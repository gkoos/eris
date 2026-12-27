package confluence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type testPage struct {
	Title   string
	Version int
	Status  string
	Body    string
	Parent  string
	SpaceID string
}

type testComment struct {
	ID     string
	Parent string
	Body   string
}

// crawlSite serves a Confluence site for crawl tests and counts the requests it answers.
type crawlSite struct {
	mu          sync.Mutex
	pages       map[int64]testPage
	comments    map[int64][]testComment
	children    map[int64][]int64
	spaces      map[string]string
	macro       map[string][]int64
	fail        map[string]int
	delay       map[int64]time.Duration
	commentNext map[int64]string
	requests    map[string]int
	server      *httptest.Server
}

func newCrawlSite(t *testing.T) *crawlSite {
	t.Helper()

	s := &crawlSite{
		pages:       map[int64]testPage{},
		comments:    map[int64][]testComment{},
		children:    map[int64][]int64{},
		spaces:      map[string]string{},
		macro:       map[string][]int64{},
		fail:        map[string]int{},
		delay:       map[int64]time.Duration{},
		commentNext: map[int64]string{},
		requests:    map[string]int{},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /wiki/api/v2/pages/{id}", s.page)
	mux.HandleFunc("GET /wiki/api/v2/pages/{id}/footer-comments", s.pageComments)
	mux.HandleFunc("GET /wiki/api/v2/footer-comments/{id}/children", s.commentChildren)
	mux.HandleFunc("GET /wiki/api/v2/pages/{id}/direct-children", s.pageChildren)
	mux.HandleFunc("GET /wiki/api/v2/spaces/{id}", s.space)
	mux.HandleFunc("GET /wiki/rest/api/search", s.search)
	mux.HandleFunc("GET /wiki/rest/api/user", s.user)

	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entry := r.URL.Path
		if strings.Contains(r.URL.RawQuery, "body-format=atlas_doc_format") {
			entry += " body"
		}
		s.mu.Lock()
		s.requests[entry]++
		s.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(s.server.Close)

	return s
}

func (s *crawlSite) host() string {
	return strings.TrimPrefix(s.server.URL, "http://")
}

func (s *crawlSite) clients(t *testing.T) *ClientSet {
	t.Helper()

	client, err := NewClient(s.server.URL, s.server.URL, "user", "token",
		RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	set := NewClientSet()
	set.Add(client)

	return set
}

func (s *crawlSite) requestCount(entry string) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.requests[entry]
}

func (s *crawlSite) page(w http.ResponseWriter, r *http.Request) {
	id, _ := parseID(r.PathValue("id"))

	s.mu.Lock()
	delay := s.delay[id]
	s.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if status, failed := s.fail[fmt.Sprintf("page:%d", id)]; failed {
		writeTestJSON(w, status, map[string]any{"message": "page failed"})

		return
	}
	page, ok := s.pages[id]
	if !ok {
		writeTestJSON(w, http.StatusNotFound, map[string]any{"message": "Page not found"})

		return
	}
	status := page.Status
	if status == "" {
		status = "current"
	}
	payload := map[string]any{
		"id": fmt.Sprint(id), "title": page.Title, "status": status,
		"createdAt": "2026-01-01T00:00:00Z", "authorId": "u1",
		"version": map[string]any{"number": page.Version, "createdAt": "2026-01-02T00:00:00Z", "authorId": "u1"},
		"body":    map[string]any{"atlas_doc_format": map[string]any{"value": page.Body}},
	}
	if page.Parent != "" {
		payload["parentId"] = page.Parent
	}
	if page.SpaceID != "" {
		payload["spaceId"] = page.SpaceID
	}
	writeTestJSON(w, http.StatusOK, payload)
}

func (s *crawlSite) space(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	s.mu.Lock()
	defer s.mu.Unlock()
	if status, failed := s.fail["space:"+id]; failed {
		writeTestJSON(w, status, map[string]any{"message": "space failed"})

		return
	}
	key, ok := s.spaces[id]
	if !ok {
		writeTestJSON(w, http.StatusNotFound, map[string]any{"message": "Space not found"})

		return
	}
	writeTestJSON(w, http.StatusOK, map[string]any{"id": id, "key": key})
}

func (s *crawlSite) pageComments(w http.ResponseWriter, r *http.Request) {
	id, _ := parseID(r.PathValue("id"))
	cursor := r.URL.Query().Get("cursor")

	s.mu.Lock()
	defer s.mu.Unlock()

	if cursor != "" {
		if status, failed := s.fail[fmt.Sprintf("comments:%d:cursor", id)]; failed {
			writeTestJSON(w, status, map[string]any{"message": "comments page failed"})

			return
		}
		writeTestJSON(w, http.StatusOK, map[string]any{"results": []map[string]any{}, "_links": map[string]any{}})

		return
	}
	if status, failed := s.fail[fmt.Sprintf("comments:%d", id)]; failed {
		writeTestJSON(w, status, map[string]any{"message": "comments failed"})

		return
	}
	results := []map[string]any{}
	for _, comment := range s.comments[id] {
		if comment.Parent == "" {
			results = append(results, commentPayload(comment))
		}
	}
	links := map[string]any{}
	if next := s.commentNext[id]; next != "" {
		links["next"] = next
	}
	writeTestJSON(w, http.StatusOK, map[string]any{"results": results, "_links": links})
}

func (s *crawlSite) commentChildren(w http.ResponseWriter, r *http.Request) {
	parent := r.PathValue("id")

	s.mu.Lock()
	defer s.mu.Unlock()

	if status, failed := s.fail["commentchildren:"+parent]; failed {
		writeTestJSON(w, status, map[string]any{"message": "comment replies failed"})

		return
	}

	results := []map[string]any{}
	for _, comments := range s.comments {
		for _, comment := range comments {
			if comment.Parent == parent {
				results = append(results, commentPayload(comment))
			}
		}
	}
	writeTestJSON(w, http.StatusOK, map[string]any{"results": results, "_links": map[string]any{}})
}

func commentPayload(comment testComment) map[string]any {
	return map[string]any{
		"id": comment.ID, "parentCommentId": comment.Parent,
		"version": map[string]any{"createdAt": "2026-01-03T00:00:00Z", "authorId": "u1"},
		"body":    map[string]any{"atlas_doc_format": map[string]any{"value": comment.Body}},
	}
}

func (s *crawlSite) pageChildren(w http.ResponseWriter, r *http.Request) {
	id, _ := parseID(r.PathValue("id"))

	s.mu.Lock()
	defer s.mu.Unlock()

	if status, failed := s.fail[fmt.Sprintf("children:%d", id)]; failed {
		writeTestJSON(w, status, map[string]any{"message": "children failed"})

		return
	}
	results := []map[string]any{}
	for _, child := range s.children[id] {
		results = append(results, map[string]any{"id": fmt.Sprint(child), "type": "page"})
	}
	writeTestJSON(w, http.StatusOK, map[string]any{"results": results, "_links": map[string]any{}})
}

func (s *crawlSite) search(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if status, failed := s.fail["search"]; failed {
		writeTestJSON(w, status, map[string]any{"message": "search failed"})

		return
	}
	results := []map[string]any{}
	for _, id := range s.macro[r.URL.Query().Get("cql")] {
		results = append(results, map[string]any{"content": map[string]any{"id": fmt.Sprint(id), "type": "page"}})
	}
	writeTestJSON(w, http.StatusOK, map[string]any{"results": results, "totalSize": len(results)})
}

func (s *crawlSite) user(w http.ResponseWriter, r *http.Request) {
	writeTestJSON(w, http.StatusOK, map[string]any{"accountId": r.URL.Query().Get("accountId"), "displayName": "Ada Lovelace"})
}

func parseID(raw string) (int64, error) {
	var id int64
	_, err := fmt.Sscan(raw, &id)

	return id, err
}

func writeTestJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func adfText(text string) string {
	raw, _ := json.Marshal(map[string]any{"type": "text", "text": text})

	return string(raw)
}

func adfLink(id int64) string {
	raw, _ := json.Marshal(map[string]any{
		"type": "text", "text": fmt.Sprintf("page %d", id),
		"marks": []any{map[string]any{"type": "link", "attrs": map[string]any{
			"href": fmt.Sprintf("/wiki/spaces/S/pages/%d/Page", id),
		}}},
	})

	return string(raw)
}

func adfAbsLink(host string, id int64) string {
	raw, _ := json.Marshal(map[string]any{
		"type": "text", "text": fmt.Sprintf("page %d", id),
		"marks": []any{map[string]any{"type": "link", "attrs": map[string]any{
			"href": fmt.Sprintf("http://%s/wiki/spaces/S/pages/%d/Page", host, id),
		}}},
	})

	return string(raw)
}

func adfMacro(cql string) string {
	raw, _ := json.Marshal(map[string]any{
		"type": "extension",
		"attrs": map[string]any{
			"extensionType": "com.atlassian.confluence.macro.core", "extensionKey": "contentbylabel",
			"parameters": map[string]any{"macroParams": map[string]any{"cql": map[string]any{"value": cql}}},
		},
	})

	return string(raw)
}

func adfDoc(nodes ...string) string {
	return fmt.Sprintf(`{"version":1,"type":"doc","content":[{"type":"paragraph","content":[%s]}]}`, strings.Join(nodes, ","))
}

func refIDs(refs []PageRef) []int64 {
	ids := make([]int64, 0, len(refs))
	for _, ref := range refs {
		ids = append(ids, ref.ID)
	}

	return ids
}

func seeded(t *testing.T, site *crawlSite, ids ...int64) Options {
	t.Helper()

	seeds := make([]PageRef, 0, len(ids))
	for _, id := range ids {
		seeds = append(seeds, PageRef{Host: site.host(), ID: id})
	}

	return Options{
		Clients: site.clients(t), Seeds: seeds, SpaceKey: "S",
		MaxDepth: 3, Concurrency: 1, QueueSize: 10,
	}
}

func seededWith(t *testing.T, site *crawlSite, followChildren bool, ids ...int64) Options {
	t.Helper()

	opts := seeded(t, site, ids...)
	opts.FollowChildren = followChildren

	return opts
}

func TestCrawlFailsWhenASeedCannotAuthenticate(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfText("end"))}
	site.fail["page:1"] = http.StatusUnauthorized

	_, err := Crawl(context.Background(), seeded(t, site, 1))
	if err == nil || !IsAuthFailure(err) {
		t.Fatalf("err = %v, want the failed seed authentication reported", err)
	}
}

