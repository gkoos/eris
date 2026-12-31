package service

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/embedding/embeddingtest"
	"github.com/gkoos/eris/internal/indexer"
)

func jiraIssue(id string, key string, summary string) fakeJiraIssue {
	return fakeJiraIssue{
		id: id, key: key, summary: summary, project: "ENG", issueType: "Bug",
		status: "Open", statusCategory: "new", priority: "High", creator: "Bob",
		created: "2026-12-01T08:00:00.000+0000", updated: "2026-12-15T10:00:00.000+0000",
		description: adfDoc("Issue " + key + " body text."),
	}
}

// indexPathJiraSource runs one index of a single Jira source against the fake site.
func indexPathJiraSource(t *testing.T, site *fakeJiraSite, dbPath string, sources []indexer.Source, progress func(ProgressEvent)) (*IndexResponse, error) {
	t.Helper()

	return Index(context.Background(), IndexRequest{
		Sources:  sources,
		DBPath:   dbPath,
		Provider: embeddingtest.New(8),
		Jira:     site.clients(t),
		Progress: progress,
	})
}

func jiraSources(site *fakeJiraSite) []indexer.Source {
	return []indexer.Source{{ID: "eng", Type: indexer.TypeJira, URL: site.URL(), JQL: "project = ENG"}}
}

// embeddingCount counts the stored vectors of one identity.
func embeddingCount(t *testing.T, dbPath string) int {
	t.Helper()

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = database.Close() }()

	var count int
	if err := database.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM embeddings`).Scan(&count); err != nil {
		t.Fatalf("count embeddings: %v", err)
	}

	return count
}

func TestJiraSourceIndexesUpdatesAndRemovesIssues(t *testing.T) {
	site := newFakeJiraSite(t, jiraIssue("1", "ENG-1", "Fix authentication timeout"), jiraIssue("2", "ENG-2", "Slow login"))
	site.setIssues(site.issues[0], fakeJiraIssue{
		id: "2", key: "ENG-2", summary: "Slow login", project: "ENG", issueType: "Bug",
		status: "Open", statusCategory: "new", creator: "Bob",
		created: "2026-12-01T08:00:00.000+0000", updated: "2026-12-15T10:00:00.000+0000",
		comments: []fakeJiraComment{{id: "c1", author: "Alice", created: "2026-12-16T09:00:00.000+0000", text: adfDoc("A comment about login.")}},
	})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := jiraSources(site)

	first, err := indexPathJiraSource(t, site, dbPath, sources, nil)
	if err != nil {
		t.Fatalf("first index: %v", err)
	}
	if first.PageCount != 2 || first.Inserted != 2 || first.Sources[0].Type != indexer.TypeJira || first.Sources[0].Outcome != db.OutcomeSuccess {
		t.Fatalf("first index = %+v, want both issues inserted as a jira source", first)
	}

	doc := readConfluenceDocument(t, dbPath, "eng/1")
	if doc.ExternalID != "1" || doc.ContainerKey != "ENG" || doc.SourceType != indexer.TypeJira || doc.Revision != "2026-12-15T10:00:00Z" {
		t.Fatalf("document = %+v", doc)
	}
	if doc.Attributes["status"] != "Open" || doc.Attributes["issueType"] != "Bug" {
		t.Fatalf("attributes = %v, want the status and issue type stored", doc.Attributes)
	}
	if !strings.Contains(doc.Content, "# ENG-1 — Fix authentication timeout") {
		t.Fatalf("content = %q, want the issue heading", doc.Content)
	}
	if countResults(t, dbPath, "login") == 0 {
		t.Fatal("the second issue must be searchable")
	}
	vectors := embeddingCount(t, dbPath)

	// The same listing again: nothing changed, so nothing is written.
	second, err := indexPathJiraSource(t, site, dbPath, sources, nil)
	if err != nil {
		t.Fatalf("second index: %v", err)
	}
	if second.Skipped != 2 || second.MetadataUpdates != 0 || second.Updated != 0 {
		t.Fatalf("second index = skipped %d metadata %d updated %d, want both skipped", second.Skipped, second.MetadataUpdates, second.Updated)
	}

	// An assignee-only change refreshes metadata without re-embedding anything.
	changed := site.issues[0]
	changed.assignee = "Alice"
	site.setIssues(changed, site.issues[1])
	third, err := indexPathJiraSource(t, site, dbPath, sources, nil)
	if err != nil {
		t.Fatalf("third index: %v", err)
	}
	if third.MetadataUpdates != 1 || third.Updated != 0 || third.Skipped != 1 {
		t.Fatalf("third index = metadata %d updated %d skipped %d, want a metadata-only refresh", third.MetadataUpdates, third.Updated, third.Skipped)
	}
	if got := embeddingCount(t, dbPath); got != vectors {
		t.Fatalf("embeddings = %d, want %d: an assignee change must not re-embed", got, vectors)
	}
	if got := readConfluenceDocument(t, dbPath, "eng/1").Attributes["assignee"]; got != "Alice" {
		t.Fatalf("assignee = %v, want the stored refresh", got)
	}

	// A status change alters the searchable header, so the document is rewritten.
	closed := site.issues[0]
	closed.status = "Closed"
	closed.statusCategory = "done"
	site.setIssues(closed, site.issues[1])
	fourth, err := indexPathJiraSource(t, site, dbPath, sources, nil)
	if err != nil {
		t.Fatalf("fourth index: %v", err)
	}
	if fourth.Updated != 1 || fourth.Skipped != 1 {
		t.Fatalf("fourth index = updated %d skipped %d, want the status change rewritten", fourth.Updated, fourth.Skipped)
	}
	if !strings.Contains(readConfluenceDocument(t, dbPath, "eng/1").Content, "Status: Closed") {
		t.Fatal("the new status must be in the searchable content")
	}

	// An issue that is no longer selected is removed.
	site.setIssues(closed)
	fifth, err := indexPathJiraSource(t, site, dbPath, sources, nil)
	if err != nil {
		t.Fatalf("fifth index: %v", err)
	}
	if fifth.Deleted != 1 || documentExists(t, dbPath, "eng/2") {
		t.Fatalf("fifth index = deleted %d, want the dropped issue removed", fifth.Deleted)
	}
}
