package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/gkoos/eris/connectors/github"
	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/embedding/embeddingtest"
	"github.com/gkoos/eris/internal/indexer"
)

const testRepo = "acme/docs"

// fakeGitHub serves one repository from memory: each branch points at a commit, each commit
// maps a path to the blob id of its content, and each blob id carries its content. It records
// every request, so a test can tell which calls a run made, and can refuse or abort one thing
// at a time.
type fakeGitHub struct {
	mu       sync.Mutex
	branches map[string]string
	commits  map[string]map[string]string
	blobs    map[string]string
	refusing map[string]int
	aborting map[string]bool
	truncate bool
	requests []string
	onTree   func()
	server   *httptest.Server
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()

	api := &fakeGitHub{
		branches: map[string]string{},
		commits:  map[string]map[string]string{},
		blobs:    map[string]string{},
		refusing: map[string]int{},
		aborting: map[string]bool{},
	}
	api.server = httptest.NewServer(http.HandlerFunc(api.handle))
	t.Cleanup(api.server.Close)

	return api
}

// publish makes a commit of the given files the tip of a branch.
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

// refuse answers every request for one thing with a status: "ref:<branch>", "tree:<commit>"
// or "blob:<sha>".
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

// truncateTrees makes every tree answer truncated, which no descent can complete.
func (g *fakeGitHub) truncateTrees() {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.truncate = true
}

// clearRequests forgets the requests so far, so a test can list what the next run asked for.
func (g *fakeGitHub) clearRequests() {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.requests = nil
}

// asked is the list of requests since the last clear.
func (g *fakeGitHub) asked() []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	return append([]string(nil), g.requests...)
}

// askedOfKind lists the requests of one kind: "ref", "commit", "tree" or "blob".
func (g *fakeGitHub) askedOfKind(kind string) []string {
	out := []string{}
	for _, request := range g.asked() {
		if strings.HasPrefix(request, kind+" ") {
			out = append(out, request)
		}
	}

	return out
}

func (g *fakeGitHub) handle(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()

	path := strings.TrimPrefix(r.URL.Path, "/repos/"+testRepo+"/git/")
	switch {
	case strings.HasPrefix(path, "ref/heads/"):
		branch := strings.TrimPrefix(path, "ref/heads/")
		g.requests = append(g.requests, "ref "+branch)
		if status, ok := g.refusing["ref:"+branch]; ok {
			writeGitHubRefusal(w, status, "No commit found for the ref "+branch)

			return
		}
		commit, ok := g.branches[branch]
		if !ok {
			writeGitHubRefusal(w, http.StatusNotFound, "No commit found for the ref "+branch)

			return
		}
		writeGitHubJSON(w, map[string]any{"object": map[string]any{"sha": commit, "type": "commit"}})
	case strings.HasPrefix(path, "commits/"):
		commit := strings.TrimPrefix(path, "commits/")
		g.requests = append(g.requests, "commit "+commit)
		if status, ok := g.refusing["commit:"+commit]; ok {
			writeGitHubRefusal(w, status, "Server Error")

			return
		}
		if _, ok := g.commits[commit]; !ok {
			writeGitHubRefusal(w, http.StatusNotFound, "No commit found for SHA")

			return
		}
		writeGitHubJSON(w, map[string]any{"sha": commit})
	case strings.HasPrefix(path, "trees/"):
		commit := strings.TrimPrefix(path, "trees/")
		g.requests = append(g.requests, "tree "+commit)
		if hook := g.onTree; hook != nil {
			g.onTree = nil
			go hook()
		}
		if status, ok := g.refusing["tree:"+commit]; ok {
			writeGitHubRefusal(w, status, "Not Found")

			return
		}
		tree, ok := g.commits[commit]
		if !ok {
			writeGitHubRefusal(w, http.StatusNotFound, "Not Found")

			return
		}
		writeGitHubJSON(w, map[string]any{"sha": commit, "tree": g.treeEntries(tree), "truncated": g.truncate})
	case strings.HasPrefix(path, "blobs/"):
		sha := strings.TrimPrefix(path, "blobs/")
		g.requests = append(g.requests, "blob "+sha)
		if g.aborting["blob:"+sha] {
			panic(http.ErrAbortHandler)
		}
		if status, ok := g.refusing["blob:"+sha]; ok {
			writeGitHubRefusal(w, status, "Server Error")

			return
		}
		content, ok := g.blobs[sha]
		if !ok {
			writeGitHubRefusal(w, http.StatusNotFound, "Not Found")

			return
		}
		_, _ = io.WriteString(w, content)
	default:
		writeGitHubRefusal(w, http.StatusNotFound, "Not Found")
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
		entries = append(entries, map[string]any{
			"path": path, "type": "blob", "mode": "100644",
			"sha": tree[path], "size": len(g.blobs[tree[path]]),
		})
	}

	return entries
}

func writeGitHubJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func writeGitHubRefusal(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"message": message})
}

