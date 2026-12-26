package service

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/embedding"
	"github.com/gkoos/eris/internal/embedding/embeddingtest"
	"github.com/gkoos/eris/internal/indexer"
)

func scopedFixture(t *testing.T) (a string, b string, dbPath string, both []indexer.Source, words []string) {
	t.Helper()
	a = writeTwoSectionFolder(t, "apricot alpha", "avocado anchor")
	b = writeTwoSectionFolder(t, "blueberry beta", "banana bridge")
	dbPath = filepath.Join(t.TempDir(), "index.db")
	both = []indexer.Source{{ID: "a", Folder: a}, {ID: "b", Folder: b}}
	words = []string{"apricot", "cherry", "blueberry"}
	if _, err := Index(context.Background(), IndexRequest{Sources: both, DBPath: dbPath}); err != nil {
		t.Fatalf("seed index: %v", err)
	}
	return a, b, dbPath, both, words
}

func TestScopedRefreshOfOneSourceLeavesTheOtherUntouched(t *testing.T) {
	_, _, dbPath, both, words := scopedFixture(t)
	beforeA := snapshotSource(t, dbPath, "a", words...)
	beforeB := snapshotSource(t, dbPath, "b", words...)

	resp, err := Index(context.Background(), IndexRequest{Sources: both[:1], DBPath: dbPath, Scoped: true})
	if err != nil {
		t.Fatalf("scoped index: %v", err)
	}
	if !resp.Scoped || resp.Deleted != 0 || resp.Skipped != 1 {
		t.Fatalf("scoped = %v, deleted = %d, skipped = %d, want true, 0 and 1", resp.Scoped, resp.Deleted, resp.Skipped)
	}
	requireSnapshotsEqual(t, "source a", beforeA, snapshotSource(t, dbPath, "a", words...))
	requireSnapshotsEqual(t, "source b", beforeB, snapshotSource(t, dbPath, "b", words...))
}

func TestScopedRefreshUpdatesOnlyTheChangedSource(t *testing.T) {
	a, _, dbPath, both, words := scopedFixture(t)
	beforeA := snapshotSource(t, dbPath, "a", words...)
	beforeB := snapshotSource(t, dbPath, "b", words...)

	metadata := `{"pages": {"1": {"local_path": "a.md", "title": "Page", "space_key": "ENG", "last_modified_at": "2026-02-01T12:00:00Z", "source_url": "https://example.test/1"}}}`
	if err := os.WriteFile(filepath.Join(a, "metadata.json"), []byte(metadata), 0644); err != nil {
		t.Fatalf("rewrite metadata: %v", err)
	}
	if err := os.WriteFile(filepath.Join(a, "a.md"), []byte("# One\n\ncherry gamma\n\n# Two\n\navocado anchor\n"), 0644); err != nil {
		t.Fatalf("rewrite markdown: %v", err)
	}

	resp, err := Index(context.Background(), IndexRequest{Sources: both[:1], DBPath: dbPath, Scoped: true})
	if err != nil {
		t.Fatalf("scoped index: %v", err)
	}
	if resp.Updated != 1 {
		t.Fatalf("updated = %d, want 1", resp.Updated)
	}
	afterA := snapshotSource(t, dbPath, "a", words...)
	if reflect.DeepEqual(beforeA, afterA) || !reflect.DeepEqual(afterA.Hits, []string{"cherry>a/1"}) {
		t.Fatalf("source a must reflect its new text, hits = %v", afterA.Hits)
	}
	requireSnapshotsEqual(t, "source b", beforeB, snapshotSource(t, dbPath, "b", words...))
}

func TestScopedRefreshOfAnEmptyExportIsRefusedAndChangesNothing(t *testing.T) {
	a, _, dbPath, both, words := scopedFixture(t)
	beforeA := snapshotSource(t, dbPath, "a", words...)
	beforeB := snapshotSource(t, dbPath, "b", words...)

	if err := os.WriteFile(filepath.Join(a, "metadata.json"), []byte(`{"pages": {}}`), 0644); err != nil {
		t.Fatalf("empty metadata: %v", err)
	}

	if _, err := Index(context.Background(), IndexRequest{Sources: both[:1], DBPath: dbPath, Scoped: true}); err == nil {
		t.Fatal("expected an empty export to be refused")
	}
	requireSnapshotsEqual(t, "source a", beforeA, snapshotSource(t, dbPath, "a", words...))
	requireSnapshotsEqual(t, "source b", beforeB, snapshotSource(t, dbPath, "b", words...))
}

