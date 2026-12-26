package service

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/embedding"
	"github.com/gkoos/eris/internal/embedding/embeddingtest"
	"github.com/gkoos/eris/internal/extract"
	"github.com/gkoos/eris/internal/indexer"
	"github.com/gkoos/eris/internal/query"
)

// stubFormat reads files of the made-up ".stub" type: one "breadcrumb|text" section per
// line, with a few magic bodies that fail the way real parsers do.
type stubFormat struct {
	calls *int
}

func (stubFormat) Extensions() []string { return []string{".stub"} }
func (stubFormat) MaxSize() int64       { return 1 << 20 }

func (s stubFormat) Extract(_ context.Context, r io.ReaderAt, size int64) (extract.Result, error) {
	*s.calls++

	body := make([]byte, size)
	if _, err := r.ReadAt(body, 0); err != nil && !errors.Is(err, io.EOF) {
		return extract.Result{}, err
	}
	if string(body) == "ENCRYPTED" {
		return extract.Result{}, extract.Fail(extract.ReasonEncrypted, errors.New("password required"))
	}

	var result extract.Result
	for line := range strings.SplitSeq(string(body), "\n") {
		crumb, text, found := strings.Cut(line, "|")
		switch {
		case line == "PARTIAL":
			result.Partial = &extract.Partial{Reason: "pages failed", Missing: 1, Total: 3}
		case found:
			result.Sections = append(result.Sections, extract.Section{Breadcrumb: crumb, Text: text})
		}
	}

	return result, nil
}

func registerStubFormat(t *testing.T) *int {
	t.Helper()

	calls := new(int)
	t.Cleanup(extract.Register(stubFormat{calls: calls}))

	return calls
}

func docSources(root string) []indexer.Source {
	return []indexer.Source{{ID: "docs", Type: indexer.TypeFolder, Folder: root}}
}

// setModTime gives a file a distinct modification time. The store keeps whole seconds, so a
// test that edits a file twice within one second has to move the time itself.
func setModTime(t *testing.T, path string, offset time.Duration) {
	t.Helper()

	when := time.Now().Add(offset)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatalf("set modification time: %v", err)
	}
}

func countResults(t *testing.T, dbPath string, text string) int {
	t.Helper()

	found, err := Query(context.Background(), dbPath, query.Request{Text: text, Mode: "lexical", TopK: 10, CandidateK: 10})
	if err != nil {
		t.Fatalf("query %q: %v", text, err)
	}

	return len(found.Results)
}

func TestIndexReadsDocumentFormatsAndFindsThemByBreadcrumb(t *testing.T) {
	registerStubFormat(t)
	ctx := context.Background()
	root := writeNotesFolder(t, map[string]string{
		"guide.stub": "Deployment > Rollback|restore the previous release\nAppendix|glossary of terms",
		"note.md":    "# Note\n\nplain markdown",
	})
	dbPath := filepath.Join(t.TempDir(), "index.db")

	resp, err := Index(ctx, IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: embeddingtest.New(8)})
	if err != nil || resp.Inserted != 2 || resp.PageCount != 2 {
		t.Fatalf("index: %+v, %v, want both documents inserted", resp, err)
	}

	for text, want := range map[string]int{"previous": 1, "Rollback": 1, "Appendix": 1, "markdown": 1} {
		if got := countResults(t, dbPath, text); got != want {
			t.Fatalf("query %q returned %d results, want %d", text, got, want)
		}
	}
	found, err := Query(ctx, dbPath, query.Request{Text: "glossary", Mode: "lexical", TopK: 5, CandidateK: 10})
	if err != nil || len(found.Results) != 1 || found.Results[0].DocumentID != "docs/guide.stub" || found.Results[0].SourceType != indexer.TypeFolder || found.Results[0].Title != "guide" {
		t.Fatalf("result = %+v, %v, want the document under its path with the file name as title", found, err)
	}
}