// githubSources is one github source of the test repository, under the given id.
func githubSources(ids ...string) []indexer.Source {
	sources := make([]indexer.Source, 0, len(ids))
	for _, id := range ids {
		sources = append(sources, indexer.Source{ID: id, Type: indexer.TypeGitHub, Repository: testRepo, Branch: "main"})
	}

	return sources
}

// indexGitHub runs an index of the given sources against the fake API.
func indexGitHub(t *testing.T, api *fakeGitHub, sources []indexer.Source, dbPath string, mutate func(*IndexRequest)) (*IndexResponse, error) {
	t.Helper()

	request := IndexRequest{
		Sources:  sources,
		DBPath:   dbPath,
		Provider: embeddingtest.New(8),
		GitHub:   github.New(github.Options{APIBase: api.server.URL, MaxRetries: -1}),
	}
	if mutate != nil {
		mutate(&request)
	}

	return Index(context.Background(), request)
}

// sourceStateOf reads the committed result of one source, and fails when there is none.
func sourceStateOf(t *testing.T, dbPath string, sourceID string) db.SourceState {
	t.Helper()

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open %s: %v", dbPath, err)
	}
	defer func() { _ = database.Close() }()

	state, err := db.GetSourceState(context.Background(), database, sourceID)
	if err != nil || state == nil {
		t.Fatalf("source state of %q = %+v, %v, want a committed result", sourceID, state, err)
	}

	return *state
}

// documentRow reads one stored document.
func documentRow(t *testing.T, dbPath string, documentID string) db.DocumentRecord {
	t.Helper()

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open %s: %v", dbPath, err)
	}
	defer func() { _ = database.Close() }()

	doc, err := db.GetDocument(context.Background(), database, documentID)
	if err != nil {
		t.Fatalf("document %q: %v", documentID, err)
	}

	return doc
}

// documentExists reports whether the index holds a document.
func documentExists(t *testing.T, dbPath string, documentID string) bool {
	t.Helper()

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open %s: %v", dbPath, err)
	}
	defer func() { _ = database.Close() }()

	_, err = db.GetDocument(context.Background(), database, documentID)

	return err == nil
}

func TestGitHubFirstScanIndexesEligibleFilesAndRecordsTheCommit(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{
		"docs/a.md":  "# A\n\napricot",
		"notes.txt":  "blueberry",
		".hidden.md": "secret",
		"image.png":  "binary",
	})
	dbPath := filepath.Join(t.TempDir(), "index.db")

	resp, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil)
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	source := resp.Sources[0]
	if source.Type != indexer.TypeGitHub || source.CommitSHA != "c1" || source.PageCount != 2 {
		t.Fatalf("source = %+v, want two documents at c1", source)
	}
	if source.Repository != testRepo || source.Branch != "main" {
		t.Fatalf("source = %+v, want the repository and branch reported", source)
	}

	state := sourceStateOf(t, dbPath, "gh")
	if state.Type != indexer.TypeGitHub || state.CommitSHA != "c1" || state.HasFailures || state.Outcome != db.OutcomeSuccess {
		t.Fatalf("state = %+v, want a clean commit at c1", state)
	}

	doc := documentRow(t, dbPath, "gh/docs/a.md")
	if doc.Revision != api.blobOf("c1", "docs/a.md") || doc.LocalPath != "docs/a.md" || doc.Title != "A" {
		t.Fatalf("document = %+v, want the blob id and path recorded", doc)
	}
	if doc.LastModifiedAt != "" {
		t.Fatalf("modified at = %q, want none for a repository file", doc.LastModifiedAt)
	}
	if countResults(t, dbPath, "apricot") != 1 || countResults(t, dbPath, "blueberry") != 1 || countResults(t, dbPath, "secret") != 0 {
		t.Fatal("the two eligible files must be searchable and the hidden one not")
	}
	if documentExists(t, dbPath, "gh/image.png") {
		t.Fatal("a file of an unsupported type must not be indexed")
	}
	if refs := api.askedOfKind("ref"); !slices.Equal(refs, []string{"ref main"}) {
		t.Fatalf("ref requests = %v", refs)
	}
	if trees := api.askedOfKind("tree"); !slices.Equal(trees, []string{"tree c1"}) {
		t.Fatalf("tree requests = %v, want the resolved commit", trees)
	}
	if blobs := api.askedOfKind("blob"); len(blobs) != 2 {
		t.Fatalf("blob requests = %v, want only the two eligible files", blobs)
	}
}

