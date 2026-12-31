package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestForeignKeysAreEnabledOnEveryPooledConnection(t *testing.T) {
	database, err := Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = database.Close() }()

	// Holding several connections at once forces the pool to open new ones, which a PRAGMA
	// run once after opening would not have reached.
	ctx := context.Background()
	var conns []*sql.Conn
	for range 4 {
		conn, err := database.Conn(ctx)
		if err != nil {
			t.Fatalf("take connection: %v", err)
		}
		defer func() { _ = conn.Close() }()
		conns = append(conns, conn)
	}

	for i, conn := range conns {
		var enabled int
		if err := conn.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&enabled); err != nil {
			t.Fatalf("read pragma on connection %d: %v", i, err)
		}
		if enabled != 1 {
			t.Fatalf("foreign keys are off on connection %d", i)
		}
	}
}

func TestHelpersJoinTheCallersTransaction(t *testing.T) {
	ctx := context.Background()
	database, err := Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = database.Close() }()
	if err := Migrate(ctx, database); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	doc := DocumentRecord{
		ID: "a/1", ExternalID: "1", SourceID: "a", Title: "Page", LocalPath: "a.md", ContentHash: "h1",
		Sections: []SectionRecord{{Text: "banana text"}},
	}
	chunks := []ChunkRecord{{ID: "a/1:000000", ChunkIndex: 0, Text: "banana text", ChunkHash: "c1"}}
	vectors := []EmbeddingRecord{{ChunkID: "a/1:000000", Name: "stub:test", Dimension: 2, Vector: []float32{1, 0}}}

	abandoned := errors.New("abandon the transaction")
	err = InTransaction(ctx, database, func(tx *sql.Tx) error {
		plan, err := PlanDocument(ctx, tx, doc, chunks, "stub:test")
		if err != nil {
			return err
		}
		if err := ApplyDocumentPlan(ctx, tx, doc, chunks, plan); err != nil {
			return err
		}
		if _, err := UpsertEmbeddings(ctx, tx, vectors); err != nil {
			return err
		}
		return abandoned
	})
	if !errors.Is(err, abandoned) {
		t.Fatalf("err = %v, want the abandoned transaction's error", err)
	}

	stats, err := GetStats(ctx, database)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if stats.Documents != 0 || stats.Chunks != 0 || stats.Embeddings != 0 {
		t.Fatalf("a rolled back transaction left documents = %d, chunks = %d, embeddings = %d", stats.Documents, stats.Chunks, stats.Embeddings)
	}

	err = InTransaction(ctx, database, func(tx *sql.Tx) error {
		plan, err := PlanDocument(ctx, tx, doc, chunks, "stub:test")
		if err != nil {
			return err
		}
		if err := ApplyDocumentPlan(ctx, tx, doc, chunks, plan); err != nil {
			return err
		}
		_, err = UpsertEmbeddings(ctx, tx, vectors)
		return err
	})
	if err != nil {
		t.Fatalf("committed transaction: %v", err)
	}
	stats, err = GetStats(ctx, database)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if stats.Documents != 1 || stats.Chunks != 1 || stats.Embeddings != 1 {
		t.Fatalf("committed documents = %d, chunks = %d, embeddings = %d, want 1 each", stats.Documents, stats.Chunks, stats.Embeddings)
	}
}

func TestReadSnapshotIgnoresAPublishLandingMidway(t *testing.T) {
	ctx := context.Background()
	database, err := Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = database.Close() }()
	if err := Migrate(ctx, database); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	count := func(ex Executor) int {
		var n int
		if err := ex.QueryRowContext(ctx, `SELECT COUNT(*) FROM documents`).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}

	err = InReadSnapshot(ctx, database, func(ex Executor) error {
		if got := count(ex); got != 0 {
			t.Fatalf("documents before publish = %d, want 0", got)
		}

		doc := DocumentRecord{ID: "a/1", ExternalID: "1", SourceID: "a", Title: "Page", LocalPath: "a.md", ContentHash: "h1", Sections: []SectionRecord{{Text: "banana"}}}
		chunks := []ChunkRecord{{ID: "a/1:000000", ChunkIndex: 0, Text: "banana", ChunkHash: "c1"}}
		if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, ""); err != nil {
			t.Fatalf("publish while a reader holds a snapshot: %v", err)
		}

		if got := count(ex); got != 0 {
			t.Fatalf("snapshot saw the publish: documents = %d, want 0", got)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if got := count(database); got != 1 {
		t.Fatalf("documents after snapshot = %d, want 1", got)
	}
}

func TestApplyDocumentPlanStoresTheExternalIDAsGiven(t *testing.T) {
	ctx := context.Background()
	database, err := Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = database.Close() }()
	if err := Migrate(ctx, database); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// The spaces are part of the id: a relative path may begin or end with one.
	doc := DocumentRecord{ID: "a/1", ExternalID: " 1 ", SourceID: "a", Title: "Page", LocalPath: "a.md", ContentHash: "h1", Sections: []SectionRecord{{Text: "banana"}}}
	chunks := []ChunkRecord{{ID: "a/1:000000", ChunkIndex: 0, Text: "banana", ChunkHash: "c1"}}
	if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, ""); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	var stored string
	if err := database.QueryRowContext(ctx, `SELECT external_id FROM documents WHERE id = 'a/1'`).Scan(&stored); err != nil {
		t.Fatalf("read external id: %v", err)
	}
	if stored != " 1 " {
		t.Fatalf("stored external id = %q, want %q", stored, " 1 ")
	}
}

func TestExecutorHelpersRejectTypedNilHandles(t *testing.T) {
	ctx := context.Background()
	var nilDB *sql.DB
	var nilTx *sql.Tx

	for name, handle := range map[string]Executor{"database": nilDB, "transaction": nilTx} {
		if _, err := GetStats(ctx, handle); err == nil || !strings.Contains(err.Error(), "database is nil") {
			t.Fatalf("GetStats with a nil %s: err = %v, want a database is nil error", name, err)
		}
		if _, err := EmbeddingManifest(ctx, handle); err == nil || !strings.Contains(err.Error(), "database is nil") {
			t.Fatalf("EmbeddingManifest with a nil %s: err = %v, want a database is nil error", name, err)
		}
	}
}
