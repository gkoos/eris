package github

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gkoos/eris/connectors/acquire"
)

// testClient points a client at a test server, with retries that finish quickly.
func testClient(t *testing.T, baseURL string, opts Options) *Client {
	t.Helper()
	opts.APIBase = baseURL
	opts.RetryDelay = time.Millisecond
	opts.MaxRetryWait = 100 * time.Millisecond

	return New(opts)
}

// writeJSON answers a request with a JSON body.
func writeJSON(t *testing.T, w http.ResponseWriter, status int, body any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		t.Errorf("encode test response: %v", err)
	}
}

// writeRefusal answers a request with the message GitHub sends for a failed one.
func writeRefusal(t *testing.T, w http.ResponseWriter, status int, message string) {
	t.Helper()
	writeJSON(t, w, status, map[string]any{"message": message})
}

// seenRequest is one request the fake API received.
type seenRequest struct {
	URI    string
	Accept string
	Auth   string
}

// recorder wraps a handler and keeps every request, safe to read while the server runs.
type recorder struct {
	mu       sync.Mutex
	requests []seenRequest
}

func (r *recorder) wrap(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.requests = append(r.requests, seenRequest{
			URI:    req.URL.RequestURI(),
			Accept: req.Header.Get("Accept"),
			Auth:   req.Header.Get("Authorization"),
		})
		r.mu.Unlock()
		next(w, req)
	}
}

func (r *recorder) seen() []seenRequest {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.requests)
}

func (r *recorder) uris() []string {
	out := make([]string, 0, len(r.seen()))
	for _, request := range r.seen() {
		out = append(out, request.URI)
	}

	return out
}

// statusError asserts that err is a source failure caused by the given HTTP status.
func statusError(t *testing.T, err error, want int) *ResponseError {
	t.Helper()
	if err == nil {
		t.Fatalf("err = nil, want a failure with status %d", want)
	}
	if !acquire.IsSourceError(err) {
		t.Fatalf("err = %v, want an *acquire.SourceError", err)
	}
	var response *ResponseError
	if !errors.As(err, &response) {
		t.Fatalf("err = %v, want a *github.ResponseError", err)
	}
	if response.Status != want {
		t.Fatalf("status = %d, want %d", response.Status, want)
	}

	return response
}

func TestResolveReturnsTheCommitOfABranch(t *testing.T) {
	var recorded recorder
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"object": map[string]any{"sha": "c1", "type": "commit"}})
	}))
	defer server.Close()

	commit, err := testClient(t, server.URL, Options{Token: "s3cret"}).Resolve(context.Background(), "acme/docs", "main")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if commit != "c1" {
		t.Fatalf("commit = %q, want c1", commit)
	}

	requests := recorded.seen()
	if len(requests) != 1 || requests[0].URI != "/repos/acme/docs/git/ref/heads/main" {
		t.Fatalf("requests = %+v", requests)
	}
	if requests[0].Accept != acceptJSON || requests[0].Auth != "Bearer s3cret" {
		t.Fatalf("request headers = %+v", requests[0])
	}
}

func TestResolveEscapesABranchNameWithASlash(t *testing.T) {
	var recorded recorder
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"object": map[string]any{"sha": "c1"}})
	}))
	defer server.Close()

	client := testClient(t, server.URL, Options{})
	for _, branch := range []string{"feature/x", "refs/heads/feature/x"} {
		if _, err := client.Resolve(context.Background(), "acme/docs", branch); err != nil {
			t.Fatalf("resolve %q: %v", branch, err)
		}
	}

	uris := recorded.uris()
	if len(uris) != 2 {
		t.Fatalf("requests = %v, want two", uris)
	}
	for _, uri := range uris {
		if uri != "/repos/acme/docs/git/ref/heads/feature/x" {
			t.Fatalf("uri = %q, want the whole branch kept as one ref", uri)
		}
	}
}