func TestGitHubUnchangedHeadSkipsTheTreeAndKeepsEveryDocument(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"a.md": "# A\n\napricot", "b.md": "# B\n\nblueberry"})
	dbPath := filepath.Join(t.TempDir(), "index.db")

	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, func(r *IndexRequest) { r.AttemptID = "attempt-one" }); err != nil {
		t.Fatalf("first index: %v", err)
	}
	before := sourceStateOf(t, dbPath, "gh")
	api.clearRequests()

	resp, err := indexGitHub(t, api, githubSources("gh"), dbPath, func(r *IndexRequest) { r.AttemptID = "attempt-two" })
	if err != nil {
		t.Fatalf("second index: %v", err)
	}

	if trees := api.askedOfKind("tree"); len(trees) != 0 {
		t.Fatalf("tree requests = %v, want none for an unchanged head", trees)
	}
	if blobs := api.askedOfKind("blob"); len(blobs) != 0 {
		t.Fatalf("blob requests = %v, want none for an unchanged head", blobs)
	}
	if refs := api.askedOfKind("ref"); !slices.Equal(refs, []string{"ref main"}) {
		t.Fatalf("ref requests = %v, want the head checked once", refs)
	}
	source := resp.Sources[0]
	if source.PageCount != 2 || source.CommitSHA != "c1" || resp.Skipped != 2 || resp.Deleted != 0 {
		t.Fatalf("result = %+v, want the two documents kept and a successful check", resp)
	}

	after := sourceStateOf(t, dbPath, "gh")
	if after.AttemptID != "attempt-two" || after.CommitSHA != "c1" || after.HasFailures || after.Outcome != db.OutcomeSuccess {
		t.Fatalf("state = %+v, want the unchanged head committed against the new attempt", after)
	}
	if after.CompletedAt == before.CompletedAt || source.CompletedAt != after.CompletedAt {
		t.Fatalf("completion time = %q then %q, reported %q", before.CompletedAt, after.CompletedAt, source.CompletedAt)
	}
	if countRows(t, dbPath, "documents") != 2 || countResults(t, dbPath, "apricot") != 1 || countResults(t, dbPath, "blueberry") != 1 {
		t.Fatal("every document must stay indexed")
	}
}

func TestGitHubInitialFailureLeavesTheSourceReadyForRetry(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"a.md": "# A\n\napricot"})
	api.refuse("ref:main", http.StatusUnauthorized)
	dbPath := filepath.Join(t.TempDir(), "index.db")

	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v, want the rejected credentials reported", err)
	}
	if countRows(t, dbPath, "documents") != 0 || countRows(t, dbPath, "source_state") != 0 {
		t.Fatal("a failed first sync must leave no documents and no committed result")
	}

	api.allow("ref:main")
	resp, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil)
	if err != nil || resp.Sources[0].PageCount != 1 || resp.Sources[0].CommitSHA != "c1" {
		t.Fatalf("retry = %+v, %v, want the source indexed", resp, err)
	}
	if state := sourceStateOf(t, dbPath, "gh"); state.CommitSHA != "c1" || state.HasFailures {
		t.Fatalf("state = %+v, want a clean commit after the retry", state)
	}
}

func TestGitHubChangedFileAtANewCommitFetchesOnlyThatBlob(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"a.md": "# A\n\nalpha", "b.md": "# B\n\nbravo"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}

	api.publish("main", "c2", map[string]string{"a.md": "# A\n\napricot", "b.md": "# B\n\nbravo"})
	api.clearRequests()

	resp, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil)
	if err != nil {
		t.Fatalf("second index: %v", err)
	}
	want := []string{"blob " + api.blobOf("c2", "a.md")}
	if blobs := api.askedOfKind("blob"); !slices.Equal(blobs, want) {
		t.Fatalf("blob requests = %v, want only the changed file %v", blobs, want)
	}
	if resp.Updated != 1 || resp.Deleted != 0 || resp.Skipped != 1 {
		t.Fatalf("result = %+v, want one update and one kept document", resp)
	}
	if countResults(t, dbPath, "apricot") != 1 || countResults(t, dbPath, "alpha") != 0 || countResults(t, dbPath, "bravo") != 1 {
		t.Fatal("the changed file must refresh and the unchanged one stay")
	}
	if doc := documentRow(t, dbPath, "gh/a.md"); doc.Revision != api.blobOf("c2", "a.md") {
		t.Fatalf("blob sha = %q, want the commit's blob %q", doc.Revision, api.blobOf("c2", "a.md"))
	}
	if state := sourceStateOf(t, dbPath, "gh"); state.CommitSHA != "c2" || state.HasFailures {
		t.Fatalf("state = %+v, want the new commit recorded", state)
	}
}

func TestGitHubDeletedPathLeavesTheIndex(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"a.md": "# A\n\nalpha", "b.md": "# B\n\nbravo"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}

	api.publish("main", "c2", map[string]string{"a.md": "# A\n\nalpha"})
	api.clearRequests()

	resp, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil)
	if err != nil {
		t.Fatalf("second index: %v", err)
	}
	if resp.Deleted != 1 || resp.Sources[0].PageCount != 1 {
		t.Fatalf("result = %+v, want the removed path reported", resp)
	}
	if documentExists(t, dbPath, "gh/b.md") || countResults(t, dbPath, "bravo") != 0 {
		t.Fatal("a path the tree no longer lists must leave the index")
	}
	if countResults(t, dbPath, "alpha") != 1 {
		t.Fatal("the remaining path must stay indexed")
	}
}

