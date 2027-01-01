package ranking

import (
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/gkoos/eris/internal/db"
)

// chunkIDs lists the ranked chunk ids in order, so an assertion reads like the order the
// caller receives.
func chunkIDs(ranked []RankedCandidate) []string {
	ids := make([]string, len(ranked))
	for i, candidate := range ranked {
		ids[i] = candidate.Candidate.ChunkID
	}

	return ids
}

func TestRankDropsCandidatesWithoutSignal(t *testing.T) {
	ranked := Rank(Config{Mode: "lexical"}, []db.Candidate{
		{ChunkID: "c-keep", LexicalScoreRaw: 10},
		{ChunkID: "c-drop", LexicalScoreRaw: 0},
	}, nil)

	if len(ranked) != 1 {
		t.Fatalf("expected one positive lexical result after filtering, got %d", len(ranked))
	}
	if ranked[0].Candidate.ChunkID != "c-keep" {
		t.Fatalf("expected c-keep to remain, got %s", ranked[0].Candidate.ChunkID)
	}
}

func TestRankKeepsTheWeakestRealCandidate(t *testing.T) {
	// Min-max normalisation maps the weakest of several positive scores to exactly
	// zero, and the "no signal" filter used to drop it, which silently removed the
	// last real match of every query. A genuinely positive hit survives even when
	// normalisation maps its score to zero.
	ranked := Rank(Config{Mode: "lexical"}, []db.Candidate{
		{ChunkID: "c-strong", LexicalScoreRaw: 10},
		{ChunkID: "c-middle", LexicalScoreRaw: 4},
		{ChunkID: "c-weak", LexicalScoreRaw: 1},
	}, nil)

	if len(ranked) != 3 {
		t.Fatalf("expected three lexical results, got %d", len(ranked))
	}
	if ranked[len(ranked)-1].Candidate.ChunkID != "c-weak" {
		t.Fatalf("expected the weakest match to rank last, got %s", ranked[len(ranked)-1].Candidate.ChunkID)
	}
	if ranked[len(ranked)-1].Fused != 0 {
		t.Fatalf("expected the weakest match to keep its zero normalised score, got %v", ranked[len(ranked)-1].Fused)
	}
}

func TestRankDropsVectorCandidatesWithoutSimilarity(t *testing.T) {
	ranked := Rank(Config{Mode: "vector"}, nil, []db.Candidate{
		{ChunkID: "c-keep", VectorScoreRaw: 0.4},
		{ChunkID: "c-zero", VectorScoreRaw: 0},
		{ChunkID: "c-negative", VectorScoreRaw: -0.2},
	})

	if len(ranked) != 1 {
		t.Fatalf("expected one scored vector result, got %d", len(ranked))
	}
	if ranked[0].Candidate.ChunkID != "c-keep" {
		t.Fatalf("expected c-keep to remain, got %s", ranked[0].Candidate.ChunkID)
	}
}

