package db

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
)

func stateOf(id, runID, indexedAt string, crawl *SourceCrawl) SourceState {
	return SourceState{
		SourceID: id, Type: "confluence2md", RunID: runID, AttemptID: "attempt-" + id,
		IndexedAt: indexedAt, CompletedAt: indexedAt, Outcome: OutcomeSuccess, Crawl: crawl,
	}
}

func TestSourceStateRoundTripsWithoutAnyDocument(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	want := SourceState{
		SourceID: "repo", Type: "github", RunID: "run-1", AttemptID: "attempt-7",
		IndexedAt: "2026-05-01T10:00:00Z", CompletedAt: "2026-05-01T10:00:05Z",
		Outcome: OutcomeSuccessWithWarnings, Warnings: []string{"2 items could not be read"},
		CommitSHA: "9fceb02d0ae598e95dc970b74767f19372d61af8", HasFailures: true,
	}
	if err := RecordSourceState(ctx, database, want); err != nil {
		t.Fatalf("record: %v", err)
	}

	got, err := GetSourceState(ctx, database, "repo")
	if err != nil || got == nil {
		t.Fatalf("get = %+v, %v", got, err)
	}
	if !reflect.DeepEqual(*got, want) {
		t.Fatalf("state = %+v, want %+v", *got, want)
	}

	missing, err := GetSourceState(ctx, database, "other")
	if err != nil || missing != nil {
		t.Fatalf("unknown source = %+v, %v, want nil", missing, err)
	}
}

func TestSourceStateIsReplacedByTheNextCommittedResult(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	first := stateOf("a", "run-1", "2026-05-01T10:00:00Z", nil)
	second := stateOf("a", "run-2", "2026-05-02T10:00:00Z", nil)
	second.AttemptID = "attempt-2"
	for _, state := range []SourceState{first, second} {
		if err := RecordSourceState(ctx, database, state); err != nil {
			t.Fatalf("record: %v", err)
		}
	}

	got, err := GetSourceState(ctx, database, "a")
	if err != nil || got.AttemptID != "attempt-2" || got.RunID != "run-2" {
		t.Fatalf("state = %+v, %v, want the second attempt", got, err)
	}
	if states, _ := ListSourceStates(ctx, database); len(states) != 1 {
		t.Fatalf("states = %d, want one row per source", len(states))
	}
}

func TestSourceStateIsRolledBackWithItsTransaction(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	failure := errors.New("publish failed")
	err := InTransaction(ctx, database, func(tx *sql.Tx) error {
		if err := RecordSourceState(ctx, tx, stateOf("a", "run-1", "2026-05-01T10:00:00Z", nil)); err != nil {
			return err
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatalf("err = %v, want the publish failure", err)
	}

	if got, _ := GetSourceState(ctx, database, "a"); got != nil {
		t.Fatalf("state = %+v, want none after a rolled-back publish", got)
	}
}

func TestRemoveSourceDocumentsClearsStateOfASourceWithNoDocuments(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	for _, id := range []string{"empty", "kept"} {
		if err := RecordSourceState(ctx, database, stateOf(id, "run-1", "2026-05-01T10:00:00Z", nil)); err != nil {
			t.Fatalf("record: %v", err)
		}
	}

	removal, err := RemoveSourceDocuments(ctx, database, "empty")
	if err != nil || removal.Deleted != 0 {
		t.Fatalf("removal = %+v, %v, want success with nothing deleted", removal, err)
	}
	if got, _ := GetSourceState(ctx, database, "empty"); got != nil {
		t.Fatalf("state = %+v, want it removed with the source", got)
	}
	if got, _ := GetSourceState(ctx, database, "kept"); got == nil {
		t.Fatal("removing one source must keep the others' state")
	}

	if _, err := RemoveSourceDocuments(ctx, database, "empty"); !errors.Is(err, ErrSourceNotFound) {
		t.Fatalf("second removal err = %v, want ErrSourceNotFound", err)
	}
}

func TestDeleteSourceStatesNotInKeepsOnlyTheListedSources(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	for _, id := range []string{"a", "b", "c"} {
		if err := RecordSourceState(ctx, database, stateOf(id, "run-1", "2026-05-01T10:00:00Z", nil)); err != nil {
			t.Fatalf("record: %v", err)
		}
	}
	if err := DeleteSourceStatesNotIn(ctx, database, []string{"b"}); err != nil {
		t.Fatalf("delete: %v", err)
	}

	types, err := SourceTypes(ctx, database)
	if err != nil || len(types) != 1 || types["b"] != "confluence2md" {
		t.Fatalf("types = %v, %v, want only b", types, err)
	}
}

func TestBlobSHARoundTripsThroughTheDocumentRow(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	doc, chunks := documentWithSections("repo/README.md", "repo", "hello")
	doc.SourceType = "github"
	doc.Revision = "b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0"
	if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, ""); err != nil {
		t.Fatalf("insert: %v", err)
	}

	var got string
	if err := database.QueryRowContext(ctx, `SELECT revision FROM documents WHERE id = ?`, doc.ID).Scan(&got); err != nil || got != doc.Revision {
		t.Fatalf("revision = %q, %v, want %q", got, err, doc.Revision)
	}

	doc.Revision = "0123456789abcdef0123456789abcdef01234567"
	doc.Content, doc.ContentHash = "changed", "h-changed"
	doc.Sections = []SectionRecord{{Text: "changed"}}
	chunks = []ChunkRecord{{ID: chunks[0].ID, ChunkIndex: 0, Text: "changed", ChunkHash: "c-changed"}}
	if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, ""); err != nil {
		t.Fatalf("update: %v", err)
	}
	if err := database.QueryRowContext(ctx, `SELECT revision FROM documents WHERE id = ?`, doc.ID).Scan(&got); err != nil || got != doc.Revision {
		t.Fatalf("blob sha after update = %q, %v, want %q", got, err, doc.Revision)
	}
}

