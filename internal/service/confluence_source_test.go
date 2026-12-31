package service

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/embedding/embeddingtest"
	"github.com/gkoos/eris/internal/indexer"
)

// crawlNumber reads a numeric crawl attribute a stored document reports.
func crawlNumber(t *testing.T, doc db.DocumentRecord, key string) int64 {
	t.Helper()

	number, ok := doc.Attributes[key].(json.Number)
	if !ok {
		t.Fatalf("document %s reports no numeric %s attribute: %v", doc.ID, key, doc.Attributes)
	}
	value, err := number.Int64()
	if err != nil {
		t.Fatalf("document %s attribute %s: %v", doc.ID, key, err)
	}

	return value
}

// crawlFlag reads a boolean crawl attribute a stored document reports.
func crawlFlag(t *testing.T, doc db.DocumentRecord, key string) bool {
	t.Helper()

	value, ok := doc.Attributes[key].(bool)
	if !ok {
		t.Fatalf("document %s reports no boolean %s attribute: %v", doc.ID, key, doc.Attributes)
	}

	return value
}

// crawlText reads a string crawl attribute a stored document reports.
func crawlText(t *testing.T, doc db.DocumentRecord, key string) string {
	t.Helper()

	value, ok := doc.Attributes[key].(string)
	if !ok {
		t.Fatalf("document %s reports no text %s attribute: %v", doc.ID, key, doc.Attributes)
	}

	return value
}