func TestIndexDoesNotExtractUnchangedDocumentsAgain(t *testing.T) {
	calls := registerStubFormat(t)
	ctx := context.Background()
	root := writeNotesFolder(t, map[string]string{"a.stub": "Page 1|alpha words", "note.md": "# Note\n\nbody"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	request := func(provider *embeddingtest.Provider, rebuild bool) IndexRequest {
		return IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: provider, Rebuild: rebuild}
	}

	if _, err := Index(ctx, request(embeddingtest.New(8), false)); err != nil || *calls != 1 {
		t.Fatalf("first run: calls = %d, %v, want one extraction", *calls, err)
	}

	again, err := Index(ctx, request(embeddingtest.New(8), false))
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if *calls != 1 {
		t.Fatalf("calls = %d after an unchanged run, want the document not extracted again", *calls)
	}
	if again.Skipped != 2 || again.Inserted != 0 || again.Updated != 0 || again.PageCount != 2 || again.Deleted != 0 {
		t.Fatalf("second run = %+v, want both documents kept and counted", again)
	}
	if got := countResults(t, dbPath, "alpha"); got != 1 {
		t.Fatalf("the kept document must stay searchable, got %d results", got)
	}

	if _, err := Index(ctx, request(embeddingtest.NewWithCaps("stub:other", 8, embedding.Caps{Semantic: true}), false)); err != nil || *calls != 2 {
		t.Fatalf("a new embedding identity needs the chunks again: calls = %d, %v, want a second extraction", *calls, err)
	}

	if _, err := Index(ctx, request(embeddingtest.NewWithCaps("stub:other", 8, embedding.Caps{Semantic: true}), true)); err != nil || *calls != 3 {
		t.Fatalf("a rebuild reads everything: calls = %d, %v", *calls, err)
	}
}

func TestIndexUpdatesBreadcrumbsWhenOnlyTheStructureChanges(t *testing.T) {
	calls := registerStubFormat(t)
	ctx := context.Background()
	root := writeNotesFolder(t, map[string]string{"a.stub": "Chapter One|same words"})
	file := filepath.Join(root, "a.stub")
	dbPath := filepath.Join(t.TempDir(), "index.db")
	request := IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: embeddingtest.New(8)}

	setModTime(t, file, -time.Hour)
	if _, err := Index(ctx, request); err != nil {
		t.Fatalf("index: %v", err)
	}
	if countResults(t, dbPath, "Chapter") != 1 || countResults(t, dbPath, "Appendix") != 0 {
		t.Fatal("the breadcrumb must be searchable before the edit")
	}

	if err := os.WriteFile(file, []byte("Appendix|same words"), 0o644); err != nil {
		t.Fatalf("edit: %v", err)
	}
	setModTime(t, file, -30*time.Minute)

	resp, err := Index(ctx, request)
	if err != nil {
		t.Fatalf("re-index: %v", err)
	}
	if *calls != 2 || resp.Updated != 1 {
		t.Fatalf("calls = %d, updated = %d, want the edited file read and its document rewritten", *calls, resp.Updated)
	}
	if countResults(t, dbPath, "Appendix") != 1 || countResults(t, dbPath, "Chapter") != 0 {
		t.Fatal("the stored breadcrumb must follow a structural change although the text is the same")
	}
}

