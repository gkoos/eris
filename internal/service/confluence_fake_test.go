package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gkoos/eris/connectors/confluence"
	"github.com/gkoos/eris/internal/embedding/embeddingtest"
	"github.com/gkoos/eris/internal/indexer"
)

const confluenceTestSpace = "DOCS"

type fakeConfluencePage struct {
	title            string
	body             string
	version          int
	status           string
	authorID         string
	createdAt        string
	versionCreatedAt string
	parentID         string
	spaceID          string
}

type fakeConfluenceComment struct {
	id        string
	parentID  string
	authorID  string
	createdAt string
	body      string
}

// fakeConfluence serves a small Confluence site from memory for the direct crawler: pages,
// their children, footer comments, comment replies and user display names. Each failure
// injector makes one request fail, so a test can break one thing at a time.
type fakeConfluence struct {
	mu            sync.Mutex
	pages         map[int64]*fakeConfluencePage
	children      map[int64][]int64
	comments      map[int64][]fakeConfluenceComment
	spaces        map[string]string
	users         map[string]string
	failPage      map[int64]int
	failPageAfter map[int64]int
	pageHits      map[int64]int
	failComments  map[int64]int
	failChildren  map[int64]int
	abortPage     map[int64]bool
	authStatus    int
	server        *httptest.Server
}

func newFakeConfluence(t *testing.T) *fakeConfluence {
	t.Helper()

	api := &fakeConfluence{
		pages:         map[int64]*fakeConfluencePage{},
		children:      map[int64][]int64{},
		comments:      map[int64][]fakeConfluenceComment{},
		spaces:        map[string]string{},
		users:         map[string]string{"u1": "Ada Lovelace", "u2": "Grace Hopper"},
		failPage:      map[int64]int{},
		failPageAfter: map[int64]int{},
		pageHits:      map[int64]int{},
		failComments:  map[int64]int{},
		failChildren:  map[int64]int{},
		abortPage:     map[int64]bool{},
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

// setPage stores a page with version 1 and the default author and timestamps.
func (f *fakeConfluence) setPage(id int64, title string, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.pages[id] = &fakeConfluencePage{
		title:            title,
		body:             body,
		version:          1,
		authorID:         "u1",
		createdAt:        "2026-01-05T09:00:00Z",
		versionCreatedAt: "2026-01-06T10:30:00Z",
	}
}

func (f *fakeConfluence) setChildren(parent int64, children ...int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.children[parent] = children
}

func (f *fakeConfluence) addComment(pageID int64, comment fakeConfluenceComment) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.comments[pageID] = append(f.comments[pageID], comment)
}

func (f *fakeConfluence) allowPage(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.failPage, id)
	delete(f.abortPage, id)
}

// failAfter makes a page answer normally for its first hits and fail afterwards, so a seed
// can resolve and then fail when the crawl reads it.
func (f *fakeConfluence) failAfter(id int64, hits int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.failPageAfter[id] = hits
}

func (f *fakeConfluence) resetPageHits() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.pageHits = map[int64]int{}
}

func (f *fakeConfluence) seedURL(id int64) string {
	return fmt.Sprintf("%s/wiki/spaces/%s/pages/%d/Page", f.server.URL, confluenceTestSpace, id)
}

func (f *fakeConfluence) clients(t *testing.T) *confluence.ClientSet {
	t.Helper()

	client, err := confluence.NewClient(f.server.URL, f.server.URL, "user", "token",
		confluence.RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatalf("new confluence client: %v", err)
	}
	clients := confluence.NewClientSet()
	clients.Add(client)

	return clients
}

func (f *fakeConfluence) failure(w http.ResponseWriter) bool {
	f.mu.Lock()
	status := f.authStatus
	f.mu.Unlock()
	if status != 0 {
		writeConfluenceJSON(w, status, map[string]any{"message": "unauthorized"})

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
	if f.abortPage[id] {
		abortConnection(w)

		return
	}
	if status, ok := f.failPage[id]; ok {
		writeConfluenceJSON(w, status, map[string]any{"message": "page request failed"})

		return
	}
	f.pageHits[id]++
	if after, ok := f.failPageAfter[id]; ok && f.pageHits[id] > after {
		writeConfluenceJSON(w, http.StatusInternalServerError, map[string]any{"message": "page request failed"})

		return
	}
	page := f.pages[id]
	if page == nil {
		writeConfluenceJSON(w, http.StatusNotFound, map[string]any{"message": "Page not found"})

		return
	}

	status := page.status
	if status == "" {
		status = "current"
	}
	payload := map[string]any{
		"id": r.PathValue("id"), "title": page.title, "status": status,
		"authorId": page.authorID, "createdAt": page.createdAt,
		"version": map[string]any{
			"number": page.version, "createdAt": page.versionCreatedAt, "authorId": page.authorID,
		},
		"body": map[string]any{"atlas_doc_format": map[string]any{"value": page.body}},
	}
	if page.parentID != "" {
		payload["parentId"] = page.parentID
	}
	if page.spaceID != "" {
		payload["spaceId"] = page.spaceID
	}
	writeConfluenceJSON(w, http.StatusOK, payload)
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
		writeConfluenceJSON(w, http.StatusNotFound, map[string]any{"message": "Space not found"})

		return
	}
	writeConfluenceJSON(w, http.StatusOK, map[string]any{"id": id, "key": key})
}

