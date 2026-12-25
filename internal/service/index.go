package service

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	// Progress, when set, is called synchronously as the run advances. It must not
	// block for long, because indexing waits for it.
	Progress func(ProgressEvent)
	// Provider overrides provider resolution. Tests inject a deterministic
	// provider here; command paths leave it nil and resolve from Embedding.
	Provider embedding.Provider
	// Embedding configures provider resolution when Provider is nil.
	Embedding embedding.Options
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
}

type IndexResponse struct {
	Status      string
	Incremental bool
	Rebuild     bool
	// Scoped reports that the run could only delete documents of the sources it listed.
	Scoped              bool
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
	sources, err := indexer.NormalizeSources(req.Sources)
	if err != nil {
		return nil, fmt.Errorf("index sources are invalid: %w", err)
	}
	dbPath := strings.TrimSpace(req.DBPath)
	if dbPath == "" {
		return nil, fmt.Errorf("index requires a non-empty --db path")
	}
	if req.Scoped && req.Rebuild {
		return nil, fmt.Errorf("a scoped run cannot rebuild: a rebuild recreates the whole index")
	}

	sourceResults := make([]SourceResult, 0, len(sources))
	for _, source := range sources {
		summary, err := indexer.PreflightSource(source)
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
		})
	}

	// A rebuild deletes the database files, so it must be the only user; every
	// other run shares the index with queries.
	lock, err := db.AcquireLock(dbPath, req.Rebuild)
	if err != nil {
		return nil, fmt.Errorf("index lock failed: %w", err)
	}
	defer func() { _ = lock.Release() }()

	// Runs that write take turns, so the embedding identity checked below is still the
	// stored one when this run writes its vectors. A rebuild already has the index alone.
	if !req.Rebuild {
		writer, err := db.AcquireWriterLock(dbPath)
		if err != nil {
			return nil, fmt.Errorf("index writer lock failed: %w", err)
		}
		defer func() { _ = writer.Release() }()
	}

	if req.Rebuild {
		// The WAL and shared-memory sidecars belong to the file being replaced. db.Open
		// derives its path with filepath.Abs, so the rebuild removes that same file.
		target, err := filepath.Abs(dbPath)
		if err != nil {
			return nil, fmt.Errorf("index rebuild failed to resolve db path: %w", err)
		}
		for _, path := range []string{target, target + "-wal", target + "-shm"} {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return nil, fmt.Errorf("index rebuild failed to recreate db file: %w", err)
			}
		}
	}

	database, err := db.Open(dbPath)
	if err != nil {
		return nil, fmt.Errorf("index db init failed: %w", err)
	}
	defer func() { _ = database.Close() }()

	if err := db.Migrate(ctx, database); err != nil {
		return nil, fmt.Errorf("index db migration failed: %w", err)
	}

	runMode := "incremental"
	if req.Rebuild {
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

	if req.Scoped {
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
	loadOptions := indexer.LoadOptions{Unchanged: func(documentID string, modifiedAt string) bool {
		return db.DocumentCurrent(ctx, database, documentID, modifiedAt, embeddingName)
	}}

	var documents []indexer.DocumentInput
	var retainedIDs []string
	crawls := make([]indexer.CrawlInfo, 0, len(sources))
	var totalPages, totalChecked int
	for i, source := range sources {
		corpus, err := indexer.LoadSourceWith(ctx, source, indexer.DefaultChunkSize, indexer.DefaultChunkOverlap, loadOptions)
		if err != nil {
			return nil, fmt.Errorf("index ingestion failed for source %q: %w", source.ID, err)
		}
		documents = append(documents, corpus.Documents...)

		// Only a crawl has crawl times, so a files source must not drag the combined
		// last-success time to "unknown".
		if source.Type == indexer.TypeConfluence {
			crawls = append(crawls, corpus.Crawl)
		}

		// What was read can differ from what the preflight counted, because a file that
		// is not text or is empty is only found when it is read.
		sourceResults[i].PageCount = len(corpus.Documents)
		sourceResults[i].SkippedFiles = corpus.Skipped
		sourceResults[i].SkipReasons = corpus.SkipReasons
		sourceResults[i].PartialDocuments = corpus.Partial
		sourceResults[i].UnreadableFiles = len(corpus.Retained)
		retainedIDs = append(retainedIDs, corpus.Retained...)
		totalPages += len(corpus.Documents)
		totalChecked += sourceResults[i].CheckedFiles
	}
	crawl := combineCrawls(crawls)
	crawl.PageCount = len(documents)

	var inserted, updated, metadataUpdates, skipped, chunkWrites, embeddingWrites int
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
		docRecord := db.DocumentRecord{
			ID:             doc.ID,
			PageID:         doc.PageID,
			SourceID:       doc.SourceID,
			SourceType:     doc.SourceType,
			Title:          doc.Title,
			LocalPath:      doc.LocalPath,
			SpaceKey:       doc.SpaceKey,
			SourceURL:      doc.SourceURL,
			LastModifiedAt: doc.ModifiedAt,
			ContentHash:    doc.ContentHash,
			MetadataHash:   doc.MetadataFingerprint(),
			Host:           doc.Metadata.Host,
			CanonicalURL:   doc.Metadata.CanonicalURL,
			Version:        doc.Metadata.Version,
			Depth:          doc.Metadata.Depth,
			ParentID:       doc.Metadata.ParentID,
			CreatedAt:      doc.Metadata.CreatedAt,
			CrawledAt:      doc.Metadata.CrawledAt,
			CreatedByName:  doc.Metadata.CreatedByName,
			ModifiedByName: doc.Metadata.ModifiedByName,
			IsSeed:         doc.Metadata.IsSeed,
			LinkIn:         doc.Metadata.LinkIn,
			LinkOut:        doc.Metadata.LinkOut,
			Attachments:    doc.Metadata.Attachments,
			Comments:       doc.Metadata.Comments,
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
				Space:   doc.SpaceKey,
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
	var snapshot db.CorpusSnapshot
	var dbStats *db.Stats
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

		if req.Scoped {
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
			if !req.Scoped {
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

		snapshot, err = recordSnapshot(ctx, tx, run, req.Scoped, crawl, len(crawls))
		if err != nil {
			return err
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
		Incremental:         !req.Rebuild,
		Rebuild:             req.Rebuild,
		Scoped:              req.Scoped,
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
		Corpus:              &snapshot,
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

// recordSnapshot stores the crawl the index was built from, so a later report can show how
// stale the index is relative to the crawler output. A scoped run that read no crawler
// output has no crawl to describe: writing its empty snapshot would replace the latest one
// and hide that the untouched crawler sources may be stale, so the previous snapshot stays
// in force with its original indexing time.
func recordSnapshot(ctx context.Context, tx *sql.Tx, run *db.Run, scoped bool, crawl indexer.CrawlInfo, crawlSources int) (db.CorpusSnapshot, error) {
	snapshot := db.CorpusSnapshot{
		RunID:       run.ID,
		StartedAt:   crawl.StartedAt,
		CompletedAt: crawl.CompletedAt,
		SucceededAt: crawl.SucceededAt,
		Mode:        crawl.Mode,
		SeedCount:   crawl.SeedCount,
		PageCount:   crawl.PageCount,
	}
	if scoped && crawlSources == 0 {
		previous, err := db.LatestCorpusSnapshot(ctx, tx)
		if err != nil {
			return snapshot, fmt.Errorf("index corpus snapshot failed: %w", err)
		}
		if previous != nil {
			return *previous, nil
		}
	}

	if scoped {
		// The snapshot describes the whole index, so a scoped run counts every document
		// it holds, not only the refreshed ones.
		total, err := db.GetStats(ctx, tx)
		if err != nil {
			return snapshot, fmt.Errorf("index db stats failed: %w", err)
		}
		snapshot.PageCount = total.Documents
	}
	if err := db.RecordCorpusSnapshot(ctx, tx, run.ID, snapshot); err != nil {
		return snapshot, fmt.Errorf("index corpus snapshot failed: %w", err)
	}
	// The recorded row derives IndexedAt from the run, so report the same value here.
	snapshot.IndexedAt = run.StartedAt.UTC().Format(time.RFC3339Nano)

	return snapshot, nil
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
