package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gkoos/eris/internal/embedding/embeddingtest"
	"github.com/gkoos/eris/internal/indexer"
)

func TestFolderThatGoesAwayIsRefusedKeepsTheIndexAndRecoversWhenItReturns(t *testing.T) {
	ctx := context.Background()
	folder := writeNotesFolder(t, map[string]string{"a.md": "# A\n\napricot"})
	moved := folder + "-away"
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := []indexer.Source{{ID: "n", Folder: folder}}
	if _, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath, Provider: embeddingtest.New(8)}); err != nil {
		t.Fatalf("first run: %v", err)
	}

	if err := os.Rename(folder, moved); err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	if _, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath, Provider: embeddingtest.New(8)}); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("err = %v, want the missing folder refused", err)
	}
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Fatalf("the missing folder was created: %v", err)
	}
	if countRows(t, dbPath, "documents") != 1 || countResults(t, dbPath, "apricot") != 1 {
		t.Fatal("a folder that is gone must not clear what the index holds")
	}

	if err := os.Rename(moved, folder); err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	resp, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath, Provider: embeddingtest.New(8)})
	if err != nil || resp.Deleted != 0 || countResults(t, dbPath, "apricot") != 1 {
		t.Fatalf("the retry must succeed and keep the document: %+v, %v", resp, err)
	}
}

func TestFolderAddedByAScopedRunJoinsTheIndexOfAnother(t *testing.T) {
	ctx := context.Background()
	first := writeNotesFolder(t, map[string]string{"a.md": "# A\n\napricot"})
	second := writeNotesFolder(t, map[string]string{"b.md": "# B\n\nblueberry"})
	dbPath := filepath.Join(t.TempDir(), "index.db")

	if _, err := Index(ctx, IndexRequest{Sources: []indexer.Source{{ID: "first", Folder: first}}, DBPath: dbPath, Provider: embeddingtest.New(8)}); err != nil {
		t.Fatalf("first source: %v", err)
	}
	if _, err := Index(ctx, IndexRequest{Sources: []indexer.Source{{ID: "second", Folder: second}}, DBPath: dbPath, Provider: embeddingtest.New(8), Scoped: true}); err != nil {
		t.Fatalf("second source: %v", err)
	}

	if countRows(t, dbPath, "documents") != 2 || countResults(t, dbPath, "apricot") != 1 || countResults(t, dbPath, "blueberry") != 1 {
		t.Fatal("both folders must be searchable after being added separately")
	}
}

func TestOversizedSingleFileIsRefusedAndKeepsTheIndex(t *testing.T) {
	dir := writeNotesFolder(t, map[string]string{"notes.txt": "apricot"})
	file := filepath.Join(dir, "notes.txt")
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := indexFileSource(t, file, dbPath); err != nil {
		t.Fatalf("index: %v", err)
	}

	writeFile(t, file, strings.Repeat("blueberry ", 1<<20))
	if _, err := indexFileSource(t, file, dbPath); err == nil || !strings.Contains(err.Error(), "no indexable files") {
		t.Fatalf("err = %v, want the oversized file refused", err)
	}
	if countRows(t, dbPath, "documents") != 1 || countResults(t, dbPath, "apricot") != 1 {
		t.Fatal("an oversized file must not delete or replace what the index holds")
	}
}