func TestIsolatedPageFailureLeavesOtherPagesCrawled(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfLink(2), adfLink(3))}
	site.pages[2] = testPage{Title: "Two", Version: 1, Body: adfDoc(adfText("ok"))}
	site.pages[3] = testPage{Title: "Three", Version: 1, Body: adfDoc(adfText("never read"))}
	site.fail["page:3"] = http.StatusInternalServerError

	res, err := Crawl(context.Background(), seeded(t, site, 1))
	if err != nil {
		t.Fatalf("an isolated page failure must not fail the crawl: %v", err)
	}
	if page := res.Pages[PageKey(site.host(), 2)]; page == nil || page.Status != PageFetched {
		t.Fatalf("page 2 = %+v, want fetched beside the failure", page)
	}
	failed := res.Pages[PageKey(site.host(), 3)]
	if failed == nil || failed.Status != PageFailed || failed.Err == nil {
		t.Fatalf("page 3 = %+v, want a failed page with its cause", failed)
	}
	if !res.Incomplete || !strings.Contains(strings.Join(res.IncompleteReasons, " "), "page 3") {
		t.Fatalf("reasons = %v, want the unvisited links of page 3 reported", res.IncompleteReasons)
	}

	// At the depth limit a failed page hides nothing in scope.
	shallow := seeded(t, site, 1)
	shallow.MaxDepth = 1
	res, err = Crawl(context.Background(), shallow)
	if err != nil {
		t.Fatalf("shallow crawl: %v", err)
	}
	if res.Incomplete {
		t.Fatalf("reasons = %v, a failure at the depth limit leaves nothing unvisited", res.IncompleteReasons)
	}
}