func TestScopedDeleteWithNothingToKeepClearsOnlyTheListedSource(t *testing.T) {
	_, _, dbPath, _, words := scopedFixture(t)
	beforeB := snapshotSource(t, dbPath, "b", words...)

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	deleted, err := db.DeleteSourceDocumentsNotIn(context.Background(), database, []string{"a"}, nil)
	_ = database.Close()
	if err != nil {
		t.Fatalf("scoped delete: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	requireSourceEmpty(t, snapshotSource(t, dbPath, "a", words...), "a")
	requireSnapshotsEqual(t, "source b", beforeB, snapshotSource(t, dbPath, "b", words...))
}

func TestScopedDeleteRefusesToRunWithoutASource(t *testing.T) {
	_, _, dbPath, _, _ := scopedFixture(t)
	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = database.Close() }()
	if _, err := db.DeleteSourceDocumentsNotIn(context.Background(), database, nil, nil); err == nil {
		t.Fatal("expected an error instead of deleting the whole index")
	}
}

func TestScopedRefreshOfAFilesSourceKeepsTheCrawlSnapshot(t *testing.T) {
	ctx := context.Background()
	crawled := writeSourceFolder(t, "text")
	notes := writeNotesFolder(t, map[string]string{"a.md": "# A\n\nbody"})
	dbPath := filepath.Join(t.TempDir(), "index.db")

	metadata := `{"last_completed_crawl_completed_at": "2999-01-01T10:05:00Z", "last_successful_crawl_completed_at": "2999-01-01T10:05:00Z", "pages": {"1": {"local_path": "a.md", "title": "Page", "space_key": "ENG", "source_url": "https://example.test/1"}}}`
	if err := os.WriteFile(filepath.Join(crawled, "metadata.json"), []byte(metadata), 0o644); err != nil {
		t.Fatalf("write metadata: %v", err)
	}
	sources := []indexer.Source{{ID: "wiki", Folder: crawled}, {ID: "notes", Folder: notes}}
	if _, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath}); err != nil {
		t.Fatalf("index: %v", err)
	}

	resp, err := Index(ctx, IndexRequest{Sources: sources[1:], DBPath: dbPath, Scoped: true})
	if err != nil {
		t.Fatalf("scoped index: %v", err)
	}
	if resp.Corpus.CompletedAt != "2999-01-01T10:05:00Z" {
		t.Fatalf("response snapshot = %+v, want the crawl of the untouched source", resp.Corpus)
	}

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = database.Close() }()
	stored, err := db.LatestCorpusSnapshot(ctx, database)
	if err != nil || stored == nil || stored.CompletedAt != "2999-01-01T10:05:00Z" {
		t.Fatalf("stored snapshot = %+v, %v, want the crawl completion kept so staleness is still detected", stored, err)
	}
}

func TestScopedRunRefusesToLeaveTheIndexWithPartialVectors(t *testing.T) {
	_, _, dbPath, both, _ := scopedFixture(t)
	ctx := context.Background()

	_, err := Index(ctx, IndexRequest{Sources: both[:1], DBPath: dbPath, Embedding: embedding.Options{Skip: true}, Scoped: true})
	if err == nil || !strings.Contains(err.Error(), "without embeddings") {
		t.Fatalf("scoped run without embeddings over vectors: err = %v, want a refusal", err)
	}

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = database.Close() }()
	if _, err := database.ExecContext(ctx, `DELETE FROM embeddings`); err != nil {
		t.Fatalf("drop vectors: %v", err)
	}

	// With no vectors left, embedding only one source would leave the other bare.
	_, err = Index(ctx, IndexRequest{Sources: both[:1], DBPath: dbPath, Provider: embeddingtest.New(8), Scoped: true})
	if err == nil || !strings.Contains(err.Error(), "no vectors") {
		t.Fatalf("scoped run over a vector-less index: err = %v, want a refusal", err)
	}
}

func TestScopedRunOnAnEmptyIndexMayEmbed(t *testing.T) {
	a := writeTwoSectionFolder(t, "apricot alpha", "avocado anchor")
	dbPath := filepath.Join(t.TempDir(), "index.db")

	if _, err := Index(context.Background(), IndexRequest{Sources: []indexer.Source{{ID: "a", Folder: a}}, DBPath: dbPath, Provider: embeddingtest.New(8), Scoped: true}); err != nil {
		t.Fatalf("scoped run on an empty index: %v", err)
	}
}

