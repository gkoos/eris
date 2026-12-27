package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// erisRun is one finished indexer CLI invocation.
type erisRun struct {
	exit   int
	stdout string
	stderr string
}

func (r erisRun) describe() string {
	return fmt.Sprintf("exit %d\nstdout:\n%s\nstderr:\n%s", r.exit, r.stdout, r.stderr)
}

// payload decodes the JSON document the CLI printed on stdout.
func (r erisRun) payload(t *testing.T) map[string]any {
	t.Helper()

	var payload map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &payload); err != nil {
		t.Fatalf("indexer stdout is not JSON: %v\n%s", err, r.describe())
	}

	return payload
}

// sourceResult finds the entry of one source in an index run's sources array.
func (r erisRun) sourceResult(t *testing.T, sourceID string) map[string]any {
	t.Helper()

	entries, _ := r.payload(t)["sources"].([]any)
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		if entry["id"] == sourceID {
			return entry
		}
	}
	t.Fatalf("index run reports no source %q: %s", sourceID, r.describe())

	return nil
}

// runIndexer runs the pinned indexer CLI. The env entries are added after the test
// process environment, so they win; an entry such as "GITHUB_TOKEN=" clears it.
func runIndexer(t *testing.T, env []string, args ...string) erisRun {
	t.Helper()

	cmd := exec.Command(indexerBinary(t), args...)
	cmd.Env = append(append(os.Environ(), "ERIS_EMBEDDING_PROVIDER=bow-local"), env...)

	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err := cmd.Run()
	run := erisRun{stdout: stdout.String(), stderr: stderr.String()}
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run indexer %v: %v", args, err)
		}
		run.exit = exitErr.ExitCode()
	}

	return run
}

// mustIndex runs the indexer and fails the test unless it exits zero.
func mustIndex(t *testing.T, env []string, args ...string) erisRun {
	t.Helper()

	run := runIndexer(t, env, args...)
	if run.exit != 0 {
		t.Fatalf("indexer %v failed: %s", args, run.describe())
	}

	return run
}

// sourceState reads the committed result of one source through the read-only lookup.
func sourceState(t *testing.T, dbPath string, sourceID string) map[string]any {
	t.Helper()

	payload := mustIndex(t, nil, "stats", "--source", sourceID, "--db", dbPath, "--json").payload(t)
	source, ok := payload["source"].(map[string]any)
	if !ok {
		t.Fatalf("stats --source %s carries no source record: %v", sourceID, payload)
	}

	return source
}

// statsPayload reads the whole-index statistics through the CLI, as the stats tool
// returns them.
func statsPayload(t *testing.T, dbPath string) map[string]any {
	t.Helper()

	stats, ok := mustIndex(t, nil, "stats", "--db", dbPath, "--json").payload(t)["stats"].(map[string]any)
	if !ok {
		t.Fatalf("stats payload carries no stats object for %s", dbPath)
	}

	return stats
}

// searchRows runs eris.search and returns the result rows in rank order.
func searchRows(t *testing.T, session *mcpSession, id int, args map[string]any) []map[string]any {
	t.Helper()

	payload := toolPayload(t, session.call(id, "eris.search", args))
	raw, present := payload["results"]
	if !present {
		t.Fatalf("payload carries no results field: %v", payload)
	}
	rows := []map[string]any{}
	items, _ := raw.([]any)
	for _, item := range items {
		row, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("result row is not an object: %v", item)
		}
		rows = append(rows, row)
	}

	return rows
}

// getDocument reads one document through eris.get_document and returns the payload.
func getDocument(t *testing.T, session *mcpSession, id int, documentID string) map[string]any {
	t.Helper()

	return toolPayload(t, session.call(id, "eris.get_document", map[string]any{"documentId": documentID}))
}

// expectToolError runs a tool call that must fail, and checks the message mentions want.
func expectToolError(t *testing.T, session *mcpSession, id int, tool string, args map[string]any, want string) string {
	t.Helper()

	text, isError := toolResult(t, session.call(id, tool, args))
	if !isError {
		t.Fatalf("%s %v must fail, got: %s", tool, args, text)
	}
	if want != "" && !strings.Contains(text, want) {
		t.Fatalf("%s %v = %q, want a message mentioning %q", tool, args, text, want)
	}

	return text
}