func previously(pages map[string]*Page) map[string]Previous {
	previous := make(map[string]Previous, len(pages))
	for key, page := range pages {
		previous[key] = page.Previous()
	}

	return previous
}

func TestCrawlResolvesEachPagesOwnSpaceKey(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{
		Title: "One", Version: 1, SpaceID: "10",
		Body: `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"see ","marks":[{"type":"link","attrs":{"href":"/spaces/OPS/pages/2/Two"}}]}]}]}`,
	}
	site.pages[2] = testPage{Title: "Two", Version: 1, Body: `{"type":"doc","content":[]}`, SpaceID: "20"}
	site.pages[3] = testPage{Title: "Three", Version: 1, Body: `{"type":"doc","content":[]}`, SpaceID: "10"}
	site.children[1] = []int64{3}
	site.spaces["10"] = "DOCS"
	site.spaces["20"] = "OPS"

	res, err := Crawl(context.Background(), Options{
		Clients: site.clients(t), Seeds: []PageRef{{Host: site.host(), ID: 1}},
		SpaceKey: "DOCS", MaxDepth: 2, Concurrency: 4, QueueSize: 10, FollowChildren: true,
	})
	if err != nil {
		t.Fatalf("crawl: %v", err)
	}
	if got := res.Pages[PageKey(site.host(), 1)].SpaceKey; got != "DOCS" {
		t.Fatalf("page 1 space = %q, want DOCS", got)
	}
	if got := res.Pages[PageKey(site.host(), 2)].SpaceKey; got != "OPS" {
		t.Fatalf("page 2 space = %q, want the page's own space OPS", got)
	}
	if got := site.requestCount("/wiki/api/v2/spaces/10"); got != 1 {
		t.Fatalf("space 10 lookups = %d, want one cached lookup for both pages", got)
	}
	if got := site.requestCount("/wiki/api/v2/spaces/20"); got != 1 {
		t.Fatalf("space 20 lookups = %d, want one", got)
	}
}

func TestGetSpaceKeyMergesConcurrentLookups(t *testing.T) {
	site := newCrawlSite(t)
	site.spaces["10"] = "DOCS"
	client := site.clients(t).ForHost(site.host())

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key, err := client.GetSpaceKey(context.Background(), "10")
			if err == nil && key != "DOCS" {
				err = fmt.Errorf("key = %q, want DOCS", key)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent lookup: %v", err)
		}
	}
	if got := site.requestCount("/wiki/api/v2/spaces/10"); got != 1 {
		t.Fatalf("space 10 requests = %d, want one shared request", got)
	}
}

