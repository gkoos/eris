package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// githubStubAPI answers the calls a github source makes: the branch, a commit by SHA, its
// tree and the blobs of the tree.
func githubStubAPI(t *testing.T) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/git/ref/heads/main"):
			_ = json.NewEncoder(w).Encode(map[string]any{"object": map[string]any{"sha": "c1", "type": "commit"}})
		case strings.Contains(r.URL.Path, "/git/commits/"):
			parts := strings.Split(r.URL.Path, "/")
			_ = json.NewEncoder(w).Encode(map[string]any{"sha": parts[len(parts)-1]})
		case strings.Contains(r.URL.Path, "/git/trees/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"sha": "c1", "truncated": false, "tree": []map[string]any{
				{"path": "docs/a.md", "type": "blob", "mode": "100644", "sha": "b1", "size": 14},
			}})
		default:
			_, _ = w.Write([]byte("# A\n\napricot"))
		}
	}))
	t.Cleanup(server.Close)

	return server
}

func TestIndexReadsAGitHubSourceFromTheCommandLine(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("GITHUB_TOKEN", "s3cret")
	server := githubStubAPI(t)
	t.Setenv("ERIS_GITHUB_API_URL", server.URL)

	dbPath := filepath.Join(t.TempDir(), "index.db")
	app := newTestApp(t)

	var out string
	_ = captureStderr(t, func() {
		out = captureStdout(t, func() {
			exit := app.Run([]string{"index", "--source", "gh:github=acme/docs@main", "--db", dbPath, "--skip-embeddings", "--json"})
			if exit != exitCodeOK {
				t.Fatalf("index exit code: %d", exit)
			}
		})
	})

	var payload struct {
		Sources    []map[string]any `json:"sources"`
		PageCount  int              `json:"pageCount"`
		Documents  map[string]any   `json:"documents"`
		Embeddings map[string]any   `json:"embedding"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}
	if len(payload.Sources) != 1 {
		t.Fatalf("sources = %+v, want one", payload.Sources)
	}
	source := payload.Sources[0]
	if source["type"] != "github" || source["repository"] != "acme/docs" || source["branch"] != "main" || source["commitSha"] != "c1" {
		t.Fatalf("source = %+v, want the github source reported", source)
	}
	if source["outcome"] != "success" || payload.PageCount != 1 {
		t.Fatalf("result = %+v, want one document indexed", payload)
	}
	if strings.Contains(out, "s3cret") {
		t.Fatal("the token must never reach the output")
	}

	// The indexed text is readable from the index, with the origin no longer needed.
	server.Close()
	_ = captureStdout(t, func() {
		if exit := app.Run([]string{"query", "--q", "apricot", "--db", dbPath, "--mode", "lexical", "--json"}); exit != exitCodeOK {
			t.Fatalf("query exit code: %d", exit)
		}
	})
}

func TestIndexRefusesAGitHubSourceWithoutARepositoryAndBranch(t *testing.T) {
	app := newTestApp(t)
	dbPath := filepath.Join(t.TempDir(), "index.db")

	stderr := captureStderr(t, func() {
		exit := app.Run([]string{"index", "--source", "gh:github=acme/docs", "--db", dbPath})
		if exit != exitCodeInvalidUsage {
			t.Fatalf("exit code = %d, want a refusal", exit)
		}
	})
	if !strings.Contains(stderr, "owner/name@branch") {
		t.Fatalf("stderr = %q, want the expected form named", stderr)
	}
}

func TestIndexReadsAPinnedGitHubCommitFromTheConfigFile(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("GITHUB_TOKEN", "s3cret")
	server := githubStubAPI(t)
	t.Setenv("ERIS_GITHUB_API_URL", server.URL)
	pinned := strings.Repeat("d4", 20)

	dbPath := filepath.Join(t.TempDir(), "index.db")
	configPath := writeConfigFile(t, "db:\n  path: '"+filepath.ToSlash(dbPath)+"'\nembedding:\n  provider: \"bow-local\"\nsources:\n"+
		"  - id: \"gh\"\n    type: \"github\"\n    repository: \"acme/docs\"\n    commit: \""+pinned+"\"\n")
	app := newTestApp(t)

	payload := runJSON(t, app, "index", "--config", configPath, "--skip-embeddings", "--json")
	sources, _ := payload["sources"].([]any)
	if len(sources) != 1 {
		t.Fatalf("sources = %+v, want one", payload["sources"])
	}
	source, _ := sources[0].(map[string]any)
	if source["commit"] != pinned || source["commitSha"] != pinned {
		t.Fatalf("source = %+v, want the pinned commit reported", source)
	}
	if _, ok := source["branch"]; ok {
		t.Fatalf("source = %+v, a pinned source reports no branch", source)
	}
}