func TestGitHubChangedFileFailingRemovesItsRowAndFlagsTheCommit(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"a.md": "# A\n\nalpha", "b.md": "# B\n\nbravo"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}

	api.publish("main", "c2", map[string]string{"a.md": "# A\n\napricot", "b.md": "# B\n\nblueberry"})
	api.refuse("blob:"+api.blobOf("c2", "b.md"), http.StatusInternalServerError)

	resp, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil)
	if err != nil {
		t.Fatalf("one failed file must not fail the run: %v", err)
	}
	source := resp.Sources[0]
	if source.Outcome != db.OutcomeSuccessWithWarnings || source.FailedFiles != 1 || source.CommitSHA != "c2" {
		t.Fatalf("source = %+v, want one failed file reported at c2", source)
	}
	if len(source.Warnings) != 1 || !strings.Contains(source.Warnings[0], "removed") {
		t.Fatalf("warnings = %v, want the removed item named", source.Warnings)
	}

	state := sourceStateOf(t, dbPath, "gh")
	if state.CommitSHA != "c2" || !state.HasFailures || state.Outcome != db.OutcomeSuccessWithWarnings {
		t.Fatalf("state = %+v, want c2 recorded with failures", state)
	}
	if countResults(t, dbPath, "apricot") != 1 || countResults(t, dbPath, "alpha") != 0 {
		t.Fatal("the other change must commit")
	}
	if documentExists(t, dbPath, "gh/b.md") || countResults(t, dbPath, "bravo") != 0 || countResults(t, dbPath, "blueberry") != 0 {
		t.Fatal("the failed file must leave the index")
	}
}

func TestGitHubRetryAtTheSameCommitRecoversTheFailedFileAndClearsTheFlag(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"a.md": "# A\n\nalpha", "b.md": "# B\n\nbravo"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}
	api.publish("main", "c2", map[string]string{"a.md": "# A\n\napricot", "b.md": "# B\n\nblueberry"})
	failing := "blob:" + api.blobOf("c2", "b.md")
	api.refuse(failing, http.StatusInternalServerError)
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err != nil {
		t.Fatalf("second index: %v", err)
	}

	api.allow(failing)
	api.clearRequests()

	resp, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if trees := api.askedOfKind("tree"); !slices.Equal(trees, []string{"tree c2"}) {
		t.Fatalf("tree requests = %v, want the tree compared again after a failure", trees)
	}
	if resp.Sources[0].Outcome != db.OutcomeSuccess || resp.Sources[0].FailedFiles != 0 {
		t.Fatalf("source = %+v, want a clean retry", resp.Sources[0])
	}
	if !documentExists(t, dbPath, "gh/b.md") || countResults(t, dbPath, "blueberry") != 1 {
		t.Fatal("the recovered file must be indexed")
	}
	if state := sourceStateOf(t, dbPath, "gh"); state.HasFailures || state.CommitSHA != "c2" {
		t.Fatalf("state = %+v, want the flag cleared at c2", state)
	}

	api.clearRequests()
	resp, err = indexGitHub(t, api, githubSources("gh"), dbPath, nil)
	if err != nil || resp.Sources[0].PageCount != 2 {
		t.Fatalf("third index = %+v, %v", resp, err)
	}
	if trees := api.askedOfKind("tree"); len(trees) != 0 {
		t.Fatalf("tree requests = %v, want the recovered commit skipped", trees)
	}
}

func TestGitHubEveryEligibleFileFailingLeavesTheSourceStateForRetry(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"a.md": "# A\n\nalpha"})
	failing := "blob:" + api.blobOf("c1", "a.md")
	api.refuse(failing, http.StatusInternalServerError)
	dbPath := filepath.Join(t.TempDir(), "index.db")

	resp, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil)
	if err != nil {
		t.Fatalf("every file failing must still commit a result: %v", err)
	}
	if resp.Sources[0].PageCount != 0 || resp.Sources[0].FailedFiles != 1 || resp.Sources[0].Outcome != db.OutcomeSuccessWithWarnings {
		t.Fatalf("source = %+v, want a warning and no documents", resp.Sources[0])
	}
	if countRows(t, dbPath, "documents") != 0 {
		t.Fatal("a failed file must not be indexed")
	}
	state := sourceStateOf(t, dbPath, "gh")
	if state.CommitSHA != "c1" || !state.HasFailures {
		t.Fatalf("state = %+v, want the commit recorded with failures", state)
	}

	api.allow(failing)
	api.clearRequests()
	resp, err = indexGitHub(t, api, githubSources("gh"), dbPath, nil)
	if err != nil || resp.Sources[0].PageCount != 1 {
		t.Fatalf("retry = %+v, %v, want the source indexed at the same commit", resp, err)
	}
	if trees := api.askedOfKind("tree"); !slices.Equal(trees, []string{"tree c1"}) {
		t.Fatalf("tree requests = %v, want the tree compared again", trees)
	}
	if state := sourceStateOf(t, dbPath, "gh"); state.HasFailures {
		t.Fatalf("state = %+v, want the flag cleared", state)
	}
}