func TestGetSpaceKeyRejectsAndDoesNotCacheAnEmptyKey(t *testing.T) {
	site := newCrawlSite(t)
	site.spaces["10"] = ""
	client := site.clients(t).ForHost(site.host())

	if key, err := client.GetSpaceKey(context.Background(), "10"); err == nil {
		t.Fatalf("key = %q, want an error for an empty key", key)
	}
	site.mu.Lock()
	site.spaces["10"] = "OPS"
	site.mu.Unlock()
	key, err := client.GetSpaceKey(context.Background(), "10")
	if err != nil || key != "OPS" {
		t.Fatalf("second lookup = %q, %v, want OPS after the correction", key, err)
	}
	if got := site.requestCount("/wiki/api/v2/spaces/10"); got != 2 {
		t.Fatalf("space 10 requests = %d, want the empty answer not cached", got)
	}
}

func TestCrawlIncrementalResolvesEachPagesOwnSpaceKey(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, SpaceID: "10", Body: adfDoc(adfText("see"), adfLink(2))}
	site.pages[2] = testPage{Title: "Two", Version: 1, SpaceID: "20", Body: adfDoc(adfText("leaf"))}
	site.spaces["10"] = "DOCS"
	site.spaces["20"] = "OPS"

	full, err := Crawl(context.Background(), seeded(t, site, 1))
	if err != nil {
		t.Fatalf("full crawl: %v", err)
	}
	previous := previously(full.Pages)

	// A fresh client set, so the incremental lookups are really made.
	next := seeded(t, site, 1)
	next.Previous = previous
	res, err := Crawl(context.Background(), next)
	if err != nil {
		t.Fatalf("incremental crawl: %v", err)
	}
	one := res.Pages[PageKey(site.host(), 1)]
	two := res.Pages[PageKey(site.host(), 2)]
	if one == nil || one.Status != PageUnchanged || two == nil || two.Status != PageUnchanged {
		t.Fatalf("pages 1/2 = %+v %+v, want both unchanged", one, two)
	}
	if one.SpaceKey != "DOCS" || two.SpaceKey != "OPS" {
		t.Fatalf("incremental spaces = %q / %q, want DOCS / OPS", one.SpaceKey, two.SpaceKey)
	}
}

func TestCrawlSpaceLookupFailureWarnsAndFallsBack(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, SpaceID: "10", Body: adfDoc(adfText("hello"))}
	site.spaces["10"] = "DOCS"
	site.fail["space:10"] = http.StatusInternalServerError

	opts := seeded(t, site, 1)
	opts.SpaceKey = "FALLBACK"
	res, err := Crawl(context.Background(), opts)
	if err != nil {
		t.Fatalf("crawl: %v", err)
	}
	page := res.Pages[PageKey(site.host(), 1)]
	if page.SpaceKey != "FALLBACK" {
		t.Fatalf("space = %q, want the fallback key", page.SpaceKey)
	}
	if !strings.Contains(strings.Join(page.Warnings, " "), "space key lookup failed") {
		t.Fatalf("warnings = %v, want the space lookup warning", page.Warnings)
	}
}

func TestCrawlIncrementalSpaceLookupFailureWarnsAndFallsBack(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, SpaceID: "10", Body: adfDoc(adfText("hello"))}
	site.spaces["10"] = "DOCS"

	full, err := Crawl(context.Background(), seeded(t, site, 1))
	if err != nil {
		t.Fatalf("full crawl: %v", err)
	}
	previous := previously(full.Pages)

	site.fail["space:10"] = http.StatusInternalServerError
	next := seeded(t, site, 1)
	next.SpaceKey = "FALLBACK"
	next.Previous = previous
	res, err := Crawl(context.Background(), next)
	if err != nil {
		t.Fatalf("incremental crawl: %v", err)
	}
	page := res.Pages[PageKey(site.host(), 1)]
	if page.Status != PageUnchanged || page.SpaceKey != "FALLBACK" {
		t.Fatalf("page = %+v, want an unchanged page on the fallback key", page)
	}
	if !strings.Contains(strings.Join(page.Warnings, " "), "space key lookup failed") {
		t.Fatalf("warnings = %v, want the space lookup warning", page.Warnings)
	}
}

func TestCrawlKeepsDiscoveryErrorCauses(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfText("one"))}
	site.pages[2] = testPage{Title: "Two", Version: 1, Body: adfDoc(adfText("two"))}
	site.fail["comments:1"] = http.StatusTooManyRequests
	site.fail["children:2"] = http.StatusInternalServerError

	res, err := Crawl(context.Background(), seededWith(t, site, true, 1, 2))
	if err != nil {
		t.Fatalf("crawl: %v", err)
	}
	one := res.Pages[PageKey(site.host(), 1)]
	if len(one.DiscoveryErrors) != 1 || !IsSourceWideFailure(one.DiscoveryErrors[0]) {
		t.Fatalf("page 1 discovery errors = %v, want the rate-limited comment listing kept as a source-wide cause", one.DiscoveryErrors)
	}
	two := res.Pages[PageKey(site.host(), 2)]
	if len(two.DiscoveryErrors) != 1 || IsSourceWideFailure(two.DiscoveryErrors[0]) {
		t.Fatalf("page 2 discovery errors = %v, want the child listing failure kept as a page-local cause", two.DiscoveryErrors)
	}
}

