package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/gkoos/eris/connectors/confluence"
	"github.com/gkoos/eris/connectors/github"
	"github.com/gkoos/eris/connectors/jira"
	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/embedding"
	"github.com/gkoos/eris/internal/indexer"
)

type IndexRequest struct {
	// Sources are the folders the index is built from. Documents are namespaced by
	// source id, and anything the index holds that no source lists any more is removed.
	Sources []indexer.Source
	DBPath  string
	Rebuild bool
	// Scoped limits what the run may delete to the documents of the listed sources. Without
	// it the run is a full replacement: the index ends up holding exactly the listed sources
	// and everything else is removed. A scoped run refreshes those sources, deletes what
	// they no longer contain, and leaves every other source alone. It cannot be combined
	// with Rebuild, and it is refused when it would change the index's embedding identity,
	// because the vectors of the other sources would then no longer match.
	Scoped bool
	// Staged writes the run into the replacement a staged rebuild initialised, refreshing
	// only the listed sources. The live index is not touched; PublishRebuild switches the
	// replacement in. It behaves as a scoped run and cannot be combined with Rebuild.
	Staged bool
	// Progress, when set, is called synchronously as the run advances. It must not
	// block for long, because indexing waits for it.
	Progress func(ProgressEvent)
	// Provider overrides provider resolution. Tests inject a deterministic
	// provider here; command paths leave it nil and resolve from Embedding.
	Provider embedding.Provider
	// Embedding configures provider resolution when Provider is nil.
	Embedding embedding.Options
	// AttemptID is the caller's id for this attempt, recorded with every source's
	// committed result. It defaults to the run id and is distinct from it: a caller that
	// retries after an uncertain outcome reads it back to learn whether the attempt
	// committed.
	AttemptID string
	// GitHub overrides the client github sources read through. Tests inject one pointed at a
	// test server here; command paths leave it nil and build one from the environment.
	GitHub *github.Client
	// Confluence overrides the clients confluence sources read through. Tests inject clients
	// pointed at a test server here; command paths leave it nil and resolve credentials from
	// the environment.
	Confluence *confluence.ClientSet
	// Jira overrides the clients jira sources read through, one per site. Tests inject
	// clients pointed at a test server here; command paths leave it nil and resolve
	// credentials from the environment.
	Jira *jira.ClientSet
}

// SourceResult is what one source contributed to an index run.
type SourceResult struct {
	ID           string
	Type         string
	Folder       string
	MetadataPath string
	PageCount    int
	CheckedFiles int
	// SkippedFiles counts files a files source left out: links, files over the size limit,
	// and files that are empty, not text or could not be read as documents.
	SkippedFiles int
	// SkipReasons counts the skipped files by reason, nil when none were skipped.
	SkipReasons map[string]int
	// PartialDocuments lists documents that were indexed with part of their content missing.
	PartialDocuments []indexer.PartialDocument
	// UnreadableFiles counts files that could not be read as a whole item. Whatever the
	// index already holds for them is kept instead of being deleted.
	UnreadableFiles int
	// FailedFiles counts items of a remote source that could not be downloaded or extracted
	// as a whole. Whatever the index held for them was removed, and the next run retries them.
	FailedFiles int
	// CommitSHA is the commit a github source was read at.
	CommitSHA string
	// Repository, with Branch or Commit, identifies a github source; all are empty for every
	// other type.
	Repository string
	Branch     string
	Commit     string
	// Seeds are the crawl seeds of a confluence source.
	Seeds []string
	// Incomplete reports that a direct Confluence crawl did not finish discovery.
	Incomplete bool
	// IncompleteReasons names each discovery step that did not finish.
	IncompleteReasons []string
	// RetainedPages counts pages that keep their earlier index because an incomplete crawl
	// did not reach them.
	RetainedPages int
	// CrawlWarnings lists problems of pages that were still indexed.
	CrawlWarnings []string
	// AttemptID, CompletedAt, Outcome and Warnings are the result committed for this source
	// by the run, read back from what was stored.
	AttemptID   string
	CompletedAt string
	Outcome     string
	Warnings    []string
}

type IndexResponse struct {
	Status      string
	Incremental bool
	Rebuild     bool
	// Scoped reports that the run could only delete documents of the sources it listed.
	Scoped bool
	// Staged reports that the run wrote into a staged rebuild's replacement, not the live index.
	Staged              bool
	DBPath              string
	EmbeddingName       string
	EmbeddingSource     string
	EmbeddingWrites     int
	EmbeddingPruned     int
	EmbeddingDimension  int
	EmbeddingCapability string
	// Sources lists what each source contributed, in the order they were given.
	Sources []SourceResult
	// PageCount and CheckedFiles total the sources.
	PageCount    int
	CheckedFiles int
	Inserted     int
	Updated      int
	// MetadataUpdates counts pages whose text was unchanged but whose crawler
	// metadata moved; they are refreshed without re-embedding anything.
	MetadataUpdates int
	Skipped         int
	Deleted         int
	ChunkWrites     int
	RunID           string
	DBStats         *db.Stats
	// Corpus is the crawl this run recorded, carrying the run's own start time as
	// IndexedAt, so a caller can tell whether the run read a corpus that was still moving.
	Corpus *db.CorpusSnapshot
}

