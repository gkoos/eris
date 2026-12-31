package service

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/indexer"
	"github.com/gkoos/eris/internal/query"
)

// sourceSnapshot is everything one source holds in the index, in a form that can be
// compared before and after an operation on a different source.
type sourceSnapshot struct {
	Documents []string
	Sections  []string
	Chunks    []string
	Vectors   []string
	Hits      []string
}

// writeTwoSectionFolder writes an export whose single page has the same relative path
// and page key in every folder, with two sections whose text differs only by word, so
// a mix-up between two folders changes the snapshot.
func writeTwoSectionFolder(t *testing.T, first string, second string) string {
	t.Helper()
	dir := t.TempDir()

	metadata := `{"pages": {"1": {"local_path": "a.md", "title": "Page", "space_key": "ENG", "last_modified_at": "2026-01-15T12:00:00Z", "source_url": "https://example.test/1"}}}`
	if err := os.WriteFile(filepath.Join(dir, "metadata.json"), []byte(metadata), 0644); err != nil {
		t.Fatalf("write metadata: %v", err)
	}
	markdown := "# One\n\n" + first + "\n\n# Two\n\n" + second + "\n"
	if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte(markdown), 0644); err != nil {
		t.Fatalf("write markdown: %v", err)
	}
	return dir
}

// snapshotSource reads one source's rows straight from the database, so it observes
// what is stored and not what a query layer chooses to show.
func snapshotSource(t *testing.T, dbPath string, sourceID string, queryWords ...string) sourceSnapshot {
	t.Helper()
	ctx := context.Background()

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = database.Close() }()

	var snap sourceSnapshot
	collect := func(target *[]string, sqlText string, scan func(rows interface{ Scan(...any) error }) (string, error)) {
		t.Helper()
		rows, err := database.QueryContext(ctx, sqlText, sourceID)
		if err != nil {
			t.Fatalf("query %q: %v", sqlText, err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			line, err := scan(rows)
			if err != nil {
				t.Fatalf("scan: %v", err)
			}
			*target = append(*target, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("rows: %v", err)
		}
	}

	collect(&snap.Documents, `SELECT id, external_id, source_type, title, local_path, content_hash, metadata_hash, content
		FROM documents WHERE source_id = ? ORDER BY id`, func(rows interface{ Scan(...any) error }) (string, error) {
		var id, pageID, sourceType, title, localPath, contentHash, metadataHash, content string
		err := rows.Scan(&id, &pageID, &sourceType, &title, &localPath, &contentHash, &metadataHash, &content)
		return fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s|%s", id, pageID, sourceType, title, localPath, contentHash, metadataHash, content), err
	})
	collect(&snap.Sections, `SELECT s.document_id, s.section_index, s.breadcrumb, s.text
		FROM sections s JOIN documents d ON d.id = s.document_id WHERE d.source_id = ?
		ORDER BY s.document_id, s.section_index`, func(rows interface{ Scan(...any) error }) (string, error) {
		var documentID, breadcrumb, text string
		var index int
		err := rows.Scan(&documentID, &index, &breadcrumb, &text)
		return fmt.Sprintf("%s|%d|%s|%s", documentID, index, breadcrumb, text), err
	})
	collect(&snap.Chunks, `SELECT c.id, c.document_id, c.chunk_index, c.chunk_hash, c.section, c.section_index
		FROM chunks c JOIN documents d ON d.id = c.document_id WHERE d.source_id = ?
		ORDER BY c.id`, func(rows interface{ Scan(...any) error }) (string, error) {
		var id, documentID, chunkHash, section string
		var chunkIndex, sectionIndex int
		err := rows.Scan(&id, &documentID, &chunkIndex, &chunkHash, &section, &sectionIndex)
		return fmt.Sprintf("%s|%s|%d|%s|%s|%d", id, documentID, chunkIndex, chunkHash, section, sectionIndex), err
	})
	collect(&snap.Vectors, `SELECT e.chunk_id, e.name, e.dimension, e.vector
		FROM embeddings e JOIN chunks c ON c.id = e.chunk_id JOIN documents d ON d.id = c.document_id
		WHERE d.source_id = ? ORDER BY e.chunk_id, e.name`, func(rows interface{ Scan(...any) error }) (string, error) {
		var chunkID, name string
		var dimension int
		var vector []byte
		err := rows.Scan(&chunkID, &name, &dimension, &vector)
		return fmt.Sprintf("%s|%s|%d|%s", chunkID, name, dimension, hex.EncodeToString(vector)), err
	})

	for _, word := range queryWords {
		found, err := Query(ctx, dbPath, query.Request{Text: word, Mode: "lexical", TopK: 20, CandidateK: 50})
		if err != nil {
			t.Fatalf("query %q: %v", word, err)
		}
		for _, result := range found.Results {
			if result.SourceID == sourceID {
				snap.Hits = append(snap.Hits, fmt.Sprintf("%s>%s", word, result.DocumentID))
			}
		}
	}
	sort.Strings(snap.Hits)

	return snap
}

func requireSnapshotsEqual(t *testing.T, label string, want sourceSnapshot, got sourceSnapshot) {
	t.Helper()
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("%s changed.\nbefore: %+v\nafter:  %+v", label, want, got)
	}
}

