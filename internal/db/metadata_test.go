package db

import (
	"context"
	"testing"

	"github.com/gkoos/eris/internal/embedding"
	"github.com/gkoos/eris/internal/embedding/embeddingtest"
)

func TestRevisionOnlyChangeReplacesTheStoredRevision(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	doc := DocumentRecord{
		ID: "1", ExternalID: "1", Title: "Deployment", LocalPath: "a.md", ContainerKey: "OPS",
		LastModifiedAt: "2026-05-20T10:00:00Z", ContentHash: "h1", MetadataHash: "m1", Revision: "7",
	}
	chunks := []ChunkRecord{{ID: "1:000000", ChunkIndex: 0, Text: "body", ChunkHash: "c1"}}
	if _, _, err := UpsertDocumentWithChunks(ctx, database, withSections(doc, chunks), chunks, ""); err != nil {
		t.Fatalf("insert: %v", err)
	}

	// Only the revision moved: the text, the metadata hash and the vectors did not change.
	doc.Revision = "8"
	status, written, err := UpsertDocumentWithChunks(ctx, database, withSections(doc, chunks), chunks, "")
	if err != nil {
		t.Fatalf("second upsert: %v", err)
	}
	if status != "metadata" || written != 0 {
		t.Fatalf("status = %q, written = %d, want metadata with no chunk writes", status, written)
	}
	got, err := GetDocument(ctx, database, "1")
	if err != nil {
		t.Fatalf("get document: %v", err)
	}
	if got.Revision != "8" {
		t.Fatalf("revision = %q, want the new revision stored", got.Revision)
	}
}

