package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Outcomes a committed source result can have.
const (
	OutcomeSuccess             = "success"
	OutcomeSuccessWithWarnings = "success_with_warnings"
)

// SourceState is the latest committed result of one source. It is written in the same
// transaction as the changes it describes, so a failed or cancelled attempt leaves it
// untouched, and it exists even when the source holds no documents.
type SourceState struct {
	SourceID string `json:"sourceId"`
	Type     string `json:"type"`
	// RunID is the internal run that committed the result; AttemptID is the caller's id
	// for the attempt, which defaults to the run id.
	RunID     string `json:"runId"`
	AttemptID string `json:"attemptId"`
	// IndexedAt is when the committing run started; CompletedAt is when it committed.
	IndexedAt   string   `json:"indexedAt"`
	CompletedAt string   `json:"completedAt"`
	Outcome     string   `json:"outcome"`
	Warnings    []string `json:"warnings"`
	// CommitSHA is the commit a github source was read at. HasFailures records that the
	// last committed result left isolated item failures behind.
	CommitSHA   string `json:"commitSha,omitempty"`
	HasFailures bool   `json:"hasFailures"`
	// Crawl is set for a source that reports crawl times.
	Crawl *SourceCrawl `json:"crawl,omitempty"`
}

// SourceCrawl is the crawl a source was last indexed from.
type SourceCrawl struct {
	StartedAt   string `json:"startedAt"`
	CompletedAt string `json:"completedAt"`
	SucceededAt string `json:"succeededAt"`
	Mode        string `json:"mode"`
	SeedCount   int    `json:"seedCount"`
}

const sourceStateColumns = `source_id, source_type, run_id, attempt_id, indexed_at, completed_at, outcome, warnings,
commit_sha, has_failures, has_crawl, crawl_started_at, crawl_completed_at, crawl_succeeded_at, crawl_mode, seed_count`

// RecordSourceState stores the committed result of one source, replacing the previous one.
func RecordSourceState(ctx context.Context, database Executor, state SourceState) error {
	if isNilHandle(database) {
		return fmt.Errorf("database is nil")
	}
	state.SourceID = strings.TrimSpace(state.SourceID)
	if state.SourceID == "" {
		return fmt.Errorf("source id is empty")
	}
	if state.Warnings == nil {
		state.Warnings = []string{}
	}
	warnings, err := json.Marshal(state.Warnings)
	if err != nil {
		return fmt.Errorf("encode source warnings: %w", err)
	}

	var crawl SourceCrawl
	if state.Crawl != nil {
		crawl = *state.Crawl
	}

	const q = `INSERT INTO source_state(` + sourceStateColumns + `)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(source_id) DO UPDATE SET source_type = excluded.source_type, run_id = excluded.run_id,
attempt_id = excluded.attempt_id, indexed_at = excluded.indexed_at, completed_at = excluded.completed_at,
outcome = excluded.outcome, warnings = excluded.warnings, commit_sha = excluded.commit_sha,
has_failures = excluded.has_failures, has_crawl = excluded.has_crawl, crawl_started_at = excluded.crawl_started_at,
crawl_completed_at = excluded.crawl_completed_at, crawl_succeeded_at = excluded.crawl_succeeded_at,
crawl_mode = excluded.crawl_mode, seed_count = excluded.seed_count`
	if _, err := database.ExecContext(ctx, q, state.SourceID, state.Type, state.RunID, state.AttemptID, state.IndexedAt,
		state.CompletedAt, state.Outcome, string(warnings), state.CommitSHA, state.HasFailures, state.Crawl != nil,
		crawl.StartedAt, crawl.CompletedAt, crawl.SucceededAt, crawl.Mode, crawl.SeedCount); err != nil {
		return fmt.Errorf("record source state: %w", err)
	}

	return nil
}

// GetSourceState reads the latest committed result of one source, or nil when the source
// has none. It reads the state alone, so it works without documents, statistics or
// access to the source's origin.
func GetSourceState(ctx context.Context, database Executor, sourceID string) (*SourceState, error) {
	if isNilHandle(database) {
		return nil, fmt.Errorf("database is nil")
	}

	row := database.QueryRowContext(ctx, `SELECT `+sourceStateColumns+` FROM source_state WHERE source_id = ?`, strings.TrimSpace(sourceID))
	state, err := scanSourceState(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query source state: %w", err)
	}

	return &state, nil
}