func readConfluenceDocument(t *testing.T, dbPath string, documentID string) db.DocumentRecord {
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

func TestConfluenceFirstScanIndexesPagesAndMetadata(t *testing.T) {
	api := newFakeConfluence(t)
	api.setPage(1001, "Getting Started", confLinkADF("Child page ", 1002))
	api.setPage(1002, "Install", confADF("Install the tool."))
	api.addComment(1001, fakeConfluenceComment{
		id: "c1", authorID: "u2", createdAt: "2026-01-07T08:00:00Z",
		body: confADF("A helpful note from Grace"),
	})

	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := confluenceSource("conf", api.seedURL(1001))
	resp, err := indexConfluence(t, api, sources, dbPath, nil)
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	if resp.PageCount != 2 {
		t.Fatalf("pageCount = %d, want 2", resp.PageCount)
	}
	result := resp.Sources[0]
	if result.Type != indexer.TypeConfluence || result.Outcome != db.OutcomeSuccess || result.FailedFiles != 0 || result.Incomplete {
		t.Fatalf("source result = %+v, want a clean direct confluence success", result)
	}
	if len(result.Seeds) != 1 || result.Seeds[0] != api.seedURL(1001) {
		t.Fatalf("seeds = %v", result.Seeds)
	}

	host := strings.TrimPrefix(api.server.URL, "http://")
	root := readConfluenceDocument(t, dbPath, "conf/"+host+"/1001")
	if root.Title != "Getting Started" || root.Host != host || root.ContainerKey != confluenceTestSpace ||
		!crawlFlag(t, root, db.AttrIsSeed) || crawlNumber(t, root, db.AttrDepth) != 0 || root.Revision != "1" {
		t.Fatalf("root = %+v", root)
	}
	if !strings.HasSuffix(root.SourceURL, "/wiki/pages/viewpage.action?pageId=1001") || root.CanonicalURL != root.SourceURL {
		t.Fatalf("urls = %q / %q", root.SourceURL, root.CanonicalURL)
	}
	if root.CreatedByName != "Ada Lovelace" || root.ModifiedByName != "Ada Lovelace" {
		t.Fatalf("authors = %q / %q", root.CreatedByName, root.ModifiedByName)
	}
	if crawlNumber(t, root, db.AttrLinksOut) != 1 || crawlNumber(t, root, db.AttrLinksIn) != 0 || root.Comments != 1 {
		t.Fatalf("counts = in %d out %d comments %d", crawlNumber(t, root, db.AttrLinksIn), crawlNumber(t, root, db.AttrLinksOut), root.Comments)
	}
	for _, want := range []string{"# Getting Started", "## Comments", "A helpful note from Grace"} {
		if !strings.Contains(root.Content, want) {
			t.Fatalf("content = %q, want %q", root.Content, want)
		}
	}
	if len(root.Sections) == 0 {
		t.Fatal("want sections")
	}

	child := readConfluenceDocument(t, dbPath, "conf/"+host+"/1002")
	if crawlFlag(t, child, db.AttrIsSeed) || crawlNumber(t, child, db.AttrDepth) != 1 || crawlNumber(t, child, db.AttrLinksIn) != 1 {
		t.Fatalf("child = %+v", child)
	}
	if countResults(t, dbPath, "Install") == 0 {
		t.Fatal("the child page must be searchable")
	}

	state := sourceStateOf(t, dbPath, "conf")
	if state.Type != indexer.TypeConfluence || state.Crawl == nil || state.Crawl.Mode != "direct" || state.Crawl.SeedCount != 1 {
		t.Fatalf("state = %+v, want direct crawl info", state)
	}
}

func TestConfluencePagesKeepTheirOwnSpaceKey(t *testing.T) {
	api := newFakeConfluence(t)
	api.setPage(1001, "Docs Root", confLinkADF("Ops page ", 1002))
	api.pages[1001].spaceID = "10"
	api.setPage(1002, "Ops Page", confADF("Ops page body."))
	api.pages[1002].spaceID = "20"
	api.spaces["10"] = "DOCS"
	api.spaces["20"] = "OPS"

	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := confluenceSource("conf", api.seedURL(1001))
	if _, err := indexConfluence(t, api, sources, dbPath, nil); err != nil {
		t.Fatalf("index: %v", err)
	}
	host := strings.TrimPrefix(api.server.URL, "http://")
	if got := readConfluenceDocument(t, dbPath, "conf/"+host+"/1001").ContainerKey; got != "DOCS" {
		t.Fatalf("seed page space = %q, want DOCS", got)
	}
	if got := readConfluenceDocument(t, dbPath, "conf/"+host+"/1002").ContainerKey; got != "OPS" {
		t.Fatalf("cross-space page space = %q, want OPS", got)
	}
}

func TestConfluenceUnchangedRescanSkipsWrites(t *testing.T) {
	api := newFakeConfluence(t)
	api.setPage(1001, "Root", confLinkADF("Child ", 1002))
	api.setPage(1002, "Child", confADF("Child body that does not change."))
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := confluenceSource("conf", api.seedURL(1001))
	if _, err := indexConfluence(t, api, sources, dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}
	host := strings.TrimPrefix(api.server.URL, "http://")
	before := crawlText(t, readConfluenceDocument(t, dbPath, "conf/"+host+"/1001"), db.AttrCrawledAt)

	// A later crawl stamps a new crawl time on every page.
	time.Sleep(1100 * time.Millisecond)
	second, err := indexConfluence(t, api, sources, dbPath, nil)
	if err != nil {
		t.Fatalf("second index: %v", err)
	}
	if second.Inserted != 0 || second.Updated != 0 || second.MetadataUpdates != 0 || second.Skipped != 2 {
		t.Fatalf("second index = inserted %d updated %d metadata %d skipped %d, want both pages skipped",
			second.Inserted, second.Updated, second.MetadataUpdates, second.Skipped)
	}
	if after := crawlText(t, readConfluenceDocument(t, dbPath, "conf/"+host+"/1001"), db.AttrCrawledAt); after != before {
		t.Fatalf("crawledAt = %q, want the stored %q kept", after, before)
	}
}

func TestConfluenceMalformedADFListItemDoesNotStopIndexing(t *testing.T) {
	api := newFakeConfluence(t)
	malformed := `{"type":"doc","version":1,"content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"orphan item text"}]}]}]}`
	api.setPage(1001, "Malformed", malformed)

	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := confluenceSource("conf", api.seedURL(1001))
	resp, err := indexConfluence(t, api, sources, dbPath, nil)
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	if resp.PageCount != 1 {
		t.Fatalf("pageCount = %d, want 1", resp.PageCount)
	}
	host := strings.TrimPrefix(api.server.URL, "http://")
	content := readConfluenceDocument(t, dbPath, "conf/"+host+"/1001").Content
	if !strings.Contains(content, "- orphan item text") {
		t.Fatalf("content = %q, want the orphan list item rendered", content)
	}
}

func TestConfluenceFailedPageIsRemovedWhileItsSiblingUpdates(t *testing.T) {
	api := newFakeConfluence(t)
	api.setPage(1001, "Getting Started", confLinkADF("Child page ", 1002))
	api.setPage(1002, "Install", confADF("Install v1."))
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := confluenceSource("conf", api.seedURL(1001))
	first, err := indexConfluence(t, api, sources, dbPath, nil)
	if err != nil {
		t.Fatalf("first index: %v", err)
	}

	api.setPage(1001, "Getting Started", confLinkADF("Updated root link ", 1002))
	api.failPage[1002] = http.StatusInternalServerError
	second, err := indexConfluence(t, api, sources, dbPath, nil)
	if err != nil {
		t.Fatalf("second index: %v", err)
	}

	host := strings.TrimPrefix(api.server.URL, "http://")
	if documentExists(t, dbPath, "conf/"+host+"/1002") {
		t.Fatal("the failed page must be removed from the index")
	}
	if countResults(t, dbPath, "Install") != 0 {
		t.Fatal("the failed page must leave search")
	}
	if countResults(t, dbPath, "Updated root") == 0 {
		t.Fatal("the readable sibling must commit its update")
	}
	result := second.Sources[0]
	if result.FailedFiles != 1 || result.Outcome != db.OutcomeSuccessWithWarnings || !result.Incomplete {
		t.Fatalf("result = %+v, want one failure and a warning", result)
	}
	if result.CompletedAt == first.Sources[0].CompletedAt {
		t.Fatal("the last-success timestamp must move on")
	}
	if state := sourceStateOf(t, dbPath, "conf"); !state.HasFailures {
		t.Fatalf("state = %+v, want the retry flag set", state)
	}
}

func TestConfluenceFailedParentKeepsUnvisitedChildOnRefreshAndRebuild(t *testing.T) {
	api := newFakeConfluence(t)
	api.setPage(1001, "Runbook", confADF("Top page."))
	api.setPage(1002, "Parent", confADF("Parent page."))
	api.setPage(1003, "Child", confADF("Child page."))
	api.setPage(1004, "Hidden", confADF("Hidden grandchild page."))
	api.setChildren(1001, 1002)
	api.setChildren(1002, 1003, 1004)

	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := confluenceSource("conf", api.seedURL(1001))
	if _, err := indexConfluence(t, api, sources, dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}

	api.failPage[1002] = http.StatusInternalServerError
	second, err := indexConfluence(t, api, sources, dbPath, nil)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	host := strings.TrimPrefix(api.server.URL, "http://")
	if documentExists(t, dbPath, "conf/"+host+"/1002") {
		t.Fatal("the failed parent must be removed")
	}
	for _, id := range []string{"1003", "1004"} {
		if !documentExists(t, dbPath, "conf/"+host+"/"+id) {
			t.Fatalf("unvisited page %s must keep its earlier index", id)
		}
	}
	if result := second.Sources[0]; result.RetainedPages != 2 || !result.Incomplete {
		t.Fatalf("result = %+v, want two retained pages and incomplete discovery", result)
	}

	if _, err := indexConfluence(t, api, sources, dbPath, func(r *IndexRequest) { r.Rebuild = true }); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if documentExists(t, dbPath, "conf/"+host+"/1002") {
		t.Fatal("a rebuild must not keep the failed parent")
	}
	for _, id := range []string{"1003", "1004"} {
		if !documentExists(t, dbPath, "conf/"+host+"/"+id) {
			t.Fatalf("a rebuild must carry the unvisited page %s over", id)
		}
	}

	// The parent recovers without a version change and a new child appears.
	api.allowPage(1002)
	api.setPage(1005, "New child", confADF("Added while the parent failed."))
	api.setChildren(1002, 1003, 1004, 1005)
	recovered, err := indexConfluence(t, api, sources, dbPath, nil)
	if err != nil {
		t.Fatalf("recovery: %v", err)
	}
	if !documentExists(t, dbPath, "conf/"+host+"/1002") {
		t.Fatal("the recovered parent must be indexed again")
	}
	if !documentExists(t, dbPath, "conf/"+host+"/1005") {
		t.Fatal("the recovered parent's children must be followed again")
	}
	if result := recovered.Sources[0]; result.Incomplete || result.RetainedPages != 0 {
		t.Fatalf("result = %+v, want complete discovery", result)
	}
}

func TestConfluencePageStaysWhileOneOfTwoRoutesRemains(t *testing.T) {
	api := newFakeConfluence(t)
	api.setPage(1001, "Seed One", confLinkADF("Target ", 3000))
	api.setPage(2001, "Seed Two", confLinkADF("Target ", 3000))
	api.setPage(3000, "Shared Target", confADF("Reachable from both seeds."))

	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := confluenceSource("conf", api.seedURL(1001), api.seedURL(2001))
	if _, err := indexConfluence(t, api, sources, dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}
	host := strings.TrimPrefix(api.server.URL, "http://")
	targetID := "conf/" + host + "/3000"
	if !documentExists(t, dbPath, targetID) {
		t.Fatal("the target must be indexed")
	}

	api.setPage(1001, "Seed One", confADF("No more links."))
	if _, err := indexConfluence(t, api, sources, dbPath, nil); err != nil {
		t.Fatalf("one route lost: %v", err)
	}
	if !documentExists(t, dbPath, targetID) {
		t.Fatal("the target is still reachable through the second seed")
	}

	api.setPage(2001, "Seed Two", confADF("No more links either."))
	if _, err := indexConfluence(t, api, sources, dbPath, nil); err != nil {
		t.Fatalf("last route lost: %v", err)
	}
	if documentExists(t, dbPath, targetID) {
		t.Fatal("a page unreachable from every seed after complete discovery must be removed")
	}
}

func TestConfluenceOutageAfterItemFailureDiscardsTheRun(t *testing.T) {
	api := newFakeConfluence(t)
	api.setPage(1001, "Root", confLinkADF("Leaf ", 1002, 1003))
	api.setPage(1002, "Leaf A", confADF("Leaf alpha content."))
	api.setPage(1003, "Leaf B", confADF("Leaf beta content."))
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := confluenceSource("conf", api.seedURL(1001))
	first, err := indexConfluence(t, api, sources, dbPath, nil)
	if err != nil {
		t.Fatalf("first index: %v", err)
	}

	api.setPage(1001, "Root", confLinkADF("Changed ", 1002, 1003))
	api.failPage[1002] = http.StatusInternalServerError
	api.abortPage[1003] = true
	if _, err := indexConfluence(t, api, sources, dbPath, nil); err == nil {
		t.Fatal("a transport outage must fail the run")
	}

	host := strings.TrimPrefix(api.server.URL, "http://")
	if countResults(t, dbPath, "Changed") != 0 {
		t.Fatal("no pending change may be committed")
	}
	for _, id := range []string{"1002", "1003"} {
		if !documentExists(t, dbPath, "conf/"+host+"/"+id) {
			t.Fatalf("the failed leaf %s must keep its earlier index", id)
		}
	}
	if state := sourceStateOf(t, dbPath, "conf"); state.CompletedAt != first.Sources[0].CompletedAt {
		t.Fatalf("state = %+v, want the last-success timestamp untouched", state)
	}
}

func TestConfluenceInvalidCredentialsPreserveTheIndex(t *testing.T) {
	api := newFakeConfluence(t)
	api.setPage(1001, "Root", confADF("Stable text."))
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := confluenceSource("conf", api.seedURL(1001))
	first, err := indexConfluence(t, api, sources, dbPath, nil)
	if err != nil {
		t.Fatalf("first index: %v", err)
	}

	api.authStatus = http.StatusUnauthorized
	if _, err := indexConfluence(t, api, sources, dbPath, nil); err == nil {
		t.Fatal("invalid credentials must fail the run")
	}
	if countResults(t, dbPath, "Stable text") != 1 {
		t.Fatal("the index must stay readable")
	}
	if state := sourceStateOf(t, dbPath, "conf"); state.CompletedAt != first.Sources[0].CompletedAt {
		t.Fatalf("state = %+v, want the earlier committed result", state)
	}
}

func TestConfluenceFailedSeedPreservesTheIndex(t *testing.T) {
	api := newFakeConfluence(t)
	api.setPage(1001, "Seed One", confADF("First seed text."))
	api.setPage(2001, "Seed Two", confADF("Second seed text."))
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := confluenceSource("conf", api.seedURL(1001), api.seedURL(2001))
	first, err := indexConfluence(t, api, sources, dbPath, nil)
	if err != nil {
		t.Fatalf("first index: %v", err)
	}

	api.failAfter(1001, 1)
	api.failAfter(2001, 1)
	api.resetPageHits()
	_, err = indexConfluence(t, api, sources, dbPath, nil)
	if err == nil || !strings.Contains(err.Error(), "seed page") {
		t.Fatalf("err = %v, want the failed seed reported even without a crawl error", err)
	}
	host := strings.TrimPrefix(api.server.URL, "http://")
	if !documentExists(t, dbPath, "conf/"+host+"/1001") || !documentExists(t, dbPath, "conf/"+host+"/2001") {
		t.Fatal("prior state must be preserved")
	}
	if state := sourceStateOf(t, dbPath, "conf"); state.CompletedAt != first.Sources[0].CompletedAt {
		t.Fatalf("state = %+v, want the earlier committed result", state)
	}
}

func TestConfluenceRateLimitedCommentDiscoveryPreservesTheIndex(t *testing.T) {
	api := newFakeConfluence(t)
	api.setPage(1001, "Root", confADF("Root body text."))
	api.addComment(1001, fakeConfluenceComment{
		id: "c1", authorID: "u1", createdAt: "2026-01-07T08:00:00Z",
		body: confADF("comment apricot text"),
	})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := confluenceSource("conf", api.seedURL(1001))
	first, err := indexConfluence(t, api, sources, dbPath, nil)
	if err != nil {
		t.Fatalf("first index: %v", err)
	}
	host := strings.TrimPrefix(api.server.URL, "http://")
	if got := readConfluenceDocument(t, dbPath, "conf/"+host+"/1001").Content; !strings.Contains(got, "comment apricot text") {
		t.Fatalf("first content = %q, want the comment indexed", got)
	}

	api.failComments[1001] = http.StatusTooManyRequests
	if _, err := indexConfluence(t, api, sources, dbPath, nil); err == nil {
		t.Fatal("a rate-limited comment listing must fail the source")
	}
	if got := readConfluenceDocument(t, dbPath, "conf/"+host+"/1001").Content; !strings.Contains(got, "comment apricot text") {
		t.Fatalf("content = %q, want the indexed comment preserved", got)
	}
	if state := sourceStateOf(t, dbPath, "conf"); state.CompletedAt != first.Sources[0].CompletedAt {
		t.Fatalf("state = %+v, want the earlier committed result", state)
	}
}

func TestConfluenceCommentDiscoveryFailureRetainsUnvisitedPages(t *testing.T) {
	api := newFakeConfluence(t)
	api.setPage(1001, "Root", confLinkADF("Linked ", 1002))
	api.setPage(1002, "Linked Page", confADF("Linked page body."))
	api.setPage(1003, "Comment Page", confADF("Only reachable from a comment."))
	api.addComment(1001, fakeConfluenceComment{
		id: "c1", authorID: "u1", createdAt: "2026-01-07T08:00:00Z",
		body: confLinkADF("See ", 1003),
	})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := confluenceSource("conf", api.seedURL(1001))
	if _, err := indexConfluence(t, api, sources, dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}

	api.failComments[1001] = http.StatusInternalServerError
	api.failPage[1002] = http.StatusInternalServerError
	second, err := indexConfluence(t, api, sources, dbPath, nil)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}

	host := strings.TrimPrefix(api.server.URL, "http://")
	if !documentExists(t, dbPath, "conf/"+host+"/1001") {
		t.Fatal("the readable page must stay indexed")
	}
	if documentExists(t, dbPath, "conf/"+host+"/1002") {
		t.Fatal("the individually failed page must be removed")
	}
	if !documentExists(t, dbPath, "conf/"+host+"/1003") {
		t.Fatal("the page reachable only through the failed comments must be retained")
	}
	result := second.Sources[0]
	if !result.Incomplete || result.RetainedPages != 1 || result.FailedFiles != 1 {
		t.Fatalf("result = %+v, want one retained, one failed and incomplete discovery", result)
	}
	state := sourceStateOf(t, dbPath, "conf")
	if !state.HasFailures {
		t.Fatalf("state = %+v, want the retry flag set", state)
	}
	joined := strings.Join(state.Warnings, " | ")
	if !strings.Contains(joined, "comments fetch failed") || !strings.Contains(joined, "discovery was incomplete") {
		t.Fatalf("warnings = %q, want the comment warning and the incomplete discovery", joined)
	}
}

