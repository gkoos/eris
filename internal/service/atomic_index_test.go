package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/embedding"
	"github.com/gkoos/eris/internal/embedding/embeddingtest"
	"github.com/gkoos/eris/internal/indexer"
)

// flakyProvider fails or returns unusable vectors on one chosen document embedding call,
// which is how a run is made to fail after earlier documents were already prepared.
type flakyProvider struct {
	*embeddingtest.Provider
	failOnCall int
	emptyOnly  bool
	calls      int
}

func (p *flakyProvider) Embed(ctx context.Context, kind embedding.Kind, texts []string) ([][]float32, error) {
	if kind != embedding.KindDocument {
		return p.Provider.Embed(ctx, kind, texts)
	}

	p.calls++
	if p.calls != p.failOnCall {
		return p.Provider.Embed(ctx, kind, texts)
	}
	if p.emptyOnly {
		return make([][]float32, len(texts)), nil
	}

	return nil, errors.New("embedding service unavailable")
}

// rewriteSourceText gives a fixture source new text and a newer modification time, so the
// next run reads and rewrites it.
func rewriteSourceText(t *testing.T, dir string, first string, second string) {
	t.Helper()

	metadata := `{"pages": {"1": {"local_path": "a.md", "title": "Page", "space_key": "ENG", "last_modified_at": "2026-03-01T12:00:00Z", "source_url": "https://example.test/1"}}}`
	if err := os.WriteFile(filepath.Join(dir, "metadata.json"), []byte(metadata), 0644); err != nil {
		t.Fatalf("rewrite metadata: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte("# One\n\n"+first+"\n\n# Two\n\n"+second+"\n"), 0644); err != nil {
		t.Fatalf("rewrite markdown: %v", err)
	}
}

func seededTwoSourceIndex(t *testing.T) (a string, b string, dbPath string, sources []indexer.Source) {
	t.Helper()
	a = writeTwoSectionFolder(t, "apricot alpha", "avocado anchor")
	b = writeTwoSectionFolder(t, "blueberry beta", "banana bridge")
	dbPath = filepath.Join(t.TempDir(), "index.db")
	sources = []indexer.Source{{ID: "a", Folder: a}, {ID: "b", Folder: b}}
	if _, err := Index(context.Background(), IndexRequest{Sources: sources, DBPath: dbPath, Provider: embeddingtest.New(8)}); err != nil {
		t.Fatalf("seed index: %v", err)
	}
	return a, b, dbPath, sources
}

func TestEmbeddingFailureOnALaterDocumentLeavesThePreviousIndexUntouched(t *testing.T) {
	a, b, dbPath, sources := seededTwoSourceIndex(t)
	words := []string{"apricot", "cherry", "blueberry", "damson"}
	beforeA := snapshotSource(t, dbPath, "a", words...)
	beforeB := snapshotSource(t, dbPath, "b", words...)

	rewriteSourceText(t, a, "cherry gamma", "avocado anchor")
	rewriteSourceText(t, b, "damson delta", "banana bridge")

	provider := &flakyProvider{Provider: embeddingtest.New(8), failOnCall: 2}
	if _, err := Index(context.Background(), IndexRequest{Sources: sources, DBPath: dbPath, Provider: provider}); err == nil {
		t.Fatal("expected the failed embedding to fail the run")
	}

	requireSnapshotsEqual(t, "source a", beforeA, snapshotSource(t, dbPath, "a", words...))
	requireSnapshotsEqual(t, "source b", beforeB, snapshotSource(t, dbPath, "b", words...))
}

func TestFailureWhilePublishingRollsBackEveryDocumentOfTheRun(t *testing.T) {
	a, b, dbPath, sources := seededTwoSourceIndex(t)
	words := []string{"apricot", "cherry", "blueberry", "damson"}
	beforeA := snapshotSource(t, dbPath, "a", words...)
	beforeB := snapshotSource(t, dbPath, "b", words...)

	rewriteSourceText(t, a, "cherry gamma", "avocado anchor")
	rewriteSourceText(t, b, "damson delta", "banana bridge")

	// The second document's vectors are unusable, which only the store notices, after the
	// first document has already been written inside the publishing transaction.
	provider := &flakyProvider{Provider: embeddingtest.New(8), failOnCall: 2, emptyOnly: true}
	if _, err := Index(context.Background(), IndexRequest{Sources: sources, DBPath: dbPath, Provider: provider}); err == nil {
		t.Fatal("expected unusable vectors to fail the run")
	}

	requireSnapshotsEqual(t, "source a", beforeA, snapshotSource(t, dbPath, "a", words...))
	requireSnapshotsEqual(t, "source b", beforeB, snapshotSource(t, dbPath, "b", words...))
}

func TestFailedRunIsRecordedAsNeverCompleted(t *testing.T) {
	a, _, dbPath, sources := seededTwoSourceIndex(t)
	rewriteSourceText(t, a, "cherry gamma", "avocado anchor")

	provider := &flakyProvider{Provider: embeddingtest.New(8), failOnCall: 1}
	if _, err := Index(context.Background(), IndexRequest{Sources: sources, DBPath: dbPath, Provider: provider}); err == nil {
		t.Fatal("expected the failed embedding to fail the run")
	}

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = database.Close() }()
	var incomplete int
	if err = database.QueryRow(`SELECT COUNT(*) FROM runs WHERE completed_at IS NULL OR completed_at = ''`).Scan(&incomplete); err != nil {
		t.Fatalf("count incomplete runs: %v", err)
	}
	if incomplete != 1 {
		t.Fatalf("incomplete runs = %d, want 1 for the failed run", incomplete)
	}
}

func TestRemovingTheLastSourceFreesTheIndexToTakeANewEmbeddingIdentity(t *testing.T) {
	ctx := context.Background()
	_, _, dbPath, sources := seededTwoSourceIndex(t)
	for _, id := range []string{"a", "b"} {
		if _, err := RemoveSource(ctx, dbPath, id); err != nil {
			t.Fatalf("remove %s: %v", id, err)
		}
	}

	other := embeddingtest.NewWithCaps("stub:other", 8, embedding.Caps{Semantic: true})
	if _, err := Index(ctx, IndexRequest{Sources: sources[:1], DBPath: dbPath, Provider: other, Scoped: true}); err != nil {
		t.Fatalf("a scoped run on an emptied index must take its own identity: %v", err)
	}

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = database.Close() }()
	manifest, err := db.EmbeddingManifest(ctx, database)
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if len(manifest.Names) != 1 || manifest.Names[0] != "stub:other" {
		t.Fatalf("manifest names = %v, want only stub:other", manifest.Names)
	}
}

func TestScopedRunWithoutEmbeddingsIsAllowedOnAnEmptiedIndex(t *testing.T) {
	ctx := context.Background()
	_, _, dbPath, sources := seededTwoSourceIndex(t)
	for _, id := range []string{"a", "b"} {
		if _, err := RemoveSource(ctx, dbPath, id); err != nil {
			t.Fatalf("remove %s: %v", id, err)
		}
	}

	if _, err := Index(ctx, IndexRequest{Sources: sources[:1], DBPath: dbPath, Embedding: embedding.Options{Skip: true}, Scoped: true}); err != nil {
		t.Fatalf("a scoped run without embeddings on an emptied index: %v", err)
	}
}