// ListSourceStates reads every source's committed result, ordered by source id.
func ListSourceStates(ctx context.Context, database Executor) ([]SourceState, error) {
	if isNilHandle(database) {
		return nil, fmt.Errorf("database is nil")
	}

	rows, err := database.QueryContext(ctx, `SELECT `+sourceStateColumns+` FROM source_state ORDER BY source_id`)
	if err != nil {
		return nil, fmt.Errorf("query source states: %w", err)
	}
	defer func() { _ = rows.Close() }()

	states := []SourceState{}
	for rows.Next() {
		state, err := scanSourceState(rows)
		if err != nil {
			return nil, fmt.Errorf("scan source state: %w", err)
		}
		states = append(states, state)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read source states: %w", err)
	}

	return states, nil
}

// SourceTypes maps each source id the index holds a committed type for to that type. It
// is how a refresh reuses the type a source already has instead of detecting one again.
func SourceTypes(ctx context.Context, database Executor) (map[string]string, error) {
	states, err := ListSourceStates(ctx, database)
	if err != nil {
		return nil, err
	}

	types := make(map[string]string, len(states))
	for _, state := range states {
		types[state.SourceID] = state.Type
	}

	return types, nil
}

func scanSourceState(row rowScanner) (SourceState, error) {
	var state SourceState
	var warnings string
	var hasCrawl bool
	var crawl SourceCrawl
	if err := row.Scan(&state.SourceID, &state.Type, &state.RunID, &state.AttemptID, &state.IndexedAt, &state.CompletedAt,
		&state.Outcome, &warnings, &state.CommitSHA, &state.HasFailures, &hasCrawl, &crawl.StartedAt,
		&crawl.CompletedAt, &crawl.SucceededAt, &crawl.Mode, &crawl.SeedCount); err != nil {
		return SourceState{}, err
	}
	if err := json.Unmarshal([]byte(warnings), &state.Warnings); err != nil {
		return SourceState{}, fmt.Errorf("decode source warnings: %w", err)
	}
	if state.Warnings == nil {
		state.Warnings = []string{}
	}
	if hasCrawl {
		state.Crawl = &crawl
	}

	return state, nil
}

// deleteSourceState removes one source's state and reports how many rows went.
func deleteSourceState(ctx context.Context, tx *sql.Tx, sourceID string) (int64, error) {
	res, err := tx.ExecContext(ctx, `DELETE FROM source_state WHERE source_id = ?`, sourceID)
	if err != nil {
		return 0, fmt.Errorf("delete source state: %w", err)
	}

	return res.RowsAffected()
}

// DeleteSourceStatesNotIn removes the state of every source not listed, for a full run
// whose source list replaces the index's.
func DeleteSourceStatesNotIn(ctx context.Context, database Executor, sourceIDs []string) error {
	keep := make(map[string]bool, len(sourceIDs))
	for _, id := range sourceIDs {
		keep[id] = true
	}

	return withTransaction(ctx, database, func(tx *sql.Tx) error {
		states, err := ListSourceStates(ctx, tx)
		if err != nil {
			return err
		}
		for _, state := range states {
			if keep[state.SourceID] {
				continue
			}
			if _, err := deleteSourceState(ctx, tx, state.SourceID); err != nil {
				return err
			}
		}

		return nil
	})
}

// LatestCorpusSnapshot combines the crawl of every source that reports one into the
// snapshot the freshness check reads, and returns nil when no source does.
//
// The combination keeps the check conservative. The index is stale when any source's
// crawl finished after the run that last indexed that source started, so the reported
// completion and indexing time are those of a stale source when there is one. A
// last-success time is only claimed when every crawl source reported one. The page count
// is what the index holds for those sources now.
func LatestCorpusSnapshot(ctx context.Context, database Executor) (*CorpusSnapshot, error) {
	handle, ok := database.(*sql.DB)
	if !ok {
		return latestCorpusSnapshot(ctx, database)
	}

	// The state list and the document counts must come from one committed state, or a
	// removal landing between them reports a crawl with no pages.
	var snapshot *CorpusSnapshot
	err := InReadSnapshot(ctx, handle, func(ex Executor) error {
		var err error
		snapshot, err = latestCorpusSnapshot(ctx, ex)
		return err
	})

	return snapshot, err
}