// limitJSONBody lowers the decoded-body limit for a test.
func limitJSONBody(t *testing.T, limit int) {
	t.Helper()
	previous := maxJSONBody
	maxJSONBody = limit
	t.Cleanup(func() { maxJSONBody = previous })
}

func TestResolveRejectsATrailingBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"object":{"sha":"c1","type":"commit"}}trailing`))
	}))
	defer server.Close()

	_, err := testClient(t, server.URL, Options{}).Resolve(context.Background(), "acme/docs", "main")
	if err == nil || !acquire.IsSourceError(err) || !strings.Contains(err.Error(), "decode") {
		t.Fatalf("err = %v, want the trailing content refused", err)
	}
}

func TestResolveReportsABrokenJSONBody(t *testing.T) {
	client := New(Options{
		APIBase:    "http://github.test",
		MaxRetries: -1,
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(&brokenReader{chunk: []byte(`{"object":{"sha":"c1"}}`), err: errors.New("connection reset by peer")}),
				Header:     http.Header{},
			}, nil
		})},
	})

	_, err := client.Resolve(context.Background(), "acme/docs", "main")
	if err == nil || !acquire.IsSourceError(err) || !strings.Contains(err.Error(), "read the response") {
		t.Fatalf("err = %v, want the broken body reported", err)
	}
}

func TestTreeRejectsAnOversizedBody(t *testing.T) {
	limitJSONBody(t, 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, treeOf(false, blobEntry("docs/a.md", "b1", 1)))
	}))
	defer server.Close()

	_, err := testClient(t, server.URL, Options{}).Tree(context.Background(), "acme/docs", "c1", TreeOptions{Match: markdownOnly})
	if err == nil || !acquire.IsSourceError(err) || !strings.Contains(err.Error(), "longer than 64 bytes") {
		t.Fatalf("err = %v, want the oversized body refused", err)
	}
}

func TestResolveRefusesAMalformedRepository(t *testing.T) {
	var recorded recorder
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		t.Error("a malformed repository must not reach the API")
		writeRefusal(t, w, http.StatusNotFound, "Not Found")
	}))
	defer server.Close()

	client := testClient(t, server.URL, Options{})
	for _, repo := range []string{"", "acme", "acme/", "/docs", "acme/docs/extra", "acme/do cs"} {
		_, err := client.Resolve(context.Background(), repo, "main")
		if err == nil || !acquire.IsSourceError(err) || !strings.Contains(err.Error(), "owner/name") {
			t.Fatalf("repo %q: err = %v, want the owner/name refusal", repo, err)
		}
	}
	if got := recorded.uris(); len(got) != 0 {
		t.Fatalf("requests = %v, want none", got)
	}
}

func TestResolveRefusesAnEmptyBranch(t *testing.T) {
	client := testClient(t, "http://127.0.0.1:1", Options{})
	_, err := client.Resolve(context.Background(), "acme/docs", "  ")
	if err == nil || !acquire.IsSourceError(err) || !strings.Contains(err.Error(), "branch is empty") {
		t.Fatalf("err = %v, want the empty branch refusal", err)
	}
}

func TestResolveReportsTheAPIsRefusalAsASourceFailure(t *testing.T) {
	cases := map[string]struct {
		status  int
		message string
	}{
		"bad credentials":   {http.StatusUnauthorized, "Bad credentials"},
		"missing branch":    {http.StatusNotFound, "No commit found for the ref main"},
		"empty repository":  {http.StatusConflict, "Git Repository is empty."},
		"unprocessable ref": {http.StatusUnprocessableEntity, "Reference does not exist"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var recorded recorder
			server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
				writeRefusal(t, w, tc.status, tc.message)
			}))
			defer server.Close()

			_, err := testClient(t, server.URL, Options{MaxRetries: -1}).Resolve(context.Background(), "acme/docs", "main")
			response := statusError(t, err, tc.status)
			if response.Message != tc.message {
				t.Fatalf("message = %q, want %q", response.Message, tc.message)
			}
			if got := recorded.uris(); len(got) != 1 {
				t.Fatalf("requests = %v, want one attempt for a refusal", got)
			}
		})
	}
}

func TestResolveNeverPutsTheTokenInAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeRefusal(t, w, http.StatusUnauthorized, "Bad credentials")
	}))
	defer server.Close()

	_, err := testClient(t, server.URL, Options{Token: "s3cret", MaxRetries: -1}).Resolve(context.Background(), "acme/docs", "main")
	if err == nil {
		t.Fatal("want a failure")
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("err = %v, must not carry the token", err)
	}
}

func TestResolveRedactsATokenEchoedInARefusal(t *testing.T) {
	// A gateway can echo the refused request, in JSON or plain text.
	bodies := map[string]struct {
		contentType string
		body        string
	}{
		"json message": {acceptJSON, `{"message":"bad credentials for Bearer s3cret"}`},
		"plain body":   {"text/plain", "refused: Authorization: Bearer s3cret"},
	}

	for name, tc := range bodies {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			_, err := testClient(t, server.URL, Options{Token: "s3cret", MaxRetries: -1}).Resolve(context.Background(), "acme/docs", "main")
			response := statusError(t, err, http.StatusUnauthorized)
			if strings.Contains(response.Message, "s3cret") || strings.Contains(err.Error(), "s3cret") {
				t.Fatalf("message = %q, err = %v, must not carry the token", response.Message, err)
			}
			if !strings.Contains(response.Message, "***") {
				t.Fatalf("message = %q, want the token replaced", response.Message)
			}
		})
	}
}

func TestResolveRetriesAServerErrorWithAFarRateLimitReset(t *testing.T) {
	// Every response carries the reset header, even a 5xx.
	var recorded recorder
	attempts := 0
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			w.Header().Set("X-RateLimit-Remaining", "4999")
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
			writeRefusal(t, w, http.StatusBadGateway, "Server Error")

			return
		}
		writeJSON(t, w, http.StatusOK, map[string]any{"object": map[string]any{"sha": "c1"}})
	}))
	defer server.Close()

	commit, err := testClient(t, server.URL, Options{MaxRetries: 1}).Resolve(context.Background(), "acme/docs", "main")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if commit != "c1" || len(recorded.uris()) != 2 {
		t.Fatalf("commit = %q, requests = %v, want a retried success", commit, recorded.uris())
	}
}

func TestResolveReportsAnEmptyObjectAsASourceFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"object": map[string]any{"sha": "", "type": "commit"}})
	}))
	defer server.Close()

	_, err := testClient(t, server.URL, Options{}).Resolve(context.Background(), "acme/docs", "main")
	if err == nil || !acquire.IsSourceError(err) || !strings.Contains(err.Error(), "no commit") {
		t.Fatalf("err = %v, want the empty commit refusal", err)
	}
}

func TestResolveRetriesATransientFailure(t *testing.T) {
	var recorded recorder
	attempts := 0
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			writeRefusal(t, w, http.StatusBadGateway, "Server Error")

			return
		}
		writeJSON(t, w, http.StatusOK, map[string]any{"object": map[string]any{"sha": "c1"}})
	}))
	defer server.Close()

	commit, err := testClient(t, server.URL, Options{MaxRetries: 1}).Resolve(context.Background(), "acme/docs", "main")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if commit != "c1" || len(recorded.uris()) != 2 {
		t.Fatalf("commit = %q, requests = %v, want a retried success", commit, recorded.uris())
	}
}

func TestResolveReportsASecondaryRateLimitWithoutAWaitHintAtOnce(t *testing.T) {
	// A secondary limit asks for a minute, so the default wait cap reports it instead.
	var recorded recorder
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "4000")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		writeRefusal(t, w, http.StatusForbidden, "You have exceeded a secondary rate limit. Please wait a few minutes before you try again.")
	}))
	defer server.Close()

	_, err := testClient(t, server.URL, Options{MaxRetries: 2}).Resolve(context.Background(), "acme/docs", "main")
	response := statusError(t, err, http.StatusForbidden)
	if !strings.Contains(response.Message, "rate limit") {
		t.Fatalf("message = %q, want the limit kept for the caller", response.Message)
	}
	if got := recorded.uris(); len(got) != 1 {
		t.Fatalf("requests = %v, want no retry while the limit is in force", got)
	}
}

func TestResolveWaitsTheMinimumBeforeRetryingASecondaryRateLimit(t *testing.T) {
	limitSecondaryWait(t, 20*time.Millisecond)

	var recorded recorder
	attempts := 0
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			w.Header().Set("X-RateLimit-Remaining", "4000")
			writeRefusal(t, w, http.StatusForbidden, "You have exceeded a secondary rate limit.")

			return
		}
		writeJSON(t, w, http.StatusOK, map[string]any{"object": map[string]any{"sha": "c1"}})
	}))
	defer server.Close()

	started := time.Now()
	commit, err := testClient(t, server.URL, Options{MaxRetries: 1, MaxRetryWait: time.Second}).Resolve(context.Background(), "acme/docs", "main")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if commit != "c1" || len(recorded.uris()) != 2 {
		t.Fatalf("commit = %q, requests = %v, want a retried success", commit, recorded.uris())
	}
	if elapsed := time.Since(started); elapsed < 20*time.Millisecond {
		t.Fatalf("elapsed = %s, want at least the secondary limit wait", elapsed)
	}
}

func TestResolveReportsASpentQuotaWithoutAResetHintAtOnce(t *testing.T) {
	// Quota spent with no reset window: report the limit.
	var recorded recorder
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		writeRefusal(t, w, http.StatusForbidden, "API rate limit exceeded")
	}))
	defer server.Close()

	_, err := testClient(t, server.URL, Options{MaxRetries: 2}).Resolve(context.Background(), "acme/docs", "main")
	_ = statusError(t, err, http.StatusForbidden)
	if got := recorded.uris(); len(got) != 1 {
		t.Fatalf("requests = %v, want the limit reported at once", got)
	}
}

// limitSecondaryWait lowers the secondary-limit floor for a test.
func limitSecondaryWait(t *testing.T, wait time.Duration) {
	t.Helper()
	previous := secondaryLimitWait
	secondaryLimitWait = wait
	t.Cleanup(func() { secondaryLimitWait = previous })
}

func TestResolveRetriesWhenARefusalBreaksMidRead(t *testing.T) {
	// A broken error body yields partial bytes, which are neither trusted nor echoed.
	attempts := 0
	client := New(Options{
		APIBase:      "http://github.test",
		Token:        "s3cret",
		RetryDelay:   time.Millisecond,
		MaxRetryWait: 100 * time.Millisecond,
		MaxRetries:   1,
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			attempts++
			if attempts == 1 {
				return &http.Response{
					StatusCode: http.StatusForbidden,
					Body:       io.NopCloser(&brokenReader{chunk: []byte("refused for Bearer s3c"), err: errors.New("connection reset by peer")}),
					Header:     http.Header{"X-Ratelimit-Remaining": {"4000"}},
				}, nil
			}

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"object":{"sha":"c1","type":"commit"}}`)),
				Header:     http.Header{},
			}, nil
		})},
	})

	commit, err := client.Resolve(context.Background(), "acme/docs", "main")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if commit != "c1" || attempts != 2 {
		t.Fatalf("commit = %q, attempts = %d, want a retried success", commit, attempts)
	}
}