func TestCrawlReachesEachPageOnceAcrossSeeds(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfText("links:"), adfLink(2), adfLink(3))}
	site.pages[2] = testPage{Title: "Two", Version: 1, Body: adfDoc(adfLink(1), adfLink(4))}
	site.pages[3] = testPage{Title: "Three", Version: 1, Body: adfDoc(adfText("end"))}
	site.pages[4] = testPage{Title: "Four", Version: 1, Body: adfDoc(adfLink(3))}

	res, err := Crawl(context.Background(), seeded(t, site, 1, 4))
	if err != nil {
		t.Fatalf("crawl: %v", err)
	}
	if res.Incomplete {
		t.Fatalf("complete crawl reported incomplete: %v", res.IncompleteReasons)
	}
	for _, id := range []int64{1, 2, 3, 4} {
		if page := res.Pages[PageKey(site.host(), id)]; page == nil || page.Status != PageFetched {
			t.Fatalf("page %d = %+v, want fetched", id, page)
		}
	}
	if got := site.requestCount("/wiki/api/v2/pages/3 body"); got != 1 {
		t.Fatalf("page 3 fetched %d times, want once", got)
	}
	if got := refIDs(res.Pages[PageKey(site.host(), 1)].Links.Content); !slices.Equal(got, []int64{2, 3}) {
		t.Fatalf("page 1 content links = %v, want [2 3]", got)
	}
	if got := site.requestCount("/wiki/rest/api/user"); got == 0 {
		t.Fatal("author names must be resolved")
	}
}

func TestCrawlReportsProgressThroughTheCallback(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfText("end"))}

	var events []Event
	opts := seeded(t, site, 1)
	opts.OnEvent = func(event Event) { events = append(events, event) }
	if _, err := Crawl(context.Background(), opts); err != nil {
		t.Fatalf("crawl: %v", err)
	}

	if len(events) != 1 || events[0].Kind != "page" || events[0].Status != PageFetched ||
		events[0].PageID != 1 || events[0].Title != "One" || events[0].Depth != 0 {
		t.Fatalf("events = %+v, want one page event for page 1", events)
	}
}

func TestIncrementalFollowsACommentOnlyLinkChange(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfLink(2))}
	site.pages[2] = testPage{Title: "Two", Version: 1, Body: adfDoc(adfText("end"))}
	site.pages[3] = testPage{Title: "Three", Version: 1, Body: adfDoc(adfText("found through a comment"))}

	first, err := Crawl(context.Background(), seeded(t, site, 1))
	if err != nil {
		t.Fatalf("first crawl: %v", err)
	}
	if first.Pages[PageKey(site.host(), 3)] != nil {
		t.Fatal("page 3 must not be reachable before the comment exists")
	}

	// Title, version and attachments stay as they are; only a comment adds a link.
	site.comments[1] = []testComment{{ID: "c1", Body: adfDoc(adfLink(3))}}

	opts := seeded(t, site, 1)
	opts.Previous = previously(first.Pages)
	second, err := Crawl(context.Background(), opts)
	if err != nil {
		t.Fatalf("second crawl: %v", err)
	}

	one := second.Pages[PageKey(site.host(), 1)]
	if one == nil || one.Status != PageUnchanged {
		t.Fatalf("page 1 = %+v, want unchanged", one)
	}
	if got := refIDs(one.Links.Comments); !slices.Equal(got, []int64{3}) {
		t.Fatalf("page 1 comment links = %v, want [3]", got)
	}
	if page := second.Pages[PageKey(site.host(), 3)]; page == nil || page.Status != PageFetched {
		t.Fatalf("page 3 = %+v, want fetched through the comment link", page)
	}
	if got := site.requestCount("/wiki/api/v2/pages/1 body"); got != 1 {
		t.Fatalf("page 1 body fetched %d times, want once: an unchanged page is not fetched again", got)
	}
}

func TestIncrementalRunsMacroQueriesOnAnUnchangedPage(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfMacro("label = runbook"))}
	site.pages[2] = testPage{Title: "Two", Version: 1, Body: adfDoc(adfText("listed by the macro"))}
	site.pages[3] = testPage{Title: "Three", Version: 1, Body: adfDoc(adfText("added to the macro result"))}
	site.macro["label = runbook"] = []int64{2}

	first, err := Crawl(context.Background(), seeded(t, site, 1))
	if err != nil {
		t.Fatalf("first crawl: %v", err)
	}
	if got := refIDs(first.Pages[PageKey(site.host(), 1)].Links.Macro); !slices.Equal(got, []int64{2}) {
		t.Fatalf("first macro links = %v, want [2]", got)
	}

	// The page itself does not change; its macro now lists one more page.
	site.macro["label = runbook"] = []int64{2, 3}

	opts := seeded(t, site, 1)
	opts.Previous = previously(first.Pages)
	second, err := Crawl(context.Background(), opts)
	if err != nil {
		t.Fatalf("second crawl: %v", err)
	}

	one := second.Pages[PageKey(site.host(), 1)]
	if one == nil || one.Status != PageUnchanged {
		t.Fatalf("page 1 = %+v, want unchanged", one)
	}
	if got := refIDs(one.Links.Macro); !slices.Equal(got, []int64{2, 3}) {
		t.Fatalf("macro links = %v, want [2 3]", got)
	}
	if page := second.Pages[PageKey(site.host(), 3)]; page == nil || page.Status != PageFetched {
		t.Fatalf("page 3 = %+v, want fetched from the refreshed macro", page)
	}
	if got := site.requestCount("/wiki/api/v2/pages/1 body"); got != 1 {
		t.Fatalf("page 1 body fetched %d times, want once", got)
	}
}

