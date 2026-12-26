package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/indexer"
	"github.com/gkoos/eris/internal/query"
)

func writeNotesFolder(t *testing.T, files map[string]string) string {
	t.Helper()

	root := t.TempDir()
	for rel, content := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("create folder: %v", err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	return root
}

func TestFilesAndCrawlerSourcesShareOneIndex(t *testing.T) {
	ctx := context.Background()
	crawled := writeSourceFolder(t, "shared banana from the crawl")
	notes := writeNotesFolder(t, map[string]string{
		"ideas/one.md": "# Ideas\n\nshared cherry from my notes",
		"todo.txt":     "shared melon on the list",
	})
	dbPath := filepath.Join(t.TempDir(), "index.db")

	resp, err := Index(ctx, IndexRequest{
		Sources: []indexer.Source{{ID: "wiki", Folder: crawled}, {ID: "notes", Folder: notes}},
		DBPath:  dbPath,
	})
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	if resp.Inserted != 3 || resp.PageCount != 3 {
		t.Fatalf("inserted = %d, pages = %d, want 3 and 3", resp.Inserted, resp.PageCount)
	}
	if resp.Sources[0].Type != indexer.TypeConfluence2md || resp.Sources[1].Type != indexer.TypeFolder {
		t.Fatalf("types were not detected: %+v", resp.Sources)
	}

	all, err := Query(ctx, dbPath, query.Request{Text: "shared", Mode: "lexical", TopK: 10, CandidateK: 10})
	if err != nil || len(all.Results) != 3 {
		t.Fatalf("query returned %+v, %v, want the three documents", all, err)
	}
	types := map[string]string{}
	for _, result := range all.Results {
		types[result.DocumentID] = result.SourceType
	}
	if types["wiki/1"] != indexer.TypeConfluence2md || types["notes/ideas/one.md"] != indexer.TypeFolder || types["notes/todo.txt"] != indexer.TypeFolder {
		t.Fatalf("source types by document = %v", types)
	}

	cherry, err := Query(ctx, dbPath, query.Request{Text: "cherry", Mode: "lexical", TopK: 5, CandidateK: 10})
	if err != nil || len(cherry.Results) != 1 || cherry.Results[0].LocalPath != "ideas/one.md" || cherry.Results[0].Title != "Ideas" {
		t.Fatalf("a notes file must answer with its relative path and title: %+v, %v", cherry, err)
	}
}

func TestFilesSourceFollowsEditsAndDeletions(t *testing.T) {
	ctx := context.Background()
	notes := writeNotesFolder(t, map[string]string{"a.md": "# A\n\nbanana", "b.md": "# B\n\ncherry"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := []indexer.Source{{ID: "notes", Folder: notes}}

	if _, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath}); err != nil {
		t.Fatalf("index: %v", err)
	}

	again, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath})
	if err != nil || again.Skipped != 2 || again.Inserted != 0 || again.Updated != 0 {
		t.Fatalf("an unchanged folder must change nothing: %+v, %v", again, err)
	}

	if err := os.WriteFile(filepath.Join(notes, "a.md"), []byte("# A\n\nmelon now"), 0o644); err != nil {
		t.Fatalf("edit: %v", err)
	}
	if err := os.Remove(filepath.Join(notes, "b.md")); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := os.WriteFile(filepath.Join(notes, "c.md"), []byte("# C\n\nplum"), 0o644); err != nil {
		t.Fatalf("add: %v", err)
	}

	resp, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath})
	if err != nil {
		t.Fatalf("re-index: %v", err)
	}
	if resp.Updated != 1 || resp.Inserted != 1 || resp.Deleted != 1 {
		t.Fatalf("updated = %d, inserted = %d, deleted = %d, want 1, 1, 1", resp.Updated, resp.Inserted, resp.Deleted)
	}

	for text, want := range map[string]int{"banana": 0, "cherry": 0, "melon": 1, "plum": 1} {
		found, err := Query(ctx, dbPath, query.Request{Text: text, Mode: "lexical", TopK: 5, CandidateK: 10})
		if err != nil || len(found.Results) != want {
			t.Fatalf("query %q returned %d results (%v), want %d", text, len(found.Results), err, want)
		}
	}
}

