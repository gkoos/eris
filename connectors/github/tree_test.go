package github

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gkoos/eris/connectors/acquire"
)

// markdownOnly accepts Markdown files up to 20 bytes.
func markdownOnly(name string) (int64, bool) {
	return 20, strings.HasSuffix(name, ".md")
}

func itemKeys(listing acquire.Listing) []string {
	out := make([]string, 0, len(listing.Items))
	for _, item := range listing.Items {
		out = append(out, item.Key)
	}

	return out
}

// treeOf builds a tree response body from entries.
func treeOf(truncated bool, entries ...map[string]any) map[string]any {
	if entries == nil {
		entries = []map[string]any{}
	}

	return map[string]any{"sha": "t", "tree": entries, "truncated": truncated}
}

func blobEntry(path string, sha string, size int64) map[string]any {
	return map[string]any{"path": path, "type": "blob", "mode": "100644", "sha": sha, "size": size}
}

func TestTreeListsItemsInPathOrderWithTheirBlobs(t *testing.T) {
	var recorded recorder
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, treeOf(false,
			blobEntry("docs/b.md", "b1", 10),
			blobEntry("docs/a.md", "a1", 5),
			blobEntry("README.md", "r1", 3),
			blobEntry("notes.txt", "n1", 4),
			map[string]any{"path": "link.md", "type": "blob", "mode": "120000", "sha": "l1", "size": 7},
			map[string]any{"path": "vendor/sub", "type": "commit", "mode": "160000", "sha": "s1"},
			// A link or a submodule below a hidden folder is left out without being counted.
			map[string]any{"path": ".vendor/link.md", "type": "blob", "mode": "120000", "sha": "l2", "size": 1},
			map[string]any{"path": ".vendor/sub", "type": "commit", "mode": "160000", "sha": "s2"},
			blobEntry(".github/x.md", "h1", 1),
			blobEntry(".notes.md", "h2", 1),
			map[string]any{"path": "docs", "type": "tree", "mode": "040000", "sha": "t1"},
			blobEntry("big.md", "g1", 50),
		))
	}))
	defer server.Close()

	listing, err := testClient(t, server.URL, Options{}).Tree(context.Background(), "acme/docs", "c1", TreeOptions{Match: markdownOnly})
	if err != nil {
		t.Fatalf("tree: %v", err)
	}

	if got := itemKeys(listing); !slices.Equal(got, []string{"README.md", "docs/a.md", "docs/b.md"}) {
		t.Fatalf("keys = %v", got)
	}
	if !listing.Complete() {
		t.Fatalf("gaps = %v, want a complete listing", listing.Gaps)
	}
	want := acquire.Item{Key: "docs/b.md", Size: 10, BlobSHA: "b1"}
	if listing.Items[2] != want {
		t.Fatalf("item = %+v, want %+v", listing.Items[2], want)
	}

	wantSkipped := map[acquire.SkipReason]int{acquire.SkipLink: 1, acquire.SkipNotFile: 1, acquire.SkipTooLarge: 1}
	if len(listing.Skipped) != len(wantSkipped) {
		t.Fatalf("skipped = %v, want %v", listing.Skipped, wantSkipped)
	}
	for reason, count := range wantSkipped {
		if listing.Skipped[reason] != count {
			t.Fatalf("skipped = %v, want %v", listing.Skipped, wantSkipped)
		}
	}

	requests := recorded.seen()
	if len(requests) != 1 || requests[0].URI != "/repos/acme/docs/git/trees/c1?recursive=1" {
		t.Fatalf("requests = %+v, want the recursive tree of the commit alone", requests)
	}
}

func TestTreeAcceptsEveryFileWithoutMatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, treeOf(false, blobEntry("a.bin", "a1", 0), blobEntry("b.txt", "b1", 9)))
	}))
	defer server.Close()

	listing, err := testClient(t, server.URL, Options{}).Tree(context.Background(), "acme/docs", "c1", TreeOptions{})
	if err != nil {
		t.Fatalf("tree: %v", err)
	}
	if got := itemKeys(listing); !slices.Equal(got, []string{"a.bin", "b.txt"}) {
		t.Fatalf("keys = %v", got)
	}
	if listing.Items[0].Size != 0 || listing.Items[1].Size != 9 {
		t.Fatalf("items = %+v", listing.Items)
	}
}