func TestGitHubOutageAfterAnItemFailureDiscardsTheWholeRun(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"a.md": "# A\n\nalpha", "b.md": "# B\n\nbravo"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}

	// The new commit deletes a.md, changes b.md and adds c.md. b.md is refused and c.md
	// loses its connection, which is an outage of the source rather than of one file.
	api.publish("main", "c2", map[string]string{"b.md": "# B\n\nblueberry", "c.md": "# C\n\ncherry"})
	api.refuse("blob:"+api.blobOf("c2", "b.md"), http.StatusInternalServerError)
	api.abort("blob:" + api.blobOf("c2", "c.md"))

	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err == nil {
		t.Fatal("a source failure must fail the run")
	}
	if state := sourceStateOf(t, dbPath, "gh"); state.CommitSHA != "c1" || state.HasFailures {
		t.Fatalf("state = %+v, want the earlier commit and flag preserved", state)
	}
	if !documentExists(t, dbPath, "gh/a.md") || countResults(t, dbPath, "alpha") != 1 {
		t.Fatal("the pending removal must be discarded")
	}
	if countResults(t, dbPath, "bravo") != 1 || countResults(t, dbPath, "cherry") != 0 {
		t.Fatal("no pending change may be committed")
	}
}

func TestGitHubInaccessibleBranchLeavesTheIndexAndCheckpointAsTheyWere(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"a.md": "# A\n\nalpha"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}

	// The branch is gone, as it is when the repository is renamed or the credentials lapse.
	api.refuse("ref:main", http.StatusNotFound)
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err == nil {
		t.Fatal("an unreachable branch must fail the run")
	}
	if state := sourceStateOf(t, dbPath, "gh"); state.CommitSHA != "c1" || state.HasFailures {
		t.Fatalf("state = %+v, want the checkpoint untouched", state)
	}
	if countResults(t, dbPath, "alpha") != 1 {
		t.Fatal("the index must be left readable")
	}
}

func TestGitHubTruncatedTreeLeavesTheIndexAsItWas(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"a.md": "# A\n\nalpha"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}

	api.publish("main", "c2", map[string]string{"a.md": "# A\n\napricot"})
	api.truncateTrees()
	_, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil)
	if err == nil || !strings.Contains(err.Error(), "too large to list") {
		t.Fatalf("err = %v, want the incomplete enumeration reported", err)
	}
	if state := sourceStateOf(t, dbPath, "gh"); state.CommitSHA != "c1" {
		t.Fatalf("state = %+v, want no checkpoint advance without a complete scan", state)
	}
	if countResults(t, dbPath, "alpha") != 1 || countResults(t, dbPath, "apricot") != 0 {
		t.Fatal("no change may be committed from an incomplete tree")
	}
}

func TestGitHubBranchMovingToAnUnreadableCommitDoesNotMixTrees(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"a.md": "# A\n\nalpha"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}

	// A force push moved the branch to a commit the client cannot read: the run fails rather
	// than reconcile what it holds against a tree it never saw.
	api.publish("main", "c2", map[string]string{"a.md": "# A\n\napricot"})
	api.refuse("tree:c2", http.StatusNotFound)
	api.clearRequests()

	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err == nil {
		t.Fatal("an unreadable commit must fail the run")
	}
	if trees := api.askedOfKind("tree"); !slices.Equal(trees, []string{"tree c2"}) {
		t.Fatalf("tree requests = %v, want only the commit the branch resolved to", trees)
	}
	if countResults(t, dbPath, "alpha") != 1 || countResults(t, dbPath, "apricot") != 0 {
		t.Fatal("the index must keep the earlier commit's content")
	}
	if state := sourceStateOf(t, dbPath, "gh"); state.CommitSHA != "c1" {
		t.Fatalf("state = %+v, want the checkpoint untouched", state)
	}
}

func TestGitHubTwoBranchesSharePathsWithIndependentCheckpoints(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"docs/a.md": "# A\n\nalpha"})
	api.publish("dev", "d1", map[string]string{"docs/a.md": "# A\n\napricot"})
	dbPath := filepath.Join(t.TempDir(), "index.db")

	sources := []indexer.Source{
		{ID: "gh-main", Type: indexer.TypeGitHub, Repository: testRepo, Branch: "main"},
		{ID: "gh-dev", Type: indexer.TypeGitHub, Repository: testRepo, Branch: "dev"},
	}
	resp, err := indexGitHub(t, api, sources, dbPath, nil)
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	if resp.PageCount != 2 || resp.Sources[0].PageCount != 1 || resp.Sources[1].PageCount != 1 {
		t.Fatalf("result = %+v, want one document per branch", resp)
	}
	if documentRow(t, dbPath, "gh-main/docs/a.md").Revision != api.blobOf("c1", "docs/a.md") {
		t.Fatal("the main branch must index the commit it points at")
	}
	if documentRow(t, dbPath, "gh-dev/docs/a.md").Revision != api.blobOf("d1", "docs/a.md") {
		t.Fatal("the dev branch must index the commit it points at")
	}
	if countResults(t, dbPath, "alpha") != 1 || countResults(t, dbPath, "apricot") != 1 {
		t.Fatal("both branches must be searchable under their own source")
	}
	if state := sourceStateOf(t, dbPath, "gh-main"); state.CommitSHA != "c1" {
		t.Fatalf("main state = %+v", state)
	}
	if state := sourceStateOf(t, dbPath, "gh-dev"); state.CommitSHA != "d1" {
		t.Fatalf("dev state = %+v", state)
	}

	api.clearRequests()
	if _, err := indexGitHub(t, api, sources, dbPath, nil); err != nil {
		t.Fatalf("second index: %v", err)
	}
	if trees := api.askedOfKind("tree"); len(trees) != 0 {
		t.Fatalf("tree requests = %v, want both branches skipped", trees)
	}
}