func TestConfluenceChildListingFailureRetainsUnvisitedChildren(t *testing.T) {
	api := newFakeConfluence(t)
	api.setPage(1001, "Root", confADF("Root page."))
	api.setPage(1002, "Child", confADF("Child page body."))
	api.setChildren(1001, 1002)
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := confluenceSource("conf", api.seedURL(1001))
	if _, err := indexConfluence(t, api, sources, dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}

	api.failChildren[1001] = http.StatusInternalServerError
	second, err := indexConfluence(t, api, sources, dbPath, nil)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	host := strings.TrimPrefix(api.server.URL, "http://")
	if !documentExists(t, dbPath, "conf/"+host+"/1002") {
		t.Fatal("an unlisted child must keep its earlier index")
	}
	if result := second.Sources[0]; !result.Incomplete || result.RetainedPages != 1 || len(result.CrawlWarnings) != 1 {
		t.Fatalf("result = %+v, want one retained page and the child listing warning", result)
	}
}

// writeConfluenceExport writes an exporter-shaped folder for the page 1001 of one host: a
// metadata.json entry and the Markdown the exporter would have rendered for it.
func writeConfluenceExport(t *testing.T, dir string, host string, content string) {
	t.Helper()

	pageKey := host + "/1001"
	manifest := map[string]any{
		"seed_page_ids": []string{pageKey},
		"pages": map[string]any{
			pageKey: map[string]any{
				"id": pageKey, "host": host, "local_path": "getting-started.md",
				"title": "Getting Started", "space_key": confluenceTestSpace, "version": 1, "depth": 0,
				"created_at": "2026-01-05T09:00:00Z", "last_modified_at": "2026-01-06T10:30:00Z",
				"source_url":      "http://" + host + "/wiki/pages/viewpage.action?pageId=1001",
				"canonical_url":   "http://" + host + "/wiki/pages/viewpage.action?pageId=1001",
				"created_by_name": "Ada Lovelace", "last_modified_by_name": "Ada Lovelace",
				"outgoing_links": []string{}, "incoming_links": []string{}, "comment_count": 0,
			},
		},
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("encode manifest: %v", err)
	}
	writeFile(t, filepath.Join(dir, "metadata.json"), string(encoded))
	writeFile(t, filepath.Join(dir, "getting-started.md"), "---\npage_id: "+pageKey+"\n---\n\n"+content+"\n")
}