func TestScopedFolderRefreshRecordsStateButNoCrawlSnapshot(t *testing.T) {
	notes := writeNotesFolder(t, map[string]string{"a.md": "# A\n\nbody"})
	other := writeNotesFolder(t, map[string]string{"b.md": "# B\n\nbody"})
	sources := []indexer.Source{{ID: "notes", Type: indexer.TypeFolder, Folder: notes}, {ID: "other", Type: indexer.TypeFolder, Folder: other}}
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := Index(context.Background(), IndexRequest{Sources: sources, DBPath: dbPath}); err != nil {
		t.Fatalf("seed index: %v", err)
	}

	resp, err := Index(context.Background(), IndexRequest{Sources: sources[:1], DBPath: dbPath, Scoped: true})
	if err != nil {
		t.Fatalf("scoped index: %v", err)
	}
	if resp.Corpus != nil {
		t.Fatalf("corpus = %+v, want none: a folder has no crawl", resp.Corpus)
	}

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = database.Close() }()
	touched, err := db.GetSourceState(context.Background(), database, "notes")
	if err != nil || touched == nil || touched.RunID != resp.RunID {
		t.Fatalf("state = %+v, %v, want the scoped run's", touched, err)
	}
	untouched, err := db.GetSourceState(context.Background(), database, "other")
	if err != nil || untouched == nil || untouched.RunID == resp.RunID {
		t.Fatalf("state = %+v, %v, want the earlier run's kept", untouched, err)
	}
}

func TestScopedRunRefusesWhenAnotherSourceLacksVectors(t *testing.T) {
	_, _, dbPath, both, _ := scopedFixture(t)
	ctx := context.Background()
	provider := embeddingtest.New(8)
	if _, err := Index(ctx, IndexRequest{Sources: both, DBPath: dbPath, Provider: provider}); err != nil {
		t.Fatalf("index with vectors: %v", err)
	}

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = database.Close() }()
	if _, err := database.ExecContext(ctx, `DELETE FROM embeddings WHERE chunk_id IN (SELECT c.id FROM chunks c JOIN documents d ON d.id = c.document_id WHERE d.source_id = 'b')`); err != nil {
		t.Fatalf("drop vectors of source b: %v", err)
	}

	_, err = Index(ctx, IndexRequest{Sources: both[:1], DBPath: dbPath, Provider: provider, Scoped: true})
	if err == nil || !strings.Contains(err.Error(), "no vectors") {
		t.Fatalf("scoped run with a bare source: err = %v, want a refusal", err)
	}
}

func TestDefaultIndexIsStillFullReplacement(t *testing.T) {
	_, _, dbPath, both, words := scopedFixture(t)

	resp, err := Index(context.Background(), IndexRequest{Sources: both[:1], DBPath: dbPath})
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	if resp.Scoped || resp.Deleted != 1 {
		t.Fatalf("scoped = %v, deleted = %d, want false and 1", resp.Scoped, resp.Deleted)
	}
	requireSourceEmpty(t, snapshotSource(t, dbPath, "b", words...), "b")
}

func TestScopedWithRebuildIsRejected(t *testing.T) {
	_, _, dbPath, both, words := scopedFixture(t)
	beforeB := snapshotSource(t, dbPath, "b", words...)

	if _, err := Index(context.Background(), IndexRequest{Sources: both[:1], DBPath: dbPath, Scoped: true, Rebuild: true}); err == nil {
		t.Fatal("expected scoped plus rebuild to be rejected")
	}
	requireSnapshotsEqual(t, "source b", beforeB, snapshotSource(t, dbPath, "b", words...))
}

func TestScopedRunWithAnotherEmbeddingIdentityIsRejectedAndChangesNothing(t *testing.T) {
	_, _, dbPath, both, words := scopedFixture(t)
	if _, err := Index(context.Background(), IndexRequest{Sources: both, DBPath: dbPath, Provider: embeddingtest.New(8)}); err != nil {
		t.Fatalf("embedded index: %v", err)
	}
	beforeA := snapshotSource(t, dbPath, "a", words...)
	beforeB := snapshotSource(t, dbPath, "b", words...)

	other := embeddingtest.NewWithCaps("stub:other", 8, embedding.Caps{Semantic: true})
	if _, err := Index(context.Background(), IndexRequest{Sources: both[:1], DBPath: dbPath, Provider: other, Scoped: true}); err == nil {
		t.Fatal("expected a different embedding identity to be rejected")
	}
	requireSnapshotsEqual(t, "source a", beforeA, snapshotSource(t, dbPath, "a", words...))
	requireSnapshotsEqual(t, "source b", beforeB, snapshotSource(t, dbPath, "b", words...))
}
