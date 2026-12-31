package indexerapi

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/gkoos/eris/internal/db"
)

func TestContainersListsDistinctNonEmptyKeysSorted(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "containers.db")
	seedStatsIndex(t, dbPath)

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	// A second page in ENG and a page without a space must not change the list.
	for _, doc := range []db.DocumentRecord{
		{ID: "p3", ExternalID: "p3", Title: "Gamma", LocalPath: "p3.md", ContainerKey: "ENG", ContentHash: "h3"},
		{ID: "p4", ExternalID: "p4", Title: "Notes", LocalPath: "p4.md", ContainerKey: "", ContentHash: "h4"},
	} {
		if _, _, err := db.UpsertDocumentWithChunks(context.Background(), database, doc, nil, ""); err != nil {
			t.Fatalf("seed %s: %v", doc.ID, err)
		}
	}
	_ = database.Close()

	got, err := Containers(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("Containers: %v", err)
	}
	if want := []string{"ENG", "OPS"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("containers = %v, want %v", got, want)
	}
}

func TestContainersIsEmptyNotNilWithoutSpaces(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "nocontainers.db")
	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.Migrate(context.Background(), database); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	_ = database.Close()

	got, err := Containers(context.Background(), dbPath)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("containers = %v, err = %v, want an empty non-nil list", got, err)
	}
}

func TestContainersReportsBusyWhileARebuildHoldsTheLock(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "busy.db")
	seedStatsIndex(t, dbPath)

	lock, err := db.AcquireLock(dbPath, true)
	if err != nil {
		t.Fatalf("take exclusive lock: %v", err)
	}
	defer func() { _ = lock.Release() }()

	if _, err := Containers(context.Background(), dbPath); !errors.Is(err, ErrBusy) {
		t.Fatalf("error = %v, want ErrBusy", err)
	}
}

func TestContainersRejectsAnEmptyDBPathAndAnUnreadableIndex(t *testing.T) {
	if _, err := Containers(context.Background(), " "); err == nil {
		t.Fatal("an empty path must be an error")
	}
	if _, err := Containers(context.Background(), filepath.Join(t.TempDir(), "absent.db")); err == nil {
		t.Fatal("a file that holds no index must be an error")
	}
}