func TestUnchangedTextStillRecordsANewBlobSHAAndClearsPartial(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	doc, chunks := documentWithSections("repo/README.md", "repo", "hello")
	doc.Revision, doc.Partial = "aaaa", true
	if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, ""); err != nil {
		t.Fatalf("insert: %v", err)
	}

	doc.Revision, doc.Partial = "bbbb", false
	status, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, "")
	if err != nil || status != "metadata" {
		t.Fatalf("status = %q, %v, want a metadata update", status, err)
	}

	var sha string
	var partial bool
	if err := database.QueryRowContext(ctx, `SELECT revision, partial FROM documents WHERE id = ?`, doc.ID).Scan(&sha, &partial); err != nil || sha != "bbbb" || partial {
		t.Fatalf("revision = %q, partial = %v, %v, want bbbb and cleared", sha, partial, err)
	}
}

func TestLatestCorpusSnapshotIsNilWithoutACrawlSource(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	if err := RecordSourceState(ctx, database, stateOf("notes", "run-1", "2026-05-01T10:00:00Z", nil)); err != nil {
		t.Fatalf("record: %v", err)
	}

	snapshot, err := LatestCorpusSnapshot(ctx, database)
	if err != nil || snapshot != nil {
		t.Fatalf("snapshot = %+v, %v, want nil: a folder has no crawl", snapshot, err)
	}
}

func TestLatestCorpusSnapshotCombinesCrawlsConservatively(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	for _, state := range []SourceState{
		stateOf("one", "run-1", "2026-01-03T00:00:00Z", &SourceCrawl{
			StartedAt: "2026-01-01T10:00:00Z", CompletedAt: "2026-01-01T10:05:00Z", SucceededAt: "2026-01-01T10:05:00Z", Mode: "full", SeedCount: 1,
		}),
		stateOf("two", "run-2", "2026-01-03T00:00:00Z", &SourceCrawl{
			StartedAt: "2026-01-02T08:00:00Z", CompletedAt: "2026-01-02T08:09:00Z", SucceededAt: "2026-01-02T08:09:00Z", Mode: "updates", SeedCount: 3,
		}),
	} {
		if err := RecordSourceState(ctx, database, state); err != nil {
			t.Fatalf("record: %v", err)
		}
	}
	for _, id := range []string{"one/1", "one/2", "two/1"} {
		doc, chunks := documentWithSections(id, id[:3], "text")
		if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, ""); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	got, err := LatestCorpusSnapshot(ctx, database)
	if err != nil || got == nil {
		t.Fatalf("snapshot = %+v, %v", got, err)
	}
	if got.CompletedAt != "2026-01-02T08:09:00Z" || got.SucceededAt != "2026-01-01T10:05:00Z" || got.StartedAt != "2026-01-02T08:00:00Z" {
		t.Fatalf("times = %+v, want the latest completion and start and the earliest success", got)
	}
	if got.Mode != "mixed" || got.SeedCount != 4 || got.PageCount != 3 {
		t.Fatalf("totals = %+v, want mixed, 4 seeds and the 3 documents the index holds", got)
	}
}

