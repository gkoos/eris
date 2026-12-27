package db

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestOwnedPathsNamesEveryFileTheIndexKeepsOnDisk(t *testing.T) {
	live := filepath.Join(t.TempDir(), "index.db")

	owned, err := OwnedPaths(live)
	if err != nil {
		t.Fatalf("owned paths: %v", err)
	}

	got := map[string]bool{}
	for _, path := range owned {
		got[path] = true
	}
	for _, suffix := range []string{"", "-wal", "-shm", ".rebuild", ".rebuild-wal", ".rebuild-shm", ".lock", ".writer.lock"} {
		if !got[live+suffix] {
			t.Errorf("missing %s from %v", live+suffix, owned)
		}
	}
	if len(owned) != 8 {
		t.Errorf("got %d paths, want 8: %v", len(owned), owned)
	}
}

func TestCopyRetainedDocumentsCarriesOnlyTheNamedDocumentsAndVectors(t *testing.T) {
	ctx := context.Background()
	livePath := filepath.Join(t.TempDir(), "live.db")
	live, err := Open(livePath)
	if err != nil {
		t.Fatalf("open live: %v", err)
	}
	if err := Migrate(ctx, live); err != nil {
		t.Fatalf("migrate live: %v", err)
	}
	for _, text := range []string{"kept", "dropped"} {
		doc, chunks := documentWithSections("docs/"+text+".md", "docs", text)
		if _, _, err := UpsertDocumentWithChunks(ctx, live, doc, chunks, ""); err != nil {
			t.Fatalf("insert %s: %v", text, err)
		}
		for _, name := range []string{"stub:a", "stub:b"} {
			if _, err := UpsertEmbeddings(ctx, live, []EmbeddingRecord{{ChunkID: chunks[0].ID, Name: name, Dimension: 1, Vector: []float32{1}}}); err != nil {
				t.Fatalf("embed %s: %v", text, err)
			}
		}
	}
	if err := live.Close(); err != nil {
		t.Fatalf("close live: %v", err)
	}

	staged := newTestDatabase(t)
	copied, err := CopyRetainedDocuments(ctx, staged, livePath, []string{"docs/kept.md", "docs/new.md"}, "stub:a")
	if err != nil || copied != 1 {
		t.Fatalf("copied = %d, %v, want only the document the live index holds", copied, err)
	}

	var documents, sections, chunks, fts, vectors int
	if err := staged.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM documents), (SELECT COUNT(*) FROM sections), (SELECT COUNT(*) FROM chunks),
		(SELECT COUNT(*) FROM chunks_fts), (SELECT COUNT(*) FROM embeddings WHERE name = 'stub:a')`).Scan(&documents, &sections, &chunks, &fts, &vectors); err != nil {
		t.Fatalf("count: %v", err)
	}
	if documents != 1 || sections != 1 || chunks != 1 || fts != 1 || vectors != 1 {
		t.Fatalf("documents=%d sections=%d chunks=%d fts=%d vectors=%d, want one of each", documents, sections, chunks, fts, vectors)
	}
	var other int
	if err := staged.QueryRowContext(ctx, `SELECT COUNT(*) FROM embeddings WHERE name <> 'stub:a'`).Scan(&other); err != nil || other != 0 {
		t.Fatalf("vectors of another identity = %d, %v, want none carried", other, err)
	}
}

func TestCopyRetainedDocumentsLeavesDocumentsTheReplacementHolds(t *testing.T) {
	ctx := context.Background()
	livePath := filepath.Join(t.TempDir(), "live.db")
	live, err := Open(livePath)
	if err != nil {
		t.Fatalf("open live: %v", err)
	}
	if err := Migrate(ctx, live); err != nil {
		t.Fatalf("migrate live: %v", err)
	}
	doc, chunks := documentWithSections("docs/kept.md", "docs", "kept text")
	if _, _, err := UpsertDocumentWithChunks(ctx, live, doc, chunks, ""); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := live.Close(); err != nil {
		t.Fatalf("close live: %v", err)
	}

	staged := newTestDatabase(t)
	if copied, err := CopyRetainedDocuments(ctx, staged, livePath, []string{"docs/kept.md"}, ""); err != nil || copied != 1 {
		t.Fatalf("first copy = %d, %v, want one document", copied, err)
	}
	// A staged source refreshed again retains the document the replacement already holds.
	if copied, err := CopyRetainedDocuments(ctx, staged, livePath, []string{"docs/kept.md"}, ""); err != nil || copied != 0 {
		t.Fatalf("second copy = %d, %v, want nothing copied again", copied, err)
	}

	var documents, sections, chunkCount, fts int
	if err := staged.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM documents), (SELECT COUNT(*) FROM sections), (SELECT COUNT(*) FROM chunks),
		(SELECT COUNT(*) FROM chunks_fts)`).Scan(&documents, &sections, &chunkCount, &fts); err != nil {
		t.Fatalf("count: %v", err)
	}
	if documents != 1 || sections != 1 || chunkCount != 1 || fts != 1 {
		t.Fatalf("documents=%d sections=%d chunks=%d fts=%d, want one of each", documents, sections, chunkCount, fts)
	}
}