func TestCrawlKeepsLinkSetsSeparateAndDropsARemovedLink(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfLink(2), adfLink(3), adfMacro("label = m"))}
	for _, id := range []int64{2, 3, 4, 5, 6} {
		site.pages[id] = testPage{Title: "Page", Version: 1, Body: adfDoc(adfText("end"))}
	}
	site.comments[1] = []testComment{{ID: "c1", Body: adfDoc(adfLink(2), adfLink(5))}}
	site.children[1] = []int64{4}
	site.macro["label = m"] = []int64{6}

	first, err := Crawl(context.Background(), seededWith(t, site, true, 1))
	if err != nil {
		t.Fatalf("first crawl: %v", err)
	}
	one := first.Pages[PageKey(site.host(), 1)]
	if got := refIDs(one.Links.Content); !slices.Equal(got, []int64{2, 3}) {
		t.Fatalf("content links = %v, want [2 3]", got)
	}
	if got := refIDs(one.Links.Comments); !slices.Equal(got, []int64{2, 5}) {
		t.Fatalf("comment links = %v, want [2 5]", got)
	}
	if got := refIDs(one.Links.Macro); !slices.Equal(got, []int64{6}) {
		t.Fatalf("macro links = %v, want [6]", got)
	}
	if got := refIDs(one.Links.Children); !slices.Equal(got, []int64{4}) {
		t.Fatalf("child links = %v, want [4]", got)
	}
	if got := refIDs(one.Links.All()); !slices.Equal(got, []int64{2, 3, 5, 6, 4}) {
		t.Fatalf("all links = %v, want each page once in discovery order", got)
	}

	// Page 1 is edited: the link to 2 is removed from the body and the version moves, and
	// the comment no longer links it either.
	site.pages[1] = testPage{Title: "One", Version: 2, Body: adfDoc(adfLink(3), adfMacro("label = m"))}
	site.comments[1] = []testComment{{ID: "c1", Body: adfDoc(adfLink(5))}}

	opts := seededWith(t, site, true, 1)
	opts.Previous = previously(first.Pages)
	second, err := Crawl(context.Background(), opts)
	if err != nil {
		t.Fatalf("second crawl: %v", err)
	}
	edited := second.Pages[PageKey(site.host(), 1)]
	if edited.Status != PageFetched {
		t.Fatalf("page 1 = %+v, want fetched again after an edit", edited)
	}
	if got := refIDs(edited.Links.Content); !slices.Equal(got, []int64{3}) {
		t.Fatalf("content links after the edit = %v, want [3]", got)
	}
	if got := refIDs(edited.Links.All()); slices.Contains(got, int64(2)) {
		t.Fatalf("all links after the edit = %v, the removed link must be gone", got)
	}
}

func TestIncompleteDiscoveryIsSeparateFromDeletion(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfLink(2), adfLink(9))}
	site.pages[2] = testPage{Title: "Two", Version: 1, Body: adfDoc(adfText("end"))}

	// Page 9 is absent: a confirmed deletion, not incomplete discovery.
	res, err := Crawl(context.Background(), seeded(t, site, 1))
	if err != nil {
		t.Fatalf("crawl: %v", err)
	}
	if res.Incomplete {
		t.Fatalf("a 404 page is a deletion, not incomplete discovery: %v", res.IncompleteReasons)
	}
	if gone := res.Pages[PageKey(site.host(), 9)]; gone == nil || gone.Status != PageDeleted {
		t.Fatalf("page 9 = %+v, want deleted", gone)
	}

	// A failed comment fetch could hide links, so the crawl is incomplete instead.
	site.fail["comments:1"] = http.StatusInternalServerError
	res, err = Crawl(context.Background(), seeded(t, site, 1))
	if err != nil {
		t.Fatalf("crawl with failed comments: %v", err)
	}
	if !res.Incomplete || !strings.Contains(strings.Join(res.IncompleteReasons, " "), "comments of page 1") {
		t.Fatalf("reasons = %v, want the failed comment fetch reported", res.IncompleteReasons)
	}
	one := res.Pages[PageKey(site.host(), 1)]
	if one.Status != PageFetched || len(one.Warnings) == 0 || !strings.Contains(one.Warnings[0], "comments fetch failed") {
		t.Fatalf("page 1 = %+v, want the warning kept on the page", one)
	}
}

