package confluence

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRateLimitWaitDoesNotCountAgainstTheRequestTimeout(t *testing.T) {
	previous := requestTimeout
	requestTimeout = 200 * time.Millisecond
	t.Cleanup(func() { requestTimeout = previous })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	// 60 RPM with a burst of one: the second request waits about a second in the limiter.
	client, err := NewClient(server.URL, server.URL, "user", "token",
		RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60, 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	for i := range 2 {
		resp, err := client.httpClient.Get(server.URL + "/x")
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		_ = resp.Body.Close()
	}
}

func TestSlowResponseExceedsTheRequestTimeout(t *testing.T) {
	previous := requestTimeout
	requestTimeout = 50 * time.Millisecond
	t.Cleanup(func() { requestTimeout = previous })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(server.URL, server.URL, "user", "token",
		RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	if resp, err := client.httpClient.Get(server.URL + "/slow"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("want the slow response to hit the request timeout")
	}
}

func TestRedirectDropsCredentialsOffTheAllowlist(t *testing.T) {
	var awayAuth, localAuth string
	away := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		awayAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(away.Close)

	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/local":
			w.Header().Set("Location", "/final")
			w.WriteHeader(http.StatusFound)
		case "/final":
			localAuth = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
		default:
			w.Header().Set("Location", away.URL+"/x")
			w.WriteHeader(http.StatusFound)
		}
	}))
	t.Cleanup(site.Close)

	client, err := NewClient(site.URL, site.URL, "user", "token",
		RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	sendAuthed(t, client, site.URL+"/away")
	if awayAuth != "" {
		t.Fatalf("Authorization sent to a host outside the allowlist: %q", awayAuth)
	}

	sendAuthed(t, client, site.URL+"/local")
	if localAuth == "" {
		t.Fatal("Authorization must stay for a redirect on the allowlisted host")
	}
}

// sendAuthed sends a request carrying the client's credentials, the way API requests do.
func sendAuthed(t *testing.T, client *Client, endpoint string) {
	t.Helper()

	req, err := client.newAuthedRequest(context.Background(), http.MethodGet, endpoint, nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	resp, err := client.httpClient.Do(req)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	_ = resp.Body.Close()
}

func TestSearchPagesByCQLKeepsOnlyPages(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, http.StatusOK, map[string]any{
			"results": []map[string]any{
				{"content": map[string]any{"id": "5", "type": "page"}},
				{"content": map[string]any{"id": "6", "type": "blogpost"}},
				{"content": map[string]any{"id": "7", "type": "attachment"}},
			},
			"totalSize": 3,
		})
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(server.URL, server.URL, "user", "token",
		RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	ids, err := client.SearchPagesByCQL(context.Background(), "label = runbook")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if !slices.Equal(ids, []int64{5}) {
		t.Fatalf("ids = %v, want only the page [5]", ids)
	}
}

func TestRedirectPolicyRejectsDowngradesAndStripsCredentialsOffAllowlist(t *testing.T) {
	client, err := NewClient("https://tenant.atlassian.net", "https://tenant.atlassian.net", "user", "token",
		RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	via := func(raw string) []*http.Request {
		req, _ := http.NewRequest(http.MethodGet, raw, nil)

		return []*http.Request{req}
	}

	downgrade, _ := http.NewRequest(http.MethodGet, "http://tenant.atlassian.net/wiki/x", nil)
	downgrade.Header.Set("Authorization", "Basic x")
	if err := client.httpClient.CheckRedirect(downgrade, via("https://tenant.atlassian.net/wiki/y")); err == nil {
		t.Fatal("want an https to http redirect refused")
	}

	away, _ := http.NewRequest(http.MethodGet, "https://other.atlassian.net/wiki/x", nil)
	away.Header.Set("Authorization", "Basic x")
	if err := client.httpClient.CheckRedirect(away, via("https://tenant.atlassian.net/wiki/y")); err != nil {
		t.Fatalf("redirect off the allowlist: %v", err)
	}
	if away.Header.Get("Authorization") != "" {
		t.Fatal("credentials must be stripped off the allowlist")
	}

	local, _ := http.NewRequest(http.MethodGet, "https://tenant.atlassian.net/wiki/z", nil)
	local.Header.Set("Authorization", "Basic x")
	if err := client.httpClient.CheckRedirect(local, via("https://tenant.atlassian.net/wiki/y")); err != nil {
		t.Fatalf("redirect on the allowlist: %v", err)
	}
	if local.Header.Get("Authorization") == "" {
		t.Fatal("credentials must stay on the allowlist")
	}
}

func TestCredentialsAreNotAttachedOverPlainHTTP(t *testing.T) {
	client, err := NewClient("https://tenant.atlassian.net", "https://tenant.atlassian.net", "user", "token",
		RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	if client.hostAllowed("http://tenant.atlassian.net/wiki/api/v2/pages/1/footer-comments") {
		t.Fatal("an http URL on the https tenant must not receive credentials")
	}
	if !client.hostAllowed("https://tenant.atlassian.net/wiki/api/v2/pages/1/footer-comments") {
		t.Fatal("the https tenant origin must stay allowed")
	}
}

func TestAttachmentListingFailureIsNotAMissingPage(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusUnauthorized} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/attachments") {
				writeTestJSON(w, status, map[string]any{"message": "attachments failed"})

				return
			}
			writeTestJSON(w, http.StatusOK, map[string]any{
				"id": "1", "title": "One", "status": "current", "version": map[string]any{"number": 1},
			})
		}))

		client, err := NewClient(server.URL, server.URL, "user", "token",
			RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
		if err != nil {
			t.Fatalf("new client: %v", err)
		}

		_, err = client.GetPageState(context.Background(), 1, true)
		server.Close()
		if err == nil {
			t.Fatalf("status %d: want an error", status)
		}
		if IsNotFound(err) {
			t.Fatalf("status %d: an attachment failure reported as a missing page", status)
		}
		if status == http.StatusUnauthorized && !IsAuthFailure(err) {
			t.Fatalf("status %d: want the auth failure classified", status)
		}
	}
}

