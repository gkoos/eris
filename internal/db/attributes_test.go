package db

import (
	"context"
	"encoding/json"
	"math"
	"reflect"
	"testing"

	"github.com/gkoos/eris/internal/embedding"
	"github.com/gkoos/eris/internal/embedding/embeddingtest"
)

func TestEncodeAttributesIsDeterministicAndRefusesInvalidValues(t *testing.T) {
	encoded, err := encodeAttributes(map[string]any{
		"b": 1, "a": "x", "c": []any{"y"}, "d": map[string]any{"k": true},
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	// encoding/json sorts map keys, so the same attributes always produce the same text.
	if want := `{"a":"x","b":1,"c":["y"],"d":{"k":true}}`; encoded != want {
		t.Fatalf("encoded = %s, want %s", encoded, want)
	}

	for name, attributes := range map[string]map[string]any{"nil map": nil, "empty map": {}} {
		if got, err := encodeAttributes(attributes); err != nil || got != "{}" {
			t.Fatalf("%s encoded = %q (%v), want {}", name, got, err)
		}
	}

	for name, attributes := range map[string]map[string]any{
		"function": {"bad": func() {}},
		"NaN":      {"bad": math.NaN()},
	} {
		if _, err := encodeAttributes(attributes); err == nil {
			t.Fatalf("%s must be refused rather than stored", name)
		}
	}
}

func TestDecodeAttributesKeepsNumbersAndRejectsNonObjects(t *testing.T) {
	attributes, err := decodeAttributes(`{"n":1,"f":1.5,"ok":true,"label":"x"}`)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := map[string]any{"n": json.Number("1"), "f": json.Number("1.5"), "ok": true, "label": "x"}
	if !reflect.DeepEqual(attributes, want) {
		t.Fatalf("attributes = %#v, want %#v", attributes, want)
	}

	for _, raw := range []string{"", "  ", "{}"} {
		if got, err := decodeAttributes(raw); err != nil || got != nil {
			t.Fatalf("decode(%q) = %v (%v), want no attributes", raw, got, err)
		}
	}
	for _, raw := range []string{`[1,2]`, `"text"`, `{`} {
		if _, err := decodeAttributes(raw); err == nil {
			t.Fatalf("decode(%q) must fail: stored attributes are an object", raw)
		}
	}
}

func TestAttributeFilterRejectsInvalidValues(t *testing.T) {
	invalid := map[string]map[string]any{
		"null value":   {"a": nil},
		"array value":  {"a": []any{"x"}},
		"object value": {"a": map[string]any{"x": 1}},
		"empty key":    {"  ": "x"},
	}
	for name, filter := range invalid {
		t.Run(name, func(t *testing.T) {
			if err := ValidateAttributeFilter(filter); err == nil {
				t.Fatal("validation must refuse the filter")
			}
			if _, _, err := filterClauses(SearchFilters{Attributes: filter}); err == nil {
				t.Fatal("filter clauses must refuse the filter")
			}
		})
	}

	if err := ValidateAttributeFilter(map[string]any{"text": "x", "number": 1, "flag": true}); err != nil {
		t.Fatalf("valid filter refused: %v", err)
	}
	if err := ValidateAttributeFilter(nil); err != nil {
		t.Fatalf("no filter refused: %v", err)
	}
}

func TestAttributeFilterMatchesExactScalars(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	seed := func(id string, attributes map[string]any) {
		seedSearchDocument(t, database, DocumentRecord{
			ID: id, ExternalID: id, Title: id, LocalPath: id + ".md", SourceType: "jira",
			ContentHash: "h-" + id, MetadataHash: "m-" + id, Attributes: attributes,
		}, ChunkRecord{ID: id + ":000000", ChunkIndex: 0, Text: "shared term", ChunkHash: "c-" + id})
	}
	seed("1", map[string]any{"status": "Done", "priority": 1, "flag": true, "labels": []any{"a", "b"}})
	seed("2", map[string]any{"status": "done", "priority": 1.0, "flag": 1})
	seed("3", map[string]any{"status": "Done", "priority": true, "flag": "true", "rating": 1.5})

	cases := map[string]struct {
		filter map[string]any
		want   []string
	}{
		"string exact":                {map[string]any{"status": "Done"}, []string{"1", "3"}},
		"string is case-sensitive":    {map[string]any{"status": "done"}, []string{"2"}},
		"integer matches real":        {map[string]any{"priority": 1}, []string{"1", "2"}},
		"real matches integer":        {map[string]any{"priority": 1.0}, []string{"1", "2"}},
		"boolean matches only bool":   {map[string]any{"flag": true}, []string{"1"}},
		"number does not match bool":  {map[string]any{"flag": 1}, []string{"2"}},
		"string does not match bool":  {map[string]any{"flag": "true"}, []string{"3"}},
		"fractional number":           {map[string]any{"rating": 1.5}, []string{"3"}},
		"every key must match":        {map[string]any{"status": "Done", "priority": 1}, []string{"1"}},
		"json.Number binds as number": {map[string]any{"priority": json.Number("1")}, []string{"1", "2"}},
		"missing attribute":           {map[string]any{"rating": 1}, []string{}},
		"array is not filterable":     {map[string]any{"labels": "a"}, []string{}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			hits, err := SearchLexical(ctx, database, "shared", SearchFilters{Attributes: tc.filter})
			if err != nil {
				t.Fatalf("lexical search: %v", err)
			}
			if got := candidateIDs(hits); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("document ids = %v, want %v", got, tc.want)
			}
		})
	}

	// The vector channel reads the same shared predicates before candidates are limited.
	provider := embeddingtest.New(8)
	vectors, err := provider.Embed(ctx, embedding.KindDocument, []string{"shared term", "shared term", "shared term"})
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	records := make([]EmbeddingRecord, 0, len(vectors))
	for i, vector := range vectors {
		records = append(records, EmbeddingRecord{
			ChunkID: []string{"1:000000", "2:000000", "3:000000"}[i], Name: provider.Name(),
			Dimension: len(vector), Vector: vector,
		})
	}
	if _, err := UpsertEmbeddings(ctx, database, records); err != nil {
		t.Fatalf("upsert embeddings: %v", err)
	}
	hits, err := SearchVector(ctx, database, vectors[0], SearchFilters{Attributes: map[string]any{"status": "Done"}})
	if err != nil {
		t.Fatalf("vector search: %v", err)
	}
	if got := candidateIDs(hits); !reflect.DeepEqual(got, []string{"1", "3"}) {
		t.Fatalf("vector document ids = %v, want [1 3]", got)
	}
}