func TestIncompleteDiscoveryWhenChildrenOrMacroQueriesFail(t *testing.T) {
	t.Run("children", func(t *testing.T) {
		site := newCrawlSite(t)
		site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfText("parent"))}
		site.pages[3] = testPage{Title: "Three", Version: 1, Body: adfDoc(adfText("child"))}
		site.children[1] = []int64{3}
		site.fail["children:1"] = http.StatusInternalServerError

		res, err := Crawl(context.Background(), seededWith(t, site, true, 1))
		if err != nil {
			t.Fatalf("crawl: %v", err)
		}
		if !res.Incomplete || !strings.Contains(strings.Join(res.IncompleteReasons, " "), "children of page 1") {
			t.Fatalf("reasons = %v, want the failed child listing reported", res.IncompleteReasons)
		}
	})

	t.Run("macro", func(t *testing.T) {
		site := newCrawlSite(t)
		site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfMacro("label = runbook"))}
		site.fail["search"] = http.StatusInternalServerError

		res, err := Crawl(context.Background(), seeded(t, site, 1))
		if err != nil {
			t.Fatalf("crawl: %v", err)
		}
		if !res.Incomplete || !strings.Contains(strings.Join(res.IncompleteReasons, " "), "contentbylabel query") {
			t.Fatalf("reasons = %v, want the failed macro query reported", res.IncompleteReasons)
		}
	})
}

func TestCommentListingFailuresAreIncompleteExceptTheFirst404(t *testing.T) {
	t.Run("first listing 404 is no comments", func(t *testing.T) {
		site := newCrawlSite(t)
		site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfText("end"))}
		site.fail["comments:1"] = http.StatusNotFound

		res, err := Crawl(context.Background(), seeded(t, site, 1))
		if err != nil {
			t.Fatalf("crawl: %v", err)
		}
		if res.Incomplete {
			t.Fatalf("reasons = %v, a 404 on the first comment listing means no comments", res.IncompleteReasons)
		}
	})

	t.Run("later comment page 404", func(t *testing.T) {
		site := newCrawlSite(t)
		site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfText("end"))}
		site.comments[1] = []testComment{{ID: "c1", Body: adfDoc(adfText("hi"))}}
		site.commentNext[1] = "/wiki/api/v2/pages/1/footer-comments?cursor=second"
		site.fail["comments:1:cursor"] = http.StatusNotFound

		res, err := Crawl(context.Background(), seeded(t, site, 1))
		if err != nil {
			t.Fatalf("crawl: %v", err)
		}
		if !res.Incomplete || !strings.Contains(strings.Join(res.IncompleteReasons, " "), "comments of page 1") {
			t.Fatalf("reasons = %v, want the failed comment page reported", res.IncompleteReasons)
		}
	})

	t.Run("reply 404", func(t *testing.T) {
		site := newCrawlSite(t)
		site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfText("end"))}
		site.comments[1] = []testComment{{ID: "c1", Body: adfDoc(adfText("hi"))}}
		site.fail["commentchildren:c1"] = http.StatusNotFound

		res, err := Crawl(context.Background(), seeded(t, site, 1))
		if err != nil {
			t.Fatalf("crawl: %v", err)
		}
		if !res.Incomplete || !strings.Contains(strings.Join(res.IncompleteReasons, " "), "comments of page 1") {
			t.Fatalf("reasons = %v, want the failed reply listing reported", res.IncompleteReasons)
		}
	})
}

func TestCancelledCrawlIsIncomplete(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfText("end"))}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	res, err := Crawl(ctx, seeded(t, site, 1))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if !res.Incomplete || !strings.Contains(strings.Join(res.IncompleteReasons, " "), "stopped") {
		t.Fatalf("reasons = %v, want the cancelled crawl marked incomplete", res.IncompleteReasons)
	}
}

func TestSaturatedQueueIsIncomplete(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfLink(2), adfLink(3), adfLink(4))}
	for _, id := range []int64{2, 3, 4} {
		site.pages[id] = testPage{Title: "Page", Version: 1, Body: adfDoc(adfText("end"))}
	}

	opts := seeded(t, site, 1)
	opts.QueueSize = 1
	res, err := Crawl(context.Background(), opts)
	if err == nil || !strings.Contains(err.Error(), "saturated") {
		t.Fatalf("err = %v, want the saturated queue reported", err)
	}
	if !res.Incomplete || !strings.Contains(strings.Join(res.IncompleteReasons, " "), "dropped") {
		t.Fatalf("reasons = %v, want the dropped pages marked incomplete", res.IncompleteReasons)
	}
}

