package github

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gkoos/eris/connectors/acquire"
)

// isolatedTemp sends this test's temporary files into its own directory.
func isolatedTemp(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)

	return dir
}

// assertNoTempFiles fails when anything was left in the isolated temporary directory.
func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read temporary directory: %v", err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("temporary files left behind: %v", names)
	}
}

// limitSpool lowers the size at which a blob is spooled to a temporary file.
func limitSpool(t *testing.T, limit int64) {
	t.Helper()
	previous := spoolMemoryLimit
	spoolMemoryLimit = limit
	t.Cleanup(func() { spoolMemoryLimit = previous })
}

func blobServer(t *testing.T, body string) (*recorder, *httptest.Server) {
	t.Helper()
	var recorded recorder
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.WriteString(w, body)
	}))

	return &recorded, server
}

func TestOpenReadsASmallBlobIntoMemory(t *testing.T) {
	isolatedTemp(t)
	recorded, server := blobServer(t, "hello world")
	defer server.Close()

	blob, err := testClient(t, server.URL, Options{}).Open(context.Background(), "acme/docs", "b1", 0)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = blob.Close() }()

	if blob.Size() != 11 || blob.SHA != "b1" {
		t.Fatalf("blob = %q of %d bytes, want b1 of 11", blob.SHA, blob.Size())
	}
	if blob.file != nil {
		t.Fatal("a small blob belongs in memory")
	}

	tail := make([]byte, 5)
	if _, err := blob.ReadAt(tail, 6); err != nil || string(tail) != "world" {
		t.Fatalf("read at 6 = %q, %v", tail, err)
	}
	head, err := io.ReadAll(io.LimitReader(blob, 5))
	if err != nil || string(head) != "hello" {
		t.Fatalf("sequential read = %q, %v", head, err)
	}

	requests := recorded.seen()
	if len(requests) != 1 || requests[0].URI != "/repos/acme/docs/git/blobs/b1" {
		t.Fatalf("requests = %+v", requests)
	}
	if requests[0].Accept != acceptRaw {
		t.Fatalf("accept = %q, want the raw media type", requests[0].Accept)
	}
}

func TestOpenSpillsALargeBlobToATemporaryFile(t *testing.T) {
	isolatedTemp(t)
	limitSpool(t, 8)
	body := "0123456789abcdefghijklmnopqrstuvwxyz"
	_, server := blobServer(t, body)
	defer server.Close()

	blob, err := testClient(t, server.URL, Options{}).Open(context.Background(), "acme/docs", "b1", 0)
	if err != nil {
		t.Fatalf("open: %v", err)
	}

	if blob.file == nil || blob.dir == "" {
		t.Fatal("a blob over the memory limit belongs in a temporary file")
	}
	if blob.Size() != int64(len(body)) {
		t.Fatalf("size = %d, want %d", blob.Size(), len(body))
	}
	content, err := io.ReadAll(io.NewSectionReader(blob, 0, blob.Size()))
	if err != nil || string(content) != body {
		t.Fatalf("content = %q, %v", content, err)
	}

	dir := blob.dir
	if err := blob.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary directory %s is still there: %v", dir, err)
	}
}

func TestOpenStopsAtTheSizeLimit(t *testing.T) {
	dir := isolatedTemp(t)
	limitSpool(t, 4)
	_, server := blobServer(t, "0123456789abcdefghijklmnopqrstuvwxyz")
	defer server.Close()

	_, err := testClient(t, server.URL, Options{}).Open(context.Background(), "acme/docs", "b1", 10)
	if !errors.Is(err, acquire.ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
	var item *acquire.ItemError
	if !errors.As(err, &item) {
		t.Fatalf("err = %v, want an *acquire.ItemError for one oversized file", err)
	}
	if acquire.IsSourceError(err) {
		t.Fatalf("err = %v, want the failure scoped to the item", err)
	}
	assertNoTempFiles(t, dir)
}

func TestOpenCleansUpWhenTheStreamBreaks(t *testing.T) {
	dir := isolatedTemp(t)
	limitSpool(t, 4)

	client := New(Options{
		APIBase:    "http://github.test",
		RetryDelay: time.Millisecond,
		MaxRetries: -1,
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(&brokenReader{chunk: []byte("0123456789")}),
				Header:     http.Header{},
			}, nil
		})},
	})

	_, err := client.Open(context.Background(), "acme/docs", "b1", 0)
	if err == nil || !acquire.IsSourceError(err) {
		t.Fatalf("err = %v, want a source failure for a broken stream", err)
	}
	assertNoTempFiles(t, dir)
}

