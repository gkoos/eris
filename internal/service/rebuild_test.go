package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/embedding"
	"github.com/gkoos/eris/internal/embedding/embeddingtest"
)

// failingProvider embeds like the stub until it has been asked failAfter times, then fails.
type failingProvider struct {
	*embeddingtest.Provider
	failAfter int
	calls     int
}

func (p *failingProvider) Embed(ctx context.Context, kind embedding.Kind, texts []string) ([][]float32, error) {
	p.calls++
	if p.calls > p.failAfter {
		return nil, errors.New("embedding service unavailable")
	}

	return p.Provider.Embed(ctx, kind, texts)
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func assertNoRebuildLeftovers(t *testing.T, dbPath string) {
	t.Helper()

	for _, name := range []string{dbPath + ".rebuild", dbPath + ".rebuild-wal", dbPath + ".rebuild-shm", dbPath + "-wal", dbPath + "-shm"} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Fatalf("%s should not exist after the run: %v", name, err)
		}
	}
}

func countRows(t *testing.T, dbPath string, table string) int {
	t.Helper()

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open %s: %v", dbPath, err)
	}
	defer func() { _ = database.Close() }()

	var count int
	if err := database.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}

	return count
}

func TestFailedRebuildLeavesTheLiveIndexReadable(t *testing.T) {
	ctx := context.Background()
	root := writeNotesFolder(t, map[string]string{"a.md": "# A\n\nalpha original", "b.md": "# B\n\nbravo original"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := Index(ctx, IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: embeddingtest.New(8)}); err != nil {
		t.Fatalf("first run: %v", err)
	}

	writeFile(t, filepath.Join(root, "a.md"), "# A\n\nalpha changed")
	writeFile(t, filepath.Join(root, "b.md"), "# B\n\nbravo changed")
	provider := &failingProvider{Provider: embeddingtest.New(8), failAfter: 1}
	if _, err := Index(ctx, IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: provider, Rebuild: true}); err == nil {
		t.Fatal("rebuild with a failing embedding service succeeded, want an error")
	}

	if countResults(t, dbPath, "original") != 2 || countResults(t, dbPath, "changed") != 0 {
		t.Fatal("a failed rebuild must leave every earlier result in place")
	}
	assertNoRebuildLeftovers(t, dbPath)

	if _, err := Index(ctx, IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: embeddingtest.New(8), Rebuild: true}); err != nil {
		t.Fatalf("rebuild after the failure: %v", err)
	}
	if countResults(t, dbPath, "changed") != 2 || countResults(t, dbPath, "original") != 0 {
		t.Fatal("the next rebuild must publish the new content")
	}
}

func TestRebuildKeepsAnUnreadableItemAndDropsARemovedOne(t *testing.T) {
	registerStubFormat(t)
	ctx := context.Background()
	root := writeNotesFolder(t, map[string]string{
		"keep.stub": "Page 1|alpha words",
		"gone.md":   "# Gone\n\nbravo words",
		"note.md":   "# Note\n\ncharlie words",
	})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	provider := embeddingtest.New(8)
	if _, err := Index(ctx, IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: provider}); err != nil {
		t.Fatalf("first run: %v", err)
	}

	writeFile(t, filepath.Join(root, "keep.stub"), "ENCRYPTED")
	if err := os.Remove(filepath.Join(root, "gone.md")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	resp, err := Index(ctx, IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: provider, Rebuild: true})
	if err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if resp.Sources[0].UnreadableFiles != 1 {
		t.Fatalf("unreadable = %d, want the encrypted file reported", resp.Sources[0].UnreadableFiles)
	}

	if countResults(t, dbPath, "alpha") != 1 || countResults(t, dbPath, "charlie") != 1 || countResults(t, dbPath, "bravo") != 0 {
		t.Fatal("the unreadable item must keep its text, the removed one must go, the readable one must stay")
	}
	if chunks, vectors := countRows(t, dbPath, "chunks"), countRows(t, dbPath, "embeddings"); chunks != 2 || vectors != chunks {
		t.Fatalf("chunks = %d, vectors = %d, want every kept chunk to hold a vector", chunks, vectors)
	}
	assertNoRebuildLeftovers(t, dbPath)
}

// indexWithAnUnreadableItem indexes a readable note and a stub document, then makes the
// stub unreadable, so the next rebuild has one item to carry over.
func indexWithAnUnreadableItem(t *testing.T) (root string, dbPath string) {
	t.Helper()

	registerStubFormat(t)
	root = writeNotesFolder(t, map[string]string{"keep.stub": "Page 1|alpha words", "note.md": "# Note\n\ncharlie words"})
	dbPath = filepath.Join(t.TempDir(), "index.db")
	if _, err := Index(context.Background(), IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: embeddingtest.New(8)}); err != nil {
		t.Fatalf("first run: %v", err)
	}
	writeFile(t, filepath.Join(root, "keep.stub"), "ENCRYPTED")

	return root, dbPath
}

func assertLiveIndexUnchanged(t *testing.T, dbPath string) {
	t.Helper()

	if countRows(t, dbPath, "documents") != 2 || countRows(t, dbPath, "chunks") != 2 || countRows(t, dbPath, "embeddings") != 2 {
		t.Fatal("the live documents, chunks and vectors must be unchanged")
	}
	if countResults(t, dbPath, "alpha") != 1 || countResults(t, dbPath, "charlie") != 1 {
		t.Fatal("the live text must still be searchable")
	}
	assertNoRebuildLeftovers(t, dbPath)
}