func requireSourceEmpty(t *testing.T, snap sourceSnapshot, sourceID string) {
	t.Helper()
	if len(snap.Documents)+len(snap.Sections)+len(snap.Chunks)+len(snap.Vectors)+len(snap.Hits) != 0 {
		t.Fatalf("source %q must hold nothing, got %+v", sourceID, snap)
	}
}

func TestTwoSourcesHoldTheirOwnRowsAtTheSameRelativePath(t *testing.T) {
	ctx := context.Background()
	a := writeTwoSectionFolder(t, "apricot alpha", "avocado anchor")
	b := writeTwoSectionFolder(t, "blueberry beta", "banana bridge")
	dbPath := filepath.Join(t.TempDir(), "index.db")

	if _, err := Index(ctx, IndexRequest{Sources: []indexer.Source{{ID: "a", Folder: a}, {ID: "b", Folder: b}}, DBPath: dbPath}); err != nil {
		t.Fatalf("index: %v", err)
	}

	snapA := snapshotSource(t, dbPath, "a", "apricot", "blueberry")
	snapB := snapshotSource(t, dbPath, "b", "apricot", "blueberry")

	if !reflect.DeepEqual(snapA.Hits, []string{"apricot>a/1"}) || !reflect.DeepEqual(snapB.Hits, []string{"blueberry>b/1"}) {
		t.Fatalf("hits must stay with their own source: a=%v b=%v", snapA.Hits, snapB.Hits)
	}
	if len(snapA.Documents) != 1 || len(snapA.Sections) != 2 || len(snapA.Vectors) == 0 {
		t.Fatalf("source a must hold one document, two sections and its vectors: %+v", snapA)
	}
	if len(snapB.Documents) != 1 || len(snapB.Sections) != 2 || len(snapB.Vectors) == 0 {
		t.Fatalf("source b must hold one document, two sections and its vectors: %+v", snapB)
	}
	if got := mustSourceCounts(t, dbPath); got["a"] != 1 || got["b"] != 1 || len(got) != 2 {
		t.Fatalf("source counts = %v, want one document each", got)
	}
}

func TestRemovingOneSourceLeavesTheOtherSnapshotUnchanged(t *testing.T) {
	ctx := context.Background()
	a := writeTwoSectionFolder(t, "apricot alpha", "avocado anchor")
	b := writeTwoSectionFolder(t, "blueberry beta", "banana bridge")
	dbPath := filepath.Join(t.TempDir(), "index.db")
	words := []string{"apricot", "blueberry", "banana"}

	if _, err := Index(ctx, IndexRequest{Sources: []indexer.Source{{ID: "a", Folder: a}, {ID: "b", Folder: b}}, DBPath: dbPath}); err != nil {
		t.Fatalf("index: %v", err)
	}
	beforeB := snapshotSource(t, dbPath, "b", words...)

	if _, err := RemoveSource(ctx, dbPath, "a"); err != nil {
		t.Fatalf("remove a: %v", err)
	}

	requireSourceEmpty(t, snapshotSource(t, dbPath, "a", words...), "a")
	requireSnapshotsEqual(t, "source b after removing a", beforeB, snapshotSource(t, dbPath, "b", words...))

	if _, err := RemoveSource(ctx, dbPath, "b"); err != nil {
		t.Fatalf("remove b: %v", err)
	}
	requireSourceEmpty(t, snapshotSource(t, dbPath, "b", words...), "b")
	if got := mustSourceCounts(t, dbPath); len(got) != 0 {
		t.Fatalf("source counts after removing both = %v, want none", got)
	}
}

