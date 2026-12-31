package db

import (
	"context"
	"database/sql"
	"reflect"
	"sort"
	"testing"

	"github.com/gkoos/eris/internal/embedding"
	"github.com/gkoos/eris/internal/embedding/embeddingtest"
)

// seedFilterCorpus stores three documents that differ in every metadata filter the
// query layer exposes. They are export pages, because the crawl filters (depth and seed)
// apply only to the crawl sources; see TestCrawlFiltersExcludeNonCrawlDocuments for a
// connector that stores the same attribute names.
func seedFilterCorpus(t *testing.T, database *sql.DB) {
	t.Helper()

	docs := []DocumentRecord{
		{
			ID: "1", ExternalID: "1", Title: "Seed page", LocalPath: "1.md", ContainerKey: "OPS",
			SourceType: "confluence2md",
			SourceURL:  "https://example.test/1", LastModifiedAt: "2026-05-20T10:00:00Z",
			ContentHash: "h-1", MetadataHash: "m-1", Host: "a.test",
			Attributes:    map[string]any{AttrDepth: 0, AttrIsSeed: true},
			CreatedByName: "Ada Lovelace", ModifiedByName: "Ada Lovelace", Attachments: 2,
		},
		{
			ID: "2", ExternalID: "2", Title: "Child page", LocalPath: "2.md", ContainerKey: "OPS",
			SourceType: "confluence2md",
			SourceURL:  "https://example.test/2", LastModifiedAt: "2025-01-01T10:00:00Z",
			ContentHash: "h-2", MetadataHash: "m-2", Host: "a.test",
			Attributes: map[string]any{AttrDepth: 1, AttrIsSeed: false},
			ParentID:   "1", CreatedByName: "Grace Hopper", ModifiedByName: "Ada Lovelace", Attachments: 0,
		},
		{
			ID: "3", ExternalID: "3", Title: "Other space", LocalPath: "3.md", ContainerKey: "ENG",
			SourceType: "confluence2md",
			SourceURL:  "https://example.test/3", LastModifiedAt: "2026-06-01T10:00:00Z",
			ContentHash: "h-3", MetadataHash: "m-3", Host: "b.test",
			Attributes: map[string]any{AttrDepth: 2, AttrIsSeed: false},
			ParentID:   "2", CreatedByName: "Ada Lovelace", ModifiedByName: "Grace Hopper", Attachments: 1,
		},
	}

	for _, doc := range docs {
		chunk := ChunkRecord{ID: doc.ID + ":000000", ChunkIndex: 0, Text: "shared term", ChunkHash: "c-" + doc.ID}
		seedSearchDocument(t, database, doc, chunk)
	}
}

func candidateIDs(candidates []Candidate) []string {
	ids := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		ids = append(ids, candidate.DocumentID)
	}
	sort.Strings(ids)

	return ids
}