func TestGitHubPartialExtractionIsIndexedWithAWarningAndDoesNotSetTheFlag(t *testing.T) {
	registerStubFormat(t)
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"cut.stub": "Page|some words\nPARTIAL"})
	dbPath := filepath.Join(t.TempDir(), "index.db")

	resp, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil)
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	source := resp.Sources[0]
	if source.PageCount != 1 || len(source.PartialDocuments) != 1 || source.FailedFiles != 0 {
		t.Fatalf("source = %+v, want one document indexed in part", source)
	}
	if source.Outcome != db.OutcomeSuccessWithWarnings {
		t.Fatalf("outcome = %q, want a warning", source.Outcome)
	}
	state := sourceStateOf(t, dbPath, "gh")
	if state.HasFailures {
		t.Fatalf("state = %+v, a partial document alone must not set the retry flag", state)
	}
	if countResults(t, dbPath, "words") != 1 {
		t.Fatal("the readable part must be searchable")
	}

	// The same blob at the next commit is not downloaded again: the warning alone does not
	// force another read.
	api.publish("main", "c2", map[string]string{"cut.stub": "Page|some words\nPARTIAL", "b.md": "# B\n\nbravo"})
	api.clearRequests()
	resp, err = indexGitHub(t, api, githubSources("gh"), dbPath, nil)
	if err != nil {
		t.Fatalf("second index: %v", err)
	}
	want := []string{"blob " + api.blobOf("c2", "b.md")}
	if blobs := api.askedOfKind("blob"); !slices.Equal(blobs, want) {
		t.Fatalf("blob requests = %v, want only the new file %v", blobs, want)
	}
	if resp.Sources[0].Outcome != db.OutcomeSuccess || resp.Sources[0].PageCount != 2 {
		t.Fatalf("source = %+v, want a clean refresh of the other file", resp.Sources[0])
	}
}

func TestGitHubCompleteExtractionFailureRemovesTheItemAndSetsTheFlag(t *testing.T) {
	registerStubFormat(t)
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"ok.md": "# Ok\n\nalpha", "bad.stub": "ENCRYPTED"})
	dbPath := filepath.Join(t.TempDir(), "index.db")

	resp, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil)
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	source := resp.Sources[0]
	if source.PageCount != 1 || source.FailedFiles != 1 || source.Outcome != db.OutcomeSuccessWithWarnings {
		t.Fatalf("source = %+v, want one failed file beside the readable one", source)
	}
	if documentExists(t, dbPath, "gh/bad.stub") {
		t.Fatal("a file that could not be read must not be indexed")
	}
	if state := sourceStateOf(t, dbPath, "gh"); !state.HasFailures {
		t.Fatalf("state = %+v, want the flag set for the failed file", state)
	}

	// The next commit makes the file readable: the tree comparison finds the missing path,
	// fetches it and clears the flag.
	api.publish("main", "c2", map[string]string{"ok.md": "# Ok\n\nalpha", "bad.stub": "Page|recovered"})
	resp, err = indexGitHub(t, api, githubSources("gh"), dbPath, nil)
	if err != nil {
		t.Fatalf("second index: %v", err)
	}
	if resp.Sources[0].FailedFiles != 0 || resp.Sources[0].Outcome != db.OutcomeSuccess {
		t.Fatalf("source = %+v, want a clean refresh", resp.Sources[0])
	}
	if !documentExists(t, dbPath, "gh/bad.stub") || countResults(t, dbPath, "recovered") != 1 {
		t.Fatal("the recovered file must be indexed")
	}
	if state := sourceStateOf(t, dbPath, "gh"); state.HasFailures || state.CommitSHA != "c2" {
		t.Fatalf("state = %+v, want the flag cleared at c2", state)
	}
}

