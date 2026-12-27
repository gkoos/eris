package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// confluenceStubSite answers the calls a direct Confluence crawl makes for its pages:
// comments, children, users and the pages themselves.
func confluenceStubSite(t *testing.T) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/footer-comments"), strings.HasSuffix(r.URL.Path, "/direct-children"):
			_, _ = w.Write([]byte(`{"results":[],"_links":{}}`))
		case r.URL.Path == "/wiki/rest/api/user":
			_, _ = w.Write([]byte(`{"accountId":"u1","displayName":"Stub Author"}`))
		case r.URL.Path == "/wiki/rest/api/search":
			_, _ = w.Write([]byte(`{"results":[],"totalSize":0}`))
		case strings.HasPrefix(r.URL.Path, "/wiki/api/v2/pages/"):
			id := strings.TrimPrefix(r.URL.Path, "/wiki/api/v2/pages/")
			_, _ = w.Write([]byte(`{"id":"` + id + `","title":"Stub Page ` + id + `","status":"current",` +
				`"authorId":"u1","createdAt":"2026-01-05T09:00:00Z",` +
				`"version":{"number":1,"createdAt":"2026-01-06T10:30:00Z","authorId":"u1"},` +
				`"body":{"atlas_doc_format":{"value":"{\"type\":\"doc\",\"version\":1,\"content\":[{\"type\":\"paragraph\",\"content\":[{\"type\":\"text\",\"text\":\"stub apricot body\"}]}]}"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	return server
}

func TestIndexReadsAConfluenceSourceFromTheCommandLine(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("CONFLUENCE_USERNAME", "user")
	t.Setenv("CONFLUENCE_TOKEN", "s3cret")
	t.Setenv("CONFLUENCE_AUTH_MODE", "classic")
	server := confluenceStubSite(t)
	seed := server.URL + "/wiki/spaces/DOCS/pages/1001/Page"

	dbPath := filepath.Join(t.TempDir(), "index.db")
	app := newTestApp(t)

	var out string
	_ = captureStderr(t, func() {
		out = captureStdout(t, func() {
			exit := app.Run([]string{"index", "--source", "corp:confluence=" + seed, "--db", dbPath, "--skip-embeddings", "--json"})
			if exit != exitCodeOK {
				t.Fatalf("index exit code: %d", exit)
			}
		})
	})

	var payload struct {
		Sources   []map[string]any `json:"sources"`
		PageCount int              `json:"pageCount"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out)
	}
	if len(payload.Sources) != 1 {
		t.Fatalf("sources = %+v, want one", payload.Sources)
	}
	source := payload.Sources[0]
	if source["type"] != "confluence" || source["outcome"] != "success" || payload.PageCount != 1 {
		t.Fatalf("result = %+v, want one indexed confluence page", source)
	}
	seeds, _ := source["seeds"].([]any)
	if len(seeds) != 1 || seeds[0] != seed {
		t.Fatalf("seeds = %v, want the configured seed", source["seeds"])
	}
	if strings.Contains(out, "s3cret") {
		t.Fatal("the token must never reach the output")
	}

	// The indexed text is readable from the index with the origin gone.
	server.Close()
	_ = captureStdout(t, func() {
		if exit := app.Run([]string{"query", "--q", "apricot", "--db", dbPath, "--mode", "lexical", "--json"}); exit != exitCodeOK {
			t.Fatalf("query exit code: %d", exit)
		}
	})
}

func TestIndexMergesRepeatedConfluenceSourceFlags(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("CONFLUENCE_USERNAME", "user")
	t.Setenv("CONFLUENCE_TOKEN", "s3cret")
	t.Setenv("CONFLUENCE_AUTH_MODE", "classic")
	server := confluenceStubSite(t)
	first := server.URL + "/wiki/spaces/DOCS/pages/1001/Page"
	second := server.URL + "/wiki/spaces/DOCS/pages/2001/Page"

	dbPath := filepath.Join(t.TempDir(), "index.db")
	app := newTestApp(t)

	var out string
	_ = captureStderr(t, func() {
		out = captureStdout(t, func() {
			exit := app.Run([]string{"index",
				"--source", "corp:confluence=" + first,
				"--source", "corp:confluence=" + second,
				"--db", dbPath, "--skip-embeddings", "--json"})
			if exit != exitCodeOK {
				t.Fatalf("index exit code: %d", exit)
			}
		})
	})

	var payload struct {
		Sources   []map[string]any `json:"sources"`
		PageCount int              `json:"pageCount"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out)
	}
	if len(payload.Sources) != 1 || payload.PageCount != 2 {
		t.Fatalf("sources = %+v, pages = %d, want one source with both seeds", payload.Sources, payload.PageCount)
	}
	seeds, _ := payload.Sources[0]["seeds"].([]any)
	if len(seeds) != 2 || seeds[0] != first || seeds[1] != second {
		t.Fatalf("seeds = %v, want both seeds in order", payload.Sources[0]["seeds"])
	}
}

func TestIndexRefusesAConfluenceSourceWithoutASeed(t *testing.T) {
	app := newTestApp(t)
	dbPath := filepath.Join(t.TempDir(), "index.db")

	stderr := captureStderr(t, func() {
		exit := app.Run([]string{"index", "--source", "corp:confluence=", "--db", dbPath})
		if exit != exitCodeInvalidUsage {
			t.Fatalf("exit code = %d, want a refusal", exit)
		}
	})
	if !strings.Contains(stderr, "id:confluence=<seed URL>") {
		t.Fatalf("stderr = %q, want the expected form named", stderr)
	}
}