func latestCorpusSnapshot(ctx context.Context, database Executor) (*CorpusSnapshot, error) {
	states, err := ListSourceStates(ctx, database)
	if err != nil {
		return nil, err
	}

	var combined *CorpusSnapshot
	var startedAt, succeededAt string
	allSucceeded := true
	modes := map[string]bool{}
	for _, state := range states {
		if state.Crawl == nil {
			continue
		}
		var pages int
		if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM documents WHERE source_id = ?`, state.SourceID).Scan(&pages); err != nil {
			return nil, fmt.Errorf("count documents of source %q: %w", state.SourceID, err)
		}

		candidate := CorpusSnapshot{RunID: state.RunID, CompletedAt: state.Crawl.CompletedAt, IndexedAt: state.IndexedAt}
		if combined == nil {
			combined = &candidate
		} else if prefersPair(combined, &candidate) {
			combined.RunID, combined.CompletedAt, combined.IndexedAt = candidate.RunID, candidate.CompletedAt, candidate.IndexedAt
		}
		combined.SeedCount += state.Crawl.SeedCount
		combined.PageCount += pages

		startedAt = laterTimestamp(startedAt, state.Crawl.StartedAt)
		if strings.TrimSpace(state.Crawl.SucceededAt) == "" {
			allSucceeded = false
		} else {
			succeededAt = earlierTimestamp(succeededAt, state.Crawl.SucceededAt)
		}
		if mode := strings.TrimSpace(state.Crawl.Mode); mode != "" {
			modes[mode] = true
		}
	}
	if combined == nil {
		return nil, nil
	}

	combined.StartedAt = startedAt
	if allSucceeded {
		combined.SucceededAt = succeededAt
	}
	switch len(modes) {
	case 0:
	case 1:
		for mode := range modes {
			combined.Mode = mode
		}
	default:
		combined.Mode = "mixed"
	}

	return combined, nil
}

// prefersPair reports whether candidate should replace current as the reported
// completion and indexing time: a stale pair always wins over a fresh one, and between
// pairs of the same kind the later completion wins.
func prefersPair(current, candidate *CorpusSnapshot) bool {
	currentStale, candidateStale := staleSource(current), staleSource(candidate)
	if currentStale != candidateStale {
		return candidateStale
	}

	return laterTimestamp(current.CompletedAt, candidate.CompletedAt) != current.CompletedAt
}

// staleSource reports whether a pair of timestamps shows a crawl that finished after the
// run started. A pair that cannot be compared counts as stale, so a corrupt record
// reaches the freshness check, which rejects it, instead of being hidden by another source.
func staleSource(pair *CorpusSnapshot) bool {
	completed, indexed := strings.TrimSpace(pair.CompletedAt), strings.TrimSpace(pair.IndexedAt)
	if completed == "" || indexed == "" {
		return false
	}
	completedAt, errCompleted := time.Parse(time.RFC3339Nano, completed)
	indexedAt, errIndexed := time.Parse(time.RFC3339Nano, indexed)
	if errCompleted != nil || errIndexed != nil {
		return true
	}

	return completedAt.After(indexedAt)
}

// laterTimestamp and earlierTimestamp compare as times, because the crawler writes
// seconds and a run writes nanoseconds. A value that is not a timestamp wins over one
// that is, so a corrupt record from any source reaches the freshness check. The result
// does not depend on order.
func laterTimestamp(a, b string) string {
	return pickTimestamp(a, b, func(x, y time.Time) bool { return y.After(x) })
}

func earlierTimestamp(a, b string) string {
	return pickTimestamp(a, b, func(x, y time.Time) bool { return y.Before(x) })
}

func pickTimestamp(a, b string, preferB func(x, y time.Time) bool) string {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}

	ta, errA := time.Parse(time.RFC3339Nano, a)
	tb, errB := time.Parse(time.RFC3339Nano, b)
	switch {
	case errA != nil && errB != nil:
		return min(a, b)
	case errA != nil:
		return a
	case errB != nil:
		return b
	case preferB(ta, tb):
		return b
	default:
		return a
	}
}