func TestCrawlAccessorsReadOnlyCrawlSources(t *testing.T) {
	crawl := Candidate{
		SourceType: "confluence2md",
		Attributes: map[string]any{AttrDepth: json.Number("0"), AttrIsSeed: true, AttrLinksIn: json.Number("3")},
	}
	if depth, ok := crawl.CrawlDepth(); !ok || depth != 0 {
		t.Fatalf("depth = %d (%t), want a reported zero", depth, ok)
	}
	if !crawl.CrawlIsSeed() || crawl.CrawlLinksIn() != 3 {
		t.Fatalf("seed = %t, linksIn = %d, want true and 3", crawl.CrawlIsSeed(), crawl.CrawlLinksIn())
	}

	unreported := Candidate{SourceType: "confluence", Attributes: map[string]any{}}
	if depth, ok := unreported.CrawlDepth(); ok || depth != 0 {
		t.Fatalf("absent depth = %d (%t), want no depth", depth, ok)
	}
	if unreported.CrawlIsSeed() || unreported.CrawlLinksIn() != 0 {
		t.Fatalf("seed = %t, linksIn = %d, want no signal", unreported.CrawlIsSeed(), unreported.CrawlLinksIn())
	}

	// A connector that happens to use the same attribute names is not crawled metadata.
	other := Candidate{
		SourceType: "folder",
		Attributes: map[string]any{AttrDepth: json.Number("2"), AttrIsSeed: true, AttrLinksIn: json.Number("9")},
	}
	if depth, ok := other.CrawlDepth(); ok || depth != 0 {
		t.Fatalf("non-crawl depth = %d (%t), want no depth", depth, ok)
	}
	if other.CrawlIsSeed() || other.CrawlLinksIn() != 0 {
		t.Fatalf("non-crawl seed = %t, linksIn = %d, want no signal", other.CrawlIsSeed(), other.CrawlLinksIn())
	}
}