// listSourcesByID runs eris.list_sources and returns the entries by source id.
func listSourcesByID(t *testing.T, session *mcpSession, id int) map[string]map[string]any {
	t.Helper()

	payload := toolPayload(t, session.call(id, "eris.list_sources", map[string]any{}))
	entries, ok := payload["sources"].([]any)
	if !ok {
		t.Fatalf("list_sources payload carries no sources array: %v", payload)
	}
	byID := map[string]map[string]any{}
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		byID[fmt.Sprint(entry["id"])] = entry
	}

	return byID
}

// fakeGitHub serves one repository from memory: each branch points at a commit, each
// commit maps a path to the blob id of its content, and each blob id carries its
// content. It records every request, so a test can tell which calls a run made, and can
// refuse or abort one thing at a time.
type fakeGitHub struct {
	mu       sync.Mutex
	branches map[string]string
	commits  map[string]map[string]string
	blobs    map[string]string
	sizes    map[string]int64
	refusing map[string]int
	aborting map[string]bool
	requests []string
	server   *httptest.Server
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()

	api := &fakeGitHub{
		branches: map[string]string{},
		commits:  map[string]map[string]string{},
		blobs:    map[string]string{},
		sizes:    map[string]int64{},
		refusing: map[string]int{},
		aborting: map[string]bool{},
	}
	api.server = httptest.NewServer(http.HandlerFunc(api.handle))
	t.Cleanup(api.server.Close)

	return api
}

// env points an indexer run at the fake API with a token.
func (g *fakeGitHub) env() []string {
	return []string{"ERIS_GITHUB_API_URL=" + g.server.URL, "GITHUB_TOKEN=test-token"}
}

// publish makes a commit of the given files the tip of a branch, with a blob id
// derived from the content.
func (g *fakeGitHub) publish(branch string, commit string, files map[string]string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	tree := make(map[string]string, len(files))
	for path, content := range files {
		sum := sha256.Sum256([]byte(content))
		sha := hex.EncodeToString(sum[:])[:12]
		g.blobs[sha] = content
		tree[path] = sha
	}
	g.commits[commit] = tree
	g.branches[branch] = commit
}

// blobOf is the blob id a path has in a commit.
func (g *fakeGitHub) blobOf(commit string, path string) string {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.commits[commit][path]
}

// reportSize overrides the size the tree reports for one path, so an oversized entry
// can be listed without holding its bytes.
func (g *fakeGitHub) reportSize(path string, size int64) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.sizes[path] = size
}

// refuse answers every request for one thing with a status: "ref:<branch>",
// "tree:<commit>" or "blob:<sha>".
func (g *fakeGitHub) refuse(key string, status int) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.refusing[key] = status
}

// abort drops the connection for one thing, as a network outage does.
func (g *fakeGitHub) abort(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.aborting[key] = true
}

// allow lets one thing through again.
func (g *fakeGitHub) allow(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	delete(g.refusing, key)
	delete(g.aborting, key)
}

// askedOfKind lists the requests of one kind so far: "ref", "tree" or "blob".
func (g *fakeGitHub) askedOfKind(kind string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	out := []string{}
	for _, request := range g.requests {
		if strings.HasPrefix(request, kind+" ") {
			out = append(out, request)
		}
	}

	return out
}

func (g *fakeGitHub) handle(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()

	path := r.URL.Path
	if index := strings.Index(path, "/git/"); index >= 0 {
		path = path[index+len("/git/"):]
	}
	switch {
	case strings.HasPrefix(path, "ref/heads/"):
		branch := strings.TrimPrefix(path, "ref/heads/")
		g.requests = append(g.requests, "ref "+branch)
		if g.aborting["ref:"+branch] {
			panic(http.ErrAbortHandler)
		}
		if status, ok := g.refusing["ref:"+branch]; ok {
			writeFakeJSON(w, status, map[string]any{"message": "ref refused"})

			return
		}
		commit, ok := g.branches[branch]
		if !ok {
			writeFakeJSON(w, http.StatusNotFound, map[string]any{"message": "No commit found for the ref " + branch})

			return
		}
		writeFakeJSON(w, http.StatusOK, map[string]any{"object": map[string]any{"sha": commit, "type": "commit"}})
	case strings.HasPrefix(path, "trees/"):
		commit := strings.TrimPrefix(path, "trees/")
		g.requests = append(g.requests, "tree "+commit)
		if g.aborting["tree:"+commit] {
			panic(http.ErrAbortHandler)
		}
		if status, ok := g.refusing["tree:"+commit]; ok {
			writeFakeJSON(w, status, map[string]any{"message": "tree refused"})

			return
		}
		tree, ok := g.commits[commit]
		if !ok {
			writeFakeJSON(w, http.StatusNotFound, map[string]any{"message": "Not Found"})

			return
		}
		writeFakeJSON(w, http.StatusOK, map[string]any{"sha": commit, "tree": g.treeEntries(tree), "truncated": false})
	case strings.HasPrefix(path, "blobs/"):
		sha := strings.TrimPrefix(path, "blobs/")
		g.requests = append(g.requests, "blob "+sha)
		if g.aborting["blob:"+sha] {
			panic(http.ErrAbortHandler)
		}
		if status, ok := g.refusing["blob:"+sha]; ok {
			writeFakeJSON(w, status, map[string]any{"message": "blob refused"})

			return
		}
		content, ok := g.blobs[sha]
		if !ok {
			writeFakeJSON(w, http.StatusNotFound, map[string]any{"message": "Not Found"})

			return
		}
		_, _ = io.WriteString(w, content)
	default:
		writeFakeJSON(w, http.StatusNotFound, map[string]any{"message": "Not Found"})
	}
}