func (f *fakeConfluence) handleComments(w http.ResponseWriter, r *http.Request) {
	if f.failure(w) {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)

	f.mu.Lock()
	defer f.mu.Unlock()
	if status, ok := f.failComments[id]; ok {
		writeConfluenceJSON(w, status, map[string]any{"message": "comments request failed"})

		return
	}
	results := []map[string]any{}
	for _, comment := range f.comments[id] {
		if comment.parentID == "" {
			results = append(results, confluenceCommentJSON(comment))
		}
	}
	writeConfluenceJSON(w, http.StatusOK, map[string]any{"results": results, "_links": map[string]any{}})
}

func (f *fakeConfluence) handleCommentChildren(w http.ResponseWriter, r *http.Request) {
	if f.failure(w) {
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	results := []map[string]any{}
	for _, list := range f.comments {
		for _, comment := range list {
			if comment.parentID == r.PathValue("id") {
				results = append(results, confluenceCommentJSON(comment))
			}
		}
	}
	writeConfluenceJSON(w, http.StatusOK, map[string]any{"results": results, "_links": map[string]any{}})
}

func confluenceCommentJSON(comment fakeConfluenceComment) map[string]any {
	return map[string]any{
		"id":              comment.id,
		"parentCommentId": comment.parentID,
		"version":         map[string]any{"createdAt": comment.createdAt, "authorId": comment.authorID},
		"body":            map[string]any{"atlas_doc_format": map[string]any{"value": comment.body}},
	}
}

func (f *fakeConfluence) handleChildren(w http.ResponseWriter, r *http.Request) {
	if f.failure(w) {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)

	f.mu.Lock()
	defer f.mu.Unlock()
	if status, ok := f.failChildren[id]; ok {
		writeConfluenceJSON(w, status, map[string]any{"message": "children request failed"})

		return
	}
	results := []map[string]any{}
	for _, child := range f.children[id] {
		results = append(results, map[string]any{"id": strconv.FormatInt(child, 10), "type": "page"})
	}
	writeConfluenceJSON(w, http.StatusOK, map[string]any{"results": results, "_links": map[string]any{}})
}

func (f *fakeConfluence) handleUser(w http.ResponseWriter, r *http.Request) {
	if f.failure(w) {
		return
	}
	accountID := r.URL.Query().Get("accountId")

	f.mu.Lock()
	defer f.mu.Unlock()
	if name, ok := f.users[accountID]; ok {
		writeConfluenceJSON(w, http.StatusOK, map[string]any{"accountId": accountID, "displayName": name})

		return
	}
	writeConfluenceJSON(w, http.StatusNotFound, map[string]any{"message": "User not found"})
}

func (f *fakeConfluence) handleSearch(w http.ResponseWriter, r *http.Request) {
	if f.failure(w) {
		return
	}
	writeConfluenceJSON(w, http.StatusOK, map[string]any{"results": []any{}, "totalSize": 0})
}

func writeConfluenceJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// abortConnection closes the connection without a response, as a network outage does.
func abortConnection(w http.ResponseWriter) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		return
	}
	conn, _, err := hijacker.Hijack()
	if err != nil {
		return
	}
	_ = conn.Close()
}

// confADF builds an ADF document from plain paragraphs.
func confADF(paragraphs ...string) string {
	parts := make([]string, 0, len(paragraphs))
	for _, paragraph := range paragraphs {
		parts = append(parts, `{"type":"paragraph","content":[{"type":"text","text":`+strconv.Quote(paragraph)+`}]}`)
	}

	return `{"type":"doc","version":1,"content":[` + strings.Join(parts, ",") + `]}`
}

// confLinkADF builds an ADF document whose one paragraph links to the given pages.
func confLinkADF(text string, targetIDs ...int64) string {
	parts := make([]string, 0, len(targetIDs))
	for _, id := range targetIDs {
		href := fmt.Sprintf("/spaces/%s/pages/%d/Page", confluenceTestSpace, id)
		label := text + strconv.FormatInt(id, 10)
		parts = append(parts, `{"type":"text","text":`+strconv.Quote(label)+`,"marks":[{"type":"link","attrs":{"href":`+strconv.Quote(href)+`}}]}`)
	}

	return `{"type":"doc","version":1,"content":[{"type":"paragraph","content":[` + strings.Join(parts, ",") + `]}]}`
}

func confluenceSource(id string, seeds ...string) []indexer.Source {
	return []indexer.Source{{ID: id, Type: indexer.TypeConfluence, Seeds: seeds}}
}

// indexConfluence runs an index of the given sources against the fake site.
func indexConfluence(t *testing.T, api *fakeConfluence, sources []indexer.Source, dbPath string, mutate func(*IndexRequest)) (*IndexResponse, error) {
	t.Helper()

	request := IndexRequest{
		Sources:    sources,
		DBPath:     dbPath,
		Provider:   embeddingtest.New(8),
		Confluence: api.clients(t),
	}
	if mutate != nil {
		mutate(&request)
	}

	return Index(context.Background(), request)
}