func TestReindexingBothSourcesUnchangedRewritesNothing(t *testing.T) {
	ctx := context.Background()
	a := writeTwoSectionFolder(t, "apricot alpha", "avocado anchor")
	b := writeTwoSectionFolder(t, "blueberry beta", "banana bridge")
	dbPath := filepath.Join(t.TempDir(), "index.db")
	both := []indexer.Source{{ID: "a", Folder: a}, {ID: "b", Folder: b}}
	words := []string{"apricot", "blueberry"}

	if _, err := Index(ctx, IndexRequest{Sources: both, DBPath: dbPath}); err != nil {
		t.Fatalf("first index: %v", err)
	}
	beforeA := snapshotSource(t, dbPath, "a", words...)
	beforeB := snapshotSource(t, dbPath, "b", words...)

	resp, err := Index(ctx, IndexRequest{Sources: both, DBPath: dbPath})
	if err != nil {
		t.Fatalf("second index: %v", err)
	}
	if resp.Skipped != 2 || resp.Inserted != 0 || resp.Updated != 0 || resp.Deleted != 0 || resp.ChunkWrites != 0 {
		t.Fatalf("an unchanged run must skip both documents and write nothing: %+v", resp)
	}

	requireSnapshotsEqual(t, "source a", beforeA, snapshotSource(t, dbPath, "a", words...))
	requireSnapshotsEqual(t, "source b", beforeB, snapshotSource(t, dbPath, "b", words...))
}

func TestChangingOneSourceLeavesTheOtherSnapshotUnchanged(t *testing.T) {
	ctx := context.Background()
	a := writeTwoSectionFolder(t, "apricot alpha", "avocado anchor")
	b := writeTwoSectionFolder(t, "blueberry beta", "banana bridge")
	dbPath := filepath.Join(t.TempDir(), "index.db")
	both := []indexer.Source{{ID: "a", Folder: a}, {ID: "b", Folder: b}}
	words := []string{"apricot", "cherry", "blueberry"}

	if _, err := Index(ctx, IndexRequest{Sources: both, DBPath: dbPath}); err != nil {
		t.Fatalf("first index: %v", err)
	}
	beforeA := snapshotSource(t, dbPath, "a", words...)
	beforeB := snapshotSource(t, dbPath, "b", words...)

	// Rewrite a's page with new text and a newer modification time, so the run reads it.
	metadata := `{"pages": {"1": {"local_path": "a.md", "title": "Page", "space_key": "ENG", "last_modified_at": "2026-02-01T12:00:00Z", "source_url": "https://example.test/1"}}}`
	if err := os.WriteFile(filepath.Join(a, "metadata.json"), []byte(metadata), 0644); err != nil {
		t.Fatalf("rewrite metadata: %v", err)
	}
	if err := os.WriteFile(filepath.Join(a, "a.md"), []byte("# One\n\ncherry gamma\n\n# Two\n\navocado anchor\n"), 0644); err != nil {
		t.Fatalf("rewrite markdown: %v", err)
	}

	resp, err := Index(ctx, IndexRequest{Sources: both, DBPath: dbPath})
	if err != nil {
		t.Fatalf("second index: %v", err)
	}
	if resp.Updated != 1 || resp.Skipped != 1 {
		t.Fatalf("updated = %d, skipped = %d, want 1 and 1", resp.Updated, resp.Skipped)
	}

	afterA := snapshotSource(t, dbPath, "a", words...)
	if reflect.DeepEqual(beforeA, afterA) {
		t.Fatal("source a must reflect its new text")
	}
	if !reflect.DeepEqual(afterA.Hits, []string{"cherry>a/1"}) {
		t.Fatalf("source a hits = %v, want only the new word", afterA.Hits)
	}
	requireSnapshotsEqual(t, "source b after changing a", beforeB, snapshotSource(t, dbPath, "b", words...))
}