func TestConfluenceDirectIndexMatchesAnExportOfTheSamePage(t *testing.T) {
	api := newFakeConfluence(t)
	api.setPage(1001, "Getting Started", confADF("Shared paragraph about widgets."))
	sources := confluenceSource("direct", api.seedURL(1001))
	directDir := t.TempDir()
	dbPath := filepath.Join(directDir, "index.db")
	if _, err := indexConfluence(t, api, sources, dbPath, nil); err != nil {
		t.Fatalf("direct index: %v", err)
	}
	host := strings.TrimPrefix(api.server.URL, "http://")
	direct := readConfluenceDocument(t, dbPath, "direct/"+host+"/1001")

	exportDir := t.TempDir()
	writeConfluenceExport(t, exportDir, host, direct.Content)
	exportDB := filepath.Join(t.TempDir(), "export.db")
	if _, err := Index(context.Background(), IndexRequest{
		Sources:  []indexer.Source{{ID: "direct", Type: indexer.TypeConfluence2md, Folder: exportDir}},
		DBPath:   exportDB,
		Provider: embeddingtest.New(8),
	}); err != nil {
		t.Fatalf("export index: %v", err)
	}
	exported := readConfluenceDocument(t, exportDB, "direct/"+host+"/1001")

	if direct.Content != exported.Content {
		t.Fatalf("content differs:\n--- direct ---\n%s\n--- export ---\n%s", direct.Content, exported.Content)
	}
	if len(direct.Sections) != len(exported.Sections) {
		t.Fatalf("sections = %d, export %d", len(direct.Sections), len(exported.Sections))
	}
	for i := range direct.Sections {
		if direct.Sections[i] != exported.Sections[i] {
			t.Fatalf("section %d = %+v, export %+v", i, direct.Sections[i], exported.Sections[i])
		}
	}
	if direct.Title != exported.Title || direct.ContainerKey != exported.ContainerKey || direct.Host != exported.Host ||
		direct.SourceURL != exported.SourceURL || direct.CanonicalURL != exported.CanonicalURL ||
		direct.Revision != exported.Revision ||
		direct.CreatedAt != exported.CreatedAt || direct.LastModifiedAt != exported.LastModifiedAt ||
		direct.CreatedByName != exported.CreatedByName || direct.ModifiedByName != exported.ModifiedByName ||
		direct.Comments != exported.Comments {
		t.Fatalf("provenance differs:\ndirect   = %+v\nexported = %+v", direct, exported)
	}
	for _, key := range []string{db.AttrDepth, db.AttrIsSeed, db.AttrLinksIn, db.AttrLinksOut} {
		directValue, directOK := direct.Attributes[key]
		exportValue, exportOK := exported.Attributes[key]
		if !directOK || !exportOK || !reflect.DeepEqual(directValue, exportValue) {
			t.Fatalf("attribute %s differs: direct %v (%t), export %v (%t)", key, directValue, directOK, exportValue, exportOK)
		}
	}
	if countResults(t, dbPath, "widgets") != 1 || countResults(t, exportDB, "widgets") != 1 {
		t.Fatal("both indexes must answer the same query")
	}

	entries, err := os.ReadDir(directDir)
	if err != nil {
		t.Fatalf("read direct dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".md") || entry.Name() == "metadata.json" {
			t.Fatalf("direct ingestion must create no export tree, found %s", entry.Name())
		}
	}
}