func TestFilesSourceNeverReadsTheIndexAsADocument(t *testing.T) {
	ctx := context.Background()
	notes := writeNotesFolder(t, map[string]string{"a.md": "# A\n\nbanana"})
	// The database sits inside the source and has a name a files source would read.
	dbPath := filepath.Join(notes, "index.md")
	sources := []indexer.Source{{ID: "notes", Folder: notes}}

	for _, step := range []struct {
		name      string
		rebuild   bool
		inserted  int
		unchanged int
	}{
		{"initial", false, 1, 0},
		{"incremental", false, 0, 1},
		{"rebuild", true, 1, 0},
	} {
		resp, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath, Rebuild: step.rebuild})
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		result := resp.Sources[0]
		if result.CheckedFiles != 1 || result.PageCount != 1 || result.SkippedFiles != 0 {
			t.Fatalf("%s: checked = %d, pages = %d, skipped = %d, want 1, 1, 0", step.name, result.CheckedFiles, result.PageCount, result.SkippedFiles)
		}
		if resp.Inserted != step.inserted || resp.Skipped != step.unchanged {
			t.Fatalf("%s: inserted = %d, unchanged = %d, want %d and %d", step.name, resp.Inserted, resp.Skipped, step.inserted, step.unchanged)
		}
	}

	found, err := Query(ctx, dbPath, query.Request{Text: "banana", Mode: "lexical", TopK: 5, CandidateK: 10})
	if err != nil || len(found.Results) != 1 || found.Results[0].LocalPath != "a.md" {
		t.Fatalf("query = %+v, %v, want only a.md stored", found, err)
	}
}

func TestFilesSourceDoesNotHideTheCrawlSuccessTime(t *testing.T) {
	ctx := context.Background()
	crawled := writeSourceFolder(t, "text")
	notes := writeNotesFolder(t, map[string]string{"a.md": "# A\n\nbody"})
	dbPath := filepath.Join(t.TempDir(), "index.db")

	metadata := `{"last_completed_crawl_completed_at": "2026-01-01T10:05:00Z", "last_successful_crawl_completed_at": "2026-01-01T10:05:00Z", "pages": {"1": {"local_path": "a.md", "title": "Page", "space_key": "ENG", "source_url": "https://example.test/1"}}}`
	if err := os.WriteFile(filepath.Join(crawled, "metadata.json"), []byte(metadata), 0o644); err != nil {
		t.Fatalf("write metadata: %v", err)
	}

	resp, err := Index(ctx, IndexRequest{
		Sources: []indexer.Source{{ID: "wiki", Folder: crawled}, {ID: "notes", Folder: notes}},
		DBPath:  dbPath,
	})
	if err != nil {
		t.Fatalf("index: %v", err)
	}

	if resp.Corpus.SucceededAt != "2026-01-01T10:05:00Z" || resp.Corpus.CompletedAt != "2026-01-01T10:05:00Z" {
		t.Fatalf("the files source dragged the crawl times: %+v", resp.Corpus)
	}
	if resp.Corpus.PageCount != 1 {
		t.Fatalf("snapshot page count = %d, want the crawl source's one document", resp.Corpus.PageCount)
	}
}