func TestResolveNeverEchoesAPartialRefusal(t *testing.T) {
	client := New(Options{
		APIBase:    "http://github.test",
		Token:      "s3cret",
		MaxRetries: -1,
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusForbidden,
				Body:       io.NopCloser(&brokenReader{chunk: []byte("Bearer s3c"), err: errors.New("connection reset by peer")}),
				Header:     http.Header{"X-Ratelimit-Remaining": {"4000"}},
			}, nil
		})},
	})

	_, err := client.Resolve(context.Background(), "acme/docs", "main")
	if err == nil || !acquire.IsSourceError(err) {
		t.Fatalf("err = %v, want a source failure for a refusal that broke mid-read", err)
	}
	if strings.Contains(err.Error(), "s3c") || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("err = %v, must not echo the partial body", err)
	}
	if !strings.Contains(err.Error(), "connection reset by peer") {
		t.Fatalf("err = %v, want the transport cause kept", err)
	}
}

func TestResolveSuppressesABodyCutAtTheReadLimit(t *testing.T) {
	// A token cut at the read limit cannot be redacted, so a body that did not fit is not echoed.
	bodies := map[string]string{
		"token cut at the limit":   strings.Repeat("x", maxErrorBody-3) + "s3cret and more text after it",
		"token inside a long body": strings.Repeat("x", maxErrorBody) + " Bearer s3cret",
	}

	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()

			_, err := testClient(t, server.URL, Options{Token: "s3cret", MaxRetries: -1}).Resolve(context.Background(), "acme/docs", "main")
			response := statusError(t, err, http.StatusUnauthorized)
			for _, leak := range []string{"s3cret", "s3c", "s3cr", "s3cre"} {
				if strings.Contains(response.Message, leak) || strings.Contains(err.Error(), leak) {
					t.Fatalf("message = %q, err = %v, must not echo a cut body", response.Message, err)
				}
			}
			if !strings.Contains(response.Message, "longer than") {
				t.Fatalf("message = %q, want the cut body reported", response.Message)
			}
		})
	}
}

