package query

// Built-in retrieval defaults shared by the command line and the public API, so a
// default changes in one place. The scoring defaults, which are the fusion mode, the
// weighted alpha and the RRF constant, live with the ranking package.
const (
	DefaultMode       = "hybrid"
	DefaultTopK       = 10
	DefaultCandidateK = 50
)