// TestIndexNeverCreatesAMissingSourceFolder covers an index kept inside a folder that does not
// exist: taking the index's lock must not bring the folder into being and index it as empty.
func TestIndexNeverCreatesAMissingSourceFolder(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")

	for _, sourceType := range []string{"", "  "} {
		_, err := Index(context.Background(), IndexRequest{
			Sources: []indexer.Source{{ID: "notes", Type: sourceType, Folder: missing}},
			DBPath:  filepath.Join(missing, "eris.db"),
		})
		if err == nil || !strings.Contains(err.Error(), "does not exist") {
			t.Fatalf("type %q: err = %v, want the missing folder reported", sourceType, err)
		}
		if _, statErr := os.Stat(missing); !os.IsNotExist(statErr) {
			t.Fatalf("type %q: the missing folder was created: %v", sourceType, statErr)
		}
	}
}

// TestIndexClearsOnlyTheFolderThatWasEmptied covers a folder read completely and found empty:
// its documents go, and a sibling source is left as it was.
func TestIndexClearsOnlyTheFolderThatWasEmptied(t *testing.T) {
	ctx := context.Background()
	for name, scoped := range map[string]bool{"full": false, "scoped": true} {
		t.Run(name, func(t *testing.T) {
			emptied := writeNotesFolder(t, map[string]string{"a.md": "# A\n\nbanana"})
			sibling := writeNotesFolder(t, map[string]string{"b.md": "# B\n\ncherry"})
			dbPath := filepath.Join(t.TempDir(), "index.db")
			sources := []indexer.Source{{ID: "emptied", Folder: emptied}, {ID: "sibling", Folder: sibling}}

			if _, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath}); err != nil {
				t.Fatalf("index: %v", err)
			}
			if err := os.Remove(filepath.Join(emptied, "a.md")); err != nil {
				t.Fatal(err)
			}

			request := IndexRequest{Sources: sources, DBPath: dbPath}
			if scoped {
				request = IndexRequest{Sources: sources[:1], DBPath: dbPath, Scoped: true}
			}
			if _, err := Index(ctx, request); err != nil {
				t.Fatalf("an emptied folder must index: %v", err)
			}
			gone, err := Query(ctx, dbPath, query.Request{Text: "banana", Mode: "lexical", TopK: 5, CandidateK: 10})
			if err != nil || len(gone.Results) != 0 {
				t.Fatalf("the emptied folder still has %d results (%v)", len(gone.Results), err)
			}
			kept, err := Query(ctx, dbPath, query.Request{Text: "cherry", Mode: "lexical", TopK: 5, CandidateK: 10})
			if err != nil || len(kept.Results) != 1 {
				t.Fatalf("the sibling source has %d results (%v), want it untouched", len(kept.Results), err)
			}
		})
	}
}

func TestLiveDocumentIDsUnderReadsTheLiveIndexOnly(t *testing.T) {
	ctx := context.Background()
	notes := writeNotesFolder(t, map[string]string{"a/x.md": "# X\n\nbanana", "b/y.md": "# Y\n\ncherry"})
	dbPath := filepath.Join(t.TempDir(), "index.db")

	missing, err := db.LiveDocumentIDsUnder(ctx, dbPath, "notes", []string{"."})
	if err != nil || missing != nil {
		t.Fatalf("a missing index = %v, %v, want nothing held", missing, err)
	}
	if _, err := Index(ctx, IndexRequest{Sources: []indexer.Source{{ID: "notes", Folder: notes}}, DBPath: dbPath}); err != nil {
		t.Fatalf("index: %v", err)
	}

	ids, err := db.LiveDocumentIDsUnder(ctx, dbPath, "notes", []string{"a"})
	if err != nil || len(ids) != 1 || ids[0] != "notes/a/x.md" {
		t.Fatalf("ids = %v, %v, want only the document below the gap", ids, err)
	}

	foreign := filepath.Join(t.TempDir(), "foreign.db")
	if err := os.WriteFile(foreign, []byte("this is not a database, just text of some length"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ids, err := db.LiveDocumentIDsUnder(ctx, foreign, "notes", []string{"."}); err != nil || ids != nil {
		t.Fatalf("an unreadable index = %v, %v, want nothing held", ids, err)
	}
}
