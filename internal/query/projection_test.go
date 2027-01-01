package query

import (
	"reflect"
	"testing"

	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/ranking"
)

// TestProjectRankedCandidateIntoResult checks the whole projection: a fully populated
// ranked candidate becomes the result the response carries, with every document field
// copied from the backing row and every score component passed through. The result JSON
// tests build results directly, so they would not notice a field the projection dropped.
func TestProjectRankedCandidateIntoResult(t *testing.T) {
	candidate := db.Candidate{
		ChunkID:        "p1:000002",
		DocumentID:     "doc-p1",
		ExternalID:     "p1",
		Title:          "Banana guide",
		LocalPath:      "pages/banana.md",
		ContainerKey:   "ENG",
		SourceID:       "confluence",
		SourceType:     "confluence2md",
		SourceURL:      "https://example.test/pages/p1",
		CanonicalURL:   "https://example.test/pages/p1",
		Revision:       "7",
		ChunkText:      "bananas are yellow",
		ChunkIndex:     2,
		Section:        "Fruit > Banana",
		SectionIndex:   1,
		LastModifiedAt: "2026-01-01T00:00:00Z",
		CreatedAt:      "2025-12-01T09:00:00Z",
		ParentID:       "root",
		Host:           "example.test",
		CreatedByName:  "Grace Hopper",
		ModifiedByName: "Ada Lovelace",
		Attachments:    2,
		Comments:       3,
	}

	ranked := ranking.RankedCandidate{
		Candidate:       candidate,
		Lexical:         0.75,
		Vector:          0.5,
		Fused:           0.675,
		Fusion:          "weighted",
		MetadataBoost:   0.0675,
		SourceWeight:    2,
		MetadataFactors: map[string]float64{"recency": 0.5, "seed": 1},
	}

	want := Result{
		ChunkID:       "p1:000002",
		DocumentID:    "doc-p1",
		ExternalID:    "p1",
		Title:         "Banana guide",
		LocalPath:     "pages/banana.md",
		ContainerKey:  "ENG",
		SourceID:      "confluence",
		SourceType:    "confluence2md",
		SourceURL:     "https://example.test/pages/p1",
		CanonicalURL:  "https://example.test/pages/p1",
		Revision:      "7",
		ChunkText:     "bananas are yellow",
		ChunkIndex:    2,
		Section:       "Fruit > Banana",
		SectionIndex:  1,
		Lexical:       0.75,
		Vector:        0.5,
		Fused:         0.675,
		Fusion:        "weighted",
		MetadataBoost: 0.0675,
		SourceWeight:  2,
		MetadataFactors: map[string]float64{
			"recency": 0.5,
			"seed":    1,
		},
		Metadata: candidate.Metadata(),
	}

	if got := projectResult(ranked); !reflect.DeepEqual(got, want) {
		t.Fatalf("projected result = %+v, want %+v", got, want)
	}

	projected := projectResults([]ranking.RankedCandidate{ranked, {Candidate: db.Candidate{ChunkID: "p1:000003"}, Fusion: "lexical"}})
	if len(projected) != 2 {
		t.Fatalf("projected %d results, want 2", len(projected))
	}
	if projected[1].ChunkID != "p1:000003" || projected[1].Fusion != "lexical" {
		t.Fatalf("second projection = %+v", projected[1])
	}
	if projected[1].MetadataFactors != nil || projected[1].MetadataBoost != 0 || projected[1].SourceWeight != 0 {
		t.Fatalf("a candidate without priors or weights carries ranking fields: %+v", projected[1])
	}
}