// treeEntries renders a commit's files in path order.
func (g *fakeGitHub) treeEntries(tree map[string]string) []map[string]any {
	paths := make([]string, 0, len(tree))
	for path := range tree {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	entries := make([]map[string]any, 0, len(paths))
	for _, path := range paths {
		sha := tree[path]
		size := int64(len(g.blobs[sha]))
		if override, ok := g.sizes[path]; ok {
			size = override
		}
		entries = append(entries, map[string]any{
			"path": path, "type": "blob", "mode": "100644", "sha": sha, "size": size,
		})
	}

	return entries
}

func writeFakeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// fakeConfluenceSpace is the space key every fake page reports.
const fakeConfluenceSpace = "DOCS"

// fakeConfluenceSpaceID is the numeric space id the fake pages carry.
const fakeConfluenceSpaceID = "s1"

type fakeConfluencePage struct {
	title            string
	body             string
	version          int
	status           string
	authorID         string
	createdAt        string
	versionCreatedAt string
}

// fakeConfluence serves a small Confluence site from memory for the direct crawler:
// pages, their children, footer comments, spaces and user display names. Each failure
// injector makes one request fail, so a test can break one thing at a time.
type fakeConfluence struct {
	mu              sync.Mutex
	pages           map[int64]*fakeConfluencePage
	children        map[int64][]int64
	spaces          map[string]string
	users           map[string]string
	failingPages    map[int64]int
	failingChildren map[int64]int
	authStatus      int
	server          *httptest.Server
}

func newFakeConfluence(t *testing.T) *fakeConfluence {
	t.Helper()

	api := &fakeConfluence{
		pages:           map[int64]*fakeConfluencePage{},
		children:        map[int64][]int64{},
		spaces:          map[string]string{fakeConfluenceSpaceID: fakeConfluenceSpace},
		users:           map[string]string{"u1": "Ada Lovelace", "u2": "Grace Hopper"},
		failingPages:    map[int64]int{},
		failingChildren: map[int64]int{},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /wiki/api/v2/pages/{id}", api.handlePage)
	mux.HandleFunc("GET /wiki/api/v2/pages/{id}/footer-comments", api.handleComments)
	mux.HandleFunc("GET /wiki/api/v2/footer-comments/{id}/children", api.handleCommentChildren)
	mux.HandleFunc("GET /wiki/api/v2/pages/{id}/direct-children", api.handleChildren)
	mux.HandleFunc("GET /wiki/api/v2/spaces/{id}", api.handleSpace)
	mux.HandleFunc("GET /wiki/rest/api/user", api.handleUser)
	mux.HandleFunc("GET /wiki/rest/api/search", api.handleSearch)

	api.server = httptest.NewServer(mux)
	t.Cleanup(api.server.Close)

	return api
}

// env points an indexer run at the fake site with classic credentials.
func (f *fakeConfluence) env() []string {
	return []string{
		"CONFLUENCE_USERNAME=ada@example.test",
		"CONFLUENCE_TOKEN=test-token",
		"CONFLUENCE_AUTH_MODE=classic",
	}
}

// host is the lower-cased host the crawler records for the fake site, port included.
func (f *fakeConfluence) host() string {
	return strings.TrimPrefix(f.server.URL, "http://")
}

// seedURL is a seed page URL on the fake site.
func (f *fakeConfluence) seedURL(id int64) string {
	return fmt.Sprintf("%s/wiki/spaces/%s/pages/%d/Page", f.server.URL, fakeConfluenceSpace, id)
}

// documentID is the documentId the index gives a page of the given source.
func (f *fakeConfluence) documentID(sourceID string, pageID int64) string {
	return sourceID + "/" + f.host() + "/" + strconv.FormatInt(pageID, 10)
}

// setPage stores a page with version 1 and the default author and timestamps.
func (f *fakeConfluence) setPage(id int64, title string, body string) {
	f.setPageVersion(id, title, body, 1)
}

// setPageVersion stores a page at the given version.
func (f *fakeConfluence) setPageVersion(id int64, title string, body string, version int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.pages[id] = &fakeConfluencePage{
		title:            title,
		body:             body,
		version:          version,
		authorID:         "u1",
		createdAt:        "2026-01-05T09:00:00Z",
		versionCreatedAt: "2026-01-06T10:30:00Z",
	}
}

// setChildren makes a page list the given child pages.
func (f *fakeConfluence) setChildren(parent int64, children ...int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.children[parent] = children
}

// failPage makes every request for one page answer with the status.
func (f *fakeConfluence) failPage(id int64, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.failingPages[id] = status
}

// allowPage lets a page answer again.
func (f *fakeConfluence) allowPage(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.failingPages, id)
}

// setAuthStatus makes every request answer with the status, as expired credentials do.
func (f *fakeConfluence) setAuthStatus(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.authStatus = status
}

func (f *fakeConfluence) failure(w http.ResponseWriter) bool {
	f.mu.Lock()
	status := f.authStatus
	f.mu.Unlock()
	if status != 0 {
		writeFakeJSON(w, status, map[string]any{"message": "credentials rejected"})

		return true
	}

	return false
}

func (f *fakeConfluence) handlePage(w http.ResponseWriter, r *http.Request) {
	if f.failure(w) {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)

	f.mu.Lock()
	defer f.mu.Unlock()
	if status, ok := f.failingPages[id]; ok {
		writeFakeJSON(w, status, map[string]any{"message": "page request failed"})

		return
	}
	page := f.pages[id]
	if page == nil {
		writeFakeJSON(w, http.StatusNotFound, map[string]any{"message": "Page not found"})

		return
	}
	status := page.status
	if status == "" {
		status = "current"
	}
	writeFakeJSON(w, http.StatusOK, map[string]any{
		"id": r.PathValue("id"), "title": page.title, "status": status,
		"authorId": page.authorID, "createdAt": page.createdAt, "spaceId": fakeConfluenceSpaceID,
		"version": map[string]any{
			"number": page.version, "createdAt": page.versionCreatedAt, "authorId": page.authorID,
		},
		"body": map[string]any{"atlas_doc_format": map[string]any{"value": page.body}},
	})
}

func (f *fakeConfluence) handleComments(w http.ResponseWriter, r *http.Request) {
	if f.failure(w) {
		return
	}
	writeFakeJSON(w, http.StatusOK, map[string]any{"results": []any{}, "_links": map[string]any{}})
}

func (f *fakeConfluence) handleCommentChildren(w http.ResponseWriter, r *http.Request) {
	if f.failure(w) {
		return
	}
	writeFakeJSON(w, http.StatusOK, map[string]any{"results": []any{}, "_links": map[string]any{}})
}

func (f *fakeConfluence) handleChildren(w http.ResponseWriter, r *http.Request) {
	if f.failure(w) {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)

	f.mu.Lock()
	defer f.mu.Unlock()
	if status, ok := f.failingChildren[id]; ok {
		writeFakeJSON(w, status, map[string]any{"message": "children request failed"})

		return
	}
	results := []map[string]any{}
	for _, child := range f.children[id] {
		results = append(results, map[string]any{"id": strconv.FormatInt(child, 10), "type": "page"})
	}
	writeFakeJSON(w, http.StatusOK, map[string]any{"results": results, "_links": map[string]any{}})
}

func (f *fakeConfluence) handleSpace(w http.ResponseWriter, r *http.Request) {
	if f.failure(w) {
		return
	}
	id := r.PathValue("id")

	f.mu.Lock()
	defer f.mu.Unlock()
	key, ok := f.spaces[id]
	if !ok {
		writeFakeJSON(w, http.StatusNotFound, map[string]any{"message": "Space not found"})

		return
	}
	writeFakeJSON(w, http.StatusOK, map[string]any{"id": id, "key": key})
}

func (f *fakeConfluence) handleUser(w http.ResponseWriter, r *http.Request) {
	if f.failure(w) {
		return
	}
	accountID := r.URL.Query().Get("accountId")

	f.mu.Lock()
	defer f.mu.Unlock()
	if name, ok := f.users[accountID]; ok {
		writeFakeJSON(w, http.StatusOK, map[string]any{"accountId": accountID, "displayName": name})

		return
	}
	writeFakeJSON(w, http.StatusNotFound, map[string]any{"message": "User not found"})
}

func (f *fakeConfluence) handleSearch(w http.ResponseWriter, r *http.Request) {
	if f.failure(w) {
		return
	}
	writeFakeJSON(w, http.StatusOK, map[string]any{"results": []any{}, "totalSize": 0})
}

// confluenceADF builds an Atlas doc format document from plain paragraphs.
func confluenceADF(paragraphs ...string) string {
	parts := make([]string, 0, len(paragraphs))
	for _, paragraph := range paragraphs {
		parts = append(parts, `{"type":"paragraph","content":[{"type":"text","text":`+strconv.Quote(paragraph)+`}]}`)
	}

	return `{"type":"doc","version":1,"content":[` + strings.Join(parts, ",") + `]}`
}

// confluenceLinkADF builds a document whose one paragraph links to the given pages.
func confluenceLinkADF(text string, targetIDs ...int64) string {
	parts := make([]string, 0, len(targetIDs))
	for _, id := range targetIDs {
		href := fmt.Sprintf("/spaces/%s/pages/%d/Page", fakeConfluenceSpace, id)
		label := text + strconv.FormatInt(id, 10)
		parts = append(parts, `{"type":"text","text":`+strconv.Quote(label)+`,"marks":[{"type":"link","attrs":{"href":`+strconv.Quote(href)+`}}]}`)
	}

	return `{"type":"doc","version":1,"content":[{"type":"paragraph","content":[` + strings.Join(parts, ",") + `]}]}`
}

// requireField checks one scalar field of a payload object.
func requireField(t *testing.T, label string, object map[string]any, key string, want any) {
	t.Helper()

	if got := object[key]; got != want {
		t.Fatalf("%s: %s = %v, want %v (object: %v)", label, key, got, want, object)
	}
}

// requireAbsent checks that an optional field is omitted.
func requireAbsent(t *testing.T, label string, object map[string]any, key string) {
	t.Helper()

	if value, present := object[key]; present {
		t.Fatalf("%s: %s must be absent, got %v", label, key, value)
	}
}

// writeFiles creates files under dir, making subdirectories as needed, and returns dir.
func writeFiles(t *testing.T, dir string, files map[string]string) string {
	t.Helper()

	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("create %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	return dir
}

// writeExportCorpus writes a confluence2md export: one page that carries a version,
// one that carries only a modification time, and one with two sections for grouping.
func writeExportCorpus(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	pages := map[string]map[string]any{
		"2001": {
			"local_path": "apple.md", "title": "Apple Runbook", "space_key": "ENG",
			"version": 7, "last_modified_at": "2026-02-10T10:00:00Z",
			"source_url":      "https://example.test/pages/2001",
			"canonical_url":   "https://example.test/pages/2001-canonical",
			"created_by_name": "Ada Lovelace", "last_modified_by_name": "Ada Lovelace",
		},
		"2002": {
			"local_path": "oncall.md", "title": "On-call Handbook", "space_key": "OPS",
			"last_modified_at": "2025-01-05T08:00:00Z",
			"source_url":       "https://example.test/pages/2002",
			"created_by_name":  "Grace Hopper", "last_modified_by_name": "Ada Lovelace",
		},
		"2003": {
			"local_path": "deploy.md", "title": "Deployment Runbook", "space_key": "ENG",
			"last_modified_at": "2026-03-01T09:00:00Z",
			"source_url":       "https://example.test/pages/2003",
			"created_by_name":  "Ada Lovelace", "last_modified_by_name": "Grace Hopper",
		},
	}
	metadata, err := json.MarshalIndent(map[string]any{
		"last_completed_crawl_completed_at": "2026-02-01T00:00:00Z",
		"pages":                             pages,
	}, "", "  ")
	if err != nil {
		t.Fatalf("marshal metadata: %v", err)
	}

	writeFiles(t, dir, map[string]string{
		"metadata.json": string(metadata),
		"apple.md":      "# Apple Runbook\n\nThe apple rotation happens on Mondays.\n",
		"oncall.md":     "# On-call Handbook\n\nEscalate the apple incident to the ops channel.\n",
		"deploy.md":     "# Deployment Runbook\n\nIntro text.\n\n## Rollback\n\nSteps to undo the deployment.\n",
	})

	return dir
}