func TestTreeRefusesAMalformedRepository(t *testing.T) {
	client := testClient(t, "http://127.0.0.1:1", Options{})
	_, err := client.Tree(context.Background(), "acme", "c1", TreeOptions{})
	if err == nil || !acquire.IsSourceError(err) || !strings.Contains(err.Error(), "owner/name") {
		t.Fatalf("err = %v, want the owner/name refusal", err)
	}
}

func TestTreeRejectsAResponseThatNamesNoTree(t *testing.T) {
	// A body with no tree in it must not read as an empty tree.
	bodies := map[string]string{
		"null":            "null",
		"empty object":    "{}",
		"no identity":     `{"tree":[],"truncated":false}`,
		"no entry list":   `{"sha":"t","truncated":false}`,
		"null entry list": `{"sha":"t","tree":null,"truncated":false}`,
	}

	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()

			listing, err := testClient(t, server.URL, Options{}).Tree(context.Background(), "acme/docs", "c1", TreeOptions{Match: markdownOnly})
			if err == nil || !acquire.IsSourceError(err) || !strings.Contains(err.Error(), "named no tree") {
				t.Fatalf("err = %v, want the empty answer refused", err)
			}
			if len(listing.Items) != 0 {
				t.Fatalf("listing = %+v, want no items", listing)
			}
		})
	}
}

func TestTreeRejectsMalformedBlobSizes(t *testing.T) {
	// A blob without a size, or with a negative one, must not pass as zero.
	bodies := map[string]string{
		"missing size":  `{"sha":"t","tree":[{"path":"a.md","type":"blob","mode":"100644","sha":"b1"}],"truncated":false}`,
		"null size":     `{"sha":"t","tree":[{"path":"a.md","type":"blob","mode":"100644","sha":"b1","size":null}],"truncated":false}`,
		"negative size": `{"sha":"t","tree":[{"path":"a.md","type":"blob","mode":"100644","sha":"b1","size":-1}],"truncated":false}`,
	}

	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()

			_, err := testClient(t, server.URL, Options{}).Tree(context.Background(), "acme/docs", "c1", TreeOptions{Match: markdownOnly})
			if err == nil || !acquire.IsSourceError(err) || !strings.Contains(err.Error(), "size") {
				t.Fatalf("err = %v, want the blob size refused", err)
			}
		})
	}
}

func TestTreeRejectsMalformedEntries(t *testing.T) {
	// A row that cannot be placed fails the whole tree.
	bodies := map[string]string{
		"null row":            `{"sha":"t","tree":[null],"truncated":false}`,
		"row with no type":    `{"sha":"t","tree":[{"path":"a.md","mode":"100644","sha":"b1","size":1}],"truncated":false}`,
		"row of unknown type": `{"sha":"t","tree":[{"path":"a.md","type":"symlink","mode":"100644","sha":"b1","size":1}],"truncated":false}`,
		"row with no path":    `{"sha":"t","tree":[{"type":"blob","mode":"100644","sha":"b1","size":1}],"truncated":false}`,
		"row with no id":      `{"sha":"t","tree":[{"path":"a.md","type":"blob","mode":"100644","size":1}],"truncated":false}`,
		"row with no mode":    `{"sha":"t","tree":[{"path":"a.md","type":"blob","sha":"b1","size":1}],"truncated":false}`,
	}

	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()

			listing, err := testClient(t, server.URL, Options{}).Tree(context.Background(), "acme/docs", "c1", TreeOptions{Match: markdownOnly})
			if err == nil || !acquire.IsSourceError(err) {
				t.Fatalf("err = %v, want a source failure for a malformed entry", err)
			}
			if len(listing.Items) != 0 {
				t.Fatalf("listing = %+v, want no items", listing)
			}
		})
	}
}

func TestTreeRejectsAResponseThatOmitsTruncated(t *testing.T) {
	// A missing completeness flag must not read as complete.
	bodies := map[string]string{
		"missing truncated": `{"sha":"t","tree":[]}`,
		"null truncated":    `{"sha":"t","tree":[],"truncated":null}`,
	}

	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()

			_, err := testClient(t, server.URL, Options{}).Tree(context.Background(), "acme/docs", "c1", TreeOptions{Match: markdownOnly})
			if err == nil || !acquire.IsSourceError(err) || !strings.Contains(err.Error(), "did not say whether it was complete") {
				t.Fatalf("err = %v, want the missing completeness flag refused", err)
			}
		})
	}
}