func TestOpenRedactsATokenInAStreamError(t *testing.T) {
	dir := isolatedTemp(t)
	limitSpool(t, 4)

	client := New(Options{
		APIBase:    "http://github.test",
		Token:      "s3cret",
		RetryDelay: time.Millisecond,
		MaxRetries: -1,
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(&brokenReader{chunk: []byte("0123456789"), err: errors.New("proxy refused Bearer s3cret")}),
				Header:     http.Header{},
			}, nil
		})},
	})

	_, err := client.Open(context.Background(), "acme/docs", "b1", 0)
	if err == nil || !acquire.IsSourceError(err) {
		t.Fatalf("err = %v, want a source failure for a broken stream", err)
	}
	if strings.Contains(err.Error(), "s3cret") || !strings.Contains(err.Error(), "***") {
		t.Fatalf("err = %v, want the token redacted", err)
	}
	assertNoTempFiles(t, dir)
}

func TestOpenReportsASecondaryRateLimitNamedOnlyInTheMessage(t *testing.T) {
	// A secondary limit answers 403 with the quota still showing requests left.
	var recorded recorder
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "4000")
		writeRefusal(t, w, http.StatusForbidden, "You have exceeded a secondary rate limit. Please wait a few minutes before you try again.")
	}))
	defer server.Close()

	_, err := testClient(t, server.URL, Options{MaxRetries: -1}).Open(context.Background(), "acme/docs", "b1", 0)
	_ = statusError(t, err, http.StatusForbidden)
	var item *acquire.ItemError
	if errors.As(err, &item) {
		t.Fatalf("err = %v, must not be scoped to one item", err)
	}
}

// roundTripFunc lets a test answer a request without a server.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// brokenReader hands out one chunk and then fails, as a dropped connection does.
type brokenReader struct {
	chunk []byte
	err   error
	sent  bool
}

func (r *brokenReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true

		return copy(p, r.chunk), nil
	}
	if r.err != nil {
		return 0, r.err
	}

	return 0, errors.New("connection reset by peer")
}

// itemStatusError asserts that err is scoped to one file and caused by the given status.
func itemStatusError(t *testing.T, err error, want int) *ResponseError {
	t.Helper()
	if err == nil {
		t.Fatalf("err = nil, want a failure with status %d", want)
	}
	if acquire.IsSourceError(err) {
		t.Fatalf("err = %v, want the failure scoped to the item", err)
	}
	var item *acquire.ItemError
	if !errors.As(err, &item) {
		t.Fatalf("err = %v, want an *acquire.ItemError", err)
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

func TestOpenReportsABlobRefusalAsAnItemFailure(t *testing.T) {
	cases := map[string]struct {
		status  int
		message string
	}{
		"permission denied": {http.StatusForbidden, "Resource not accessible by integration"},
		"missing blob":      {http.StatusNotFound, "Not Found"},
		"server error":      {http.StatusInternalServerError, "Server Error"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var recorded recorder
			server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
				writeRefusal(t, w, tc.status, tc.message)
			}))
			defer server.Close()

			_, err := testClient(t, server.URL, Options{MaxRetries: -1}).Open(context.Background(), "acme/docs", "b1", 0)
			response := itemStatusError(t, err, tc.status)
			if response.Message != tc.message {
				t.Fatalf("message = %q, want %q", response.Message, tc.message)
			}
			if got := recorded.uris(); len(got) != 1 {
				t.Fatalf("requests = %v, want one attempt for a refusal", got)
			}
		})
	}
}

func TestOpenReportsCredentialsAndQuotaFailuresAsSourceFailures(t *testing.T) {
	// Rejected credentials and a spent quota concern the whole source, whatever was requested.
	cases := map[string]struct {
		status int
		header http.Header
	}{
		"rejected credentials": {http.StatusUnauthorized, http.Header{}},
		"too many requests":    {http.StatusTooManyRequests, http.Header{}},
		"quota exhausted": {http.StatusForbidden, http.Header{
			"X-Ratelimit-Remaining": {"0"},
			"X-Ratelimit-Reset":     {strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)},
		}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var recorded recorder
			server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
				for key, values := range tc.header {
					for _, value := range values {
						w.Header().Set(key, value)
					}
				}
				writeRefusal(t, w, tc.status, "API rate limit exceeded")
			}))
			defer server.Close()

			_, err := testClient(t, server.URL, Options{MaxRetries: -1}).Open(context.Background(), "acme/docs", "b1", 0)
			_ = statusError(t, err, tc.status)
			var item *acquire.ItemError
			if errors.As(err, &item) {
				t.Fatalf("err = %v, must not be scoped to one item", err)
			}
		})
	}
}

