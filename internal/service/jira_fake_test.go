package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gkoos/eris/connectors/jira"
)

const (
	jiraTestUser  = "ada@example.test"
	jiraTestToken = "secret-token"
)

// fakeJiraComment is one comment the fake site returns.
type fakeJiraComment struct {
	id      string
	author  string
	created string
	text    string
}

// fakeJiraIssue is one issue the fake site lists; empty fields are left out of the answer.
type fakeJiraIssue struct {
	id, key, summary string
	project          string
	issueType        string
	status           string
	statusCategory   string
	priority         string
	resolution       string
	assignee         string
	reporter         string
	creator          string
	created          string
	updated          string
	description      string
	labels           []string
	components       []string
	comments         []fakeJiraComment
}

// fakeJiraSite serves the two Jira endpoints the connector uses: the enhanced search and an
// issue's comment collection. Its answers are mutable, so a test can change an issue, remove
// it or fail one call between index runs.
type fakeJiraSite struct {
	mu            sync.Mutex
	issues        []fakeJiraIssue
	searchStatus  int
	searchBody    string
	commentStatus map[string]int
	server        *httptest.Server
}

func newFakeJiraSite(t *testing.T, issues ...fakeJiraIssue) *fakeJiraSite {
	t.Helper()

	site := &fakeJiraSite{issues: issues, commentStatus: map[string]int{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/rest/api/3/search/jql", site.search)
	mux.HandleFunc("/rest/api/3/issue/", site.issueComments)
	site.server = httptest.NewTLSServer(mux)
	t.Cleanup(site.server.Close)

	return site
}

func (s *fakeJiraSite) URL() string { return s.server.URL }

func (s *fakeJiraSite) clients(t *testing.T) *jira.ClientSet {
	t.Helper()

	// The site is served over TLS with a test certificate; the server's own client trusts it.
	client := jira.NewClient(jira.Options{
		APIBase: s.URL(), SiteURL: s.URL(), Mode: jira.AuthModeClassic,
		Username: jiraTestUser, Token: jiraTestToken,
		HTTPClient: s.server.Client(),
	})
	set := jira.NewClientSet()
	set.Add(s.URL(), client)

	return set
}

func (s *fakeJiraSite) authorised(r *http.Request) bool {
	user, pass, ok := r.BasicAuth()

	return ok && user == jiraTestUser && pass == jiraTestToken
}

func (s *fakeJiraSite) setIssues(issues ...fakeJiraIssue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.issues = issues
}

func (s *fakeJiraSite) setSearchStatus(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.searchStatus = status
}

// setSearchBody answers every search with this raw body instead of the issue listing, which
// is how a malformed or incomplete search response is simulated.
func (s *fakeJiraSite) setSearchBody(body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.searchBody = body
}

func (s *fakeJiraSite) setCommentStatus(issueID string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commentStatus[issueID] = status
}

func (s *fakeJiraSite) search(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !s.authorised(r) {
		w.WriteHeader(http.StatusUnauthorized)

		return
	}
	s.mu.Lock()
	status := s.searchStatus
	body := s.searchBody
	issues := append([]fakeJiraIssue(nil), s.issues...)
	s.mu.Unlock()

	if status != 0 {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"errorMessages":["search failed"]}`))

		return
	}
	if body != "" {
		_, _ = w.Write([]byte(body))

		return
	}

	listed := make([]map[string]any, 0, len(issues))
	for _, issue := range issues {
		listed = append(listed, map[string]any{"id": issue.id, "key": issue.key, "fields": issue.responseFields()})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"issues": listed, "isLast": true})
}

func (s *fakeJiraSite) issueComments(w http.ResponseWriter, r *http.Request) {
	if !s.authorised(r) {
		w.WriteHeader(http.StatusUnauthorized)

		return
	}
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/rest/api/3/issue/"), "/comment")

	s.mu.Lock()
	status := s.commentStatus[id]
	var comments []fakeJiraComment
	for _, issue := range s.issues {
		if issue.id == id {
			comments = issue.comments
		}
	}
	s.mu.Unlock()

	if status != 0 {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"errorMessages":["comments failed"]}`))

		return
	}

	listed := make([]map[string]any, 0, len(comments))
	for _, comment := range comments {
		listed = append(listed, map[string]any{
			"id": comment.id, "author": map[string]any{"displayName": comment.author},
			"created": comment.created, "body": json.RawMessage(comment.text),
		})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"startAt": 0, "maxResults": 100, "total": len(listed), "comments": listed,
	})
}