func TestTreeRedactsATokenQuotedInARefusal(t *testing.T) {
	// A malformed row can quote what a gateway echoed.
	bodies := map[string]string{
		"path": `{"sha":"t","tree":[{"path":"s3cret","type":"blob","mode":"100644","size":1}],"truncated":false}`,
		"type": `{"sha":"t","tree":[{"path":"a.md","type":"s3cret","mode":"100644","sha":"b1","size":1}],"truncated":false}`,
	}

	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()

			_, err := testClient(t, server.URL, Options{Token: "s3cret"}).Tree(context.Background(), "acme/docs", "c1", TreeOptions{Match: markdownOnly})
			if err == nil || !acquire.IsSourceError(err) {
				t.Fatalf("err = %v, want the malformed row refused", err)
			}
			if strings.Contains(err.Error(), "s3cret") || !strings.Contains(err.Error(), "***") {
				t.Fatalf("err = %v, want the quoted text redacted", err)
			}
		})
	}
}

func TestTreeAcceptsAWhitespaceOnlyPath(t *testing.T) {
	// A name may be a space: it is a valid Git path and not a missing one.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, treeOf(false, blobEntry(" ", "b1", 3)))
	}))
	defer server.Close()

	client := testClient(t, server.URL, Options{})
	listing, err := client.Tree(context.Background(), "acme/docs", "c1", TreeOptions{Match: markdownOnly})
	if err != nil {
		t.Fatalf("tree: %v", err)
	}
	if len(listing.Items) != 0 || !listing.Complete() {
		t.Fatalf("listing = %+v, want the file left to Match, not refused", listing)
	}

	listing, err = client.Tree(context.Background(), "acme/docs", "c1", TreeOptions{})
	if err != nil || len(listing.Items) != 1 || listing.Items[0].Key != " " {
		t.Fatalf("listing = %+v, %v, want the whitespace path listed as it is", listing, err)
	}
}

func TestTreeAcceptsACompleteEmptyTree(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, treeOf(false))
	}))
	defer server.Close()

	listing, err := testClient(t, server.URL, Options{}).Tree(context.Background(), "acme/docs", "c1", TreeOptions{Match: markdownOnly})
	if err != nil {
		t.Fatalf("tree: %v", err)
	}
	if len(listing.Items) != 0 || !listing.Complete() || len(listing.Gaps) != 0 {
		t.Fatalf("listing = %+v, want a complete listing of nothing", listing)
	}
}

func TestTreeReportsAnUnreachableCommitAsASourceFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeRefusal(t, w, http.StatusNotFound, "Not Found")
	}))
	defer server.Close()

	_, err := testClient(t, server.URL, Options{MaxRetries: -1}).Tree(context.Background(), "acme/docs", "gone", TreeOptions{})
	_ = statusError(t, err, http.StatusNotFound)
}

