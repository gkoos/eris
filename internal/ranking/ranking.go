// Package ranking scores and orders the candidates a retrieval produced. It is a pure
// in-memory step: the caller supplies the materialised candidates of both channels and
// the effective ranking settings, and gets back every surviving chunk in ranked order.
// Ranking never opens a database, calls an embedding provider, mutates its inputs or
// shapes a response, so the same code serves a query and a test.
package ranking

import (
	"sort"

	"github.com/gkoos/eris/internal/db"
)

// Built-in scoring defaults shared by the command line and the public API, so a default
// changes in one place. The retrieval defaults a query also needs, such as the mode and
// the candidate budget, stay with the query package.
const (
	DefaultFusion = "weighted"
	DefaultAlpha  = 0.70
	DefaultRRFK   = 60
)

// Config is the effective ranking configuration of one query. Resolving defaults and
// validating source weights happen at the query boundary, so Rank consumes the settings
// it is given and never second-guesses a zero value.
type Config struct {
	// Mode is the retrieval mode the request selected: hybrid, lexical or vector.
	Mode string
	// Fusion selects how the hybrid channels combine: weighted or rrf.
	Fusion string
	// Alpha is the lexical share of a weighted hybrid score; zero and one are both valid.
	Alpha float64
	// RRFK is the rank constant reciprocal rank fusion adds to each position.
	RRFK int
	// SourceWeights scales how much a source's relevance counts, keyed by source id.
	SourceWeights map[string]float64
	// Priors are the metadata ranking signals to apply after fusion.
	Priors PriorConfig
}

// RankedCandidate is one chunk with the scores the ranking gave it. Candidate is the
// backing row the chunk was read from, so a caller can shape a response without a second
// lookup, and every ranked candidate carries one.
type RankedCandidate struct {
	Candidate db.Candidate
	Lexical   float64
	Vector    float64
	Fused     float64
	// Fusion names the scoring path that produced Fused: lexical, vector, weighted or rrf.
	Fusion string
	// MetadataBoost is the adjustment the enabled priors applied, in the same units as
	// Fused. It is zero when no prior is enabled.
	MetadataBoost float64
	// SourceWeight is the multiplier the request set for the chunk's source. It is zero
	// when no weight applied, which includes a weight of one.
	SourceWeight float64
	// MetadataFactors holds the normalised value of every enabled prior for this chunk,
	// which makes the adjustment explainable. It is nil when no prior is enabled.
	MetadataFactors map[string]float64
}

// Rank scores the candidates of both retrieval channels and returns every surviving
// unique chunk in ranked order, best first. It is the whole ranked set, not a top-K list:
// truncation, grouping, paging and expansion are the caller's business.
//
// The two input lists keep the ordering and raw scores their channels produced, and are
// never modified. Equal fused scores are ordered by chunk id, so a run is reproducible
// from its inputs.
func Rank(cfg Config, lexical, vector []db.Candidate) []RankedCandidate {
	// A channel only speaks when it scored something: both BM25 (negated, so higher
	// is better) and cosine similarity treat zero as "no signal". Filtering here,
	// on the raw score, keeps the weakest real match, which min-max normalisation
	// maps to exactly zero and the previous version then dropped.
	lexical = withSignal(lexical, func(c db.Candidate) float64 { return c.LexicalScoreRaw })
	vector = withSignal(vector, func(c db.Candidate) float64 { return c.VectorScoreRaw })

	// Source weights scale the raw scores before they are normalised; rank fusion has no
	// raw scores, so it is weighted after fusion instead.
	if !usesRRF(cfg) {
		lexical = scaleRawScores(lexical, cfg.SourceWeights, func(c *db.Candidate, w float64) { c.LexicalScoreRaw *= w })
		vector = scaleRawScores(vector, cfg.SourceWeights, func(c *db.Candidate, w float64) { c.VectorScoreRaw *= w })
	}

	lexNorm := normalizeScores(lexical, func(c db.Candidate) float64 { return c.LexicalScoreRaw })
	vecNorm := normalizeScores(vector, func(c db.Candidate) float64 { return c.VectorScoreRaw })

	combined := map[string]*RankedCandidate{}
	// merge records the first backing row of a chunk and returns it for later sightings.
	// The lexical list is visited first, so a chunk both channels returned keeps the
	// lexical row's metadata.
	merge := func(c db.Candidate) *RankedCandidate {
		if existing, ok := combined[c.ChunkID]; ok {
			return existing
		}
		r := &RankedCandidate{Candidate: c}
		if weight, ok := cfg.SourceWeights[c.SourceID]; ok && weight != 1 {
			r.SourceWeight = weight
		}
		combined[c.ChunkID] = r
		return r
	}

	for _, c := range lexical {
		r := merge(c)
		r.Lexical = lexNorm[c.ChunkID]
	}
	for _, c := range vector {
		r := merge(c)
		r.Vector = vecNorm[c.ChunkID]
	}

	if cfg.Mode == "lexical" {
		for _, r := range combined {
			r.Fused = r.Lexical
			r.Fusion = "lexical"
		}
	} else if cfg.Mode == "vector" {
		for _, r := range combined {
			r.Fused = r.Vector
			r.Fusion = "vector"
		}
	} else if cfg.Fusion == "rrf" {
		rrf(cfg, lexical, vector, combined)
	} else {
		for _, r := range combined {
			r.Fused = cfg.Alpha*r.Lexical + (1-cfg.Alpha)*r.Vector
			r.Fusion = "weighted"
		}
	}

	// Priors run after fusion and before truncation, so they can reorder the
	// candidates that fusion produced but never invent relevance of their own.
	if cfg.Priors.Enabled() {
		applyPriors(cfg.Priors, combined)
	}
	if usesRRF(cfg) {
		weightRankedScores(cfg.SourceWeights, combined)
	}

	out := make([]RankedCandidate, 0, len(combined))
	for _, r := range combined {
		out = append(out, *r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Fused == out[j].Fused {
			return out[i].Candidate.ChunkID < out[j].Candidate.ChunkID
		}
		return out[i].Fused > out[j].Fused
	})

	return out
}