func TestDocumentIDsUnderFindsTheDocumentsAtOrBelowAGap(t *testing.T) {
	ctx := context.Background()
	database := newTestDatabase(t)
	for _, localPath := range []string{"a/b.md", "a/c/d.md", "ab/e.md", "f.md"} {
		doc, chunks := documentWithSections("docs/"+localPath, "docs", localPath)
		doc.LocalPath = localPath
		if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, ""); err != nil {
			t.Fatalf("insert %s: %v", localPath, err)
		}
	}

	got, err := DocumentIDsUnder(ctx, database, "docs", []string{"a", "f.md"})
	if err != nil || fmt.Sprint(got) != "[docs/a/b.md docs/a/c/d.md docs/f.md]" {
		t.Fatalf("ids = %v, %v, want the folder's contents and the file, not the sibling that shares a prefix", got, err)
	}
	if all, err := DocumentIDsUnder(ctx, database, "docs", []string{"."}); err != nil || len(all) != 4 {
		t.Fatalf("a gap at the root = %v, %v, want every document", all, err)
	}
	if other, err := DocumentIDsUnder(ctx, database, "elsewhere", []string{"."}); err != nil || len(other) != 0 {
		t.Fatalf("another source = %v, %v, want none", other, err)
	}
}

func TestCopyRetainedDocumentsCopiesNothingFromAMissingOrForeignIndex(t *testing.T) {
	ctx := context.Background()
	staged := newTestDatabase(t)

	if copied, err := CopyRetainedDocuments(ctx, staged, filepath.Join(t.TempDir(), "missing.db"), []string{"a"}, ""); err != nil || copied != 0 {
		t.Fatalf("missing live index: copied = %d, %v, want none", copied, err)
	}

	foreign := filepath.Join(t.TempDir(), "foreign.db")
	if err := os.WriteFile(foreign, []byte("not sqlite"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if copied, err := CopyRetainedDocuments(ctx, staged, foreign, []string{"a"}, ""); err != nil || copied != 0 {
		t.Fatalf("unreadable live index: copied = %d, %v, want none", copied, err)
	}
}

func TestReplaceDatabaseKeepsCommittedRowsWhenTheSwapFails(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	livePath, staged := filepath.Join(dir, "index.db"), filepath.Join(dir, "index.db.rebuild")

	live, err := Open(livePath)
	if err != nil {
		t.Fatalf("open live: %v", err)
	}
	defer func() { _ = live.Close() }()
	if err := Migrate(ctx, live); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	doc, chunks := documentWithSections("docs/a.md", "docs", "alpha")
	if _, _, err := UpsertDocumentWithChunks(ctx, live, doc, chunks, ""); err != nil {
		t.Fatalf("insert: %v", err)
	}

	// The staged file has a write-ahead log with content, so the swap is refused after the
	// live index was checkpointed and before anything was deleted.
	for name, content := range map[string]string{staged: "new", staged + "-wal": "unwritten"} {
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	if err := ReplaceDatabase(livePath, staged); err == nil {
		t.Fatal("swap with unwritten staged changes succeeded, want an error")
	}

	// Only the main file is read: the committed row must be in it, not just in the log.
	main, err := os.ReadFile(livePath)
	if err != nil {
		t.Fatalf("read main file: %v", err)
	}
	copyPath := filepath.Join(t.TempDir(), "copy.db")
	if err := os.WriteFile(copyPath, main, 0o644); err != nil {
		t.Fatalf("copy: %v", err)
	}
	copied, err := Open(copyPath)
	if err != nil {
		t.Fatalf("open copy: %v", err)
	}
	defer func() { _ = copied.Close() }()
	var count int
	if err := copied.QueryRow(`SELECT COUNT(*) FROM documents`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("documents in the main file = %d, %v, want the committed row", count, err)
	}
}

func TestReplaceDatabaseKeepsCommittedRowsWhenTheRenameFails(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	livePath := filepath.Join(dir, "index.db")

	live, err := Open(livePath)
	if err != nil {
		t.Fatalf("open live: %v", err)
	}
	if err := Migrate(ctx, live); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	doc, chunks := documentWithSections("docs/a.md", "docs", "alpha")
	if _, _, err := UpsertDocumentWithChunks(ctx, live, doc, chunks, ""); err != nil {
		t.Fatalf("insert: %v", err)
	}
	// The exclusive index lock means no one else has the index open during a swap.
	if err := live.Close(); err != nil {
		t.Fatalf("close live: %v", err)
	}

	// No staged file exists, so the rename fails after the live sidecars were removed.
	if err := ReplaceDatabase(livePath, filepath.Join(dir, "index.db.rebuild")); err == nil {
		t.Fatal("swap without a staged file succeeded, want an error")
	}
	for _, sidecar := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(livePath + sidecar); !os.IsNotExist(err) {
			t.Fatalf("live %s should have been removed before the rename: %v", sidecar, err)
		}
	}

	main, err := os.ReadFile(livePath)
	if err != nil {
		t.Fatalf("read main file: %v", err)
	}
	copyPath := filepath.Join(t.TempDir(), "copy.db")
	if err := os.WriteFile(copyPath, main, 0o644); err != nil {
		t.Fatalf("copy: %v", err)
	}
	copied, err := Open(copyPath)
	if err != nil {
		t.Fatalf("open copy: %v", err)
	}
	defer func() { _ = copied.Close() }()
	var count int
	if err := copied.QueryRow(`SELECT COUNT(*) FROM documents`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("documents in the main file = %d, %v, want the committed row", count, err)
	}
}

func TestReplaceDatabaseSwapsFilesAndRemovesStaleSidecars(t *testing.T) {
	dir := t.TempDir()
	live, staged := filepath.Join(dir, "index.db"), filepath.Join(dir, "index.db.rebuild")
	for path, content := range map[string]string{staged: "new"} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	for _, name := range []string{live, live + "-wal", live + "-shm"} {
		if err := os.WriteFile(name, []byte("old"), 0o644); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	if err := ReplaceDatabase(live, staged); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if got, err := os.ReadFile(live); err != nil || string(got) != "new" {
		t.Fatalf("live = %q, %v, want the staged content", got, err)
	}
	for _, name := range []string{staged, live + "-wal", live + "-shm"} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Fatalf("%s should be gone: %v", name, err)
		}
	}
}