func TestTreeDescendsSubtreesWhenTheRecursiveAnswerIsTruncated(t *testing.T) {
	var recorded recorder
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		recursive := r.URL.Query().Has("recursive")
		switch {
		case r.URL.Path == "/repos/acme/docs/git/trees/c1" && recursive:
			// A truncated answer names part of the tree; none of it is trusted.
			writeJSON(t, w, http.StatusOK, treeOf(true, blobEntry("partial.md", "p1", 1)))
		case r.URL.Path == "/repos/acme/docs/git/trees/c1":
			writeJSON(t, w, http.StatusOK, treeOf(false,
				blobEntry("README.md", "r1", 1),
				map[string]any{"path": "docs", "type": "tree", "mode": "040000", "sha": "t1"},
				map[string]any{"path": ".hidden", "type": "tree", "mode": "040000", "sha": "h1"},
			))
		case r.URL.Path == "/repos/acme/docs/git/trees/t1" && recursive:
			writeJSON(t, w, http.StatusOK, treeOf(true, blobEntry("a.md", "a1", 1)))
		case r.URL.Path == "/repos/acme/docs/git/trees/t1":
			writeJSON(t, w, http.StatusOK, treeOf(false,
				blobEntry("a.md", "a1", 1),
				map[string]any{"path": "sub", "type": "tree", "mode": "040000", "sha": "t2"},
			))
		case r.URL.Path == "/repos/acme/docs/git/trees/t2" && recursive:
			writeJSON(t, w, http.StatusOK, treeOf(false, blobEntry("b.md", "b1", 1)))
		default:
			writeRefusal(t, w, http.StatusNotFound, "Not Found")
		}
	}))
	defer server.Close()

	listing, err := testClient(t, server.URL, Options{}).Tree(context.Background(), "acme/docs", "c1", TreeOptions{Match: markdownOnly})
	if err != nil {
		t.Fatalf("tree: %v", err)
	}
	if got := itemKeys(listing); !slices.Equal(got, []string{"README.md", "docs/a.md", "docs/sub/b.md"}) {
		t.Fatalf("keys = %v", got)
	}

	want := []string{
		"/repos/acme/docs/git/trees/c1?recursive=1",
		"/repos/acme/docs/git/trees/c1",
		"/repos/acme/docs/git/trees/t1?recursive=1",
		"/repos/acme/docs/git/trees/t1",
		"/repos/acme/docs/git/trees/t2?recursive=1",
	}
	if got := recorded.uris(); !slices.Equal(got, want) {
		t.Fatalf("requests = %v, want %v: a hidden subtree must not be listed", got, want)
	}
}

func TestTreeFailsWhenASubtreeCannotBeListed(t *testing.T) {
	var recorded recorder
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/acme/docs/git/trees/c1" && !r.URL.Query().Has("recursive") {
			writeJSON(t, w, http.StatusOK, treeOf(false,
				map[string]any{"path": "docs", "type": "tree", "mode": "040000", "sha": "t1"},
			))

			return
		}
		if r.URL.Path == "/repos/acme/docs/git/trees/c1" {
			writeJSON(t, w, http.StatusOK, treeOf(true, blobEntry("a.md", "a1", 1)))

			return
		}
		writeRefusal(t, w, http.StatusNotFound, "Not Found")
	}))
	defer server.Close()

	_, err := testClient(t, server.URL, Options{MaxRetries: -1}).Tree(context.Background(), "acme/docs", "c1", TreeOptions{Match: markdownOnly})
	if err == nil || !acquire.IsSourceError(err) {
		t.Fatalf("err = %v, want a source failure for an unlistable subtree", err)
	}
	if len(recorded.uris()) < 3 {
		t.Fatalf("requests = %v, want the subtree attempt", recorded.uris())
	}
}

func TestTreeFailsOnATruncatedLevel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, treeOf(true, blobEntry("a.md", "a1", 1)))
	}))
	defer server.Close()

	_, err := testClient(t, server.URL, Options{}).Tree(context.Background(), "acme/docs", "c1", TreeOptions{Match: markdownOnly})
	if err == nil || !acquire.IsSourceError(err) || !strings.Contains(err.Error(), "single tree level") {
		t.Fatalf("err = %v, want a source failure for a level too large to list", err)
	}
}

func TestTreeStopsAtTheDepthLimit(t *testing.T) {
	var recorded recorder
	next := 0
	server := httptest.NewServer(recorded.wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("recursive") {
			writeJSON(t, w, http.StatusOK, treeOf(true, blobEntry("a.md", "a1", 1)))

			return
		}
		next++
		writeJSON(t, w, http.StatusOK, treeOf(false,
			map[string]any{"path": "sub", "type": "tree", "mode": "040000", "sha": "d" + strconv.Itoa(next)},
		))
	}))
	defer server.Close()

	_, err := testClient(t, server.URL, Options{}).Tree(context.Background(), "acme/docs", "c1", TreeOptions{Match: markdownOnly})
	if err == nil || !acquire.IsSourceError(err) || !strings.Contains(err.Error(), "nested deeper") {
		t.Fatalf("err = %v, want the depth limit refusal", err)
	}
	if got := len(recorded.uris()); got > 2*maxTreeDepth+2 {
		t.Fatalf("requests = %d, want the walk stopped at the depth limit", got)
	}
}