func TestRankKeepsBothChannelsInHybridMode(t *testing.T) {
	ranked := Rank(Config{Mode: "hybrid", Fusion: "weighted", Alpha: 0.5},
		[]db.Candidate{{ChunkID: "c-lex", LexicalScoreRaw: 8}},
		[]db.Candidate{
			{ChunkID: "c-vec", VectorScoreRaw: 0.9},
			{ChunkID: "c-vec-weak", VectorScoreRaw: 0.1},
		},
	)

	if len(ranked) != 3 {
		t.Fatalf("expected three hybrid results, got %d", len(ranked))
	}
	// The lexical chunk leads on the lexical share, the strongest vector match follows,
	// and the vector tail keeps its place with a zero normalised score.
	want := []string{"c-lex", "c-vec", "c-vec-weak"}
	if got := chunkIDs(ranked); !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

// TestRankKeepsTheLexicalBackingRowWhenBothChannelsReturnAChunk pins the merge order:
// the lexical list is visited first, so a chunk both channels returned carries the
// lexical row, metadata included.
func TestRankKeepsTheLexicalBackingRowWhenBothChannelsReturnAChunk(t *testing.T) {
	lexicalRow := db.Candidate{
		ChunkID: "c1", Title: "lexical title", SourceID: "lex", LexicalScoreRaw: 10,
		CreatedByName: "Grace Hopper", Attributes: map[string]any{db.AttrDepth: 1},
	}
	vectorRow := db.Candidate{
		ChunkID: "c1", Title: "vector title", SourceID: "vec", VectorScoreRaw: 0.8,
		CreatedByName: "Ada Lovelace", Attributes: map[string]any{db.AttrDepth: 4},
	}

	ranked := Rank(Config{Mode: "hybrid", Fusion: "weighted", Alpha: 0.5},
		[]db.Candidate{lexicalRow}, []db.Candidate{vectorRow})

	if len(ranked) != 1 {
		t.Fatalf("expected one merged candidate, got %d", len(ranked))
	}
	got := ranked[0]
	if got.Candidate.Title != "lexical title" || got.Candidate.SourceID != "lex" || got.Candidate.CreatedByName != "Grace Hopper" {
		t.Fatalf("backing row = %+v, want the lexical row", got.Candidate)
	}
	if !reflect.DeepEqual(got.Candidate.Attributes, map[string]any{db.AttrDepth: 1}) {
		t.Fatalf("attributes = %v, want the lexical row's", got.Candidate.Attributes)
	}
	// Both channels contributed their normalised score to the same chunk.
	if got.Lexical != 1 || got.Vector != 1 || got.Fused != 1 {
		t.Fatalf("scores = lex %v vec %v fused %v, want 1, 1 and 1", got.Lexical, got.Vector, got.Fused)
	}
}

// TestRankTieBreaksOnChunkID checks the documented tie-break: equal fused scores are
// ordered by chunk id, and the comparison is exact because the scores are equal.
func TestRankTieBreaksOnChunkID(t *testing.T) {
	ranked := Rank(Config{Mode: "lexical"}, []db.Candidate{
		{ChunkID: "c-b", LexicalScoreRaw: 5},
		{ChunkID: "c-a", LexicalScoreRaw: 5},
		{ChunkID: "c-c", LexicalScoreRaw: 5},
	}, nil)

	want := []string{"c-a", "c-b", "c-c"}
	if got := chunkIDs(ranked); !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	for _, candidate := range ranked {
		// Equal positive scores all normalise to one, which is what makes the tie.
		if candidate.Lexical != 1 || candidate.Fused != 1 {
			t.Fatalf("scores = %+v, want lexical 1 and fused 1", candidate)
		}
	}
}

func TestRankReturnsNothingWhenNoChannelHasSignal(t *testing.T) {
	if ranked := Rank(Config{Mode: "hybrid", Fusion: "weighted", Alpha: 0.5}, nil, nil); len(ranked) != 0 {
		t.Fatalf("empty channels ranked %d candidates", len(ranked))
	}

	ranked := Rank(Config{Mode: "hybrid", Fusion: "weighted", Alpha: 0.5},
		[]db.Candidate{{ChunkID: "c-lex", LexicalScoreRaw: 0}},
		[]db.Candidate{{ChunkID: "c-vec", VectorScoreRaw: -0.5}},
	)
	if len(ranked) != 0 {
		t.Fatalf("channels without signal ranked %v", chunkIDs(ranked))
	}
}

// wantScore is one expected ranked candidate: the chunk id and the score components the
// caller receives for it.
type wantScore struct {
	chunkID string
	lexical float64
	vector  float64
	fused   float64
	fusion  string
}

// TestRankScoreComponents walks the scoring paths over explicit synthetic candidates and
// checks the whole order and every reported component, so a change to normalisation,
// fusion or the tie-break shows up here without a database or a provider.
func TestRankScoreComponents(t *testing.T) {
	lexical := []db.Candidate{
		{ChunkID: "a", LexicalScoreRaw: 10},
		{ChunkID: "b", LexicalScoreRaw: 5},
	}
	hybridLexical := []db.Candidate{
		{ChunkID: "a", LexicalScoreRaw: 8},
		{ChunkID: "b", LexicalScoreRaw: 4},
	}
	hybridVector := []db.Candidate{
		{ChunkID: "b", VectorScoreRaw: 0.5},
		{ChunkID: "c", VectorScoreRaw: 0.25},
	}
	rrfLexical := []db.Candidate{
		{ChunkID: "a", LexicalScoreRaw: 10},
		{ChunkID: "b", LexicalScoreRaw: 5},
	}
	rrfVector := []db.Candidate{
		{ChunkID: "b", VectorScoreRaw: 0.9},
		{ChunkID: "c", VectorScoreRaw: 0.4},
	}

	cases := []struct {
		name    string
		cfg     Config
		lexical []db.Candidate
		vector  []db.Candidate
		want    []wantScore
	}{
		{
			name:    "lexical mode reports the normalised lexical score",
			cfg:     Config{Mode: "lexical"},
			lexical: lexical,
			want: []wantScore{
				{"a", 1, 0, 1, "lexical"},
				{"b", 0, 0, 0, "lexical"},
			},
		},
		{
			name:   "vector mode reports the normalised vector score",
			cfg:    Config{Mode: "vector"},
			vector: []db.Candidate{{ChunkID: "x", VectorScoreRaw: 0.9}, {ChunkID: "y", VectorScoreRaw: 0.5}, {ChunkID: "z", VectorScoreRaw: 0.1}},
			want: []wantScore{
				{"x", 0, 1, 1, "vector"},
				{"y", 0, 0.5, 0.5, "vector"},
				{"z", 0, 0, 0, "vector"},
			},
		},
		{
			name:    "weighted hybrid combines the two normalised scores at alpha 0.70",
			cfg:     Config{Mode: "hybrid", Fusion: "weighted", Alpha: 0.70},
			lexical: hybridLexical,
			vector:  hybridVector,
			want: []wantScore{
				{"a", 1, 0, 0.7, "weighted"},
				{"b", 0, 1, 0.3, "weighted"},
				{"c", 0, 0, 0, "weighted"},
			},
		},
		{
			name:    "weighted hybrid at alpha zero keeps the vector channel only",
			cfg:     Config{Mode: "hybrid", Fusion: "weighted", Alpha: 0},
			lexical: hybridLexical,
			vector:  hybridVector,
			want: []wantScore{
				{"b", 0, 1, 1, "weighted"},
				{"a", 1, 0, 0, "weighted"},
				{"c", 0, 0, 0, "weighted"},
			},
		},
		{
			name:    "weighted hybrid at alpha one keeps the lexical channel only",
			cfg:     Config{Mode: "hybrid", Fusion: "weighted", Alpha: 1},
			lexical: hybridLexical,
			vector:  hybridVector,
			want: []wantScore{
				{"a", 1, 0, 1, "weighted"},
				{"b", 0, 1, 0, "weighted"},
				{"c", 0, 0, 0, "weighted"},
			},
		},
		{
			name:    "rrf sums one over k plus the one-based rank of each channel",
			cfg:     Config{Mode: "hybrid", Fusion: "rrf", RRFK: 60},
			lexical: rrfLexical,
			vector:  rrfVector,
			want: []wantScore{
				{"b", 0, 1, 1.0/62 + 1.0/61, "rrf"},
				{"a", 1, 0, 1.0 / 61, "rrf"},
				{"c", 0, 0, 1.0 / 62, "rrf"},
			},
		},
		{
			name:    "a single positive score in a channel normalises to one",
			cfg:     Config{Mode: "lexical"},
			lexical: []db.Candidate{{ChunkID: "only", LexicalScoreRaw: 3}},
			want: []wantScore{
				{"only", 1, 0, 1, "lexical"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ranked := Rank(tc.cfg, tc.lexical, tc.vector)

			if len(ranked) != len(tc.want) {
				t.Fatalf("ranked %d candidates (%v), want %d", len(ranked), chunkIDs(ranked), len(tc.want))
			}
			for i, want := range tc.want {
				got := ranked[i]
				if got.Candidate.ChunkID != want.chunkID {
					t.Fatalf("rank %d = %s, want %s (order %v)", i+1, got.Candidate.ChunkID, want.chunkID, chunkIDs(ranked))
				}
				if got.Fusion != want.fusion {
					t.Fatalf("%s fusion = %q, want %q", want.chunkID, got.Fusion, want.fusion)
				}
				for name, pair := range map[string][2]float64{
					"lexical": {got.Lexical, want.lexical},
					"vector":  {got.Vector, want.vector},
					"fused":   {got.Fused, want.fused},
				} {
					if math.Abs(pair[0]-pair[1]) > 1e-12 {
						t.Fatalf("%s %s score = %v, want %v", want.chunkID, name, pair[0], pair[1])
					}
				}
			}
		})
	}
}

// TestRankRRFIgnoresRawScoreMagnitudes pins that rank fusion depends on the channel
// positions alone: the same ordering with wildly different raw scores fuses identically.
func TestRankRRFIgnoresRawScoreMagnitudes(t *testing.T) {
	cfg := Config{Mode: "hybrid", Fusion: "rrf", RRFK: 60}

	small := Rank(cfg,
		[]db.Candidate{{ChunkID: "a", LexicalScoreRaw: 10}, {ChunkID: "b", LexicalScoreRaw: 5}},
		[]db.Candidate{{ChunkID: "b", VectorScoreRaw: 0.9}, {ChunkID: "c", VectorScoreRaw: 0.4}},
	)
	large := Rank(cfg,
		[]db.Candidate{{ChunkID: "a", LexicalScoreRaw: 10000}, {ChunkID: "b", LexicalScoreRaw: 1}},
		[]db.Candidate{{ChunkID: "b", VectorScoreRaw: 0.9999}, {ChunkID: "c", VectorScoreRaw: 0.0001}},
	)

	if len(small) != len(large) {
		t.Fatalf("fused %d and %d candidates", len(small), len(large))
	}
	for i := range small {
		if small[i].Candidate.ChunkID != large[i].Candidate.ChunkID {
			t.Fatalf("rank %d = %s and %s, want the same order", i+1, small[i].Candidate.ChunkID, large[i].Candidate.ChunkID)
		}
		if small[i].Fused != large[i].Fused {
			t.Fatalf("%s fused = %v and %v, want the raw magnitudes to play no part", small[i].Candidate.ChunkID, small[i].Fused, large[i].Fused)
		}
	}
}

// TestRankWeightedHybridWeightsTheRawScoreBeforeNormalisation pins where the source weight
// goes in the weighted path: on the raw score, before normalisation, so a weight can lift
// a source past one that scored higher. Weighting the fused score instead would leave the
// order untouched, because both chunks normalise to the same value.
func TestRankWeightedHybridWeightsTheRawScoreBeforeNormalisation(t *testing.T) {
	ranked := Rank(Config{
		Mode:          "hybrid",
		Fusion:        "weighted",
		Alpha:         0.70,
		SourceWeights: map[string]float64{"weak": 4},
	},
		[]db.Candidate{
			{ChunkID: "a", SourceID: "strong", LexicalScoreRaw: 10},
			{ChunkID: "b", SourceID: "weak", LexicalScoreRaw: 4},
		},
		nil,
	)

	want := []string{"b", "a"}
	if got := chunkIDs(ranked); !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v: the weight scales the raw score, so the weighted source leads", got, want)
	}
	if ranked[0].Lexical != 1 || ranked[0].Fused != 0.7 {
		t.Fatalf("weighted chunk scores = %+v, want lexical 1 and fused 0.7", ranked[0])
	}
	if ranked[0].SourceWeight != 4 || ranked[1].SourceWeight != 0 {
		t.Fatalf("source weights = %v and %v, want 4 and an omitted weight", ranked[0].SourceWeight, ranked[1].SourceWeight)
	}

	// A weight of one is no weight at all, so it is not reported.
	unit := Rank(Config{
		Mode:          "lexical",
		SourceWeights: map[string]float64{"strong": 1},
	},
		[]db.Candidate{{ChunkID: "a", SourceID: "strong", LexicalScoreRaw: 10}}, nil)
	if len(unit) != 1 || unit[0].SourceWeight != 0 {
		t.Fatalf("a unit weight was reported: %+v", unit)
	}
}

// TestRankRRFWeightsAfterPriorsAndScalesTheBoost pins the order of the RRF path: base
// fusion, then priors, then the source multiplier, which also scales the recorded metadata
// boost. The normalised channel scores never change in this path, because RRF reads ranks
// and not raw scores.
func TestRankRRFWeightsAfterPriorsAndScalesTheBoost(t *testing.T) {
	now := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	seed := map[string]any{db.AttrIsSeed: true}
	ranked := Rank(Config{
		Mode:          "hybrid",
		Fusion:        "rrf",
		RRFK:          60,
		SourceWeights: map[string]float64{"weak": 2},
		Priors:        PriorConfig{Priors: []Prior{PriorSeed}, Strength: 0.2, Now: now},
	},
		[]db.Candidate{
			{ChunkID: "a", SourceID: "weak", SourceType: "confluence2md", LexicalScoreRaw: 10, Attributes: seed},
			{ChunkID: "b", SourceID: "strong", SourceType: "confluence2md", LexicalScoreRaw: 5},
		},
		[]db.Candidate{
			{ChunkID: "a", SourceID: "weak", SourceType: "confluence2md", VectorScoreRaw: 0.9, Attributes: seed},
			{ChunkID: "b", SourceID: "strong", SourceType: "confluence2md", VectorScoreRaw: 0.5},
			{ChunkID: "c", SourceID: "strong", SourceType: "confluence2md", VectorScoreRaw: 0.3},
		},
	)

	want := []string{"a", "b", "c"}
	if got := chunkIDs(ranked); !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}

	// a: 1/61 + 1/61, boosted by the seed prior (mean 1, strength 0.2) and then doubled.
	baseA := 1.0/61 + 1.0/61
	boostA := baseA * 0.2
	a := ranked[0]
	assertClose(t, "a fused", a.Fused, (baseA+boostA)*2)
	assertClose(t, "a metadata boost", a.MetadataBoost, boostA*2)
	if a.SourceWeight != 2 {
		t.Fatalf("a source weight = %v, want 2", a.SourceWeight)
	}
	// The channel scores stay the normalised ones, untouched by the weight.
	assertClose(t, "a lexical", a.Lexical, 1)
	assertClose(t, "a vector", a.Vector, 1)

	// b: 1/62 + 1/62, no seed signal so no boost, and no weight to apply.
	b := ranked[1]
	assertClose(t, "b fused", b.Fused, 1.0/62+1.0/62)
	if b.MetadataBoost != 0 {
		t.Fatalf("b metadata boost = %v, want none", b.MetadataBoost)
	}
	assertClose(t, "b vector", b.Vector, (0.5-0.3)/(0.9-0.3))
	if b.SourceWeight != 0 {
		t.Fatalf("b source weight = %v, want none", b.SourceWeight)
	}

	// c: 1/63 from the vector channel alone.
	assertClose(t, "c fused", ranked[2].Fused, 1.0/63)
}