func TestRebuildAbandonsWhenKeptTextCannotBeReembedded(t *testing.T) {
	root, dbPath := indexWithAnUnreadableItem(t)

	// The readable note embeds, then the kept item's stored text fails under the new identity.
	provider := &failingProvider{Provider: embeddingtest.NewWithCaps("stub:other", 8, embedding.Caps{Semantic: true}), failAfter: 1}
	if _, err := Index(context.Background(), IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: provider, Rebuild: true}); err == nil {
		t.Fatal("rebuild succeeded, want it abandoned")
	}

	assertLiveIndexUnchanged(t, dbPath)
}

func TestRebuildAbandonsWhenKeptRowsCannotBeCopied(t *testing.T) {
	root, dbPath := indexWithAnUnreadableItem(t)

	// A live index of the current schema that is missing a table fails the copy with an
	// error that is not corruption, which must stop the rebuild.
	live, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := live.Exec(`DROP TABLE chunks_fts`); err != nil {
		t.Fatalf("drop: %v", err)
	}
	if err := live.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	if _, err := Index(context.Background(), IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: embeddingtest.New(8), Rebuild: true}); err == nil {
		t.Fatal("rebuild succeeded, want it abandoned")
	}

	if countRows(t, dbPath, "documents") != 2 || countRows(t, dbPath, "chunks") != 2 || countRows(t, dbPath, "embeddings") != 2 {
		t.Fatal("the live documents, chunks and vectors must be unchanged")
	}
	assertNoRebuildLeftovers(t, dbPath)
}

func TestRebuildKeepsASourceWhoseOnlyItemIsUnreadable(t *testing.T) {
	registerStubFormat(t)
	ctx := context.Background()
	root := writeNotesFolder(t, map[string]string{"only.stub": "Page 1|alpha words"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	provider := embeddingtest.New(8)
	if _, err := Index(ctx, IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: provider}); err != nil {
		t.Fatalf("first run: %v", err)
	}

	writeFile(t, filepath.Join(root, "only.stub"), "ENCRYPTED")
	resp, err := Index(ctx, IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: provider, Rebuild: true})
	if err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if resp.Sources[0].UnreadableFiles != 1 || resp.Sources[0].Outcome != db.OutcomeSuccessWithWarnings {
		t.Fatalf("source = %+v, want the unreadable item reported as a warning", resp.Sources[0])
	}
	if countResults(t, dbPath, "alpha") != 1 || countRows(t, dbPath, "embeddings") != 1 {
		t.Fatal("the only document must keep its text and vector")
	}
}

func TestRebuildReembedsAKeptItemUnderANewIdentity(t *testing.T) {
	registerStubFormat(t)
	ctx := context.Background()
	root := writeNotesFolder(t, map[string]string{"keep.stub": "Page 1|alpha words", "note.md": "# Note\n\ncharlie words"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := Index(ctx, IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: embeddingtest.New(8)}); err != nil {
		t.Fatalf("first run: %v", err)
	}

	writeFile(t, filepath.Join(root, "keep.stub"), "ENCRYPTED")
	other := embeddingtest.NewWithCaps("stub:other", 8, embedding.Caps{Semantic: true})
	if _, err := Index(ctx, IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: other, Rebuild: true}); err != nil {
		t.Fatalf("rebuild: %v", err)
	}

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = database.Close() }()
	var others, all int
	if err := database.QueryRow(`SELECT COUNT(*) FILTER (WHERE name = 'stub:other'), COUNT(*) FROM embeddings`).Scan(&others, &all); err != nil || others != 2 || all != 2 {
		t.Fatalf("vectors under the new identity = %d of %d, %v, want both chunks embedded and no old vectors", others, all, err)
	}
}

func TestRebuildReplacesALeftoverStagedFileAndServesConcurrentReads(t *testing.T) {
	ctx := context.Background()
	root := writeNotesFolder(t, map[string]string{"a.md": "# A\n\nalpha words"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if err := os.WriteFile(dbPath+".rebuild", []byte("not a database"), 0o644); err != nil {
		t.Fatalf("seed leftover: %v", err)
	}

	if _, err := Index(ctx, IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: embeddingtest.New(8), Rebuild: true}); err != nil {
		t.Fatalf("rebuild over a leftover: %v", err)
	}
	assertNoRebuildLeftovers(t, dbPath)

	var wait sync.WaitGroup
	failures := make(chan int, 8)
	for range 8 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if got := countResults(t, dbPath, "alpha"); got != 1 {
				failures <- got
			}
		}()
	}
	wait.Wait()
	close(failures)
	for got := range failures {
		t.Fatalf("a concurrent read found %d results, want 1", got)
	}
}

func TestRebuildReplacesAnUnreadableLiveIndex(t *testing.T) {
	ctx := context.Background()
	root := writeNotesFolder(t, map[string]string{"a.md": "# A\n\nalpha words"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if err := os.WriteFile(dbPath, []byte("garbage, not sqlite"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if _, err := Index(ctx, IndexRequest{Sources: docSources(root), DBPath: dbPath, Provider: embeddingtest.New(8), Rebuild: true}); err != nil {
		t.Fatalf("rebuild over a corrupt index: %v", err)
	}
	if countResults(t, dbPath, "alpha") != 1 {
		t.Fatal("the rebuilt index must be readable")
	}
}