func TestLatestCorpusSnapshotClaimsNoSuccessWhenOneSourceReportedNone(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	for _, state := range []SourceState{
		stateOf("one", "run-1", "2026-02-01T00:00:00Z", &SourceCrawl{CompletedAt: "2026-01-01T10:05:00Z", SucceededAt: "2026-01-01T10:05:00Z"}),
		stateOf("two", "run-1", "2026-02-01T00:00:00Z", &SourceCrawl{CompletedAt: "2026-01-01T11:05:00Z"}),
	} {
		if err := RecordSourceState(ctx, database, state); err != nil {
			t.Fatalf("record: %v", err)
		}
	}

	got, err := LatestCorpusSnapshot(ctx, database)
	if err != nil || got.SucceededAt != "" {
		t.Fatalf("snapshot = %+v, %v, want no claimed success", got, err)
	}
}

func TestLatestCorpusSnapshotReportsTheStaleSourcesTimes(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	// "stale" was indexed at 10:00 from a crawl that finished at 10:30. "fresh" has the
	// later completion but was indexed after it, so it must not hide the stale one.
	for _, state := range []SourceState{
		stateOf("stale", "run-1", "2026-03-01T10:00:00Z", &SourceCrawl{CompletedAt: "2026-03-01T10:30:00Z"}),
		stateOf("fresh", "run-2", "2026-03-02T12:00:00Z", &SourceCrawl{CompletedAt: "2026-03-02T11:00:00Z"}),
	} {
		if err := RecordSourceState(ctx, database, state); err != nil {
			t.Fatalf("record: %v", err)
		}
	}

	got, err := LatestCorpusSnapshot(ctx, database)
	if err != nil || got.RunID != "run-1" || got.CompletedAt != "2026-03-01T10:30:00Z" || got.IndexedAt != "2026-03-01T10:00:00Z" {
		t.Fatalf("snapshot = %+v, %v, want the stale source's pair", got, err)
	}
}

func TestLatestCorpusSnapshotLetsAMalformedCompletionReachTheFreshnessCheck(t *testing.T) {
	for name, order := range map[string][]string{
		"malformed first": {"yesterday", "2026-01-01T10:00:00Z"},
		"malformed last":  {"2026-01-01T10:00:00Z", "yesterday"},
	} {
		t.Run(name, func(t *testing.T) {
			database := newTestDatabase(t)
			ctx := context.Background()

			for i, completed := range order {
				state := stateOf(string(rune('a'+i)), "run-1", "2026-02-01T00:00:00Z", &SourceCrawl{CompletedAt: completed})
				if err := RecordSourceState(ctx, database, state); err != nil {
					t.Fatalf("record: %v", err)
				}
			}

			got, err := LatestCorpusSnapshot(ctx, database)
			if err != nil || got.CompletedAt != "yesterday" {
				t.Fatalf("snapshot = %+v, %v, want the malformed value kept", got, err)
			}
		})
	}
}

func TestLatestCorpusSnapshotComparesTimesNotStrings(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	// "...:30Z" sorts after "...:30.5Z" as text but is the earlier time.
	for i, completed := range []string{"2026-01-01T10:00:30Z", "2026-01-01T10:00:30.5Z"} {
		state := stateOf(string(rune('a'+i)), "run-1", "2026-02-01T00:00:00Z", &SourceCrawl{CompletedAt: completed})
		if err := RecordSourceState(ctx, database, state); err != nil {
			t.Fatalf("record: %v", err)
		}
	}

	got, err := LatestCorpusSnapshot(ctx, database)
	if err != nil || got.CompletedAt != "2026-01-01T10:00:30.5Z" {
		t.Fatalf("snapshot = %+v, %v, want the later time", got, err)
	}
}