func TestSearchLexicalNarrowsByMetadata(t *testing.T) {
	database := newTestDatabase(t)
	seedFilterCorpus(t, database)
	ctx := context.Background()

	cases := map[string]struct {
		filters SearchFilters
		want    []string
	}{
		"no filters":         {SearchFilters{}, []string{"1", "2", "3"}},
		"space":              {SearchFilters{ContainerKey: "ENG"}, []string{"3"}},
		"spaces":             {SearchFilters{Containers: []string{"OPS", "ENG"}}, []string{"1", "2", "3"}},
		"host":               {SearchFilters{Host: "b.test"}, []string{"3"}},
		"author either role": {SearchFilters{Author: "ada lovelace"}, []string{"1", "2", "3"}},
		"created by":         {SearchFilters{CreatedBy: "grace hopper"}, []string{"2"}},
		"modified by":        {SearchFilters{ModifiedBy: "grace hopper"}, []string{"3"}},
		"depth at least one": {SearchFilters{DepthMin: new(1)}, []string{"2", "3"}},
		"depth at most one":  {SearchFilters{DepthMax: new(1)}, []string{"1", "2"}},
		"seed only":          {SearchFilters{SeedOnly: true}, []string{"1"}},
		"has attachments":    {SearchFilters{HasAttachments: true}, []string{"1", "3"}},
		"updated since":      {SearchFilters{UpdatedSince: "2026-01-01T00:00:00Z"}, []string{"1", "3"}},
		"page id":            {SearchFilters{ExternalID: "2"}, []string{"2"}},
		// Page 3 is a child of page 2, so a parent filter stops at the direct
		// children and never reaches a grandchild. Page 1 has no parent id.
		"parent":       {SearchFilters{ParentID: "1"}, []string{"2"}},
		"parent leaf":  {SearchFilters{ParentID: "3"}, []string{}},
		"parent blank": {SearchFilters{ParentID: "  "}, []string{"1", "2", "3"}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			hits, err := SearchLexical(ctx, database, "shared", tc.filters)
			if err != nil {
				t.Fatalf("lexical search: %v", err)
			}
			if got := candidateIDs(hits); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("document ids = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSearchVectorNarrowsByMetadata(t *testing.T) {
	database := newTestDatabase(t)
	seedFilterCorpus(t, database)
	ctx := context.Background()

	provider := embeddingtest.New(8)
	texts := []string{"shared term", "shared term", "shared term"}
	vectors, err := provider.Embed(ctx, embedding.KindDocument, texts)
	if err != nil {
		t.Fatalf("embed: %v", err)
	}

	records := make([]EmbeddingRecord, 0, len(vectors))
	for i, vector := range vectors {
		records = append(records, EmbeddingRecord{
			ChunkID:   []string{"1:000000", "2:000000", "3:000000"}[i],
			Name:      provider.Name(),
			Dimension: len(vector),
			Vector:    vector,
		})
	}
	if _, err := UpsertEmbeddings(ctx, database, records); err != nil {
		t.Fatalf("upsert embeddings: %v", err)
	}

	queryVector := vectors[0]

	cases := map[string]struct {
		filters SearchFilters
		want    []string
	}{
		"no filters":  {SearchFilters{}, []string{"1", "2", "3"}},
		"space":       {SearchFilters{ContainerKey: "OPS"}, []string{"1", "2"}},
		"author":      {SearchFilters{Author: "Grace Hopper"}, []string{"2", "3"}},
		"seed only":   {SearchFilters{SeedOnly: true}, []string{"1"}},
		"host":        {SearchFilters{Host: "b.test"}, []string{"3"}},
		"depth range": {SearchFilters{DepthMin: new(1), DepthMax: new(1)}, []string{"2"}},
		"parent":      {SearchFilters{ParentID: "1"}, []string{"2"}},
		"parent leaf": {SearchFilters{ParentID: "3"}, []string{}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			hits, err := SearchVector(ctx, database, queryVector, tc.filters)
			if err != nil {
				t.Fatalf("vector search: %v", err)
			}
			if got := candidateIDs(hits); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("document ids = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDocumentMetadataCoverageCountsStoredValues(t *testing.T) {
	database := newTestDatabase(t)
	seedFilterCorpus(t, database)

	// A page with links and no author exercises the remaining branches.
	seedSearchDocument(t, database, DocumentRecord{
		ID: "4", ExternalID: "4", Title: "Linked page", LocalPath: "4.md", ContainerKey: "OPS",
		SourceType: "confluence2md",
		SourceURL:  "https://a.test/4", LastModifiedAt: "2026-06-01T10:00:00Z",
		ContentHash: "h-4", MetadataHash: "m-4",
		Attributes: map[string]any{AttrLinksIn: 3, AttrLinksOut: 1},
	}, ChunkRecord{ID: "4:000000", ChunkIndex: 0, Text: "shared term", ChunkHash: "c-4"})

	// A folder document that happens to carry the crawl attribute names is not crawl
	// metadata: it adds no links, seed or nested depth to the report.
	seedSearchDocument(t, database, DocumentRecord{
		ID: "5", ExternalID: "5", Title: "Folder page", LocalPath: "5.md", ContainerKey: "OPS",
		SourceType: "folder",
		SourceURL:  "https://a.test/5", LastModifiedAt: "2026-06-01T10:00:00Z",
		ContentHash: "h-5", MetadataHash: "m-5",
		Attributes: map[string]any{AttrDepth: 3, AttrIsSeed: true, AttrLinksIn: 5},
	}, ChunkRecord{ID: "5:000000", ChunkIndex: 0, Text: "shared term", ChunkHash: "c-5"})

	coverage, err := DocumentMetadataCoverage(context.Background(), database)
	if err != nil {
		t.Fatalf("coverage: %v", err)
	}

	want := MetadataCoverage{
		Documents:       5,
		WithAuthors:     3,
		WithLinks:       1,
		WithAttachments: 2,
		WithComments:    0,
		Seeds:           1,
		Nested:          2,
		Hosts:           2,
	}
	if *coverage != want {
		t.Fatalf("coverage = %+v, want %+v", *coverage, want)
	}
}

func TestCrawlFiltersExcludeNonCrawlDocuments(t *testing.T) {
	database := newTestDatabase(t)
	seedFilterCorpus(t, database)
	// A folder document that carries crawl attribute names: the dedicated crawl filters
	// must not match it, while a generic attribute filter still can.
	seedSearchDocument(t, database, DocumentRecord{
		ID: "9", ExternalID: "9", Title: "Folder page", LocalPath: "9.md", ContainerKey: "OPS",
		SourceType: "folder", SourceURL: "https://example.test/9",
		LastModifiedAt: "2026-05-20T10:00:00Z", ContentHash: "h-9", MetadataHash: "m-9",
		Attributes: map[string]any{AttrDepth: 1, AttrIsSeed: true},
	}, ChunkRecord{ID: "9:000000", ChunkIndex: 0, Text: "shared term", ChunkHash: "c-9"})

	ctx := context.Background()
	cases := map[string]struct {
		filters SearchFilters
		want    []string
	}{
		"depth bound": {SearchFilters{DepthMax: new(5)}, []string{"1", "2", "3"}},
		"seed only":   {SearchFilters{SeedOnly: true}, []string{"1"}},
		// The generic filter is unrestricted: it reads the attribute whatever the source.
		"attribute filter": {SearchFilters{Attributes: map[string]any{AttrIsSeed: true}}, []string{"1", "9"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			hits, err := SearchLexical(ctx, database, "shared", tc.filters)
			if err != nil {
				t.Fatalf("lexical search: %v", err)
			}
			if got := candidateIDs(hits); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("document ids = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestExternalIDKeepsSignificantWhitespace covers a folder or repository document whose
// relative path starts with a space: the id is stored exactly as given and matched exactly,
// so two files that differ only by whitespace stay apart.
func TestExternalIDKeepsSignificantWhitespace(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	for _, externalID := range []string{"report.md", " report.md"} {
		docID := "notes/" + externalID
		seedSearchDocument(t, database, DocumentRecord{
			ID: docID, ExternalID: externalID, Title: "Report", LocalPath: externalID, SourceType: "folder",
			ContentHash: "h-" + externalID, MetadataHash: "m-" + externalID,
		}, ChunkRecord{ID: docID + ":000000", ChunkIndex: 0, Text: "shared term", ChunkHash: "c-" + externalID})
	}

	stored, err := GetDocument(ctx, database, "notes/ report.md")
	if err != nil {
		t.Fatalf("get document: %v", err)
	}
	if stored.ExternalID != " report.md" {
		t.Fatalf("stored external id = %q, want the path as given", stored.ExternalID)
	}

	for _, tc := range []struct{ filter, want string }{
		{"report.md", "notes/report.md"},
		{" report.md", "notes/ report.md"},
	} {
		hits, err := SearchLexical(ctx, database, "shared", SearchFilters{ExternalID: tc.filter})
		if err != nil {
			t.Fatalf("lexical search: %v", err)
		}
		if len(hits) != 1 || hits[0].DocumentID != tc.want {
			t.Fatalf("external id filter %q matched %v, want only %s", tc.filter, candidateIDs(hits), tc.want)
		}
	}
}

func TestUpsertRefusesAWhitespaceOnlyExternalID(t *testing.T) {
	database := newTestDatabase(t)
	doc := DocumentRecord{ID: "notes/1", ExternalID: "   ", Title: "Blank", LocalPath: "1.md", ContentHash: "h1"}
	if _, _, err := UpsertDocumentWithChunks(context.Background(), database, doc, nil, ""); err == nil {
		t.Fatal("a whitespace-only external id must be refused")
	}
}

func TestFilterClausesIgnoresBlankValues(t *testing.T) {
	where, args, err := filterClauses(SearchFilters{ContainerKey: "  ", Containers: []string{"", " "}, Author: " ", Host: "\t"})
	if err != nil {
		t.Fatalf("filter clauses: %v", err)
	}

	if len(where) != 1 || len(args) != 0 {
		t.Fatalf("clauses = %v (args %v), want only the placeholder clause", where, args)
	}
}
