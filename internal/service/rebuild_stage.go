package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/indexer"
)

// RebuildInitResponse reports what initialising a staged rebuild did.
type RebuildInitResponse struct {
	DBPath string
	// Replaced is true when an earlier staged replacement was cleared first.
	Replaced bool
}

// RebuildPublishResponse reports what publishing a staged rebuild switched in.
type RebuildPublishResponse struct {
	DBPath string
	// Sources are the ids of the sources the replacement holds a committed result for.
	Sources []string
}

// RebuildDiscardResponse reports whether a staged replacement was there to remove.
type RebuildDiscardResponse struct {
	DBPath    string
	Discarded bool
}

// InitRebuild creates the replacement index a staged rebuild fills, beside the live
// index, and clears any earlier replacement. The live index is not touched. The
// replacement is then filled one source at a time with Index and a Staged request, and
// made live by PublishRebuild. A step that stops halfway leaves the replacement for
// --rebuild-discard or a fresh --rebuild-init to clear.
func InitRebuild(ctx context.Context, dbPath string) (*RebuildInitResponse, error) {
	dbPath = strings.TrimSpace(dbPath)
	if dbPath == "" {
		return nil, fmt.Errorf("rebuild-init requires a non-empty --db path")
	}

	lock, err := db.AcquireLock(dbPath, true)
	if err != nil {
		return nil, fmt.Errorf("index lock failed: %w", err)
	}
	defer func() { _ = lock.Release() }()

	workPath, err := db.StagedPath(dbPath)
	if err != nil {
		return nil, fmt.Errorf("resolve the replacement path: %w", err)
	}
	_, statErr := os.Stat(workPath)
	replaced := statErr == nil
	if err := db.RemoveDatabaseFiles(workPath); err != nil {
		return nil, fmt.Errorf("clear the earlier replacement: %w", err)
	}

	database, err := db.Open(workPath)
	if err != nil {
		return nil, fmt.Errorf("create the replacement: %w", db.WrapBusy(err))
	}
	if err := db.Migrate(ctx, database); err != nil {
		_ = database.Close()
		_ = db.RemoveDatabaseFiles(workPath)

		return nil, fmt.Errorf("prepare the replacement: %w", err)
	}
	if err := database.Close(); err != nil {
		_ = db.RemoveDatabaseFiles(workPath)

		return nil, fmt.Errorf("close the replacement: %w", err)
	}

	return &RebuildInitResponse{DBPath: dbPath, Replaced: replaced}, nil
}

