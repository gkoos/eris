package indexer

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gkoos/eris/connectors/jira"
)

// fakeJira answers a listing and per-issue comments from fixed tables.
type fakeJira struct {
	issues     []jira.Issue
	comments   map[string][]jira.Comment
	searchErr  error
	commentErr map[string]error
	jql        string
}

func (f *fakeJira) Search(ctx context.Context, jql string) ([]jira.Issue, error) {
	f.jql = jql
	if f.searchErr != nil {
		return nil, f.searchErr
	}

	return f.issues, nil
}

func (f *fakeJira) Comments(ctx context.Context, issue jira.Issue) ([]jira.Comment, error) {
	if err := f.commentErr[issue.ID.String()]; err != nil {
		return nil, err
	}

	return f.comments[issue.ID.String()], nil
}

func TestLoadJiraCountsIsolatedFailuresAndDeduplicates(t *testing.T) {
	client := &fakeJira{
		issues: []jira.Issue{
			{ID: "1", Key: "ENG-1", Fields: jira.IssueFields{Summary: "Good"}},
			{ID: "1", Key: "ENG-1", Fields: jira.IssueFields{Summary: "Good again"}},
			{ID: "2", Key: "ENG-2", Fields: jira.IssueFields{Summary: "Gone before its comments"}},
			{ID: "3", Key: "ENG-3", Fields: jira.IssueFields{Summary: "Broken", Description: json.RawMessage(`{"type":"not-a-doc"}`)}},
			{Key: "ENG-4", Fields: jira.IssueFields{Summary: "No id"}},
		},
		commentErr: map[string]error{"2": &jira.APIError{StatusCode: http.StatusNotFound, Method: http.MethodGet, URL: "/rest/api/3/issue/2/comment"}},
	}

	var events []JiraEvent
	corpus, err := loadJira(context.Background(), jiraSource(), DefaultChunkSize, DefaultChunkOverlap, LoadOptions{
		Jira: &JiraLoad{Client: client, OnEvent: func(event JiraEvent) { events = append(events, event) }},
	})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if client.jql != "project = ENG" {
		t.Fatalf("jql = %q, want the configured query passed through", client.jql)
	}
	if len(corpus.Documents) != 1 || corpus.Documents[0].ID != "eng/1" {
		t.Fatalf("documents = %+v, want the one readable issue", corpus.Documents)
	}
	// The duplicate id and the issue without one do not add documents; the failed ones are
	// counted and warned about so the caller removes or retries them.
	if corpus.Checked != 3 || corpus.Failed != 3 || len(corpus.Warnings) != 3 {
		t.Fatalf("checked = %d, failed = %d, warnings = %v", corpus.Checked, corpus.Failed, corpus.Warnings)
	}
	if len(events) != 1 || events[0].DocumentID != "eng/1" || events[0].Status != "fetched" {
		t.Fatalf("events = %+v, want one fetched event for the stored issue", events)
	}
}

func TestLoadJiraAbortsOnASourceWideFailure(t *testing.T) {
	cases := map[string]*fakeJira{
		"listing rejected": {searchErr: &jira.APIError{StatusCode: http.StatusUnauthorized}},
		"comment forbidden": {
			issues:     []jira.Issue{{ID: "1", Key: "ENG-1"}},
			commentErr: map[string]error{"1": &jira.APIError{StatusCode: http.StatusForbidden}},
		},
		"comment 5xx": {
			issues:     []jira.Issue{{ID: "1", Key: "ENG-1"}},
			commentErr: map[string]error{"1": &jira.APIError{StatusCode: http.StatusInternalServerError}},
		},
	}
	for name, client := range cases {
		t.Run(name, func(t *testing.T) {
			corpus, err := loadJira(context.Background(), jiraSource(), DefaultChunkSize, DefaultChunkOverlap, LoadOptions{Jira: &JiraLoad{Client: client}})
			if err == nil {
				t.Fatalf("corpus = %+v, want the whole source to fail", corpus)
			}
		})
	}
}

func TestLoadJiraAbortsWhenTheContextIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	client := &fakeJira{issues: []jira.Issue{{ID: "1", Key: "ENG-1"}}}
	if _, err := loadJira(ctx, jiraSource(), DefaultChunkSize, DefaultChunkOverlap, LoadOptions{Jira: &JiraLoad{Client: client}}); err == nil {
		t.Fatal("a cancelled run must abort")
	}
}

func TestLoadJiraNeedsAClient(t *testing.T) {
	if _, err := loadJira(context.Background(), jiraSource(), DefaultChunkSize, DefaultChunkOverlap, LoadOptions{}); err == nil {
		t.Fatal("a jira source without a client must be refused")
	}
}