func TestResolveStillRecognisesASecondaryLimitInALongBody(t *testing.T) {
	// The body is still read as far as classification needs it, even though it is not echoed.
	body := `{"message":"You have exceeded a secondary rate limit."}` + "\n" + strings.Repeat("x", maxErrorBody)

	var recorded recorder
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "4000")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()

	blob, err := testClient(t, server.URL, Options{MaxRetries: -1}).Open(context.Background(), "acme/docs", "b1", 0)
	if blob != nil || err == nil {
		t.Fatalf("blob = %v, err = %v, want a failure", blob, err)
	}
	_ = statusError(t, err, http.StatusForbidden)
}

func TestResolveStopsAfterTheRetryBudget(t *testing.T) {
	var recorded recorder
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		writeRefusal(t, w, http.StatusBadGateway, "Server Error")
	}))
	defer server.Close()

	_, err := testClient(t, server.URL, Options{MaxRetries: 1}).Resolve(context.Background(), "acme/docs", "main")
	_ = statusError(t, err, http.StatusBadGateway)
	if got := recorded.uris(); len(got) != 2 {
		t.Fatalf("requests = %v, want one attempt and one retry", got)
	}
}

func TestResolveRetriesAShortRateLimit(t *testing.T) {
	var recorded recorder
	attempts := 0
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			w.Header().Set("Retry-After", "0")
			writeRefusal(t, w, http.StatusTooManyRequests, "You have exceeded a secondary rate limit")

			return
		}
		writeJSON(t, w, http.StatusOK, map[string]any{"object": map[string]any{"sha": "c1"}})
	}))
	defer server.Close()

	commit, err := testClient(t, server.URL, Options{MaxRetries: 1}).Resolve(context.Background(), "acme/docs", "main")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if commit != "c1" || len(recorded.uris()) != 2 {
		t.Fatalf("commit = %q, requests = %v, want a retried success", commit, recorded.uris())
	}
}