func Index(ctx context.Context, req IndexRequest) (*IndexResponse, error) {
	dbPath := strings.TrimSpace(req.DBPath)
	if dbPath == "" {
		return nil, fmt.Errorf("index requires a non-empty --db path")
	}
	if req.Scoped && req.Rebuild {
		return nil, fmt.Errorf("a scoped run cannot rebuild: a rebuild recreates the whole index")
	}
	if req.Staged && req.Rebuild {
		return nil, fmt.Errorf("a staged run cannot rebuild: a rebuild recreates the whole index")
	}
	scoped := req.Scoped || req.Staged

	// The index may live inside a source folder, and taking its lock creates that folder.
	// A folder that does not exist is a mistake, not an empty source, so it is refused
	// before anything can bring it into being.
	for _, source := range req.Sources {
		folder := strings.TrimSpace(source.Folder)
		sourceType := strings.TrimSpace(source.Type)
		if sourceType != "" && !indexer.IsIndexableType(sourceType) {
			continue
		}
		if _, err := os.Stat(folder); folder != "" && errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("index preflight failed for source %q: source folder does not exist: %s", strings.TrimSpace(source.ID), folder)
		}
	}

	// A rebuild deletes the database files, so it must be the only user; every
	// other run shares the index with queries.
	lock, err := db.AcquireLock(dbPath, req.Rebuild)
	if err != nil {
		return nil, fmt.Errorf("index lock failed: %w", err)
	}
	defer func() { _ = lock.Release() }()

	// Runs that write take turns, so the committed types resolved below and the embedding
	// identity checked later are still the stored ones when this run writes. A rebuild
	// already has the index alone.
	if !req.Rebuild {
		writer, err := db.AcquireWriterLock(dbPath)
		if err != nil {
			return nil, fmt.Errorf("index writer lock failed: %w", err)
		}
		defer func() { _ = writer.Release() }()
	}

	// A staged rebuild owns the index until it is published or discarded: an ordinary
	// refresh would write the live index after staging began and then be replaced by it.
	if !req.Rebuild && !req.Staged && stagedRebuildExists(dbPath) {
		return nil, fmt.Errorf("a rebuild is staged for %s; publish it with --rebuild-publish or discard it with --rebuild-discard before indexing", dbPath)
	}

	// Types are resolved before normalisation infers one: a known source keeps the type it
	// was committed with, and detection only ever sees a source that is new. A staged
	// rebuild starts from an empty replacement, so it resolves types the way a rebuild
	// does and can change a source's type.
	resolved, err := resolveCommittedTypes(ctx, dbPath, req.Sources, req.Rebuild || req.Staged)
	if err != nil {
		return nil, fmt.Errorf("index sources are invalid: %w", err)
	}
	sources, err := indexer.NormalizeSources(resolved)
	if err != nil {
		return nil, fmt.Errorf("index sources are invalid: %w", err)
	}
	for _, source := range sources {
		if !indexer.IsIndexableType(source.Type) {
			return nil, fmt.Errorf("index sources are invalid: source %q has type %q, which this build cannot index yet", source.ID, source.Type)
		}
	}

	owned, err := db.OwnedPaths(dbPath)
	if err != nil {
		return nil, fmt.Errorf("index db path is invalid: %w", err)
	}

	sourceResults := make([]SourceResult, 0, len(sources))
	for _, source := range sources {
		summary, err := indexer.PreflightSource(source, owned)
		if err != nil {
			return nil, fmt.Errorf("index preflight failed for source %q: %w", source.ID, err)
		}
		sourceResults = append(sourceResults, SourceResult{
			ID:           source.ID,
			Type:         source.Type,
			Folder:       summary.FolderPath,
			MetadataPath: summary.MetadataPath,
			PageCount:    summary.PageCount,
			CheckedFiles: summary.MarkdownChecked,
			Repository:   source.Repository,
			Branch:       source.Branch,
			Commit:       source.Commit,
			Seeds:        source.Seeds,
		})
	}

	// A rebuild builds its replacement beside the live index and swaps it in once every
	// source has been read and published, so a failure leaves the live index as it was.
	// The exclusive lock means a staged file already there is the leftover of a crashed run.
	// A staged run writes into the replacement a staged rebuild initialised and leaves the
	// live index alone.
	workPath := dbPath
	published := false
	switch {
	case req.Rebuild:
		workPath, err = db.StagedPath(dbPath)
		if err != nil {
			return nil, fmt.Errorf("index rebuild failed to resolve db path: %w", err)
		}
		if err := db.RemoveDatabaseFiles(workPath); err != nil {
			return nil, fmt.Errorf("index rebuild failed to clear a leftover replacement: %w", err)
		}
		defer func() {
			if !published {
				_ = db.RemoveDatabaseFiles(workPath)
			}
		}()
	case req.Staged:
		stagedPath, exists, err := stagedRebuildPath(dbPath)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, fmt.Errorf("no staged rebuild exists for %s; create one with: eris index --config <file> --rebuild-init", dbPath)
		}
		workPath = stagedPath
	}

	database, err := db.Open(workPath)
	if err != nil {
		return nil, fmt.Errorf("index db init failed: %w", err)
	}
	defer func() { _ = database.Close() }()

	if err := db.Migrate(ctx, database); err != nil {
		return nil, fmt.Errorf("index db migration failed: %w", err)
	}

	runMode := "incremental"
	if req.Rebuild || req.Staged {
		runMode = "rebuild"
	}

	run, err := db.BeginRun(ctx, database, runMode)
	if err != nil {
		return nil, fmt.Errorf("index run tracking failed: %w", err)
	}

	// The provider is resolved before the sources are read, because whether a stored
	// document can be kept without reading its file depends on the vectors it holds.
	embProvider, embOptions, embSource, err := resolveIndexProvider(req.Provider, req.Embedding)
	if err != nil {
		return nil, err
	}

	// An empty identity tells the store that no vectors are expected, which keeps
	// the skip decision correct when embeddings are disabled.
	embeddingName := ""
	if embProvider.Caps().Enabled() {
		embeddingName = embProvider.Name()
	}

	if scoped {
		if err := checkScopedEmbeddingIdentity(ctx, database, sources, embeddingName); err != nil {
			return nil, err
		}
	}

	// The header puts page metadata into the embedding input, so the store has to know
	// which fields invalidate vectors when they move without the chunk text.
	headerFields := db.EmbeddingHeader{
		Title: embedding.HasContext(embOptions.Context, embedding.ContextTitle),
		Space: embedding.HasContext(embOptions.Context, embedding.ContextSpace),
	}

	// A rebuild starts from an empty database, so nothing is current and every file is read.
	loadOptions := indexer.LoadOptions{Exclude: owned, Unchanged: func(documentID string, modifiedAt string) bool {
		return db.DocumentCurrent(ctx, database, documentID, modifiedAt, embeddingName)
	}}

	// A github source reads through one client for the whole run. The token comes from the
	// environment and never from the shared configuration.
	githubClient := req.GitHub
	if githubClient == nil && hasGitHubSource(sources) {
		githubClient = newGitHubClient()
	}

	// Jira credentials are resolved for every distinct site of the run before any source is
	// read, so the rule about a cloud ID override across several sites is checked against all
	// of them at once. Credentials come from the environment, never from the shared config.
	jiraClients := req.Jira
	if jiraClients == nil && hasJiraSource(sources) {
		resolved, err := resolveJiraClients(ctx, sources)
		if err != nil {
			return nil, fmt.Errorf("index ingestion failed: %w", err)
		}
		jiraClients = resolved
	}

	var documents []indexer.DocumentInput
	var retainedIDs []string
	// keptByCheck counts the documents a source kept because its commit was already indexed.
	keptByCheck := 0
	// crawls holds the crawl each exported-crawl source reported, by position in sources.
	// Only those sources have crawl times, so a plain folder is never given a crawl.
	crawls := make([]*indexer.CrawlInfo, len(sources))
	var totalPages, totalChecked int
	for i, source := range sources {
		sourceOptions := loadOptions
		if source.Type == indexer.TypeGitHub {
			githubLoad, err := githubLoadFor(ctx, database, source.ID, githubClient, req.Rebuild || req.Staged, embeddingName)
			if err != nil {
				return nil, fmt.Errorf("index ingestion failed for source %q: %w", source.ID, err)
			}
			sourceOptions.GitHub = githubLoad
		}
		if source.Type == indexer.TypeConfluence {
			load, err := confluenceLoadFor(ctx, source, dbPath, req.Confluence, req.Progress)
			if err != nil {
				return nil, fmt.Errorf("index ingestion failed for source %q: %w", source.ID, err)
			}
			sourceOptions.Confluence = load
		}
		if source.Type == indexer.TypeJira {
			load, err := jiraLoadFor(source, jiraClients, req.Progress)
			if err != nil {
				return nil, fmt.Errorf("index ingestion failed for source %q: %w", source.ID, err)
			}
			sourceOptions.Jira = load
		}

		corpus, err := indexer.LoadSourceWith(ctx, source, indexer.DefaultChunkSize, indexer.DefaultChunkOverlap, sourceOptions)
		if err != nil {
			return nil, fmt.Errorf("index ingestion failed for source %q: %w", source.ID, err)
		}
		documents = append(documents, corpus.Documents...)

		if source.Type == indexer.TypeConfluence2md || source.Type == indexer.TypeConfluence {
			crawl := corpus.Crawl
			crawls[i] = &crawl
		}

		// What was read can differ from what the preflight counted, because a file that
		// is not text or is empty is only found when it is read.
		sourceResults[i].PageCount = len(corpus.Documents)
		sourceResults[i].SkippedFiles = corpus.Skipped
		sourceResults[i].SkipReasons = corpus.SkipReasons
		sourceResults[i].PartialDocuments = corpus.Partial
		if indexer.IsLocalType(source.Type) {
			sourceResults[i].UnreadableFiles = len(corpus.Retained)
		} else {
			sourceResults[i].RetainedPages = len(corpus.Retained)
		}
		sourceResults[i].FailedFiles = corpus.Failed
		sourceResults[i].CommitSHA = corpus.CommitSHA
		sourceResults[i].Incomplete = corpus.Incomplete
		sourceResults[i].IncompleteReasons = corpus.IncompleteReasons
		sourceResults[i].CrawlWarnings = corpus.Warnings
		if corpus.Checked > 0 {
			sourceResults[i].CheckedFiles = corpus.Checked
		}
		retainedIDs = append(retainedIDs, corpus.Retained...)

		// A source whose commit the index already holds and whose last result left no failure
		// behind was not read at all: every document it holds stays exactly as it is, and the
		// run commits the successful check against a fresh attempt.
		if corpus.KeepAll {
			kept, err := db.DocumentIDsUnder(ctx, database, source.ID, []string{"."})
			if err != nil {
				return nil, fmt.Errorf("index ingestion failed for source %q: %w", source.ID, err)
			}
			sourceResults[i].PageCount = len(kept)
			retainedIDs = append(retainedIDs, kept...)
			keptByCheck += len(kept)
		}

		// Part of the tree vanished while it was listed, so the documents the index holds
		// below it are neither confirmed nor deleted: they are kept like unreadable items
		// and the next complete listing decides.
		if len(corpus.Gaps) > 0 {
			gapIDs, err := db.LiveDocumentIDsUnder(ctx, dbPath, source.ID, corpus.Gaps)
			if err != nil {
				return nil, fmt.Errorf("index ingestion failed for source %q: %w", source.ID, err)
			}
			sourceResults[i].UnreadableFiles += len(gapIDs)
			retainedIDs = append(retainedIDs, gapIDs...)
		}
		totalPages += sourceResults[i].PageCount
		totalChecked += sourceResults[i].CheckedFiles
	}

	var inserted, updated, metadataUpdates, chunkWrites, embeddingWrites int
	// Documents kept because their source's commit was already indexed count as skipped.
	skipped := keptByCheck
	var stagedDocuments []stagedDocument
	emit := func(event ProgressEvent) {
		if req.Progress != nil {
			req.Progress(event)
		}
	}
	emit(ProgressEvent{Event: "start", Total: len(documents)})
	keepIDs := make([]string, 0, len(documents)+len(retainedIDs))
	keepIDs = append(keepIDs, retainedIDs...)
	for i, doc := range documents {
		keepIDs = append(keepIDs, doc.ID)
		if doc.Unchanged {
			// The store holds this document at this modification time with its vectors, so
			// the file was not read and nothing is written.
			skipped++
			emit(ProgressEvent{Event: "document", SourceID: doc.SourceID, DocumentID: doc.ID, Status: "skipped", Done: i + 1, Total: len(documents)})
			continue
		}
		fingerprint, err := doc.MetadataFingerprint()
		if err != nil {
			return nil, fmt.Errorf("index persistence failed for page %s: %w", doc.ID, err)
		}
		docRecord := db.DocumentRecord{
			ID:             doc.ID,
			ExternalID:     doc.ExternalID,
			SourceID:       doc.SourceID,
			SourceType:     doc.SourceType,
			Partial:        doc.Partial,
			Title:          doc.Title,
			LocalPath:      doc.LocalPath,
			ContainerKey:   doc.ContainerKey,
			SourceURL:      doc.SourceURL,
			CanonicalURL:   doc.CanonicalURL,
			LastModifiedAt: doc.ModifiedAt,
			ContentHash:    doc.ContentHash,
			MetadataHash:   fingerprint,
			Revision:       doc.Revision,
			Host:           doc.Metadata.Host,
			ParentID:       doc.Metadata.ParentID,
			CreatedAt:      doc.Metadata.CreatedAt,
			CreatedByName:  doc.Metadata.CreatedByName,
			ModifiedByName: doc.Metadata.ModifiedByName,
			Attachments:    doc.Metadata.Attachments,
			Comments:       doc.Metadata.Comments,
			Attributes:     doc.Metadata.Attributes,
			Content:        doc.Content,
			Sections:       make([]db.SectionRecord, 0, len(doc.Sections)),
		}
		for _, section := range doc.Sections {
			docRecord.Sections = append(docRecord.Sections, db.SectionRecord{Index: section.Index, Breadcrumb: section.Breadcrumb, Text: section.Text})
		}
		chunkRecords := make([]db.ChunkRecord, 0, len(doc.Chunks))
		chunkTexts := make([]string, 0, len(doc.Chunks))
		for _, ch := range doc.Chunks {
			chunkRecords = append(chunkRecords, db.ChunkRecord{
				ID:         ch.ID,
				ChunkIndex: ch.ChunkIndex,
				Text:       ch.Text,
				ChunkHash:  ch.ChunkHash,
				// The breadcrumb is what the full-text index weights as the section
				// column; without it a chunk cannot be found by an ancestor heading.
				Section:      ch.Section,
				SectionIndex: ch.SectionIndex,
			})
			chunkTexts = append(chunkTexts, embedding.DocumentText(embOptions.Context, embedding.ContextFields{
				Title:   doc.Title,
				Space:   doc.ContainerKey,
				Section: ch.Section,
			}, ch.Text))
		}

		// Nothing is written while documents are read and embedded: the plan only reads
		// the store, and the vectors are held until every document is ready to publish.
		plan, err := db.PlanDocument(ctx, database, docRecord, chunkRecords, embeddingName, headerFields)
		if err != nil {
			return nil, fmt.Errorf("index persistence failed for page %s: %w", doc.ID, err)
		}
		status := plan.Status
		switch status {
		case "inserted":
			inserted++
		case "updated":
			updated++
		case "metadata":
			metadataUpdates++
		case "skipped":
			skipped++
		}

		staged := stagedDocument{record: docRecord, chunks: chunkRecords, plan: plan}
		if plan.Rewrites() {
			chunkWrites += len(chunkRecords)
			if len(chunkRecords) > 0 && embProvider.Caps().Enabled() {
				vectors, err := embProvider.Embed(ctx, embedding.KindDocument, chunkTexts)
				if err != nil {
					return nil, fmt.Errorf("index embedding failed for page %s: %w", doc.ID, err)
				}
				for i, vec := range vectors {
					if i >= len(chunkRecords) {
						break
					}
					staged.vectors = append(staged.vectors, db.EmbeddingRecord{
						ChunkID:   chunkRecords[i].ID,
						Name:      embProvider.Name(),
						Dimension: len(vec),
						Vector:    vec,
					})
				}
			}
		}
		if status != "skipped" {
			stagedDocuments = append(stagedDocuments, staged)
		}

		emit(ProgressEvent{Event: "document", SourceID: doc.SourceID, DocumentID: doc.ID, Status: status, Done: i + 1, Total: len(documents)})
	}

	if (req.Rebuild || req.Staged) && len(retainedIDs) > 0 {
		// The replacement starts empty, so what the live index holds for an item that could
		// not be read this time is carried over, as a refresh would have kept it.
		if _, err := db.CopyRetainedDocuments(ctx, database, dbPath, retainedIDs, embeddingName); err != nil {
			return nil, fmt.Errorf("index rebuild could not keep unreadable items: %w", err)
		}
	}

	var retainedVectors []db.EmbeddingRecord
	if embProvider.Caps().Enabled() && len(retainedIDs) > 0 {
		// Retained documents were not re-read, so the loop above never embedded them. Embed
		// their stored text now, so the previous identity's vectors can be pruned at publish.
		retainedVectors, err = embedStoredChunks(ctx, database, embProvider, embOptions.Context, retainedIDs)
		if err != nil {
			return nil, err
		}
	}

	var deleted int64
	var pruned int
	var snapshot *db.CorpusSnapshot
	var dbStats *db.Stats
	attemptID := strings.TrimSpace(req.AttemptID)
	if attemptID == "" {
		attemptID = run.ID
	}
	// Everything the run changes is published in this one transaction, so a failure leaves
	// the index exactly as it was: no document without its vectors, no source half refreshed.
	err = db.InTransaction(ctx, database, func(tx *sql.Tx) error {
		for _, staged := range stagedDocuments {
			if err := db.ApplyDocumentPlan(ctx, tx, staged.record, staged.chunks, staged.plan); err != nil {
				return fmt.Errorf("index persistence failed for page %s: %w", staged.record.ID, err)
			}
			written, err := db.UpsertEmbeddings(ctx, tx, staged.vectors)
			if err != nil {
				return fmt.Errorf("index embedding persistence failed for page %s: %w", staged.record.ID, err)
			}
			embeddingWrites += written
		}
		written, err := db.UpsertEmbeddings(ctx, tx, retainedVectors)
		if err != nil {
			return fmt.Errorf("index retained embedding persistence failed: %w", err)
		}
		embeddingWrites += written

		if scoped {
			sourceIDs := make([]string, 0, len(sources))
			for _, source := range sources {
				sourceIDs = append(sourceIDs, source.ID)
			}
			deleted, err = db.DeleteSourceDocumentsNotIn(ctx, tx, sourceIDs, keepIDs)
		} else {
			deleted, err = db.DeleteDocumentsNotIn(ctx, tx, keepIDs)
		}
		if err != nil {
			return fmt.Errorf("index stale cleanup failed: %w", err)
		}

		// Keep a single vector space per index, and record which identity produced it
		// so query time can detect a mismatch instead of scoring zeros. A scoped run has
		// already refused a different identity, so it has nothing to prune.
		if embProvider.Caps().Enabled() {
			if !scoped {
				removed, err := db.DeleteEmbeddingsNotNamed(ctx, tx, embProvider.Name())
				if err != nil {
					return fmt.Errorf("index stale embedding cleanup failed: %w", err)
				}
				pruned = int(removed)
			}
			if err := db.RecordEmbeddingRun(ctx, tx, run.ID, embProvider.Name(), embProvider.Dimension(), embProvider.Caps().Capability()); err != nil {
				return fmt.Errorf("index embedding run recording failed: %w", err)
			}
		}

		if err := db.CompleteRun(ctx, tx, run.ID); err != nil {
			return fmt.Errorf("index run completion failed: %w", err)
		}

		if !scoped {
			ids := make([]string, 0, len(sources))
			for _, source := range sources {
				ids = append(ids, source.ID)
			}
			if err := db.DeleteSourceStatesNotIn(ctx, tx, ids); err != nil {
				return fmt.Errorf("index stale source state cleanup failed: %w", err)
			}
		}

		// Every listed source records its result, including one that changed nothing or
		// holds no documents, so the caller can tell a checked source from one never run.
		completedAt := time.Now().UTC().Format(time.RFC3339Nano)
		indexedAt := run.StartedAt.UTC().Format(time.RFC3339Nano)
		for i, source := range sources {
			state := committedState(source, sourceResults[i], crawls[i], run.ID, attemptID, indexedAt, completedAt)
			if err := db.RecordSourceState(ctx, tx, state); err != nil {
				return fmt.Errorf("index source state failed for source %q: %w", source.ID, err)
			}
			sourceResults[i].AttemptID = state.AttemptID
			sourceResults[i].CompletedAt = state.CompletedAt
			sourceResults[i].Outcome = state.Outcome
			sourceResults[i].Warnings = state.Warnings
		}

		snapshot, err = db.LatestCorpusSnapshot(ctx, tx)
		if err != nil {
			return fmt.Errorf("index corpus snapshot failed: %w", err)
		}

		// Read inside the transaction, so a failure here rolls the publication back
		// instead of reporting an error for a run that already committed.
		dbStats, err = db.GetStats(ctx, tx)
		if err != nil {
			return fmt.Errorf("index db stats failed: %w", err)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	if req.Rebuild {
		if err := database.Close(); err != nil {
			return nil, fmt.Errorf("index rebuild failed to close the replacement: %w", err)
		}
		if err := db.ReplaceDatabase(dbPath, workPath); err != nil {
			return nil, fmt.Errorf("index rebuild failed to switch to the replacement: %w", err)
		}
		published = true
	}

	emit(ProgressEvent{Event: "finished", Done: len(documents), Total: len(documents), Summary: &ProgressSummary{
		Inserted:        inserted,
		Updated:         updated,
		MetadataUpdates: metadataUpdates,
		Skipped:         skipped,
		Deleted:         int(deleted),
		ChunkWrites:     chunkWrites,
		EmbeddingWrites: embeddingWrites,
	}})

	return &IndexResponse{
		Status:              "phase4-ready",
		Incremental:         !req.Rebuild && !req.Staged,
		Rebuild:             req.Rebuild,
		Scoped:              scoped,
		Staged:              req.Staged,
		DBPath:              dbPath,
		EmbeddingName:       embProvider.Name(),
		EmbeddingSource:     embSource,
		EmbeddingWrites:     embeddingWrites,
		EmbeddingPruned:     pruned,
		EmbeddingDimension:  embProvider.Dimension(),
		EmbeddingCapability: embProvider.Caps().Capability(),
		Sources:             sourceResults,
		PageCount:           totalPages,
		CheckedFiles:        totalChecked,
		Inserted:            inserted,
		Updated:             updated,
		MetadataUpdates:     metadataUpdates,
		Skipped:             skipped,
		Deleted:             int(deleted),
		ChunkWrites:         chunkWrites,
		RunID:               run.ID,
		DBStats:             dbStats,
		Corpus:              snapshot,
	}, nil
}

// resolveIndexProvider prefers an injected provider so tests never touch the
// network, and otherwise resolves one from flags, environment and defaults. It returns
// the merged options too: the caller builds document text from the context selection,
// which the environment or the configuration file may have supplied.
func resolveIndexProvider(injected embedding.Provider, options embedding.Options) (embedding.Provider, embedding.Options, string, error) {
	if injected != nil {
		return injected, options, "injected", nil
	}

	resolution, err := embedding.Resolve(options)
	if err != nil {
		return nil, embedding.Options{}, "", err
	}
	return resolution.Provider, resolution.Options, resolution.Source, nil
}

// stagedDocument is a document read and embedded but not yet written: the run publishes
// every staged document in one transaction.
type stagedDocument struct {
	record  db.DocumentRecord
	chunks  []db.ChunkRecord
	plan    db.DocumentPlan
	vectors []db.EmbeddingRecord
}

// committedState builds the result a run commits for one source. The outcome carries a
// warning when an item failed in isolation or was only indexed in part: the source's
// other items were still committed, but a caller should not treat the run as clean.
//
// The failure flag drives the next sync of a remote source: it is set only when an isolated
// item failure left a complete failure behind, so a retry compares the tree again. A local
// source keeps what it holds for an unreadable item instead, and the same flag records that
// something was kept rather than refreshed.
func committedState(source indexer.Source, result SourceResult, crawl *indexer.CrawlInfo, runID, attemptID, indexedAt, completedAt string) db.SourceState {
	warnings := []string{}
	if result.UnreadableFiles > 0 {
		warnings = append(warnings, fmt.Sprintf("%d items could not be read; any earlier version in the index was kept", result.UnreadableFiles))
	}
	if result.FailedFiles > 0 {
		warnings = append(warnings, fmt.Sprintf("%d items could not be read and were removed from the index", result.FailedFiles))
	}
	if result.Incomplete {
		reason := "discovery was incomplete"
		if len(result.IncompleteReasons) > 0 {
			reason += ": " + strings.Join(result.IncompleteReasons, "; ")
		}
		if result.RetainedPages > 0 {
			reason += fmt.Sprintf("; %d pages that were not reached keep their earlier index", result.RetainedPages)
		}
		warnings = append(warnings, reason)
	}
	warnings = append(warnings, result.CrawlWarnings...)
	for _, partial := range result.PartialDocuments {
		warnings = append(warnings, fmt.Sprintf("%s was indexed in part (%s)", partial.Path, partial.Reason))
	}

	failed := result.UnreadableFiles > 0
	if !indexer.IsLocalType(source.Type) {
		failed = result.FailedFiles > 0 || result.Incomplete
	}

	state := db.SourceState{
		SourceID:    source.ID,
		Type:        source.Type,
		RunID:       runID,
		AttemptID:   attemptID,
		IndexedAt:   indexedAt,
		CompletedAt: completedAt,
		Outcome:     db.OutcomeSuccess,
		Warnings:    warnings,
		CommitSHA:   result.CommitSHA,
		HasFailures: failed,
	}
	if len(warnings) > 0 {
		state.Outcome = db.OutcomeSuccessWithWarnings
	}
	if crawl != nil {
		state.Crawl = &db.SourceCrawl{
			StartedAt: crawl.StartedAt, CompletedAt: crawl.CompletedAt, SucceededAt: crawl.SucceededAt,
			Mode: crawl.Mode, SeedCount: crawl.SeedCount,
		}
	}

	return state
}

// githubLoadFor reads the checkpoint the index holds for a github source and builds the
// options its load runs with. A rebuild starts from an empty replacement index that holds no
// checkpoint and no document, so every blob is read again and reported against the replacement.
func githubLoadFor(ctx context.Context, database *sql.DB, sourceID string, client *github.Client, rebuild bool, embeddingName string) (*indexer.GitHubLoad, error) {
	load := &indexer.GitHubLoad{
		Client: client,
		Current: func(documentID string, blobSHA string) bool {
			return db.DocumentCurrentBlob(ctx, database, documentID, blobSHA, embeddingName)
		},
		Rebuild: rebuild,
	}
	if rebuild {
		return load, nil
	}

	state, err := db.GetSourceState(ctx, database, sourceID)
	if err != nil {
		return nil, err
	}
	if state != nil && state.Type == indexer.TypeGitHub {
		load.Known = true
		load.CommitSHA = state.CommitSHA
		load.HasFailures = state.HasFailures
	}

	return load, nil
}

// newGitHubClient builds the repository client from the environment. The token is read from
// GITHUB_TOKEN and never from a shared configuration file; ERIS_GITHUB_API_URL points the
// client at another host, such as a GitHub Enterprise installation.
func newGitHubClient() *github.Client {
	return github.New(github.Options{
		Token:   os.Getenv("GITHUB_TOKEN"),
		APIBase: os.Getenv("ERIS_GITHUB_API_URL"),
	})
}

// hasGitHubSource reports whether any source of the run reads a repository.
func hasGitHubSource(sources []indexer.Source) bool {
	for _, source := range sources {
		if source.Type == indexer.TypeGitHub {
			return true
		}
	}

	return false
}

const (
	confluenceRetryAttempts  = 3
	confluenceRetryBackoffMS = 500
	confluenceRateLimitRPM   = 60000
)

// confluenceLoadFor builds what a direct Confluence source is read with. A caller-injected
// client set is used as it is; otherwise the clients are resolved from the seeds with the
// credentials in the environment, which never come from the shared configuration. The crawl
// reuses the index's stored text through the document hashes, so no crawl state is kept.
func confluenceLoadFor(ctx context.Context, source indexer.Source, dbPath string, injected *confluence.ClientSet, progress func(ProgressEvent)) (*indexer.ConfluenceLoad, error) {
	clients := injected
	if clients == nil {
		resolved, err := confluence.ResolveAuth(ctx, confluence.AuthOptions{
			Seeds:        source.Seeds,
			Username:     os.Getenv("CONFLUENCE_USERNAME"),
			Token:        os.Getenv("CONFLUENCE_TOKEN"),
			AuthMode:     os.Getenv("CONFLUENCE_AUTH_MODE"),
			CloudID:      os.Getenv("CONFLUENCE_CLOUD_ID"),
			Retry:        confluence.RetryConfig{MaxAttempts: confluenceRetryAttempts, InitialBackoffMS: confluenceRetryBackoffMS},
			RateLimitRPM: confluenceRateLimitRPM,
			Concurrency:  indexer.DefaultConfluenceConcurrency,
		})
		if err != nil {
			return nil, err
		}
		clients = resolved.Clients()
	}

	load := &indexer.ConfluenceLoad{
		Clients:        clients,
		MaxDepth:       indexer.DefaultConfluenceMaxDepth,
		Concurrency:    indexer.DefaultConfluenceConcurrency,
		QueueSize:      indexer.DefaultConfluenceQueueSize,
		FollowChildren: indexer.DefaultConfluenceFollowChildren,
		Indexed: func() ([]string, error) {
			return db.LiveDocumentIDsUnder(ctx, dbPath, source.ID, []string{"."})
		},
	}
	if progress != nil {
		sourceID := source.ID
		load.OnEvent = func(event confluence.Event) {
			progress(ProgressEvent{
				Event:      "crawl",
				Kind:       event.Kind,
				SourceID:   sourceID,
				DocumentID: sourceID + "/" + confluence.PageKey(event.Host, event.PageID),
				Status:     event.Status,
				Message:    event.Message,
			})
		}
	}

	return load, nil
}

// resolveJiraClients authenticates the run's Jira credentials against every distinct Jira
// site it reads. Credentials are read from the environment and never from the shared
// configuration, as with the other remote sources; the connector refuses a cloud ID override
// when the run reads several distinct sites.
func resolveJiraClients(ctx context.Context, sources []indexer.Source) (*jira.ClientSet, error) {
	sites := make([]string, 0, len(sources))
	for _, source := range sources {
		if source.Type == indexer.TypeJira {
			sites = append(sites, source.URL)
		}
	}

	return jira.ResolveAuth(ctx, jira.AuthOptions{
		Sites:    sites,
		Username: os.Getenv("JIRA_USERNAME"),
		Token:    os.Getenv("JIRA_TOKEN"),
		AuthMode: os.Getenv("JIRA_AUTH_MODE"),
		CloudID:  os.Getenv("JIRA_CLOUD_ID"),
	})
}

// jiraLoadFor builds what one jira source is read with: the client bound to its own site and
// the progress callback that reports each acquired issue as the existing crawl progress
// event, one event per issue.
func jiraLoadFor(source indexer.Source, clients *jira.ClientSet, progress func(ProgressEvent)) (*indexer.JiraLoad, error) {
	client := clients.ForSite(source.URL)
	if client == nil {
		return nil, fmt.Errorf("no Jira client was resolved for site %s", source.URL)
	}

	load := &indexer.JiraLoad{Client: client}
	if progress != nil {
		sourceID := source.ID
		load.OnEvent = func(event indexer.JiraEvent) {
			progress(ProgressEvent{
				Event:      "crawl",
				Kind:       "page",
				SourceID:   sourceID,
				DocumentID: event.DocumentID,
				Status:     event.Status,
				Message:    event.Message,
			})
		}
	}

	return load, nil
}

// hasJiraSource reports whether any source of the run reads a Jira site.
func hasJiraSource(sources []indexer.Source) bool {
	for _, source := range sources {
		if source.Type == indexer.TypeJira {
			return true
		}
	}

	return false
}

// resolveCommittedTypes gives each source without a type the one the index already holds
// for its id, so detection only runs for a source the index has never seen. An explicit
// type that disagrees with the committed one is refused unless the run rebuilds, because
// the stored documents were read as the old type. A missing or unreadable database means
// nothing is committed; the run's own database checks report a real fault.
func resolveCommittedTypes(ctx context.Context, dbPath string, sources []indexer.Source, rebuild bool) ([]indexer.Source, error) {
	if rebuild {
		return sources, nil
	}
	committed := committedSourceTypes(ctx, dbPath)

	resolved := make([]indexer.Source, len(sources))
	for i, source := range sources {
		source.ID = strings.TrimSpace(source.ID)
		source.Type = strings.TrimSpace(source.Type)
		if known, ok := committed[source.ID]; ok {
			switch {
			case source.Type == "":
				source.Type = known
			case source.Type != known:
				return nil, fmt.Errorf("source %q is a %s source in this index and cannot be indexed as %s; remove it with --remove-source or rebuild", source.ID, known, source.Type)
			}
		}
		resolved[i] = source
	}

	return resolved, nil
}

// committedSourceTypes reads the source types stored in an existing index, and returns
// nil when there is no index or it cannot be read.
func committedSourceTypes(ctx context.Context, dbPath string) map[string]string {
	if _, err := os.Stat(dbPath); err != nil {
		return nil
	}
	database, err := db.Open(dbPath)
	if err != nil {
		return nil
	}
	defer func() { _ = database.Close() }()

	types, err := db.SourceTypes(ctx, database)
	if err != nil {
		return nil
	}

	return types
}

// embedStoredChunks embeds the stored text of documents that were not re-read, with the
// same header the indexing loop uses, and returns the vectors for the caller to publish.
func embedStoredChunks(ctx context.Context, database *sql.DB, provider embedding.Provider, selection []string, documentIDs []string) ([]db.EmbeddingRecord, error) {
	chunks, err := db.ChunksMissingEmbedding(ctx, database, documentIDs, provider.Name())
	if err != nil {
		return nil, fmt.Errorf("index retained chunk lookup failed: %w", err)
	}

	const batchSize = 64
	var records []db.EmbeddingRecord
	for start := 0; start < len(chunks); start += batchSize {
		batch := chunks[start:min(start+batchSize, len(chunks))]
		texts := make([]string, 0, len(batch))
		for _, chunk := range batch {
			texts = append(texts, embedding.DocumentText(selection, embedding.ContextFields{Title: chunk.Title, Space: chunk.Space, Section: chunk.Section}, chunk.Text))
		}

		vectors, err := provider.Embed(ctx, embedding.KindDocument, texts)
		if err != nil {
			return nil, fmt.Errorf("index retained embedding failed: %w", err)
		}
		for i, vector := range vectors {
			if i >= len(batch) {
				break
			}
			records = append(records, db.EmbeddingRecord{ChunkID: batch[i].ID, Name: provider.Name(), Dimension: len(vector), Vector: vector})
		}
	}

	return records, nil
}

// checkScopedEmbeddingIdentity refuses a scoped run that would leave the index with vectors
// of two identities, or with vectors for only some of its documents. Either one makes vector
// and hybrid queries reject or under-serve the sources the run did not touch.
func checkScopedEmbeddingIdentity(ctx context.Context, database *sql.DB, sources []indexer.Source, embeddingName string) error {
	manifest, err := db.EmbeddingManifest(ctx, database)
	if err != nil {
		return fmt.Errorf("index embedding identity check failed: %w", err)
	}

	if embeddingName == "" {
		if len(manifest.Names) > 0 {
			return fmt.Errorf("a scoped run without embeddings would leave the sources it refreshes without the vectors %q the rest of the index holds; index every source or rebuild instead", manifest.Names[0])
		}
		return nil
	}

	for _, name := range manifest.Names {
		if name != embeddingName {
			return fmt.Errorf("a scoped run would mix embedding identities: the index holds vectors from %q and this run uses %q; index every source or rebuild instead", name, embeddingName)
		}
	}
	sourceIDs := make([]string, 0, len(sources))
	for _, source := range sources {
		sourceIDs = append(sourceIDs, source.ID)
	}
	others, err := db.CountChunksOutsideSourcesWithoutEmbedding(ctx, database, sourceIDs, embeddingName)
	if err != nil {
		return fmt.Errorf("index embedding identity check failed: %w", err)
	}
	if others > 0 {
		return fmt.Errorf("a scoped run would embed only the sources it refreshes: %d chunks of the other sources have no vectors from %q; index every source or rebuild instead", others, embeddingName)
	}

	return nil
}