func TestSamePageFailingInExportKeepsTextWhileLiveCrawlRemovesIt(t *testing.T) {
	// The live crawl removes the page that fails while a sibling is still readable.
	api := newFakeConfluence(t)
	api.setPage(1001, "Page One", confADF("original alpha content"))
	api.setPage(1002, "Page Two", confADF("original beta content"))
	api.setChildren(1001, 1002)
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := confluenceSource("conf", api.seedURL(1001))
	if _, err := indexConfluence(t, api, sources, dbPath, nil); err != nil {
		t.Fatalf("first direct index: %v", err)
	}
	api.setPage(1001, "Page One", confADF("updated alpha content"))
	api.failPage[1002] = http.StatusInternalServerError
	if _, err := indexConfluence(t, api, sources, dbPath, nil); err != nil {
		t.Fatalf("second direct index: %v", err)
	}
	host := strings.TrimPrefix(api.server.URL, "http://")
	if documentExists(t, dbPath, "conf/"+host+"/1002") {
		t.Fatal("the live crawl must remove its individually failed page")
	}
	if countResults(t, dbPath, "beta") != 0 || countResults(t, dbPath, "alpha") != 1 {
		t.Fatal("the failed page must leave search while the sibling updates")
	}

	// A readable export keeps the text of a page it can no longer read.
	skipUnlessPermissionsAreEnforced(t)
	dir := writeTwoPageExport(t, "apricot alpha", "blueberry beta")
	exportDB := filepath.Join(t.TempDir(), "export.db")
	provider := embeddingtest.New(8)
	exportSources := []indexer.Source{{ID: "x", Type: indexer.TypeConfluence2md, Folder: dir}}
	if _, err := Index(context.Background(), IndexRequest{Sources: exportSources, DBPath: exportDB, Provider: provider}); err != nil {
		t.Fatalf("first export index: %v", err)
	}
	writeFile(t, filepath.Join(dir, "metadata.json"), twoPageManifestAt("2026-02-01T00:00:00Z"))
	writeFile(t, filepath.Join(dir, "a.md"), "# A\n\ncherry gamma\n")
	originalBytes, err := os.ReadFile(filepath.Join(dir, "b.md"))
	if err != nil {
		t.Fatalf("read original: %v", err)
	}
	if err := os.Chmod(filepath.Join(dir, "b.md"), 0o000); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, "b.md"), 0o644) })
	if _, err := Index(context.Background(), IndexRequest{Sources: exportSources, DBPath: exportDB, Provider: provider}); err != nil {
		t.Fatalf("second export index: %v", err)
	}
	if countResults(t, exportDB, "blueberry") != 1 {
		t.Fatal("the export must keep the unreadable page's earlier text")
	}
	if countResults(t, exportDB, "cherry") != 1 {
		t.Fatal("the export must refresh its readable sibling")
	}
	if err := os.Chmod(filepath.Join(dir, "b.md"), 0o644); err != nil {
		t.Fatalf("restore chmod: %v", err)
	}
	afterBytes, err := os.ReadFile(filepath.Join(dir, "b.md"))
	if err != nil {
		t.Fatalf("read after: %v", err)
	}
	if string(afterBytes) != string(originalBytes) {
		t.Fatal("the original file must not change")
	}
}