func TestResolveReportsARateLimitThatOutlastsTheWait(t *testing.T) {
	var recorded recorder
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		writeRefusal(t, w, http.StatusForbidden, "API rate limit exceeded")
	}))
	defer server.Close()

	_, err := testClient(t, server.URL, Options{}).Resolve(context.Background(), "acme/docs", "main")
	response := statusError(t, err, http.StatusForbidden)
	if !strings.Contains(response.Message, "rate limit") {
		t.Fatalf("message = %q, want the rate limit kept", response.Message)
	}
	if got := recorded.uris(); len(got) != 1 {
		t.Fatalf("requests = %v, want no retry past the wait cap", got)
	}
}

func TestResolveReportsATransportFailureAsASourceFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := server.URL
	server.Close()

	_, err := testClient(t, url, Options{MaxRetries: -1}).Resolve(context.Background(), "acme/docs", "main")
	if err == nil || !acquire.IsSourceError(err) {
		t.Fatalf("err = %v, want an *acquire.SourceError for a transport failure", err)
	}
	var response *ResponseError
	if errors.As(err, &response) {
		t.Fatalf("err = %v, want no HTTP refusal for a transport failure", err)
	}
}

func TestResolveStopsOnCancellation(t *testing.T) {
	var recorded recorder
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"object": map[string]any{"sha": "c1"}})
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := testClient(t, server.URL, Options{}).Resolve(ctx, "acme/docs", "main")
	if err == nil || !errors.Is(err, context.Canceled) || !acquire.IsSourceError(err) {
		t.Fatalf("err = %v, want a cancelled source failure", err)
	}
	if got := recorded.uris(); len(got) != 0 {
		t.Fatalf("requests = %v, want none after cancellation", got)
	}
}

