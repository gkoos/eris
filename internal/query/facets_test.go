package query

import (
	"reflect"
	"strings"
	"testing"

	"github.com/gkoos/eris/internal/db"
)

func TestParseFacetsNormalizesAndRejectsUnknown(t *testing.T) {
	dimensions, err := ParseFacets(" Container , author ,container")
	if err != nil {
		t.Fatalf("parse facets: %v", err)
	}
	if want := []string{FacetContainer, FacetAuthor}; !reflect.DeepEqual(dimensions, want) {
		t.Fatalf("dimensions = %v, want %v", dimensions, want)
	}

	if dimensions, err := ParseFacets("  "); err != nil || len(dimensions) != 0 {
		t.Fatalf("expected an empty list, got %v (err %v)", dimensions, err)
	}

	if _, err := ParseFacets("container,label"); err == nil || !strings.Contains(err.Error(), "unknown facet") {
		t.Fatalf("expected an unknown facet error, got %v", err)
	}
}

func TestBuildFacetsCountsDocumentsOncePerDimension(t *testing.T) {
	results := []Result{
		// Two chunks of one page count once, and the same person in both roles
		// counts once even when the crawler cased the names differently.
		{DocumentID: "d1", ChunkID: "d1:0", ContainerKey: "ENG", Metadata: authors("Ada Lovelace", "ada lovelace")},
		{DocumentID: "d1", ChunkID: "d1:1", ContainerKey: "ENG", Metadata: authors("Ada Lovelace", "ada lovelace")},
		// A creator and a different last modifier are two buckets, which is what
		// --author matches.
		{DocumentID: "d2", ChunkID: "d2:0", ContainerKey: "ENG", Metadata: authors("Grace Hopper", "Ada Lovelace")},
		// A page with no author metadata contributes no author bucket.
		{DocumentID: "d3", ChunkID: "d3:0", ContainerKey: ""},
	}

	facets := buildFacets([]string{FacetContainer, FacetAuthor}, results)

	wantSpaces := map[string]int{"ENG": 2}
	if !reflect.DeepEqual(facets[FacetContainer], wantSpaces) {
		t.Fatalf("space facets = %v, want %v (a page without a space adds no bucket)", facets[FacetContainer], wantSpaces)
	}

	wantAuthors := map[string]int{"Ada Lovelace": 2, "Grace Hopper": 1}
	if !reflect.DeepEqual(facets[FacetAuthor], wantAuthors) {
		t.Fatalf("author facets = %v, want %v", facets[FacetAuthor], wantAuthors)
	}

	if facets := buildFacets(nil, results); facets != nil {
		t.Fatalf("expected no facets when nothing was requested, got %v", facets)
	}
}

// authors builds the result metadata a page with the given creator and last modifier
// carries. Facets read the names from the result metadata, not from the backing row.
func authors(createdBy, modifiedBy string) db.DocumentMetadata {
	return db.DocumentMetadata{CreatedBy: createdBy, ModifiedBy: modifiedBy}
}

func TestBuildFacetsKeepsSpaceCaseExact(t *testing.T) {
	// --space filters with case-sensitive equality, so merging ENG and eng would
	// report a count that filtering by either spelling cannot reproduce.
	results := []Result{
		{DocumentID: "d1", ChunkID: "d1:0", ContainerKey: "ENG", Metadata: authors("Ada Lovelace", "Ada Lovelace")},
		{DocumentID: "d2", ChunkID: "d2:0", ContainerKey: "eng", Metadata: authors("ada lovelace", "ada lovelace")},
	}

	facets := buildFacets([]string{FacetContainer, FacetAuthor}, results)

	wantSpaces := map[string]int{"ENG": 1, "eng": 1}
	if !reflect.DeepEqual(facets[FacetContainer], wantSpaces) {
		t.Fatalf("space facets = %v, want %v", facets[FacetContainer], wantSpaces)
	}

	// Author filtering is case-insensitive, so those buckets still fold together
	// under the first spelling seen.
	wantAuthors := map[string]int{"Ada Lovelace": 2}
	if !reflect.DeepEqual(facets[FacetAuthor], wantAuthors) {
		t.Fatalf("author facets = %v, want %v", facets[FacetAuthor], wantAuthors)
	}
}

func TestFacetsSortedBucketsOrdersByCountThenValue(t *testing.T) {
	facets := Facets{FacetContainer: map[string]int{"OPS": 1, "ENG": 2, "SRE": 2}}

	want := []FacetBucket{
		{Bucket: "ENG", Count: 2},
		{Bucket: "SRE", Count: 2},
		{Bucket: "OPS", Count: 1},
	}
	if got := facets.SortedBuckets(FacetContainer); !reflect.DeepEqual(got, want) {
		t.Fatalf("sorted buckets = %v, want %v", got, want)
	}
}
