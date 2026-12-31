package jira

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestCommentsReadsEveryPageAndDeduplicates(t *testing.T) {
	full := []Comment{
		{ID: "c1", Created: "2026-12-15T09:00:00.000+0000"},
		{ID: "c2", Created: "2026-12-16T09:00:00.000+0000"},
		{ID: "c3", Created: "2026-12-17T09:00:00.000+0000"},
	}
	server := commentServer(t, full, nil)
	defer server.Close()

	client := NewClient(Options{APIBase: server.URL, SiteURL: server.URL, Mode: AuthModeClassic, Username: testUser, Token: testToken, Transport: testTransport()})
	comments, err := client.Comments(context.Background(), issueWithComments("10001", nil))
	if err != nil {
		t.Fatalf("comments: %v", err)
	}
	if want := []string{"c1", "c2", "c3"}; !reflect.DeepEqual(commentIDs(comments), want) {
		t.Fatalf("comments = %v, want %v", commentIDs(comments), want)
	}

	// A repeated id inside one answer is kept once, and equal timestamps fall back to the id.
	ordered := orderComments([]Comment{full[0], full[0], full[1]})
	if want := []string{"c1", "c2"}; !reflect.DeepEqual(commentIDs(ordered), want) {
		t.Fatalf("ordered = %v, want %v", commentIDs(ordered), want)
	}
	tied := orderComments([]Comment{
		{ID: "b", Created: "2026-12-15T09:00:00.000+0000"},
		{ID: "a", Created: "2026-12-15T09:00:00.000+0000"},
	})
	if want := []string{"a", "b"}; !reflect.DeepEqual(commentIDs(tied), want) {
		t.Fatalf("tied = %v, want %v", commentIDs(tied), want)
	}
}

func TestCommentsRejectsAnIncompleteOrMalformedList(t *testing.T) {
	cases := map[string]struct {
		body string
		want string
	}{
		"empty page before the total": {`{"startAt":0,"maxResults":100,"total":2,"comments":[]}`, "empty page"},
		"no total with comments":      {`{"startAt":0,"maxResults":100,"total":0,"comments":[{"id":"c1"}]}`, "reported total 0"},
		"malformed json":              {`{"startAt":`, "decode jira"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer server.Close()

			client := NewClient(Options{APIBase: server.URL, SiteURL: server.URL, Mode: AuthModeClassic, Username: testUser, Token: testToken, Transport: testTransport()})
			if _, err := client.Comments(context.Background(), issueWithComments("10001", nil)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

func TestTimestampNormalisesJiraForms(t *testing.T) {
	cases := map[string]string{
		"2026-12-15T09:00:00.000+0000":   "2026-12-15T09:00:00Z",
		"2026-12-15T09:00:00+0000":       "2026-12-15T09:00:00Z",
		"2026-12-15T11:00:00.000+0200":   "2026-12-15T09:00:00Z",
		"2026-12-15T09:00:00.000Z":       "2026-12-15T09:00:00Z",
		"2026-12-15T09:00:00Z":           "2026-12-15T09:00:00Z",
		" 2026-12-15T09:00:00.000+0000 ": "2026-12-15T09:00:00Z",
	}
	for raw, want := range cases {
		got, ok := Timestamp(raw)
		if !ok || got != want {
			t.Fatalf("Timestamp(%q) = %q (%t), want %q", raw, got, ok, want)
		}
	}
	for _, raw := range []string{"", "   ", "yesterday"} {
		if _, ok := Timestamp(raw); ok {
			t.Fatalf("Timestamp(%q) parsed, want it refused", raw)
		}
	}
}
