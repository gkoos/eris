package jira

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// issuePage renders one enhanced-search answer listing the given issue ids.
func issuePage(ids []string, nextToken string, isLast bool) string {
	issues := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		issues = append(issues, map[string]any{
			"id": id, "key": "ENG-" + id,
			"fields": map[string]any{"summary": "Issue " + id},
		})
	}
	page := map[string]any{"issues": issues, "isLast": isLast}
	if nextToken != "" {
		page["nextPageToken"] = nextToken
	}
	encoded, _ := json.Marshal(page)

	return string(encoded)
}

func TestSearchFollowsContinuationTokens(t *testing.T) {
	var mu sync.Mutex
	var requests []searchRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authorised(r) || r.Method != http.MethodPost || r.URL.Path != "/rest/api/3/search/jql" {
			w.WriteHeader(http.StatusUnauthorized)

			return
		}
		var req searchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode search request: %v", err)

			return
		}
		mu.Lock()
		requests = append(requests, req)
		mu.Unlock()

		switch req.NextPageToken {
		case "":
			// A short page that is not the last must not end the listing.
			_, _ = w.Write([]byte(issuePage([]string{"1", "2"}, "page-2", false)))
		case "page-2":
			_, _ = w.Write([]byte(issuePage([]string{"3"}, "", true)))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()

	client := NewClient(Options{APIBase: server.URL, SiteURL: server.URL, Mode: AuthModeClassic, Username: testUser, Token: testToken, Transport: testTransport()})
	issues, err := client.Search(context.Background(), `project = ENG AND labels = "needs triage"`)
	if err != nil {
		t.Fatalf("search: %v", err)
	}

	ids := make([]string, 0, len(issues))
	for _, issue := range issues {
		ids = append(ids, issue.ID.String())
	}
	if want := []string{"1", "2", "3"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("issue ids = %v, want %v across both pages", ids, want)
	}
	if len(requests) != 2 {
		t.Fatalf("search requests = %d, want 2", len(requests))
	}
	if requests[0].JQL != `project = ENG AND labels = "needs triage"` {
		t.Fatalf("jql = %q, want the query sent as written", requests[0].JQL)
	}
	if !reflect.DeepEqual(requests[0].Fields, requests[1].Fields) || requests[0].MaxResults != requests[1].MaxResults {
		t.Fatalf("second request = %+v, want the same fields and page size as the first", requests[1])
	}
	if requests[1].NextPageToken != "page-2" {
		t.Fatalf("second token = %q, want page-2", requests[1].NextPageToken)
	}
	joined := strings.Join(requests[0].Fields, ",")
	for _, field := range []string{"summary", "description", "status", "labels", "components", "comment"} {
		if !strings.Contains(joined, field) {
			t.Fatalf("fields = %v, want %q requested", requests[0].Fields, field)
		}
	}
}

func TestSearchRejectsBrokenPagination(t *testing.T) {
	cases := map[string]struct {
		first string
		want  string
	}{
		"no token on a nonterminal page": {issuePage([]string{"1"}, "", false), "without a continuation token"},
		"repeated token":                 {issuePage([]string{"1"}, "same", false), "repeated the continuation token"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req searchRequest
				_ = json.NewDecoder(r.Body).Decode(&req)
				if req.NextPageToken == "" {
					_, _ = w.Write([]byte(tc.first))

					return
				}
				_, _ = w.Write([]byte(issuePage([]string{"2"}, "same", false)))
			}))
			defer server.Close()

			client := NewClient(Options{APIBase: server.URL, SiteURL: server.URL, Mode: AuthModeClassic, Username: testUser, Token: testToken, Transport: testTransport()})
			if _, err := client.Search(context.Background(), "project = ENG"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

func TestSearchDistinguishesAnEmptySelectionFromAMissingIssuesArray(t *testing.T) {
	// A final page without the issues field would otherwise read as a complete empty listing,
	// which would let a sync prune every previously indexed issue.
	missingIssues := map[string]http.HandlerFunc{
		"only the last marker": func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"isLast": true}`))
		},
		"null issues": func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"issues": null, "isLast": true}`))
		},
		"second page without issues": func(w http.ResponseWriter, r *http.Request) {
			var req searchRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.NextPageToken == "" {
				_, _ = w.Write([]byte(`{"issues": [{"id": "1", "key": "ENG-1", "fields": {"summary": "One"}}], "isLast": false, "nextPageToken": "page-2"}`))

				return
			}
			_, _ = w.Write([]byte(`{"isLast": true}`))
		},
	}
	for name, handler := range missingIssues {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(handler)
			defer server.Close()

			client := NewClient(Options{APIBase: server.URL, SiteURL: server.URL, Mode: AuthModeClassic, Username: testUser, Token: testToken, Transport: testTransport()})
			if _, err := client.Search(context.Background(), "project = ENG"); err == nil || !strings.Contains(err.Error(), "without an issues array") {
				t.Fatalf("err = %v, want the missing issues array refused", err)
			}
		})
	}

	// An explicit empty array is a valid empty selection.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"issues": [], "isLast": true}`))
	}))
	defer server.Close()

	client := NewClient(Options{APIBase: server.URL, SiteURL: server.URL, Mode: AuthModeClassic, Username: testUser, Token: testToken, Transport: testTransport()})
	issues, err := client.Search(context.Background(), "project = ENG")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(issues) != 0 {
		t.Fatalf("issues = %v, want none", issues)
	}
}

func TestSearchRetryReplaysTheIdenticalBody(t *testing.T) {
	var mu sync.Mutex
	var requests []searchRequest
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req searchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode search request: %v", err)

			return
		}
		mu.Lock()
		requests = append(requests, req)
		attempts++
		attempt := attempts
		mu.Unlock()

		if attempt == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)

			return
		}
		_, _ = w.Write([]byte(issuePage([]string{"9"}, "", true)))
	}))
	defer server.Close()

	client := NewClient(Options{
		APIBase: server.URL, SiteURL: server.URL, Mode: AuthModeClassic, Username: testUser, Token: testToken,
		Transport: TransportOptions{MaxAttempts: 3, InitialBackoff: time.Millisecond, Timeout: 5 * time.Second},
	})
	issues, err := client.Search(context.Background(), "project = ENG")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(issues) != 1 || len(requests) != 2 {
		t.Fatalf("issues = %d, requests = %d, want one issue after one retry", len(issues), len(requests))
	}
	if !reflect.DeepEqual(requests[0], requests[1]) {
		t.Fatalf("retried request = %+v, want the identical body %+v", requests[1], requests[0])
	}
}
