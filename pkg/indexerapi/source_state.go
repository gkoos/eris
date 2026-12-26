package indexerapi

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gkoos/eris/internal/db"
)

// SourceState is the latest committed result of one source.
type SourceState = db.SourceState

// SourceStateResponse is the payload of stats --source --json.
type SourceStateResponse struct {
	SchemaVersion string       `json:"schemaVersion"`
	Command       string       `json:"command"`
	DBPath        string       `json:"dbPath"`
	Source        *SourceState `json:"source"`
}

// SourceStateOf reads the latest committed result of one source and nothing else. It does
// not compute statistics, metadata coverage or crawl freshness, touch the source's origin
// or require the source to hold any documents, so a caller can still learn whether an
// attempt committed when those cannot be produced.
func SourceStateOf(ctx context.Context, dbPath, sourceID string) (*SourceStateResponse, error) {
	dbPath = strings.TrimSpace(dbPath)
	if dbPath == "" {
		return nil, fmt.Errorf("source lookup requires a non-empty --db path")
	}
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return nil, fmt.Errorf("source lookup requires a source id")
	}

	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, fmt.Errorf("resolve db path %q: %w", dbPath, err)
	}

	// A lookup must not create what it reads: the lock and Open would both make files.
	if _, err := os.Stat(absPath); err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("index %s does not exist", dbPath)
		}
		return nil, fmt.Errorf("read index %s: %w", dbPath, err)
	}

	lock, err := db.AcquireLock(absPath, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Release() }()

	database, err := db.Open(absPath)
	if err != nil {
		return nil, db.WrapBusy(err)
	}
	defer func() { _ = database.Close() }()

	if err := db.Verify(ctx, database); err != nil {
		return nil, db.WrapBusy(err)
	}

	state, err := db.GetSourceState(ctx, database, sourceID)
	if err != nil {
		return nil, db.WrapBusy(err)
	}
	if state == nil {
		return nil, fmt.Errorf("the index holds no committed result for source %q", sourceID)
	}

	return &SourceStateResponse{SchemaVersion: OutputSchemaVersion, Command: "stats", DBPath: dbPath, Source: state}, nil
}