func TestOpenRedactsATokenInAnItemId(t *testing.T) {
	// An id the API sent becomes the key of anything that fails to read it.
	var recorded recorder
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		writeRefusal(t, w, http.StatusNotFound, "Not Found")
	}))
	defer server.Close()

	_, err := testClient(t, server.URL, Options{Token: "s3cret", MaxRetries: -1}).Open(context.Background(), "acme/docs", "s3cret", 0)
	_ = itemStatusError(t, err, http.StatusNotFound)
	if strings.Contains(err.Error(), "s3cret") || !strings.Contains(err.Error(), "***") {
		t.Fatalf("err = %v, want the id in the error redacted", err)
	}
}

func TestOpenReportsABrokenRefusalAsASourceFailure(t *testing.T) {
	// A refusal body that breaks mid-read is a transport failure, never an item failure.
	client := New(Options{
		APIBase:    "http://github.test",
		MaxRetries: -1,
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Body:       io.NopCloser(&brokenReader{chunk: []byte("boom"), err: errors.New("connection reset by peer")}),
				Header:     http.Header{},
			}, nil
		})},
	})

	_, err := client.Open(context.Background(), "acme/docs", "b1", 0)
	if err == nil || !acquire.IsSourceError(err) {
		t.Fatalf("err = %v, want a source failure for a broken refusal", err)
	}
	var item *acquire.ItemError
	if errors.As(err, &item) {
		t.Fatalf("err = %v, must not be scoped to the item", err)
	}
}

func TestReadAfterCloseReturnsAnError(t *testing.T) {
	isolatedTemp(t)
	limitSpool(t, 4)
	_, server := blobServer(t, "0123456789abcdef")
	defer server.Close()

	blob, err := testClient(t, server.URL, Options{}).Open(context.Background(), "acme/docs", "b1", 0)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := blob.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	if _, err := blob.Read(make([]byte, 4)); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Read after Close = %v, want os.ErrClosed", err)
	}
	if _, err := blob.ReadAt(make([]byte, 4), 0); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("ReadAt after Close = %v, want os.ErrClosed", err)
	}
}

func TestOpenRetriesAServerErrorAndSucceeds(t *testing.T) {
	isolatedTemp(t)
	var recorded recorder
	attempts := 0
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			writeRefusal(t, w, http.StatusBadGateway, "Server Error")

			return
		}
		_, _ = io.WriteString(w, "content")
	}))
	defer server.Close()

	blob, err := testClient(t, server.URL, Options{MaxRetries: 1}).Open(context.Background(), "acme/docs", "b1", 0)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = blob.Close() }()

	content, err := io.ReadAll(blob)
	if err != nil || string(content) != "content" {
		t.Fatalf("content = %q, %v", content, err)
	}
	if got := recorded.uris(); len(got) != 2 {
		t.Fatalf("requests = %v, want one attempt and one retry", got)
	}
}

func TestOpenReportsATransportFailureAsASourceFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := server.URL
	server.Close()

	_, err := testClient(t, url, Options{MaxRetries: -1}).Open(context.Background(), "acme/docs", "b1", 0)
	if err == nil || !acquire.IsSourceError(err) {
		t.Fatalf("err = %v, want an *acquire.SourceError for a transport failure", err)
	}
}

func TestOpenRefusesAnEmptyBlobId(t *testing.T) {
	client := testClient(t, "http://127.0.0.1:1", Options{})
	_, err := client.Open(context.Background(), "acme/docs", "  ", 0)
	if err == nil || !acquire.IsSourceError(err) || !strings.Contains(err.Error(), "blob id is empty") {
		t.Fatalf("err = %v, want the empty blob refusal", err)
	}
}

func TestNoGitExecutableIsNeeded(t *testing.T) {
	isolatedTemp(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/repos/acme/docs/git/ref/"):
			writeJSON(t, w, http.StatusOK, map[string]any{"object": map[string]any{"sha": "c1"}})
		case strings.HasPrefix(r.URL.Path, "/repos/acme/docs/git/trees/"):
			writeJSON(t, w, http.StatusOK, treeOf(false, blobEntry("a.md", "a1", 1)))
		default:
			_, _ = io.WriteString(w, "# A\n")
		}
	}))
	defer server.Close()

	// Nothing on PATH: the connector reaches the API over HTTP alone.
	t.Setenv("PATH", "")

	client := testClient(t, server.URL, Options{})
	commit, err := client.Resolve(context.Background(), "acme/docs", "main")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	listing, err := client.Tree(context.Background(), "acme/docs", commit, TreeOptions{Match: markdownOnly})
	if err != nil {
		t.Fatalf("tree: %v", err)
	}
	if len(listing.Items) != 1 {
		t.Fatalf("items = %+v", listing.Items)
	}
	blob, err := client.Open(context.Background(), "acme/docs", listing.Items[0].BlobSHA, 0)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = blob.Close() }()

	content, err := io.ReadAll(blob)
	if err != nil || string(content) != "# A\n" {
		t.Fatalf("content = %q, %v", content, err)
	}
}
