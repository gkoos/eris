package indexerapi

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/gkoos/eris/internal/db"
)

func seedDocumentIndex(t *testing.T) string {
	t.Helper()

	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "index.db")
	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = database.Close() }()
	if err := db.Migrate(ctx, database); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	doc := db.DocumentRecord{
		ID: "docs/1", ExternalID: "1", Title: "Café", SourceID: "docs", SourceType: "confluence", LocalPath: "1.md",
		ContainerKey: "ENG", Revision: "4", ParentID: "0", ContentHash: "h",
		Attributes: map[string]any{db.AttrDepth: 1, "status": "Done"},
		Content:    "intro\n\n# Größe\n\nnaïve",
		Sections: []db.SectionRecord{
			{Index: 0, Text: "intro"},
			{Index: 1, Breadcrumb: "Größe", Text: "# Größe\n\nnaïve"},
		},
	}
	chunks := []db.ChunkRecord{
		{ID: "docs/1:000000", ChunkIndex: 0, Text: "intro", ChunkHash: "c0", SectionIndex: 0},
		{ID: "docs/1:000001", ChunkIndex: 1, Text: "naïve", ChunkHash: "c1", Section: "Größe", SectionIndex: 1},
	}
	if _, _, err := db.UpsertDocumentWithChunks(ctx, database, doc, chunks, ""); err != nil {
		t.Fatalf("seed: %v", err)
	}
	return dbPath
}

func TestGetDocumentReturnsContentSectionsAndMetadata(t *testing.T) {
	dbPath := seedDocumentIndex(t)

	doc, err := GetDocument(context.Background(), dbPath, "docs/1")
	if err != nil {
		t.Fatalf("get document: %v", err)
	}
	if doc.ID != "docs/1" || doc.Title != "Café" || doc.ExternalID != "1" || doc.ContainerKey != "ENG" || doc.Metadata.ParentID != "0" {
		t.Fatalf("document info = %+v", doc.DocumentInfo)
	}
	if doc.Metadata.Attributes["status"] != "Done" {
		t.Fatalf("attributes = %v, want the stored connector attributes", doc.Metadata.Attributes)
	}
	if doc.Revision != "4" {
		t.Fatalf("revision = %q, want the stored revision", doc.Revision)
	}
	if doc.Chars != 21 {
		t.Fatalf("chars = %d, want 21 code points", doc.Chars)
	}
	want := []SectionSummary{{Index: 0, Chars: 5}, {Index: 1, Breadcrumb: "Größe", Chars: 14}}
	if len(doc.Sections) != 2 || doc.Sections[0] != want[0] || doc.Sections[1] != want[1] {
		t.Fatalf("sections = %+v, want %+v", doc.Sections, want)
	}
}

func TestGetSectionReturnsOneWholeSection(t *testing.T) {
	dbPath := seedDocumentIndex(t)

	section, err := GetSection(context.Background(), dbPath, "docs/1", 1)
	if err != nil {
		t.Fatalf("get section: %v", err)
	}
	if section.Text != "# Größe\n\nnaïve" || section.Chars != 14 || section.Breadcrumb != "Größe" || section.Document.ID != "docs/1" {
		t.Fatalf("section = %+v", section)
	}
	if section.Document.Revision != "4" {
		t.Fatalf("section document revision = %q, want 4", section.Document.Revision)
	}
}

// TestDocumentInfoJSONKeysAreExact pins the document contract served by the Go API and the
// MCP document tools. Decoding into a map keeps each key's case, where a struct decode would
// accept any casing and hide a rename that never happened.
func TestDocumentInfoJSONKeysAreExact(t *testing.T) {
	doc, err := GetDocument(context.Background(), seedDocumentIndex(t), "docs/1")
	if err != nil {
		t.Fatalf("get document: %v", err)
	}

	encoded, err := json.Marshal(doc.DocumentInfo)
	if err != nil {
		t.Fatalf("marshal document info: %v", err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &object); err != nil {
		t.Fatalf("decode document info: %v", err)
	}

	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	want := []string{
		"containerKey", "documentId", "externalId", "localPath", "metadata", "revision", "sourceId", "sourceType", "title",
	}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("document keys = %v, want %v", keys, want)
	}

	// A document without a container omits the field instead of sending an empty string.
	encoded, err = json.Marshal(DocumentInfo{ID: "notes/1", ExternalID: "1", Title: "Notes"})
	if err != nil {
		t.Fatalf("marshal document info: %v", err)
	}
	if strings.Contains(string(encoded), "containerKey") {
		t.Fatalf("document = %s, want an empty container omitted", encoded)
	}
}

func TestGetDocumentAndSectionReportMissingTargets(t *testing.T) {
	dbPath := seedDocumentIndex(t)
	ctx := context.Background()

	if _, err := GetDocument(ctx, dbPath, "docs/2"); !errors.Is(err, ErrDocumentNotFound) {
		t.Fatalf("error = %v, want ErrDocumentNotFound", err)
	}
	if _, err := GetSection(ctx, dbPath, "docs/1", 2); !errors.Is(err, ErrSectionNotFound) {
		t.Fatalf("error = %v, want ErrSectionNotFound", err)
	}
	if _, err := GetSection(ctx, dbPath, "docs/1", -1); err == nil {
		t.Fatal("negative section index accepted")
	}
	if _, err := GetDocument(ctx, " ", "docs/1"); err == nil {
		t.Fatal("empty db path accepted")
	}
}