func TestShorterRouteFoundLaterStillExpandsThePage(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfLink(2), adfLink(3))}
	site.pages[2] = testPage{Title: "Slow", Version: 1, Body: adfDoc(adfLink(5))}
	site.pages[3] = testPage{Title: "Fast", Version: 1, Body: adfDoc(adfLink(4))}
	site.pages[4] = testPage{Title: "Four", Version: 1, Body: adfDoc(adfLink(5))}
	site.pages[5] = testPage{Title: "Five", Version: 1, Body: adfDoc(adfLink(6))}
	site.pages[6] = testPage{Title: "Six", Version: 1, Body: adfDoc(adfText("end"))}
	site.delay[2] = 500 * time.Millisecond

	opts := seeded(t, site, 1)
	opts.MaxDepth = 3
	opts.Concurrency = 2
	res, err := Crawl(context.Background(), opts)
	if err != nil {
		t.Fatalf("crawl: %v", err)
	}

	five := res.Pages[PageKey(site.host(), 5)]
	if five == nil || five.Depth != 2 {
		t.Fatalf("page 5 = %+v, want reached at depth 2", five)
	}
	if six := res.Pages[PageKey(site.host(), 6)]; six == nil || six.Status != PageFetched {
		t.Fatalf("page 6 = %+v, want fetched through page 5 at depth 2", six)
	}
}

func TestSeedsAreRegisteredBeforeDiscovery(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfLink(2))}
	site.pages[2] = testPage{Title: "Two", Version: 1, Body: adfDoc(adfLink(3))}
	site.pages[3] = testPage{Title: "Three", Version: 1, Body: adfDoc(adfText("end"))}

	opts := seeded(t, site, 1, 2)
	opts.MaxDepth = 1
	res, err := Crawl(context.Background(), opts)
	if err != nil {
		t.Fatalf("crawl: %v", err)
	}
	if page := res.Pages[PageKey(site.host(), 3)]; page == nil || page.Status != PageFetched {
		t.Fatalf("page 3 = %+v, want fetched as a child of seed 2 at depth 1", page)
	}
	if two := res.Pages[PageKey(site.host(), 2)]; two == nil || two.Depth != 0 {
		t.Fatalf("seed 2 = %+v, want depth 0", two)
	}
}

func TestFailedPageAtTheDepthLimitBecomesIncompleteOnAShorterRoute(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfLink(2), adfLink(3))}
	site.pages[2] = testPage{Title: "Slow", Version: 1, Body: adfDoc(adfLink(5))}
	site.pages[3] = testPage{Title: "Fast", Version: 1, Body: adfDoc(adfLink(4))}
	site.pages[4] = testPage{Title: "Four", Version: 1, Body: adfDoc(adfLink(5))}
	site.pages[5] = testPage{Title: "Five", Version: 1, Body: adfDoc(adfText("end"))}
	site.fail["page:5"] = http.StatusInternalServerError
	site.delay[2] = 100 * time.Millisecond
	site.delay[5] = 400 * time.Millisecond

	opts := seeded(t, site, 1)
	opts.MaxDepth = 3
	opts.Concurrency = 2
	res, err := Crawl(context.Background(), opts)
	if err != nil {
		t.Fatalf("crawl: %v", err)
	}
	if !res.Incomplete || !strings.Contains(strings.Join(res.IncompleteReasons, " "), "page 5") {
		t.Fatalf("reasons = %v, want the failed page 5 in scope reported", res.IncompleteReasons)
	}
}

func TestCrawlRejectsANegativeMaxDepth(t *testing.T) {
	site := newCrawlSite(t)
	site.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfText("end"))}

	opts := seeded(t, site, 1)
	opts.MaxDepth = -1
	if _, err := Crawl(context.Background(), opts); err == nil {
		t.Fatal("want a negative max depth rejected")
	}
}

func TestIncrementalRefreshesLinksWhenTheHostScopeChanges(t *testing.T) {
	siteA := newCrawlSite(t)
	siteB := newCrawlSite(t)
	siteA.pages[1] = testPage{Title: "One", Version: 1, Body: adfDoc(adfAbsLink(siteB.host(), 21))}
	siteB.pages[21] = testPage{Title: "B", Version: 1, Body: adfDoc(adfText("end"))}

	first, err := Crawl(context.Background(), seeded(t, siteA, 1))
	if err != nil {
		t.Fatalf("first crawl: %v", err)
	}
	if got := first.Pages[PageKey(siteA.host(), 1)].Links.Content; len(got) != 0 {
		t.Fatalf("first content links = %v, want none while host B is out of scope", got)
	}

	opts := seeded(t, siteA, 1)
	opts.Clients.Add(siteB.clients(t).ForHost(siteB.host()))
	opts.Previous = previously(first.Pages)
	second, err := Crawl(context.Background(), opts)
	if err != nil {
		t.Fatalf("second crawl: %v", err)
	}
	one := second.Pages[PageKey(siteA.host(), 1)]
	if one == nil || one.Status != PageFetched {
		t.Fatalf("page 1 = %+v, want fetched again after the scope grew", one)
	}
	if got := refIDs(one.Links.Content); !slices.Equal(got, []int64{21}) {
		t.Fatalf("content links = %v, want [21] from host B", got)
	}
	if page := second.Pages[PageKey(siteB.host(), 21)]; page == nil || page.Status != PageFetched {
		t.Fatalf("page 21 of host B = %+v, want fetched", page)
	}
}
