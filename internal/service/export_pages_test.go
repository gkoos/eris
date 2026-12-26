package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/gkoos/eris/internal/embedding/embeddingtest"
	"github.com/gkoos/eris/internal/indexer"
)

const twoPageManifest = `{"pages": {` +
	`"1": {"local_path": "a.md", "title": "A", "space_key": "ENG", "last_modified_at": "%s", "source_url": "https://example.test/1"},` +
	`"2": {"local_path": "b.md", "title": "B", "space_key": "ENG", "last_modified_at": "%s", "source_url": "https://example.test/2"}}}`

func writeTwoPageExport(t *testing.T, aText string, bText string) string {
	t.Helper()

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "metadata.json"), twoPageManifestAt("2026-01-01T00:00:00Z"))
	writeFile(t, filepath.Join(dir, "a.md"), "# A\n\n"+aText+"\n")
	writeFile(t, filepath.Join(dir, "b.md"), "# B\n\n"+bText+"\n")

	return dir
}

func twoPageManifestAt(modified string) string {
	return fmt.Sprintf(twoPageManifest, modified, modified)
}

func skipUnlessPermissionsAreEnforced(t *testing.T) {
	t.Helper()

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file permissions are not enforced here")
	}
}

func TestExportPageThatBecomesUnreadableKeepsItsTextWhileItsSiblingRefreshes(t *testing.T) {
	skipUnlessPermissionsAreEnforced(t)

	for _, rebuild := range []bool{false, true} {
		name := "refresh"
		if rebuild {
			name = "rebuild"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			dir := writeTwoPageExport(t, "apricot alpha", "blueberry beta")
			dbPath := filepath.Join(t.TempDir(), "index.db")
			sources := []indexer.Source{{ID: "x", Folder: dir}}
			provider := embeddingtest.New(8)
			if _, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath, Provider: provider}); err != nil {
				t.Fatalf("first run: %v", err)
			}

			writeFile(t, filepath.Join(dir, "metadata.json"), twoPageManifestAt("2026-02-01T00:00:00Z"))
			writeFile(t, filepath.Join(dir, "a.md"), "# A\n\ncherry gamma\n")
			if err := os.Chmod(filepath.Join(dir, "b.md"), 0o000); err != nil {
				t.Fatalf("chmod: %v", err)
			}
			t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, "b.md"), 0o644) })

			resp, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath, Provider: provider, Rebuild: rebuild})
			if err != nil {
				t.Fatalf("second run: %v", err)
			}
			if resp.Deleted != 0 || resp.Sources[0].UnreadableFiles != 1 {
				t.Fatalf("deleted = %d, unreadable = %d, want 0 and 1", resp.Deleted, resp.Sources[0].UnreadableFiles)
			}
			if countResults(t, dbPath, "cherry") != 1 || countResults(t, dbPath, "apricot") != 0 {
				t.Fatal("the readable page must refresh")
			}
			if countResults(t, dbPath, "blueberry") != 1 {
				t.Fatal("the unreadable page must keep its earlier text")
			}
			if countRows(t, dbPath, "documents") != 2 || countRows(t, dbPath, "embeddings") != countRows(t, dbPath, "chunks") {
				t.Fatal("both pages must keep their rows and vectors")
			}
		})
	}
}

func TestEmptyExportManifestLeavesEveryIndexedSourceIntact(t *testing.T) {
	for name, manifest := range map[string]string{
		"empty pages":   `{"pages": {}}`,
		"missing pages": `{}`,
		"null pages":    `{"pages": null}`,
	} {
		t.Run(name, func(t *testing.T) {
			requireRejectedManifestLeavesSourcesIntact(t, manifest)
		})
	}
}

func requireRejectedManifestLeavesSourcesIntact(t *testing.T, manifest string) {
	t.Helper()

	ctx := context.Background()
	export := writeTwoPageExport(t, "apricot alpha", "blueberry beta")
	notes := writeNotesFolder(t, map[string]string{"n.md": "# N\n\nnectarine"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := []indexer.Source{{ID: "x", Folder: export}, {ID: "n", Folder: notes}}
	if _, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath, Provider: embeddingtest.New(8)}); err != nil {
		t.Fatalf("first run: %v", err)
	}

	writeFile(t, filepath.Join(export, "metadata.json"), manifest)
	if _, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath, Provider: embeddingtest.New(8)}); err == nil {
		t.Fatal("expected an empty manifest to be refused")
	}
	if countRows(t, dbPath, "documents") != 3 {
		t.Fatal("a refused run must leave every source as it was")
	}

	writeFile(t, filepath.Join(export, "metadata.json"), twoPageManifestAt("2026-01-01T00:00:00Z"))
	if err := os.Remove(filepath.Join(notes, "n.md")); err != nil {
		t.Fatalf("remove note: %v", err)
	}
	if _, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath, Provider: embeddingtest.New(8)}); err != nil {
		t.Fatalf("run with an emptied folder: %v", err)
	}
	if countRows(t, dbPath, "documents") != 2 || countResults(t, dbPath, "nectarine") != 0 || countResults(t, dbPath, "apricot") != 1 {
		t.Fatal("only the emptied folder's rows may clear")
	}
}

func TestExportWithoutManifestIsRefusedOnEveryRunAndChangesNothing(t *testing.T) {
	// The second case names no type, as the standalone command does: the export keeps the
	// identity it was committed with and is not read as a folder once its manifest is gone.
	for name, sourceType := range map[string]string{"typed": indexer.TypeConfluence2md, "untyped": ""} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			export := writeTwoPageExport(t, "apricot alpha", "blueberry beta")
			dbPath := filepath.Join(t.TempDir(), "index.db")
			sources := []indexer.Source{{ID: "x", Type: sourceType, Folder: export}}
			if _, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath, Provider: embeddingtest.New(8)}); err != nil {
				t.Fatalf("first run: %v", err)
			}

			if err := os.Remove(filepath.Join(export, "metadata.json")); err != nil {
				t.Fatalf("remove manifest: %v", err)
			}
			for range 2 {
				if _, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath, Provider: embeddingtest.New(8)}); err == nil {
					t.Fatal("expected a missing manifest to be refused")
				}
				if countRows(t, dbPath, "documents") != 2 || countResults(t, dbPath, "apricot") != 1 || countResults(t, dbPath, "blueberry") != 1 {
					t.Fatal("a refused run must keep the export's documents and text")
				}
			}
		})
	}
}

func TestRebuildKeepsAnExportWhoseLastPageIsUnreadable(t *testing.T) {
	skipUnlessPermissionsAreEnforced(t)

	ctx := context.Background()
	export := writeSourceFolder(t, "apricot")
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := []indexer.Source{{ID: "x", Folder: export}}
	if _, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath, Provider: embeddingtest.New(8)}); err != nil {
		t.Fatalf("first run: %v", err)
	}

	page := filepath.Join(export, "a.md")
	if err := os.Chmod(page, 0o000); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(page, 0o644) })

	resp, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath, Provider: embeddingtest.New(8), Rebuild: true})
	if err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if resp.Sources[0].UnreadableFiles != 1 || countRows(t, dbPath, "documents") != 1 || countResults(t, dbPath, "apricot") != 1 {
		t.Fatalf("the only page must survive the rebuild with its text: unreadable = %d", resp.Sources[0].UnreadableFiles)
	}
}
