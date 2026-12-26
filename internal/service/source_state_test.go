package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/indexer"
)

func TestIndexRefusesTypesThisBuildCannotIndex(t *testing.T) {
	sources := map[string]indexer.Source{
		indexer.TypeFile:       {ID: "x", Type: indexer.TypeFile, Folder: "notes.md"},
		indexer.TypeConfluence: {ID: "x", Type: indexer.TypeConfluence, Seeds: []string{"https://e.test"}},
		indexer.TypeGitHub:     {ID: "x", Type: indexer.TypeGitHub, Repository: "o/r", Branch: "main"},
	}
	for kind, source := range sources {
		t.Run(kind, func(t *testing.T) {
			_, err := Index(context.Background(), IndexRequest{Sources: []indexer.Source{source}, DBPath: filepath.Join(t.TempDir(), "i.db")})
			if err == nil || !strings.Contains(err.Error(), "cannot index yet") {
				t.Fatalf("err = %v, want the unindexable-type refusal", err)
			}
		})
	}
}

func TestIndexWritesSourceStateWithTheAttemptAndOutcome(t *testing.T) {
	ctx := context.Background()
	notes := writeNotesFolder(t, map[string]string{"a.md": "# A\n\nbody"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := []indexer.Source{{ID: "notes", Type: indexer.TypeFolder, Folder: notes}}

	resp, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath, AttemptID: "job-42"})
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	if resp.Sources[0].AttemptID != "job-42" || resp.Sources[0].Outcome != db.OutcomeSuccess {
		t.Fatalf("result = %+v, want the supplied attempt and a success", resp.Sources[0])
	}

	state, err := SourceState(ctx, dbPath, "notes")
	if err != nil || state.Source.AttemptID != "job-42" || state.Source.RunID != resp.RunID {
		t.Fatalf("state = %+v, %v, want the committed attempt", state, err)
	}

	again, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath})
	if err != nil {
		t.Fatalf("re-index: %v", err)
	}
	if again.Sources[0].AttemptID != again.RunID {
		t.Fatalf("attempt = %q, want it to default to the run id %q", again.Sources[0].AttemptID, again.RunID)
	}
}

func TestIndexKeepsTheCommittedTypeWhenMetadataDisappears(t *testing.T) {
	ctx := context.Background()
	folder := writeSourceFolder(t, "text")
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := []indexer.Source{{ID: "wiki", Folder: folder}}

	if _, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath}); err != nil {
		t.Fatalf("index: %v", err)
	}
	if err := os.Remove(filepath.Join(folder, "metadata.json")); err != nil {
		t.Fatalf("remove metadata: %v", err)
	}

	if _, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath}); err == nil {
		t.Fatal("a confluence2md source without metadata must fail, not become a folder")
	}

	_, err := Index(ctx, IndexRequest{Sources: []indexer.Source{{ID: "wiki", Type: indexer.TypeFolder, Folder: folder}}, DBPath: dbPath})
	if err == nil || !strings.Contains(err.Error(), "cannot be indexed as folder") {
		t.Fatalf("err = %v, want a type mismatch refusal", err)
	}
}

func TestFullRunDeletesTheStateOfUnlistedSources(t *testing.T) {
	ctx := context.Background()
	a := writeNotesFolder(t, map[string]string{"a.md": "# A\n\nbody"})
	b := writeNotesFolder(t, map[string]string{"b.md": "# B\n\nbody"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	both := []indexer.Source{{ID: "a", Type: indexer.TypeFolder, Folder: a}, {ID: "b", Type: indexer.TypeFolder, Folder: b}}

	if _, err := Index(ctx, IndexRequest{Sources: both, DBPath: dbPath}); err != nil {
		t.Fatalf("index: %v", err)
	}
	if _, err := Index(ctx, IndexRequest{Sources: both[:1], DBPath: dbPath}); err != nil {
		t.Fatalf("full run over fewer sources: %v", err)
	}
	if _, err := SourceState(ctx, dbPath, "b"); err == nil {
		t.Fatal("the dropped source must have no state")
	}
}

func TestSourceStateDoesNotCreateAMissingIndex(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sub", "missing.db")

	if _, err := SourceState(context.Background(), dbPath, "wiki"); err == nil {
		t.Fatal("expected an error for a missing index")
	}
	if _, err := os.Stat(filepath.Dir(dbPath)); err == nil {
		t.Fatal("the lookup created the index directory")
	}
}

func TestRemoveSourceNamesASourceWithNoDocuments(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "index.db")
	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := db.Migrate(ctx, database); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := db.RecordSourceState(ctx, database, db.SourceState{SourceID: "empty", Type: "github", Outcome: db.OutcomeSuccess}); err != nil {
		t.Fatalf("record: %v", err)
	}
	_ = database.Close()

	_, err = RemoveSource(ctx, dbPath, "typo")
	if err == nil || !strings.Contains(err.Error(), "empty") || strings.Contains(err.Error(), "index is empty") {
		t.Fatalf("err = %v, want the stateful source named", err)
	}
}

func TestSourceStateRefusesASourceWithNoCommittedResult(t *testing.T) {
	notes := writeNotesFolder(t, map[string]string{"a.md": "# A\n\nbody"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := Index(context.Background(), IndexRequest{Sources: []indexer.Source{{ID: "notes", Type: indexer.TypeFolder, Folder: notes}}, DBPath: dbPath}); err != nil {
		t.Fatalf("index: %v", err)
	}
	if _, err := SourceState(context.Background(), dbPath, "ghost"); err == nil {
		t.Fatal("an unknown source must be an error")
	}
}