const testCommitSHA = "0123456789abcdef0123456789abcdef01234567"

func TestCommitReturnsTheSHAForAFullCommit(t *testing.T) {
	var recorded recorder
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"sha": testCommitSHA})
	}))
	defer server.Close()

	commit, err := testClient(t, server.URL, Options{Token: "s3cret"}).Commit(context.Background(), "acme/docs", strings.ToUpper(testCommitSHA))
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if commit != testCommitSHA {
		t.Fatalf("commit = %q, want %q", commit, testCommitSHA)
	}
	requests := recorded.seen()
	if len(requests) != 1 || requests[0].URI != "/repos/acme/docs/git/commits/"+testCommitSHA {
		t.Fatalf("requests = %+v", requests)
	}
}

func TestCommitRefusesASHAItCannotRead(t *testing.T) {
	for _, sha := range []string{"", "c1", strings.Repeat("z", 40), testCommitSHA + "0"} {
		_, err := New(Options{}).Commit(context.Background(), "acme/docs", sha)
		var sourceErr *acquire.SourceError
		if !errors.As(err, &sourceErr) || !strings.Contains(err.Error(), "40-character") {
			t.Fatalf("sha %q: err = %v, want a source failure about the SHA", sha, err)
		}
	}
}

func TestCommitReportsAMissingCommitAsASourceFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeRefusal(t, w, http.StatusNotFound, "No commit found for SHA")
	}))
	defer server.Close()

	_, err := testClient(t, server.URL, Options{MaxRetries: -1}).Commit(context.Background(), "acme/docs", testCommitSHA)

	_ = statusError(t, err, http.StatusNotFound)
}

func TestCommitRefusesAResponseThatNamesAnotherCommit(t *testing.T) {
	other := strings.Repeat("f", 40)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"sha": other})
	}))
	defer server.Close()

	_, err := testClient(t, server.URL, Options{}).Commit(context.Background(), "acme/docs", testCommitSHA)
	var sourceErr *acquire.SourceError
	if !errors.As(err, &sourceErr) || !strings.Contains(err.Error(), "does not match requested SHA") {
		t.Fatalf("err = %v, want a source failure about the mismatch", err)
	}
}

func TestCommitRefusesAnEmptySHAResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"sha": ""})
	}))
	defer server.Close()

	// The empty sha fails the same comparison as any other wrong value.
	_, err := testClient(t, server.URL, Options{}).Commit(context.Background(), "acme/docs", testCommitSHA)
	if err == nil || !strings.Contains(err.Error(), "does not match requested SHA") {
		t.Fatalf("err = %v, want the mismatch failure", err)
	}
}
