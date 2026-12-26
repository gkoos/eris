package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/embedding/embeddingtest"
	"github.com/gkoos/eris/internal/indexer"
)

func indexFileSource(t *testing.T, file string, dbPath string) (*IndexResponse, error) {
	t.Helper()

	sources := []indexer.Source{{ID: "f", Type: indexer.TypeFile, Folder: file}}
	return Index(context.Background(), IndexRequest{Sources: sources, DBPath: dbPath, Provider: embeddingtest.New(8)})
}

func TestIndexOneFileIndexesOnlyThatFile(t *testing.T) {
	dir := writeNotesFolder(t, map[string]string{"notes.md": "# Notes\n\napricot", "other.md": "# Other\n\nblueberry"})
	dbPath := filepath.Join(t.TempDir(), "index.db")

	resp, err := indexFileSource(t, filepath.Join(dir, "notes.md"), dbPath)
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	if resp.Inserted != 1 || resp.Sources[0].Type != indexer.TypeFile {
		t.Fatalf("inserted = %d, type = %q, want 1 and file", resp.Inserted, resp.Sources[0].Type)
	}
	if countResults(t, dbPath, "apricot") != 1 || countResults(t, dbPath, "blueberry") != 0 {
		t.Fatal("only the named file may be indexed, not its siblings")
	}

	writeFile(t, filepath.Join(dir, "notes.md"), "# Notes\n\ncherry")
	resp, err = indexFileSource(t, filepath.Join(dir, "notes.md"), dbPath)
	if err != nil || resp.Updated != 1 || countResults(t, dbPath, "cherry") != 1 || countResults(t, dbPath, "apricot") != 0 {
		t.Fatalf("a changed file must refresh: %+v, %v", resp, err)
	}
}

func TestMissingSingleFileIsRefusedAndNeverDeletesWhatTheIndexHolds(t *testing.T) {
	dir := writeNotesFolder(t, map[string]string{"notes.md": "# Notes\n\napricot", "sibling.md": "# Sibling\n\nblueberry"})
	file := filepath.Join(dir, "notes.md")
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := indexFileSource(t, file, dbPath); err != nil {
		t.Fatalf("index: %v", err)
	}

	if err := os.Remove(file); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := indexFileSource(t, file, dbPath); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("err = %v, want the missing file refused", err)
	}
	if countRows(t, dbPath, "documents") != 1 || countResults(t, dbPath, "apricot") != 1 {
		t.Fatal("a missing file must not delete what the index holds for it")
	}
}

func TestSingleFileRefusesAFolderAnUnsupportedTypeAndTheIndexItself(t *testing.T) {
	dir := writeNotesFolder(t, map[string]string{"data.bin": "x", "notes.md": "# Notes\n\napricot"})
	dbPath := filepath.Join(dir, "index.md")
	if _, err := indexFileSource(t, filepath.Join(dir, "notes.md"), dbPath); err != nil {
		t.Fatalf("index: %v", err)
	}

	cases := map[string]struct {
		file string
		db   string
		want string
	}{
		"a folder":         {dir, filepath.Join(t.TempDir(), "a.db"), "not a regular file"},
		"unsupported type": {filepath.Join(dir, "data.bin"), filepath.Join(t.TempDir(), "b.db"), "not a type that can be indexed"},
		"the index itself": {dbPath, filepath.Join(dir, "index.md"), "own file"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := indexFileSource(t, tc.file, tc.db); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestSingleFileThatBecomesUnreadableKeepsItsEarlierText(t *testing.T) {
	skipUnlessPermissionsAreEnforced(t)

	dir := writeNotesFolder(t, map[string]string{"notes.md": "# Notes\n\napricot"})
	file := filepath.Join(dir, "notes.md")
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := indexFileSource(t, file, dbPath); err != nil {
		t.Fatalf("index: %v", err)
	}

	if err := os.Chmod(file, 0o000); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(file, 0o644) })

	resp, err := indexFileSource(t, file, dbPath)
	if err != nil {
		t.Fatalf("an unreadable file must not fail the run: %v", err)
	}
	if resp.Deleted != 0 || resp.Sources[0].UnreadableFiles != 1 || resp.Sources[0].Outcome != db.OutcomeSuccessWithWarnings {
		t.Fatalf("deleted = %d, unreadable = %d, outcome = %q", resp.Deleted, resp.Sources[0].UnreadableFiles, resp.Sources[0].Outcome)
	}
	if countResults(t, dbPath, "apricot") != 1 {
		t.Fatal("the earlier text must stay searchable")
	}
}