// TestRankRRFUsesTheFirstPositionForARepeatedChunkID pins the duplicate semantics: the
// channel rank of a repeated chunk is its first position, while the normalised score map
// is keyed by chunk id and so carries the last value the channel listed.
func TestRankRRFUsesTheFirstPositionForARepeatedChunkID(t *testing.T) {
	ranked := Rank(Config{Mode: "hybrid", Fusion: "rrf", RRFK: 60}, []db.Candidate{
		{ChunkID: "a", LexicalScoreRaw: 10},
		{ChunkID: "a", LexicalScoreRaw: 8},
		{ChunkID: "b", LexicalScoreRaw: 4},
	}, nil)

	want := []string{"a", "b"}
	if got := chunkIDs(ranked); !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v: a is ranked at its first position", got, want)
	}
	assertClose(t, "a fused", ranked[0].Fused, 1.0/61)
	assertClose(t, "a lexical", ranked[0].Lexical, (8.0-4.0)/(10.0-4.0))
	assertClose(t, "b fused", ranked[1].Fused, 1.0/63)
}

// TestRankDoesNotMutateItsInputs pins the ownership contract: the caller's slices, their
// backing rows and their metadata are unchanged by ranking, including on the path that
// scales raw scores by a source weight. The weighted raw score lives on the copy the
// ranking keeps, never on the caller's row.
func TestRankDoesNotMutateItsInputs(t *testing.T) {
	lexical := []db.Candidate{{
		ChunkID: "a", SourceID: "weak", LexicalScoreRaw: 4, Attributes: map[string]any{db.AttrDepth: 2, db.AttrIsSeed: true},
	}}
	vector := []db.Candidate{{
		ChunkID: "b", SourceID: "weak", VectorScoreRaw: 0.75, Attributes: map[string]any{db.AttrDepth: 3},
	}}
	weights := map[string]float64{"weak": 3}
	priors := PriorConfig{Priors: []Prior{PriorDepth}, Strength: 0.2, Now: time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)}

	lexicalBefore := []db.Candidate{{
		ChunkID: "a", SourceID: "weak", LexicalScoreRaw: 4, Attributes: map[string]any{db.AttrDepth: 2, db.AttrIsSeed: true},
	}}
	vectorBefore := []db.Candidate{{
		ChunkID: "b", SourceID: "weak", VectorScoreRaw: 0.75, Attributes: map[string]any{db.AttrDepth: 3},
	}}

	ranked := Rank(Config{Mode: "hybrid", Fusion: "weighted", Alpha: 0.5, SourceWeights: weights, Priors: priors}, lexical, vector)

	if !reflect.DeepEqual(lexical, lexicalBefore) {
		t.Fatalf("the lexical input changed:\n%+v\n%+v", lexical, lexicalBefore)
	}
	if !reflect.DeepEqual(vector, vectorBefore) {
		t.Fatalf("the vector input changed:\n%+v\n%+v", vector, vectorBefore)
	}
	if !reflect.DeepEqual(weights, map[string]float64{"weak": 3}) {
		t.Fatalf("the weights map changed: %v", weights)
	}
	if len(ranked) != 2 {
		t.Fatalf("ranked %d candidates, want 2", len(ranked))
	}

	wantBacking := map[string]db.Candidate{
		"a": {ChunkID: "a", SourceID: "weak", LexicalScoreRaw: 12, Attributes: map[string]any{db.AttrDepth: 2, db.AttrIsSeed: true}},
		"b": {ChunkID: "b", SourceID: "weak", VectorScoreRaw: 2.25, Attributes: map[string]any{db.AttrDepth: 3}},
	}
	for _, candidate := range ranked {
		want, ok := wantBacking[candidate.Candidate.ChunkID]
		if !ok {
			t.Fatalf("ranked an unexpected chunk %s", candidate.Candidate.ChunkID)
		}
		if !reflect.DeepEqual(candidate.Candidate, want) {
			t.Fatalf("ranked backing row for %s changed:\n%+v\n%+v", candidate.Candidate.ChunkID, candidate.Candidate, want)
		}
	}
}

// assertClose compares a computed score with a tolerance: prior summation walks a map, so
// a computed value can differ in the last bits, while a documented tie stays exact and is
// asserted with == instead.
func assertClose(t *testing.T, name string, got, want float64) {
	t.Helper()

	if math.Abs(got-want) > 1e-12 {
		t.Fatalf("%s = %v, want %v", name, got, want)
	}
}
