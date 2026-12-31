package jira

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// commentServer answers the comment endpoint from a fixed full list, paging by startAt the
// way Jira does.
func commentServer(t *testing.T, comments []Comment, hits *atomic.Int32) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		if !strings.HasPrefix(r.URL.Path, "/rest/api/3/issue/") || !strings.HasSuffix(r.URL.Path, "/comment") {
			w.WriteHeader(http.StatusNotFound)

			return
		}
		startAt, _ := strconv.Atoi(r.URL.Query().Get("startAt"))
		maxResults, _ := strconv.Atoi(r.URL.Query().Get("maxResults"))
		if startAt < 0 || startAt > len(comments) {
			startAt = len(comments)
		}
		end := len(comments)
		if maxResults > 0 && startAt+maxResults < end {
			end = startAt + maxResults
		}
		page := CommentContainer{StartAt: startAt, MaxResults: maxResults, Total: len(comments), Comments: comments[startAt:end]}
		_ = json.NewEncoder(w).Encode(page)
	}))
}

func issueWithComments(id string, container *CommentContainer) Issue {
	return Issue{ID: IssueID(id), Key: "ENG-1", Fields: IssueFields{Comment: container}}
}

func commentIDs(comments []Comment) []string {
	ids := make([]string, 0, len(comments))
	for _, comment := range comments {
		ids = append(ids, comment.ID)
	}

	return ids
}

func TestCommentsUsesACompleteEmbeddedCollection(t *testing.T) {
	var hits atomic.Int32
	server := commentServer(t, nil, &hits)
	defer server.Close()

	issue := issueWithComments("10001", &CommentContainer{
		StartAt: 0, Total: 2,
		Comments: []Comment{
			{ID: "c2", Created: "2026-12-17T10:00:00.000+0000"},
			{ID: "c1", Created: "2026-12-15T09:00:00.000+0000"},
		},
	})
	client := NewClient(Options{APIBase: server.URL, SiteURL: server.URL, Mode: AuthModeClassic, Username: testUser, Token: testToken, Transport: testTransport()})
	comments, err := client.Comments(context.Background(), issue)
	if err != nil {
		t.Fatalf("comments: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("comment endpoint hits = %d, want none for a complete embedded collection", hits.Load())
	}
	if want := []string{"c1", "c2"}; !reflect.DeepEqual(commentIDs(comments), want) {
		t.Fatalf("comments = %v, want %v ordered by creation", commentIDs(comments), want)
	}
}

func TestCommentsConfirmedZeroNeedsNoRequest(t *testing.T) {
	var hits atomic.Int32
	server := commentServer(t, nil, &hits)
	defer server.Close()

	client := NewClient(Options{APIBase: server.URL, SiteURL: server.URL, Mode: AuthModeClassic, Username: testUser, Token: testToken, Transport: testTransport()})
	comments, err := client.Comments(context.Background(), issueWithComments("10001", &CommentContainer{Total: 0}))
	if err != nil || len(comments) != 0 {
		t.Fatalf("comments = %v (%v), want none", comments, err)
	}
	if hits.Load() != 0 {
		t.Fatalf("comment endpoint hits = %d, want none for a confirmed zero", hits.Load())
	}
}

func TestCommentsFetchesTheWholeListWhenTheEmbeddedOneIsMissingOrPartial(t *testing.T) {
	full := []Comment{
		{ID: "c1", Created: "2026-12-15T09:00:00.000+0000"},
		{ID: "c2", Created: "2026-12-16T09:00:00.000+0000"},
		{ID: "c3", Created: "2026-12-17T09:00:00.000+0000"},
	}
	for name, container := range map[string]*CommentContainer{
		"missing": nil,
		"partial": {StartAt: 0, Total: 3, Comments: []Comment{{ID: "c2"}}},
	} {
		t.Run(name, func(t *testing.T) {
			var hits atomic.Int32
			server := commentServer(t, full, &hits)
			defer server.Close()

			client := NewClient(Options{APIBase: server.URL, SiteURL: server.URL, Mode: AuthModeClassic, Username: testUser, Token: testToken, Transport: testTransport()})
			comments, err := client.Comments(context.Background(), issueWithComments("10001", container))
			if err != nil {
				t.Fatalf("comments: %v", err)
			}
			if hits.Load() == 0 {
				t.Fatal("the comment endpoint must be read when the embedded collection is not complete")
			}
			// The endpoint's list is the whole truth: the embedded prefix is not appended to it.
			if want := []string{"c1", "c2", "c3"}; !reflect.DeepEqual(commentIDs(comments), want) {
				t.Fatalf("comments = %v, want %v", commentIDs(comments), want)
			}
		})
	}
}