// PublishRebuild validates the replacement a staged rebuild filled and switches it in,
// under the exclusive index lock. Every configured source must hold a committed result in
// the replacement, and its vectors must come from one embedding identity. A replacement
// that fails validation stays where it is and the live index is untouched; a successful
// publish leaves no replacement behind.
func PublishRebuild(ctx context.Context, dbPath string, sources []indexer.Source) (*RebuildPublishResponse, error) {
	dbPath = strings.TrimSpace(dbPath)
	if dbPath == "" {
		return nil, fmt.Errorf("rebuild-publish requires a non-empty --db path")
	}
	ids, err := rebuildSourceIDs(sources)
	if err != nil {
		return nil, err
	}

	lock, err := db.AcquireLock(dbPath, true)
	if err != nil {
		return nil, fmt.Errorf("index lock failed: %w", err)
	}
	defer func() { _ = lock.Release() }()

	workPath, exists, err := stagedRebuildPath(dbPath)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("no staged rebuild exists for %s; create one with: eris index --config <file> --rebuild-init", dbPath)
	}

	database, err := db.Open(workPath)
	if err != nil {
		return nil, fmt.Errorf("open the replacement: %w", db.WrapBusy(err))
	}
	closed := false
	defer func() {
		if !closed {
			_ = database.Close()
		}
	}()

	if err := db.Verify(ctx, database); err != nil {
		return nil, fmt.Errorf("the replacement cannot be published: %w", db.WrapBusy(err))
	}

	states, err := db.ListSourceStates(ctx, database)
	if err != nil {
		return nil, err
	}
	held := make(map[string]bool, len(states))
	for _, state := range states {
		held[state.SourceID] = true
	}
	var missing []string
	for _, id := range ids {
		if !held[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("the staged rebuild is incomplete: no result for source %s; fill it with: eris index --config <file> --only %s --staged", strings.Join(missing, ", "), missing[0])
	}

	// A source dropped from the configuration after it was staged must not come back
	// with the replacement.
	configured := make(map[string]bool, len(ids))
	for _, id := range ids {
		configured[id] = true
	}
	for _, state := range states {
		if configured[state.SourceID] {
			continue
		}
		if _, err := db.RemoveSourceDocuments(ctx, database, state.SourceID); err != nil {
			return nil, fmt.Errorf("remove the staged source %q: %w", state.SourceID, err)
		}
	}
	if err := db.DeleteSourceStatesNotIn(ctx, database, ids); err != nil {
		return nil, err
	}

	manifest, err := db.EmbeddingManifest(ctx, database)
	if err != nil {
		return nil, fmt.Errorf("read the replacement's embedding identity: %w", err)
	}
	if len(manifest.Names) > 1 {
		return nil, fmt.Errorf("the staged rebuild holds vectors from more than one embedding identity (%s); fill every source with the same embedding settings", strings.Join(manifest.Names, ", "))
	}

	if err := database.Close(); err != nil {
		return nil, fmt.Errorf("close the replacement: %w", err)
	}
	closed = true
	if err := db.ReplaceDatabase(dbPath, workPath); err != nil {
		return nil, fmt.Errorf("switch to the replacement: %w", err)
	}

	return &RebuildPublishResponse{DBPath: dbPath, Sources: ids}, nil
}

// DiscardRebuild deletes the replacement a staged rebuild filled, if one exists. The live
// index is not touched; an absent replacement is not an error.
func DiscardRebuild(ctx context.Context, dbPath string) (*RebuildDiscardResponse, error) {
	dbPath = strings.TrimSpace(dbPath)
	if dbPath == "" {
		return nil, fmt.Errorf("rebuild-discard requires a non-empty --db path")
	}

	lock, err := db.AcquireLock(dbPath, true)
	if err != nil {
		return nil, fmt.Errorf("index lock failed: %w", err)
	}
	defer func() { _ = lock.Release() }()

	workPath, exists, err := stagedRebuildPath(dbPath)
	if err != nil {
		return nil, err
	}
	if exists {
		if err := db.RemoveDatabaseFiles(workPath); err != nil {
			return nil, fmt.Errorf("remove the replacement: %w", err)
		}
	}

	return &RebuildDiscardResponse{DBPath: dbPath, Discarded: exists}, nil
}

// rebuildSourceIDs names the sources a staged rebuild publishes: one non-empty id each.
func rebuildSourceIDs(sources []indexer.Source) ([]string, error) {
	ids := make([]string, 0, len(sources))
	seen := make(map[string]bool, len(sources))
	for _, source := range sources {
		id := strings.TrimSpace(source.ID)
		if id == "" {
			return nil, fmt.Errorf("every source needs an id")
		}
		if seen[id] {
			return nil, fmt.Errorf("source id %q is used more than once", id)
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("rebuild-publish needs the sources the workspace is configured with; list them in the configuration file")
	}

	return ids, nil
}

// stagedRebuildPath reports where the replacement for dbPath lives and whether one is
// there.
func stagedRebuildPath(dbPath string) (string, bool, error) {
	workPath, err := db.StagedPath(dbPath)
	if err != nil {
		return "", false, fmt.Errorf("resolve the replacement path: %w", err)
	}
	_, err = os.Stat(workPath)
	switch {
	case err == nil:
		return workPath, true, nil
	case errors.Is(err, os.ErrNotExist):
		return workPath, false, nil
	default:
		return "", false, fmt.Errorf("read the replacement path: %w", err)
	}
}

// stagedRebuildExists reports whether an ordinary run must refuse because a replacement
// exists for the index at dbPath.
func stagedRebuildExists(dbPath string) bool {
	_, exists, err := stagedRebuildPath(dbPath)

	return err == nil && exists
}
