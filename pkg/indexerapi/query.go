package indexerapi

import (
	"context"
	"fmt"
	"strings"

	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/embedding"
	"github.com/gkoos/eris/internal/query"
)

// OutputSchemaVersion is the version of the JSON contract the query, stats, source state
// and MCP payloads share. It is "2" since the document contract normalized: documents carry
// externalId, containerKey and revision, common metadata under metadata and connector
// attributes under metadata.attributes, and the filter, facet and list vocabulary names
// containers rather than spaces.
const OutputSchemaVersion = "2"

// ErrBusy is returned (wrapped) when another process holds the index locked past
// the busy timeout; callers can test for it with errors.Is and retry.
var ErrBusy = db.ErrBusy

// ValidateAttributes refuses an attribute filter this build cannot evaluate, so a caller
// reports a bad filter before making a request. The query pipeline runs the same check
// again before any provider call.
func ValidateAttributes(attributes map[string]any) error {
	return db.ValidateAttributeFilter(attributes)
}

type QueryRequest = query.Request
type QueryResult = query.Result

type QueryResponse struct {
	Results []QueryResult
	Total   int
	// Facets holds the per-bucket document counts the request asked for. It is omitted
	// unless the request named dimensions, so the default payload stays unchanged.
	Facets query.Facets `json:"facets,omitempty"`
}

func Query(ctx context.Context, dbPath string, req QueryRequest) (*QueryResponse, error) {
	dbPath = strings.TrimSpace(dbPath)
	if dbPath == "" {
		return nil, fmt.Errorf("query requires a non-empty --db path")
	}

	// Configuration is validated before the database is opened, so a mistyped
	// provider is reported as a provider problem rather than as a problem with the
	// index. Lexical retrieval needs no provider at all, so provider configuration
	// is only resolved (and validated) for the modes that use vectors. Resolution
	// errors already name the provider and the setting to fix, so they are returned
	// unchanged.
	var provider embedding.Provider
	if req.Mode == "vector" || req.Mode == "hybrid" {
		resolution, err := embedding.Resolve(req.Embedding)
		if err != nil {
			return nil, err
		}
		provider = resolution.Provider
	}

	lock, err := db.AcquireLock(dbPath, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Release() }()

	database, err := db.Open(dbPath)
	if err != nil {
		return nil, db.WrapBusy(err)
	}
	defer func() { _ = database.Close() }()

	// Refuse a database written by another build instead of failing later with a
	// SQL error about a missing column.
	if err := db.Verify(ctx, database); err != nil {
		return nil, db.WrapBusy(err)
	}

	response, err := query.RunWithFacets(ctx, database, provider, req)
	if err != nil {
		return nil, db.WrapBusy(err)
	}

	return &QueryResponse{Results: response.Results, Total: response.Total, Facets: response.Facets}, nil
}