func TestGitHubRebuildReadsEveryBlobAgainAtTheSameCommit(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"a.md": "# A\n\nalpha", "b.md": "# B\n\nbravo"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}

	api.clearRequests()
	resp, err := indexGitHub(t, api, githubSources("gh"), dbPath, func(r *IndexRequest) { r.Rebuild = true })
	if err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if !resp.Rebuild || resp.PageCount != 2 || resp.Sources[0].CommitSHA != "c1" {
		t.Fatalf("result = %+v, want every document repopulated at c1", resp)
	}
	if trees := api.askedOfKind("tree"); !slices.Equal(trees, []string{"tree c1"}) {
		t.Fatalf("tree requests = %v, want the replacement populated from the tree", trees)
	}
	if blobs := api.askedOfKind("blob"); len(blobs) != 2 {
		t.Fatalf("blob requests = %v, want every blob read again into the replacement", blobs)
	}
	if countResults(t, dbPath, "alpha") != 1 || countResults(t, dbPath, "bravo") != 1 {
		t.Fatal("the rebuilt index must hold both documents")
	}
	if state := sourceStateOf(t, dbPath, "gh"); state.CommitSHA != "c1" || state.HasFailures {
		t.Fatalf("state = %+v, want the commit recorded in the replacement", state)
	}
}

func TestGitHubRemoveReAddThenRebuildAtTheSameHead(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"a.md": "# A\n\nalpha"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}

	if _, err := RemoveSource(context.Background(), dbPath, "gh"); err != nil {
		t.Fatalf("remove source: %v", err)
	}
	if countRows(t, dbPath, "documents") != 0 || countRows(t, dbPath, "source_state") != 0 {
		t.Fatal("removing a source must clear its documents and its result")
	}

	// Adding the same source back is an initial sync again, so the tree is read at the same
	// head instead of being skipped against the removed checkpoint.
	api.clearRequests()
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err != nil {
		t.Fatalf("re-add: %v", err)
	}
	if trees := api.askedOfKind("tree"); !slices.Equal(trees, []string{"tree c1"}) {
		t.Fatalf("tree requests = %v, want the re-added source read again", trees)
	}
	if blobs := api.askedOfKind("blob"); len(blobs) != 1 {
		t.Fatalf("blob requests = %v, want the file read again", blobs)
	}

	api.clearRequests()
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, func(r *IndexRequest) { r.Rebuild = true }); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if trees := api.askedOfKind("tree"); !slices.Equal(trees, []string{"tree c1"}) {
		t.Fatalf("tree requests = %v, want a rebuild to read the same head again", trees)
	}
}

func TestGitHubFailedReportIsRecoverableThroughTheSourceState(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"a.md": "# A\n\nalpha", "b.md": "# B\n\nbravo"})
	api.refuse("blob:"+api.blobOf("c1", "b.md"), http.StatusInternalServerError)
	dbPath := filepath.Join(t.TempDir(), "index.db")

	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, func(r *IndexRequest) { r.AttemptID = "one" }); err != nil {
		t.Fatalf("first index: %v", err)
	}
	first, err := SourceState(context.Background(), dbPath, "gh")
	if err != nil || first.Source.AttemptID != "one" || !first.Source.HasFailures || len(first.Source.Warnings) == 0 {
		t.Fatalf("state = %+v, %v, want the first attempt and its warning", first, err)
	}

	// The same file fails again at the same commit, and the caller never sees the report.
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, func(r *IndexRequest) { r.AttemptID = "two" }); err != nil {
		t.Fatalf("second index: %v", err)
	}
	second, err := SourceState(context.Background(), dbPath, "gh")
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if second.Source.AttemptID != "two" || second.Source.CommitSHA != "c1" || !second.Source.HasFailures {
		t.Fatalf("state = %+v, want the second attempt recorded at c1", second.Source)
	}
	if len(second.Source.Warnings) != len(first.Source.Warnings) {
		t.Fatalf("warnings = %v, want the same warning recovered", second.Source.Warnings)
	}
	if second.Source.CompletedAt == first.Source.CompletedAt {
		t.Fatalf("completed at = %q, want the second attempt's time", second.Source.CompletedAt)
	}
}

func TestGitHubScopedRefreshLeavesTheOtherSourcesAlone(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"a.md": "# A\n\nalpha"})
	notes := writeNotesFolder(t, map[string]string{"n.md": "# N\n\nnectar"})
	dbPath := filepath.Join(t.TempDir(), "index.db")

	sources := append([]indexer.Source{{ID: "notes", Type: indexer.TypeFolder, Folder: notes}}, githubSources("gh")...)
	if _, err := indexGitHub(t, api, sources, dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}

	api.publish("main", "c2", map[string]string{"a.md": "# A\n\napricot"})
	resp, err := indexGitHub(t, api, githubSources("gh"), dbPath, func(r *IndexRequest) { r.Scoped = true })
	if err != nil {
		t.Fatalf("scoped refresh: %v", err)
	}
	if !resp.Scoped || resp.Deleted != 0 || resp.PageCount != 1 {
		t.Fatalf("result = %+v, want only the github source refreshed", resp)
	}
	if countResults(t, dbPath, "apricot") != 1 || countResults(t, dbPath, "nectar") != 1 {
		t.Fatal("the other source must be untouched by a scoped refresh")
	}
	if countRows(t, dbPath, "documents") != 2 {
		t.Fatalf("documents = %d, want both sources still indexed", countRows(t, dbPath, "documents"))
	}
}