// rrf fuses the two channels by the rank each chunk holds in them. A chunk both channels
// returned sums the contribution of each, and the raw score magnitudes play no part, so a
// source weight is applied after priors in this path rather than to the raw score.
func rrf(cfg Config, lexical, vector []db.Candidate, combined map[string]*RankedCandidate) {
	ranksL := rankMap(lexical)
	ranksV := rankMap(vector)
	for chunkID, r := range combined {
		score := 0.0
		if rank, ok := ranksL[chunkID]; ok {
			score += 1.0 / float64(cfg.RRFK+rank)
		}
		if rank, ok := ranksV[chunkID]; ok {
			score += 1.0 / float64(cfg.RRFK+rank)
		}
		r.Fused = score
		r.Fusion = "rrf"
	}
}

// withSignal keeps the candidates a channel actually scored, dropping the rows it
// returned with no similarity at all.
func withSignal(candidates []db.Candidate, selector func(db.Candidate) float64) []db.Candidate {
	kept := make([]db.Candidate, 0, len(candidates))
	for _, c := range candidates {
		if selector(c) > 0 {
			kept = append(kept, c)
		}
	}

	return kept
}

// rankMap maps every chunk to its one-based position in a channel list. A chunk a channel
// listed twice keeps its first position, which is the rank the channel gave it.
func rankMap(candidates []db.Candidate) map[string]int {
	m := map[string]int{}
	for i, c := range candidates {
		if _, exists := m[c.ChunkID]; !exists {
			m[c.ChunkID] = i + 1
		}
	}
	return m
}

// normalizeScores maps one channel's raw scores onto [0,1], keyed by chunk id. The
// weakest match becomes exactly zero and the strongest one, so a channel holding a single
// score reports one and a channel whose candidates all scored zero reports nothing.
func normalizeScores(candidates []db.Candidate, selector func(db.Candidate) float64) map[string]float64 {
	out := map[string]float64{}
	if len(candidates) == 0 {
		return out
	}
	min := selector(candidates[0])
	max := min
	for _, c := range candidates {
		v := selector(c)
		if v < min {
			min = v
		}
		if v > max {
			max = v
		}
	}
	if max == min {
		for _, c := range candidates {
			if max <= 0 {
				// Every candidate scored zero, so this channel carries no signal.
				// Reporting 0 (rather than 1) keeps them out of the results
				// instead of ranking them all equally.
				out[c.ChunkID] = 0
				continue
			}
			out[c.ChunkID] = 1
		}
		return out
	}
	for _, c := range candidates {
		v := selector(c)
		out[c.ChunkID] = (v - min) / (max - min)
	}
	return out
}