func TestConfluenceScopedRefreshLeavesAnotherSourceAlone(t *testing.T) {
	api := newFakeConfluence(t)
	api.setPage(1001, "Root", confADF("confluence original text"))
	notes := writeNotesFolder(t, map[string]string{"note.md": "# Note\n\nnotefile original text"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := append(confluenceSource("conf", api.seedURL(1001)), indexer.Source{ID: "notes", Type: indexer.TypeFolder, Folder: notes})
	if _, err := indexConfluence(t, api, sources, dbPath, nil); err != nil {
		t.Fatalf("first index: %v", err)
	}

	api.setPage(1001, "Root", confADF("confluence refreshed text"))
	writeFile(t, filepath.Join(notes, "note.md"), "# Note\n\nnotefile changed text")
	if _, err := indexConfluence(t, api, confluenceSource("conf", api.seedURL(1001)), dbPath, func(r *IndexRequest) { r.Scoped = true }); err != nil {
		t.Fatalf("scoped refresh: %v", err)
	}

	host := strings.TrimPrefix(api.server.URL, "http://")
	if got := readConfluenceDocument(t, dbPath, "conf/"+host+"/1001").Content; !strings.Contains(got, "confluence refreshed text") {
		t.Fatalf("refreshed source content = %q", got)
	}
	if got := readConfluenceDocument(t, dbPath, "notes/note.md").Content; !strings.Contains(got, "notefile original text") {
		t.Fatalf("the other source must be untouched, got %q", got)
	}
}

func TestConfluenceCancellationBeforeCommitLeavesThePriorResult(t *testing.T) {
	api := newFakeConfluence(t)
	api.setPage(1001, "Root", confADF("original text"))
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := confluenceSource("conf", api.seedURL(1001))
	first, err := indexConfluence(t, api, sources, dbPath, nil)
	if err != nil {
		t.Fatalf("first index: %v", err)
	}

	api.setPage(1001, "Root", confADF("changed text"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath, Provider: embeddingtest.New(8), Confluence: api.clients(t)}); err == nil {
		t.Fatal("a cancelled run must fail")
	}
	host := strings.TrimPrefix(api.server.URL, "http://")
	if got := readConfluenceDocument(t, dbPath, "conf/"+host+"/1001").Content; !strings.Contains(got, "original text") || strings.Contains(got, "changed text") {
		t.Fatalf("a cancelled attempt must not commit, content = %q", got)
	}
	if state := sourceStateOf(t, dbPath, "conf"); state.CompletedAt != first.Sources[0].CompletedAt {
		t.Fatalf("state = %+v, want the earlier committed result", state)
	}
}