func TestIndexRemovesDocumentsOfDeletedFiles(t *testing.T) {
	registerStubFormat(t)
	ctx := context.Background()
	root := writeNotesFolder(t, map[string]string{"a.stub": "P|alpha", "b.stub": "P|beta"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	request := IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: embeddingtest.New(8)}

	if _, err := Index(ctx, request); err != nil {
		t.Fatalf("index: %v", err)
	}
	if err := os.Remove(filepath.Join(root, "a.stub")); err != nil {
		t.Fatalf("delete: %v", err)
	}

	resp, err := Index(ctx, request)
	if err != nil || resp.Deleted != 1 || resp.Skipped != 1 {
		t.Fatalf("resp = %+v, %v, want the deleted file's document removed and the other kept", resp, err)
	}
	if countResults(t, dbPath, "alpha") != 0 || countResults(t, dbPath, "beta") != 1 {
		t.Fatal("only the deleted file's document may leave the index")
	}
}

func TestIndexKeepsTheEarlierVersionOfAFileThatBecomesUnreadable(t *testing.T) {
	registerStubFormat(t)
	ctx := context.Background()
	root := writeNotesFolder(t, map[string]string{"a.stub": "P|alpha", "b.stub": "P|beta"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	request := IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: embeddingtest.New(8)}

	if _, err := Index(ctx, request); err != nil {
		t.Fatalf("index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.stub"), []byte("ENCRYPTED"), 0644); err != nil {
		t.Fatalf("break file: %v", err)
	}
	setModTime(t, filepath.Join(root, "a.stub"), time.Hour)

	for _, scoped := range []bool{false, true} {
		request.Scoped = scoped
		resp, err := Index(ctx, request)
		if err != nil {
			t.Fatalf("scoped = %v: %v", scoped, err)
		}
		if resp.Deleted != 0 || resp.Sources[0].UnreadableFiles != 1 {
			t.Fatalf("scoped = %v: deleted = %d, unreadable = %d, want 0 and 1", scoped, resp.Deleted, resp.Sources[0].UnreadableFiles)
		}
		if countResults(t, dbPath, "alpha") != 1 || countResults(t, dbPath, "beta") != 1 {
			t.Fatalf("scoped = %v: an unreadable file must keep its earlier text", scoped)
		}
	}
}

func TestIndexUpdatesTheFirstFileKeepsTheSecondAndRecoversItOnRetry(t *testing.T) {
	registerStubFormat(t)
	ctx := context.Background()
	root := writeNotesFolder(t, map[string]string{"a.stub": "P|alpha", "b.stub": "P|beta"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	request := IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: embeddingtest.New(8)}

	if _, err := Index(ctx, request); err != nil {
		t.Fatalf("index: %v", err)
	}

	write := func(name string, content string, offset time.Duration) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		setModTime(t, filepath.Join(root, name), offset)
	}
	write("a.stub", "P|gamma", time.Hour)
	write("b.stub", "ENCRYPTED", time.Hour)

	resp, err := Index(ctx, request)
	if err != nil || resp.Updated != 1 || resp.Deleted != 0 || resp.Sources[0].UnreadableFiles != 1 {
		t.Fatalf("resp = %+v, %v, want the first file updated and the second kept", resp, err)
	}
	if countResults(t, dbPath, "gamma") != 1 || countResults(t, dbPath, "alpha") != 0 || countResults(t, dbPath, "beta") != 1 {
		t.Fatal("the first file must refresh while the second keeps its earlier text")
	}

	// The failed file has no new fingerprint stored, so an unchanged broken file is tried
	// again and a repaired one is picked up.
	write("b.stub", "P|delta", 2*time.Hour)

	resp, err = Index(ctx, request)
	if err != nil || resp.Updated != 1 || resp.Sources[0].UnreadableFiles != 0 {
		t.Fatalf("resp = %+v, %v, want the repaired file recovered", resp, err)
	}
	if countResults(t, dbPath, "delta") != 1 || countResults(t, dbPath, "beta") != 0 {
		t.Fatal("the retry must replace the kept text with the repaired content")
	}
}

func TestIndexReembedsAnUnreadableFileWhenTheProviderChanges(t *testing.T) {
	registerStubFormat(t)
	ctx := context.Background()
	root := writeNotesFolder(t, map[string]string{"a.stub": "P|alpha", "b.stub": "P|beta"})
	dbPath := filepath.Join(t.TempDir(), "index.db")

	if _, err := Index(ctx, IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: embeddingtest.New(8)}); err != nil {
		t.Fatalf("index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.stub"), []byte("ENCRYPTED"), 0644); err != nil {
		t.Fatalf("break file: %v", err)
	}
	setModTime(t, filepath.Join(root, "a.stub"), time.Hour)

	other := embeddingtest.NewWithCaps("stub:other", 8, embedding.Caps{Semantic: true})
	if _, err := Index(ctx, IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: other}); err != nil {
		t.Fatalf("index with a new provider: %v", err)
	}

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = database.Close() }()
	var chunks, withoutVector int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(NOT EXISTS (SELECT 1 FROM embeddings e WHERE e.chunk_id = c.id AND e.name = 'stub:other')), 0) FROM chunks c`).Scan(&chunks, &withoutVector); err != nil {
		t.Fatalf("count: %v", err)
	}
	if chunks != 2 || withoutVector != 0 {
		t.Fatalf("chunks = %d, without a vector = %d, want 2 and 0: the retained file must be re-embedded", chunks, withoutVector)
	}
}

func TestIndexRemovesTheDocumentOfAFileThatNowHoldsNoText(t *testing.T) {
	registerStubFormat(t)
	ctx := context.Background()
	root := writeNotesFolder(t, map[string]string{"a.stub": "P|alpha", "b.stub": "P|beta"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	request := IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: embeddingtest.New(8)}

	if _, err := Index(ctx, request); err != nil {
		t.Fatalf("index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.stub"), []byte("nothing readable"), 0644); err != nil {
		t.Fatalf("empty file: %v", err)
	}
	setModTime(t, filepath.Join(root, "a.stub"), time.Hour)

	resp, err := Index(ctx, request)
	if err != nil || resp.Deleted != 1 {
		t.Fatalf("resp = %+v, %v, want the emptied file's document removed", resp, err)
	}
	if countResults(t, dbPath, "alpha") != 0 {
		t.Fatal("a file that holds no text is excluded, so its earlier text must go")
	}
}

func TestIndexReportsSkipReasonsAndPartialDocuments(t *testing.T) {
	registerStubFormat(t)
	root := writeNotesFolder(t, map[string]string{
		"good.stub":   "P|fine",
		"locked.stub": "ENCRYPTED",
		"cut.stub":    "P|some words\nPARTIAL",
		"notes.txt":   "a\x00b",
	})

	resp, err := Index(context.Background(), IndexRequest{Sources: docSources(root), DBPath: filepath.Join(t.TempDir(), "index.db"), Provider: embeddingtest.New(8)})
	if err != nil {
		t.Fatalf("one unreadable document must not fail the run: %v", err)
	}

	source := resp.Sources[0]
	if source.PageCount != 2 || source.SkippedFiles != 2 || source.SkipReasons["encrypted"] != 1 || source.SkipReasons["not text"] != 1 {
		t.Fatalf("source = %+v, want 2 documents and 2 skipped files with their reasons", source)
	}
	if len(source.PartialDocuments) != 1 || source.PartialDocuments[0] != (indexer.PartialDocument{Path: "cut.stub", Reason: "pages failed", Missing: 1, Total: 3}) {
		t.Fatalf("partial = %+v, want the cut document reported", source.PartialDocuments)
	}
}

func TestIndexKeepsReportingAPartialDocumentOnTheNextRun(t *testing.T) {
	registerStubFormat(t)
	root := writeNotesFolder(t, map[string]string{"cut.stub": "P|some words\nPARTIAL"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	request := IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: embeddingtest.New(8)}

	for run := 1; run <= 2; run++ {
		resp, err := Index(context.Background(), request)
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		source := resp.Sources[0]
		if len(source.PartialDocuments) != 1 || source.Outcome != db.OutcomeSuccessWithWarnings {
			t.Fatalf("run %d: partial = %+v, outcome = %q, want the gap reported again", run, source.PartialDocuments, source.Outcome)
		}
	}
}

func TestIndexStopsWhenTheContextIsCancelled(t *testing.T) {
	registerStubFormat(t)
	root := writeNotesFolder(t, map[string]string{"a.stub": "P|words"})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := Index(ctx, IndexRequest{Sources: docSources(root), DBPath: filepath.Join(t.TempDir(), "index.db"), Provider: embeddingtest.New(8)}); err == nil {
		t.Fatal("a cancelled run must fail and not index")
	}
}