func TestDownloadAttachmentFollowsASchemeRelativeRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/files/data.bin" {
			_, _ = w.Write([]byte("hello"))

			return
		}
		w.Header().Set("Location", "//"+r.Host+"/files/data.bin")
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(server.URL, server.URL, "user", "token",
		RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	var buf bytes.Buffer
	if err := client.DownloadAttachment(context.Background(), AttachmentData{ID: "att1", PageID: "1"}, 0, &buf); err != nil {
		t.Fatalf("download: %v", err)
	}
	if buf.String() != "hello" {
		t.Fatalf("body = %q, want hello", buf.String())
	}
}

func TestCommentsPaginationCycleIsAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, http.StatusOK, map[string]any{
			"results": []map[string]any{},
			"_links":  map[string]any{"next": "/wiki/api/v2/pages/1/footer-comments?cursor=same"},
		})
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(server.URL, server.URL, "user", "token",
		RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	if _, err := client.GetPageComments(context.Background(), 1); err == nil {
		t.Fatal("want a repeated comment pagination link reported")
	}
}

func TestResolveNextEndpoint(t *testing.T) {
	base := "https://api.atlassian.com/ex/confluence/cid"
	cases := []struct{ next, want string }{
		{"https://tenant.atlassian.net/x", "https://tenant.atlassian.net/x"},
		{"//cdn.example.com/x", "https://cdn.example.com/x"},
		{"/wiki/api/v2/pages/1/footer-comments?cursor=a", base + "/wiki/api/v2/pages/1/footer-comments?cursor=a"},
		{"api/v2/x", "https://api.atlassian.com/ex/confluence/api/v2/x"},
		{"", ""},
	}
	for _, c := range cases {
		if got := resolveNextEndpoint(base, c.next); got != c.want {
			t.Errorf("resolveNextEndpoint(%q) = %q, want %q", c.next, got, c.want)
		}
	}
}

func TestSearchPagesByCQLFollowsTheNextLinkWithoutTotalSize(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			writeTestJSON(w, http.StatusOK, map[string]any{
				"results": []map[string]any{{"content": map[string]any{"id": "5", "type": "page"}}},
				"_links":  map[string]any{"next": "/wiki/rest/api/search?cql=x&limit=100&start=100"},
			})

			return
		}
		writeTestJSON(w, http.StatusOK, map[string]any{
			"results": []map[string]any{{"content": map[string]any{"id": "6", "type": "page"}}},
		})
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(server.URL, server.URL, "user", "token",
		RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	ids, err := client.SearchPagesByCQL(context.Background(), "label = runbook")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if !slices.Equal(ids, []int64{5, 6}) {
		t.Fatalf("ids = %v, want [5 6] through the next link", ids)
	}
	if calls != 2 {
		t.Fatalf("requests = %d, want 2", calls)
	}
}

func TestSearchPagesByCQLRejectsAPaginationCycle(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, http.StatusOK, map[string]any{
			"results": []map[string]any{},
			"_links":  map[string]any{"next": "/wiki/rest/api/search?cursor=same"},
		})
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(server.URL, server.URL, "user", "token",
		RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	if _, err := client.SearchPagesByCQL(context.Background(), "label = runbook"); err == nil {
		t.Fatal("want the repeated pagination link reported")
	}
}

func TestSearchPagesByCQLDropsCredentialsOffTheAllowlist(t *testing.T) {
	var awayAuth string
	away := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		awayAuth = r.Header.Get("Authorization")
		writeTestJSON(w, http.StatusOK, map[string]any{"results": []map[string]any{}})
	}))
	t.Cleanup(away.Close)

	var siteAuth string
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		siteAuth = r.Header.Get("Authorization")
		writeTestJSON(w, http.StatusOK, map[string]any{
			"results": []map[string]any{{"content": map[string]any{"id": "5", "type": "page"}}},
			"_links":  map[string]any{"next": away.URL + "/page2"},
		})
	}))
	t.Cleanup(site.Close)

	client, err := NewClient(site.URL, site.URL, "user", "token",
		RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	ids, err := client.SearchPagesByCQL(context.Background(), "label = runbook")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if !slices.Equal(ids, []int64{5}) {
		t.Fatalf("ids = %v, want [5]", ids)
	}
	if siteAuth == "" {
		t.Fatal("the initial search request must carry credentials")
	}
	if awayAuth != "" {
		t.Fatalf("credentials sent to a next link off the allowlist: %q", awayAuth)
	}
}

func TestCommentsMalformedPaginationLinkIsAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, http.StatusOK, map[string]any{
			"results": []map[string]any{},
			"_links":  map[string]any{"next": "%zz"},
		})
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(server.URL, server.URL, "user", "token",
		RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	if _, err := client.GetPageComments(context.Background(), 1); err == nil {
		t.Fatal("want a malformed comment pagination link reported")
	}
}