// cancelAtRequest cancels a run's context as one request goes out, so a test can stop a run
// in the middle of reading without racing it.
type cancelAtRequest struct {
	cancel context.CancelFunc
	at     int
	mu     sync.Mutex
	calls  int
}

func (c *cancelAtRequest) RoundTrip(req *http.Request) (*http.Response, error) {
	c.mu.Lock()
	call := c.calls
	c.calls++
	c.mu.Unlock()
	if call == c.at {
		c.cancel()
	}

	return http.DefaultTransport.RoundTrip(req)
}

func TestGitHubCancellationBeforeCommitLeavesThePriorResult(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"a.md": "# A\n\nalpha"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, func(r *IndexRequest) { r.AttemptID = "one" }); err != nil {
		t.Fatalf("first index: %v", err)
	}

	api.publish("main", "c2", map[string]string{"a.md": "# A\n\napricot"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Request 0 resolves the branch, 1 lists the tree and 2 reads the first blob: cancelling
	// there stops the run after discovery but before anything is written.
	client := github.New(github.Options{
		APIBase:    api.server.URL,
		MaxRetries: -1,
		HTTPClient: &http.Client{Transport: &cancelAtRequest{cancel: cancel, at: 2}},
	})

	_, err := Index(ctx, IndexRequest{
		Sources: githubSources("gh"), DBPath: dbPath, Provider: embeddingtest.New(8), GitHub: client, AttemptID: "two",
	})
	if err == nil {
		t.Fatal("a cancelled run must fail")
	}
	state := sourceStateOf(t, dbPath, "gh")
	if state.AttemptID != "one" || state.CommitSHA != "c1" || state.HasFailures {
		t.Fatalf("state = %+v, want the earlier committed result", state)
	}
	if countResults(t, dbPath, "alpha") != 1 || countResults(t, dbPath, "apricot") != 0 {
		t.Fatal("a cancelled attempt must not commit")
	}
}

const (
	pinnedSHA = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
	movedSHA  = "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
)

func TestGitHubPinnedCommitIsReadWithoutResolvingTheBranch(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", pinnedSHA, map[string]string{"a.md": "# A\n\nalpha pinned"})
	api.publish("main", movedSHA, map[string]string{"a.md": "# A\n\napricot moved"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	pinned := []indexer.Source{{ID: "gh", Type: indexer.TypeGitHub, Repository: testRepo, Commit: pinnedSHA}}

	if _, err := indexGitHub(t, api, pinned, dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}

	if refs := api.askedOfKind("ref"); len(refs) != 0 {
		t.Fatalf("ref requests = %v, a pinned source never resolves a branch", refs)
	}
	if commits := api.askedOfKind("commit"); !slices.Equal(commits, []string{"commit " + pinnedSHA}) {
		t.Fatalf("commit requests = %v, want the pinned commit checked", commits)
	}
	if state := sourceStateOf(t, dbPath, "gh"); state.CommitSHA != pinnedSHA {
		t.Fatalf("state = %+v, want the pinned commit recorded", state)
	}
	if countResults(t, dbPath, "pinned") != 1 || countResults(t, dbPath, "moved") != 0 {
		t.Fatal("the pinned commit's content must be indexed, not the branch head's")
	}

	// The same pin again reads no tree: the checkpoint already holds that commit.
	api.clearRequests()
	if _, err := indexGitHub(t, api, pinned, dbPath, nil); err != nil {
		t.Fatalf("second index: %v", err)
	}
	if trees := api.askedOfKind("tree"); len(trees) != 0 {
		t.Fatalf("tree requests = %v, an unchanged pinned commit reads no tree", trees)
	}
}

func TestGitHubUnknownPinnedCommitFailsTheSourceAndKeepsTheDocuments(t *testing.T) {
	api := newFakeGitHub(t)
	api.publish("main", pinnedSHA, map[string]string{"a.md": "# A\n\nalpha"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	if _, err := indexGitHub(t, api, githubSources("gh"), dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}

	// The pin names a commit the repository does not hold, as after a force push or a typo.
	missing := "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"
	pinned := []indexer.Source{{ID: "gh", Type: indexer.TypeGitHub, Repository: testRepo, Commit: missing}}
	_, err := indexGitHub(t, api, pinned, dbPath, nil)
	if err == nil || !strings.Contains(err.Error(), "No commit found for SHA") {
		t.Fatalf("err = %v, want the unknown commit refused by the API", err)
	}
	if state := sourceStateOf(t, dbPath, "gh"); state.CommitSHA != pinnedSHA || state.HasFailures {
		t.Fatalf("state = %+v, want the checkpoint untouched", state)
	}
	if countResults(t, dbPath, "alpha") != 1 {
		t.Fatal("the index must keep the last good documents")
	}
}