func TestUpsertRefreshesMetadataWithoutRewritingChunks(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	doc := DocumentRecord{
		ID: "1", ExternalID: "1", Title: "Deployment", LocalPath: "a.md", ContainerKey: "OPS",
		LastModifiedAt: "2026-05-20T10:00:00Z", ContentHash: "h1", MetadataHash: "m1",
		Attributes: map[string]any{AttrDepth: 1},
	}
	chunk := ChunkRecord{ID: "1:000000", ChunkIndex: 0, Text: "rollback steps", ChunkHash: "c1"}

	provider := embeddingtest.New(8)
	vectors, err := provider.Embed(ctx, embedding.KindDocument, []string{chunk.Text})
	if err != nil {
		t.Fatalf("embed: %v", err)
	}

	status, _, err := UpsertDocumentWithChunks(ctx, database, withSections(doc, []ChunkRecord{chunk}), []ChunkRecord{chunk}, provider.Name())
	if err != nil || status != "inserted" {
		t.Fatalf("insert status = %q, err = %v, want inserted", status, err)
	}
	if _, err := UpsertEmbeddings(ctx, database, []EmbeddingRecord{
		{ChunkID: chunk.ID, Name: provider.Name(), Dimension: len(vectors[0]), Vector: vectors[0]},
	}); err != nil {
		t.Fatalf("upsert embeddings: %v", err)
	}

	// A re-crawl that changed metadata only.
	updated := doc
	updated.Title = "Deployment renamed"
	updated.Attributes = map[string]any{AttrDepth: 4, AttrIsSeed: true}
	updated.CreatedByName = "Ada Lovelace"
	updated.MetadataHash = "m2"

	status, written, err := UpsertDocumentWithChunks(ctx, database, withSections(updated, []ChunkRecord{chunk}), []ChunkRecord{chunk}, provider.Name())
	if err != nil {
		t.Fatalf("metadata update: %v", err)
	}
	if status != "metadata" || written != 0 {
		t.Fatalf("status = %q, written = %d, want metadata with no chunk writes", status, written)
	}

	var attributes string
	var createdBy string
	if err := database.QueryRowContext(ctx, `SELECT attributes_json, created_by_name FROM documents WHERE id = '1'`).Scan(&attributes, &createdBy); err != nil {
		t.Fatalf("read document: %v", err)
	}
	if attributes != `{"depth":4,"isSeed":true}` || createdBy != "Ada Lovelace" {
		t.Fatalf("attributes = %s, created_by_name = %q, want the refreshed metadata", attributes, createdBy)
	}

	var embeddings int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM embeddings`).Scan(&embeddings); err != nil {
		t.Fatalf("count embeddings: %v", err)
	}
	if embeddings != 1 {
		t.Fatalf("embeddings = %d, want the stored vector untouched", embeddings)
	}

	// The title copy in the full-text index follows a rename that arrives through
	// metadata alone.
	hits, err := SearchLexical(ctx, database, "renamed", SearchFilters{Candidate: 5})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("hits = %d, want the document found by its new title", len(hits))
	}
}

func TestUpsertSkipsAnUnchangedDocument(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	doc := DocumentRecord{
		ID: "1", ExternalID: "1", Title: "Deployment", LocalPath: "a.md", ContainerKey: "OPS",
		LastModifiedAt: "2026-05-20T10:00:00Z", ContentHash: "h1", MetadataHash: "m1",
	}
	chunks := []ChunkRecord{{ID: "1:000000", ChunkIndex: 0, Text: "body", ChunkHash: "c1"}}

	if _, _, err := UpsertDocumentWithChunks(ctx, database, withSections(doc, chunks), chunks, ""); err != nil {
		t.Fatalf("insert: %v", err)
	}

	status, written, err := UpsertDocumentWithChunks(ctx, database, withSections(doc, chunks), chunks, "")
	if err != nil {
		t.Fatalf("second upsert: %v", err)
	}
	if status != "skipped" || written != 0 {
		t.Fatalf("status = %q, written = %d, want skipped/0", status, written)
	}
}

func TestUpsertRewritesWhenTheTextChanges(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	doc := DocumentRecord{
		ID: "1", ExternalID: "1", Title: "Deployment", LocalPath: "a.md", ContainerKey: "OPS",
		LastModifiedAt: "2026-05-20T10:00:00Z", ContentHash: "h1", MetadataHash: "m1",
		Sections: []SectionRecord{{Text: "old body"}},
	}
	if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, []ChunkRecord{
		{ID: "1:000000", ChunkIndex: 0, Text: "old body", ChunkHash: "c1"},
	}, ""); err != nil {
		t.Fatalf("insert: %v", err)
	}

	doc.ContentHash = "h2"
	doc.Sections = []SectionRecord{{Text: "new body"}, {Index: 1, Text: "second chunk"}}
	status, written, err := UpsertDocumentWithChunks(ctx, database, doc, []ChunkRecord{
		{ID: "1:000000", ChunkIndex: 0, Text: "new body", ChunkHash: "c2"},
		{ID: "1:000001", ChunkIndex: 1, Text: "second chunk", ChunkHash: "c3", SectionIndex: 1},
	}, "")
	if err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if status != "updated" || written != 2 {
		t.Fatalf("status = %q, written = %d, want updated/2", status, written)
	}
}

// TestUpsertRewritesWhenAHeaderFieldMoves covers the decision that a context header makes
// necessary: the embedded text can change without the chunk text changing, so a selected
// metadata value that moved has to invalidate the vectors, while a value the header does
// not carry must keep reusing them.
func TestUpsertRewritesWhenAHeaderFieldMoves(t *testing.T) {
	cases := map[string]struct {
		header    EmbeddingHeader
		mutate    func(*DocumentRecord)
		want      string
		wantWrite int
	}{
		"title in the header": {
			header:    EmbeddingHeader{Title: true},
			mutate:    func(doc *DocumentRecord) { doc.Title = "Deployment renamed" },
			want:      "updated",
			wantWrite: 1,
		},
		"space in the header": {
			header:    EmbeddingHeader{Space: true},
			mutate:    func(doc *DocumentRecord) { doc.ContainerKey = "ENG" },
			want:      "updated",
			wantWrite: 1,
		},
		"value the header skips": {
			header:    EmbeddingHeader{Title: true},
			mutate:    func(doc *DocumentRecord) { doc.ContainerKey = "ENG" },
			want:      "metadata",
			wantWrite: 0,
		},
	}

	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			database := newTestDatabase(t)
			ctx := context.Background()

			doc := DocumentRecord{
				ID: "1", ExternalID: "1", Title: "Deployment", LocalPath: "a.md", ContainerKey: "OPS",
				LastModifiedAt: "2026-05-20T10:00:00Z", ContentHash: "h1", MetadataHash: "m1",
			}
			chunk := ChunkRecord{ID: "1:000000", ChunkIndex: 0, Text: "rollback steps", ChunkHash: "c1"}
			provider := embeddingtest.New(8)

			if status, _, err := UpsertDocumentWithChunks(ctx, database, withSections(doc, []ChunkRecord{chunk}), []ChunkRecord{chunk}, provider.Name(), testCase.header); err != nil || status != "inserted" {
				t.Fatalf("insert status = %q, err = %v", status, err)
			}
			vectors, err := provider.Embed(ctx, embedding.KindDocument, []string{chunk.Text})
			if err != nil {
				t.Fatalf("embed: %v", err)
			}
			if _, err := UpsertEmbeddings(ctx, database, []EmbeddingRecord{
				{ChunkID: chunk.ID, Name: provider.Name(), Dimension: len(vectors[0]), Vector: vectors[0]},
			}); err != nil {
				t.Fatalf("upsert embeddings: %v", err)
			}

			updated := doc
			testCase.mutate(&updated)
			updated.MetadataHash = "m2"

			status, written, err := UpsertDocumentWithChunks(ctx, database, withSections(updated, []ChunkRecord{chunk}), []ChunkRecord{chunk}, provider.Name(), testCase.header)
			if err != nil {
				t.Fatalf("second upsert: %v", err)
			}
			if status != testCase.want || written != testCase.wantWrite {
				t.Fatalf("status = %q, written = %d, want %q with %d chunk writes", status, written, testCase.want, testCase.wantWrite)
			}
		})
	}
}
