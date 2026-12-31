package service

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/indexer"
)

func TestJiraIsolatedFailureRemovesItsCopyAndRecoversAtTheSameRevision(t *testing.T) {
	issue := jiraIssue("1", "ENG-1", "Fix login")
	issue.comments = []fakeJiraComment{{id: "c1", author: "Alice", created: "2026-12-16T09:00:00.000+0000", text: adfDoc("A comment.")}}
	site := newFakeJiraSite(t, issue)
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := jiraSources(site)

	if _, err := indexPathJiraSource(t, site, dbPath, sources, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}
	if !documentExists(t, dbPath, "eng/1") {
		t.Fatal("the issue must be indexed first")
	}

	// The comment listing fails for this issue alone: its earlier copy is removed and the
	// source records the failure so the next run retries it.
	site.setCommentStatus("1", http.StatusNotFound)
	failed, err := indexPathJiraSource(t, site, dbPath, sources, nil)
	if err != nil {
		t.Fatalf("second index: %v", err)
	}
	if failed.Sources[0].FailedFiles != 1 || failed.Sources[0].Outcome != db.OutcomeSuccessWithWarnings {
		t.Fatalf("result = %+v, want one failed item and a warning", failed.Sources[0])
	}
	if documentExists(t, dbPath, "eng/1") {
		t.Fatal("the failed issue's earlier copy must be removed")
	}
	if state := sourceStateOf(t, dbPath, "eng"); !state.HasFailures {
		t.Fatalf("state = %+v, want the retry flag set", state)
	}

	// The comment endpoint answers again at the very same revision: the issue comes back.
	site.setCommentStatus("1", 0)
	recovered, err := indexPathJiraSource(t, site, dbPath, sources, nil)
	if err != nil {
		t.Fatalf("third index: %v", err)
	}
	if recovered.Inserted != 1 || !documentExists(t, dbPath, "eng/1") {
		t.Fatalf("recovered index = inserted %d, want the issue indexed again", recovered.Inserted)
	}
	if state := sourceStateOf(t, dbPath, "eng"); state.HasFailures {
		t.Fatalf("state = %+v, want the retry flag cleared", state)
	}
}

func TestJiraSearchWithoutAnIssuesArrayFailsAndKeepsTheIndex(t *testing.T) {
	site := newFakeJiraSite(t, jiraIssue("1", "ENG-1", "Fix login"))
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := jiraSources(site)

	first, err := indexPathJiraSource(t, site, dbPath, sources, nil)
	if err != nil {
		t.Fatalf("first index: %v", err)
	}
	if !documentExists(t, dbPath, "eng/1") {
		t.Fatal("the issue must be indexed first")
	}

	// A successful-looking answer that carries no issues array is not an empty selection:
	// the sync must fail and leave the previously indexed issue alone.
	site.setSearchBody(`{"isLast": true}`)
	if _, err := indexPathJiraSource(t, site, dbPath, sources, nil); err == nil {
		t.Fatal("a search answer without an issues array must fail the run")
	}
	if !documentExists(t, dbPath, "eng/1") {
		t.Fatal("an incomplete search answer must not remove the indexed issue")
	}
	if state := sourceStateOf(t, dbPath, "eng"); state.CompletedAt != first.Sources[0].CompletedAt {
		t.Fatalf("state = %+v, want the earlier committed result kept", state)
	}

	// An explicitly empty selection is still a complete listing and does prune.
	site.setSearchBody(`{"issues": [], "isLast": true}`)
	cleared, err := indexPathJiraSource(t, site, dbPath, sources, nil)
	if err != nil {
		t.Fatalf("empty listing: %v", err)
	}
	if cleared.Deleted != 1 || documentExists(t, dbPath, "eng/1") {
		t.Fatalf("empty listing = deleted %d, want the issue removed once the listing is complete", cleared.Deleted)
	}
}

func TestJiraFailedListingPrunesNothing(t *testing.T) {
	site := newFakeJiraSite(t, jiraIssue("1", "ENG-1", "Fix login"))
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := jiraSources(site)

	first, err := indexPathJiraSource(t, site, dbPath, sources, nil)
	if err != nil {
		t.Fatalf("first index: %v", err)
	}

	site.setSearchStatus(http.StatusInternalServerError)
	if _, err := indexPathJiraSource(t, site, dbPath, sources, nil); err == nil {
		t.Fatal("a failed listing must fail the run")
	}
	if !documentExists(t, dbPath, "eng/1") {
		t.Fatal("a failed listing must not remove anything")
	}
	if state := sourceStateOf(t, dbPath, "eng"); state.CompletedAt != first.Sources[0].CompletedAt {
		t.Fatalf("state = %+v, want the earlier committed result kept", state)
	}
}

func TestJiraEmptyListingClearsOnlyTheJiraSource(t *testing.T) {
	site := newFakeJiraSite(t, jiraIssue("1", "ENG-1", "Fix login"))
	notes := writeNotesFolder(t, map[string]string{"note.md": "# Note\n\nnotefile body text"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := append(jiraSources(site), indexer.Source{ID: "notes", Type: indexer.TypeFolder, Folder: notes})

	if _, err := indexPathJiraSource(t, site, dbPath, sources, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}
	if !documentExists(t, dbPath, "eng/1") || !documentExists(t, dbPath, "notes/note.md") {
		t.Fatal("both sources must be indexed first")
	}

	// The query now selects nothing: the Jira documents go, the other source stays.
	site.setIssues()
	cleared, err := indexPathJiraSource(t, site, dbPath, sources, nil)
	if err != nil {
		t.Fatalf("second index: %v", err)
	}
	if cleared.Deleted != 1 || documentExists(t, dbPath, "eng/1") {
		t.Fatalf("second index = deleted %d, want the jira document removed", cleared.Deleted)
	}
	if !documentExists(t, dbPath, "notes/note.md") {
		t.Fatal("an empty jira listing must not touch another source")
	}
	if state := sourceStateOf(t, dbPath, "eng"); state.Outcome != db.OutcomeSuccess {
		t.Fatalf("state = %+v, want the empty check recorded as a success", state)
	}
}

func TestJiraProgressReportsEachIssueOnce(t *testing.T) {
	issue := jiraIssue("1", "ENG-1", "Fix login")
	issue.comments = []fakeJiraComment{
		{id: "c1", author: "Alice", created: "2026-12-16T09:00:00.000+0000", text: adfDoc("First comment.")},
		{id: "c2", author: "Bob", created: "2026-12-17T09:00:00.000+0000", text: adfDoc("Second comment.")},
	}
	site := newFakeJiraSite(t, issue)
	dbPath := filepath.Join(t.TempDir(), "index.db")

	var events []ProgressEvent
	if _, err := indexPathJiraSource(t, site, dbPath, jiraSources(site), func(event ProgressEvent) {
		events = append(events, event)
	}); err != nil {
		t.Fatalf("index: %v", err)
	}

	crawlEvents := 0
	for _, event := range events {
		if event.Event != "crawl" {
			continue
		}
		crawlEvents++
		if event.Kind != "page" || event.SourceID != "eng" || event.DocumentID != "eng/1" || event.Status != "fetched" {
			t.Fatalf("crawl event = %+v, want one page fetch of eng/1", event)
		}
	}
	if crawlEvents != 1 {
		t.Fatalf("crawl events = %d, want one per issue, not one per comment", crawlEvents)
	}
}
