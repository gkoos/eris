package service

import (
	"context"

	"github.com/gkoos/eris/pkg/indexerapi"
)

type StatsResponse = indexerapi.StatsResponse

func Stats(ctx context.Context, dbPath string) (*StatsResponse, error) {
	return indexerapi.Stats(ctx, dbPath)
}

type SourceStateResponse = indexerapi.SourceStateResponse

// SourceState reads the latest committed result of one source from the index.
func SourceState(ctx context.Context, dbPath, sourceID string) (*SourceStateResponse, error) {
	return indexerapi.SourceStateOf(ctx, dbPath, sourceID)
}
