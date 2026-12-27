package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestOfflineProvenanceAcrossSourceKinds indexes one source of each kind and checks that
// results and documents carry the source identity, the path or URL and the revision,
// with grouping, sections, counts and pagination intact.
func TestOfflineProvenanceAcrossSourceKinds(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.publish("main", "c1", map[string]string{
		"docs/guide.md": "# Repository Guide\n\nThe githubword lives in the repository.\n",
	})
	site := newFakeConfluence(t)
	site.setPageVersion(1001, "Direct Page", confluenceADF("The confluenceword page."), 3)

	single := writeFiles(t, t.TempDir(), map[string]string{
		"single.md": "# Single File\n\nThe fileword lives in one file.\n",
	})
	folder := writeFiles(t, t.TempDir(), map[string]string{
		"notes.md": "# Folder Notes\n\nThe folderword lives in a folder.\n",
	})
	export := writeExportCorpus(t)

	// Fixed modification times, so the local revisions are predictable.
	modified := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, name := range []string{filepath.Join(single, "single.md"), filepath.Join(folder, "notes.md")} {
		if err := os.Chtimes(name, modified, modified); err != nil {
			t.Fatalf("set modification time of %s: %v", name, err)
		}
	}

	dbPath := filepath.Join(t.TempDir(), "index.db")
	env := append(gh.env(), site.env()...)
	mustIndex(t, env, "index",
		"--source", "single:file="+filepath.Join(single, "single.md"),
		"--source", "notes:folder="+folder,
		"--source", "wiki:confluence2md="+export,
		"--source", "corp:confluence="+site.seedURL(1001),
		"--source", "repo:github=acme/docs@main",
		"--db", dbPath, "--rebuild", "--json",
	)

	session := startSession(t, dbPath)

	corpURL := site.server.URL + "/wiki/pages/viewpage.action?pageId=1001"
	cases := []struct {
		word string
		want map[string]any
	}{
		{
			word: "fileword",
			want: map[string]any{
				"sourceId": "single", "sourceType": "file", "documentId": "single/single.md",
				"pageId": "single.md", "title": "Single File", "localPath": "single.md",
				"sourceUrl": "", "spaceKey": "", "revision": "2026-01-02T03:04:05Z",
			},
		},
		{
			word: "folderword",
			want: map[string]any{
				"sourceId": "notes", "sourceType": "folder", "documentId": "notes/notes.md",
				"pageId": "notes.md", "title": "Folder Notes", "localPath": "notes.md",
				"sourceUrl": "", "spaceKey": "", "revision": "2026-01-02T03:04:05Z",
			},
		},
		{
			word: "rotation",
			want: map[string]any{
				"sourceId": "wiki", "sourceType": "confluence2md", "documentId": "wiki/2001",
				"pageId": "2001", "title": "Apple Runbook", "localPath": "apple.md",
				"sourceUrl":    "https://example.test/pages/2001",
				"canonicalUrl": "https://example.test/pages/2001-canonical",
				"spaceKey":     "ENG", "revision": "7",
			},
		},
		{
			word: "escalate",
			want: map[string]any{
				"sourceId": "wiki", "sourceType": "confluence2md", "documentId": "wiki/2002",
				"pageId": "2002", "title": "On-call Handbook", "localPath": "oncall.md",
				"sourceUrl": "https://example.test/pages/2002", "spaceKey": "OPS",
				"revision": "2025-01-05T08:00:00Z",
			},
		},
		{
			word: "confluenceword",
			want: map[string]any{
				"sourceId": "corp", "sourceType": "confluence", "documentId": site.documentID("corp", 1001),
				"pageId": site.host() + "/1001", "title": "Direct Page", "localPath": "",
				"sourceUrl": corpURL, "canonicalUrl": corpURL,
				"spaceKey": fakeConfluenceSpace, "revision": "3",
			},
		},
		{
			word: "githubword",
			want: map[string]any{
				"sourceId": "repo", "sourceType": "github", "documentId": "repo/docs/guide.md",
				"pageId": "docs/guide.md", "title": "Repository Guide", "localPath": "docs/guide.md",
				"sourceUrl": "", "spaceKey": "",
				"revision": gh.blobOf("c1", "docs/guide.md"),
			},
		},
	}

	for i, tc := range cases {
		rows := searchRows(t, session, 10+i, map[string]any{
			"query": tc.word, "mode": "lexical", "sources": []string{fmt.Sprint(tc.want["sourceId"])},
		})
		if len(rows) != 1 {
			t.Fatalf("%s: results = %v, want one", tc.word, rows)
		}
		for key, want := range tc.want {
			requireField(t, tc.word, rows[0], key, want)
		}
	}

	// A document read repeats the same provenance, including the revision.
	repoDoc := getDocument(t, session, 30, "repo/docs/guide.md")
	repoInfo, _ := repoDoc["document"].(map[string]any)
	if repoInfo == nil {
		t.Fatalf("get_document returned no document info: %v", repoDoc)
	}
	requireField(t, "repo document", repoInfo, "documentId", "repo/docs/guide.md")
	requireField(t, "repo document", repoInfo, "pageId", "docs/guide.md")
	requireField(t, "repo document", repoInfo, "sourceId", "repo")
	requireField(t, "repo document", repoInfo, "sourceType", "github")
	requireField(t, "repo document", repoInfo, "localPath", "docs/guide.md")
	requireField(t, "repo document", repoInfo, "revision", gh.blobOf("c1", "docs/guide.md"))
	requireAbsent(t, "repo document", repoInfo, "canonicalUrl")
	if !strings.Contains(fmt.Sprint(repoDoc["content"]), "githubword") {
		t.Fatalf("repo document content = %v, want the repository text", repoDoc["content"])
	}

	corpDoc := getDocument(t, session, 31, site.documentID("corp", 1001))
	corpInfo, _ := corpDoc["document"].(map[string]any)
	if corpInfo == nil {
		t.Fatalf("get_document returned no document info: %v", corpDoc)
	}
	requireField(t, "corp document", corpInfo, "sourceType", "confluence")
	requireField(t, "corp document", corpInfo, "localPath", "")
	requireField(t, "corp document", corpInfo, "sourceUrl", corpURL)
	requireField(t, "corp document", corpInfo, "canonicalUrl", corpURL)
	requireField(t, "corp document", corpInfo, "revision", "3")

	// Source listings carry the five kinds and their document counts.
	listed := listSourcesByID(t, session, 32)
	wantTypes := map[string]string{
		"single": "file", "notes": "folder", "wiki": "confluence2md", "corp": "confluence", "repo": "github",
	}
	if len(listed) != len(wantTypes) {
		t.Fatalf("list_sources = %v, want the five kinds", listed)
	}
	for id, wantType := range wantTypes {
		if listed[id] == nil {
			t.Fatalf("list_sources is missing %q: %v", id, listed)
		}
		requireField(t, "source "+id, listed[id], "type", wantType)
	}
	requireField(t, "wiki", listed["wiki"], "documents", float64(3))
	requireField(t, "repo", listed["repo"], "documents", float64(1))

	// Grouping keeps the provenance and counts the page's chunks.
	grouped := searchRows(t, session, 40, map[string]any{
		"query": "deployment", "mode": "lexical", "sources": []string{"wiki"}, "group": "document",
	})
	if len(grouped) != 1 || grouped[0]["documentId"] != "wiki/2003" || grouped[0]["chunkCount"] != float64(2) {
		t.Fatalf("grouped results = %v, want one page with two chunks", grouped)
	}
	requireField(t, "grouped", grouped[0], "sourceType", "confluence2md")
	requireField(t, "grouped", grouped[0], "revision", "2026-03-01T09:00:00Z")

	// A section read repeats the document provenance.
	hits := searchRows(t, session, 41, map[string]any{
		"query": "rollback", "mode": "lexical", "sources": []string{"wiki"},
	})
	if len(hits) != 1 || hits[0]["section"] != "Deployment Runbook > Rollback" || hits[0]["sectionIndex"] != float64(1) {
		t.Fatalf("rollback hits = %v, want the Rollback section", hits)
	}
	section := toolPayload(t, session.call(42, "eris.get_section", map[string]any{
		"documentId": "wiki/2003", "sectionIndex": hits[0]["sectionIndex"],
	}))
	if !strings.Contains(fmt.Sprint(section["content"]), "Steps to undo the deployment") {
		t.Fatalf("section content = %v, want the Rollback text", section["content"])
	}
	sectionDoc, _ := section["document"].(map[string]any)
	requireField(t, "section document", sectionDoc, "revision", "2026-03-01T09:00:00Z")

	// Paging splits the two matching pages without changing the total.
	first := toolPayload(t, session.call(43, "eris.search", map[string]any{
		"query": "apple", "mode": "lexical", "sources": []string{"wiki"}, "topK": 2, "limit": 1,
	}))
	if first["count"] != float64(1) || first["total"] != float64(2) {
		t.Fatalf("first page count/total = %v/%v, want 1/2", first["count"], first["total"])
	}
	second := toolPayload(t, session.call(44, "eris.search", map[string]any{
		"query": "apple", "mode": "lexical", "sources": []string{"wiki"}, "topK": 2, "limit": 1, "offset": 1,
	}))
	if second["count"] != float64(1) || second["total"] != float64(2) {
		t.Fatalf("second page count/total = %v/%v, want 1/2", second["count"], second["total"])
	}
	firstRows, _ := first["results"].([]any)
	secondRows, _ := second["results"].([]any)
	firstRow, _ := firstRows[0].(map[string]any)
	secondRow, _ := secondRows[0].(map[string]any)
	if firstRow["documentId"] == secondRow["documentId"] {
		t.Fatalf("paging returned %v twice, want both pages", firstRow["documentId"])
	}
}

// TestOfflineIdenticalFilenamesFromTwoBranches indexes the same path from two branches of
// one repository: both results survive, the sources filter tells them apart and each
// document id reads its own branch's content.
func TestOfflineIdenticalFilenamesFromTwoBranches(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.publish("main", "c1", map[string]string{
		"docs/guide.md": "# Guide\n\nThe shared kiwi note from main.\n",
	})
	gh.publish("release", "c2", map[string]string{
		"docs/guide.md": "# Guide\n\nThe shared kiwi note from release.\n",
	})

	dbPath := filepath.Join(t.TempDir(), "index.db")
	mustIndex(t, gh.env(), "index",
		"--source", "main:github=acme/docs@main",
		"--source", "release:github=acme/docs@release",
		"--db", dbPath, "--rebuild", "--json",
	)

	session := startSession(t, dbPath)

	both := searchRows(t, session, 2, map[string]any{"query": "kiwi", "mode": "lexical"})
	if len(both) != 2 {
		t.Fatalf("results = %v, want one per branch", both)
	}
	byID := map[string]map[string]any{}
	for _, row := range both {
		byID[fmt.Sprint(row["documentId"])] = row
	}
	mainRow, releaseRow := byID["main/docs/guide.md"], byID["release/docs/guide.md"]
	if mainRow == nil || releaseRow == nil {
		t.Fatalf("document ids = %v, want main/docs/guide.md and release/docs/guide.md", both)
	}
	requireField(t, "main", mainRow, "sourceId", "main")
	requireField(t, "main", mainRow, "sourceType", "github")
	requireField(t, "main", mainRow, "revision", gh.blobOf("c1", "docs/guide.md"))
	requireField(t, "release", releaseRow, "sourceId", "release")
	requireField(t, "release", releaseRow, "revision", gh.blobOf("c2", "docs/guide.md"))
	if mainRow["revision"] == releaseRow["revision"] {
		t.Fatalf("revisions = %v, want one per branch", mainRow["revision"])
	}

	onlyMain := searchRows(t, session, 3, map[string]any{"query": "kiwi", "mode": "lexical", "sources": []string{"main"}})
	if len(onlyMain) != 1 || onlyMain[0]["documentId"] != "main/docs/guide.md" {
		t.Fatalf("main filter = %v, want the main branch only", onlyMain)
	}
	onlyRelease := searchRows(t, session, 4, map[string]any{"query": "kiwi", "mode": "lexical", "sources": []string{"release"}})
	if len(onlyRelease) != 1 || onlyRelease[0]["documentId"] != "release/docs/guide.md" {
		t.Fatalf("release filter = %v, want the release branch only", onlyRelease)
	}

	mainDoc := getDocument(t, session, 5, "main/docs/guide.md")
	if content := fmt.Sprint(mainDoc["content"]); !strings.Contains(content, "from main") || strings.Contains(content, "from release") {
		t.Fatalf("main document content = %q, want the main branch text only", content)
	}
	releaseDoc := getDocument(t, session, 6, "release/docs/guide.md")
	if content := fmt.Sprint(releaseDoc["content"]); !strings.Contains(content, "from release") || strings.Contains(content, "from main") {
		t.Fatalf("release document content = %q, want the release branch text only", content)
	}

	grouped := toolPayload(t, session.call(7, "eris.search", map[string]any{
		"query": "kiwi", "mode": "lexical", "group": "document",
	}))
	if grouped["total"] != float64(2) {
		t.Fatalf("grouped total = %v, want both branches", grouped["total"])
	}
}

// TestOfflineSourceWideFailurePreservesIndex fails each remote source as a whole and
// checks that MCP still reads the earlier documents by id and through search.
func TestOfflineSourceWideFailurePreservesIndex(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.publish("main", "c1", map[string]string{
		"docs/guide.md": "# Guide\n\nThe preserved githubword note.\n",
	})
	site := newFakeConfluence(t)
	site.setPage(1001, "Runbook", confluenceADF("The preserved confluenceword page."))

	dbPath := filepath.Join(t.TempDir(), "index.db")
	env := append(gh.env(), site.env()...)
	mustIndex(t, env, "index",
		"--source", "repo:github=acme/docs@main",
		"--source", "corp:confluence="+site.seedURL(1001),
		"--db", dbPath, "--rebuild", "--json",
	)

	session := startSession(t, dbPath)
	if rows := searchRows(t, session, 2, map[string]any{"query": "preserved", "mode": "lexical"}); len(rows) != 2 {
		t.Fatalf("results = %v, want both documents", rows)
	}

	// Expired credentials on the repository: the scoped refresh fails and commits nothing.
	gh.refuse("ref:main", http.StatusUnauthorized)
	failedGitHub := runIndexer(t, env, "index", "--source", "repo:github=acme/docs@main",
		"--db", dbPath, "--scoped", "--json")
	if failedGitHub.exit == 0 {
		t.Fatalf("a failed repository refresh must exit non-zero: %s", failedGitHub.describe())
	}

	// Expired credentials on the Confluence site.
	site.setAuthStatus(http.StatusUnauthorized)
	failedConfluence := runIndexer(t, env, "index", "--source", "corp:confluence="+site.seedURL(1001),
		"--db", dbPath, "--scoped", "--json")
	if failedConfluence.exit == 0 {
		t.Fatalf("a failed Confluence refresh must exit non-zero: %s", failedConfluence.describe())
	}

	after := searchRows(t, session, 3, map[string]any{"query": "preserved", "mode": "lexical"})
	if len(after) != 2 {
		t.Fatalf("results after the failures = %v, want both documents kept", after)
	}
	for i, documentID := range []string{"repo/docs/guide.md", site.documentID("corp", 1001)} {
		doc := getDocument(t, session, 10+i, documentID)
		if content := fmt.Sprint(doc["content"]); !strings.Contains(content, "preserved") {
			t.Fatalf("%s content = %q, want the earlier text", documentID, content)
		}
	}
	listed := listSourcesByID(t, session, 20)
	if len(listed) != 2 {
		t.Fatalf("list_sources = %v, want both sources", listed)
	}
	requireField(t, "repo", listed["repo"], "documents", float64(1))
	requireField(t, "corp", listed["corp"], "documents", float64(1))
}

// TestOfflineIsolatedGitHubFailureAndRetry removes one repository file on an isolated
// failure and restores it on retry, checking search, listings, counts and direct reads.
func TestOfflineIsolatedGitHubFailureAndRetry(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.publish("main", "c1", map[string]string{
		"docs/keep.md": "# Keep\n\nThe keepword stays indexed.\n",
		"docs/drop.md": "# Drop\n\nThe dropword is removed while its blob fails.\n",
	})

	dbPath := filepath.Join(t.TempDir(), "index.db")
	mustIndex(t, gh.env(), "index", "--source", "repo:github=acme/docs@main", "--db", dbPath, "--rebuild", "--json")

	session := startSession(t, dbPath)
	if rows := searchRows(t, session, 2, map[string]any{"query": "dropword", "mode": "lexical"}); len(rows) != 1 {
		t.Fatalf("dropword results = %v, want one before the failure", rows)
	}

	// A new commit changes the failing file: the tree lists both paths, the unchanged
	// one is reused, and the refused blob is removed while the source commits with a warning.
	gh.publish("main", "c2", map[string]string{
		"docs/keep.md": "# Keep\n\nThe keepword stays indexed.\n",
		"docs/drop.md": "# Drop\n\nThe dropword came back on the second commit.\n",
	})
	dropSHA := gh.blobOf("c2", "docs/drop.md")
	gh.refuse("blob:"+dropSHA, http.StatusNotFound)
	refresh := mustIndex(t, gh.env(), "index", "--source", "repo:github=acme/docs@main",
		"--db", dbPath, "--scoped", "--json")
	source := refresh.sourceResult(t, "repo")
	requireField(t, "refresh", source, "outcome", "success_with_warnings")
	requireField(t, "refresh", source, "failedFiles", float64(1))
	requireField(t, "refresh", source, "pageCount", float64(1))
	state := sourceState(t, dbPath, "repo")
	requireField(t, "state", state, "outcome", "success_with_warnings")
	requireField(t, "state", state, "hasFailures", true)
	requireField(t, "state", state, "commitSha", "c2")

	if rows := searchRows(t, session, 3, map[string]any{"query": "dropword", "mode": "lexical"}); len(rows) != 0 {
		t.Fatalf("dropword results = %v, want none after the failure", rows)
	}
	if rows := searchRows(t, session, 4, map[string]any{"query": "keepword", "mode": "lexical"}); len(rows) != 1 {
		t.Fatalf("keepword results = %v, want the unaffected file", rows)
	}
	expectToolError(t, session, 5, "eris.get_document", map[string]any{"documentId": "repo/docs/drop.md"}, "documentId of a search result")
	listed := listSourcesByID(t, session, 6)
	requireField(t, "repo", listed["repo"], "documents", float64(1))
	stats := toolPayload(t, session.call(7, "eris.stats", map[string]any{}))
	statsInner, _ := stats["stats"].(map[string]any)
	requireField(t, "stats", statsInner, "documents", float64(1))

	// A retry at the same HEAD finds the missing path, fetches it and clears the flag.
	gh.allow("blob:" + dropSHA)
	retry := mustIndex(t, gh.env(), "index", "--source", "repo:github=acme/docs@main",
		"--db", dbPath, "--scoped", "--json")
	requireField(t, "retry", retry.sourceResult(t, "repo"), "outcome", "success")
	state = sourceState(t, dbPath, "repo")
	requireField(t, "state after retry", state, "outcome", "success")
	requireField(t, "state after retry", state, "hasFailures", false)
	requireField(t, "state after retry", state, "commitSha", "c2")

	restored := searchRows(t, session, 8, map[string]any{"query": "dropword", "mode": "lexical"})
	if len(restored) != 1 || restored[0]["documentId"] != "repo/docs/drop.md" {
		t.Fatalf("dropword results = %v, want exactly one restored hit", restored)
	}
	requireField(t, "restored", restored[0], "revision", dropSHA)
	if rows := searchRows(t, session, 9, map[string]any{"query": "keepword", "mode": "lexical"}); len(rows) != 1 {
		t.Fatalf("keepword results = %v, want one after the retry", rows)
	}
	if content := fmt.Sprint(getDocument(t, session, 10, "repo/docs/drop.md")["content"]); !strings.Contains(content, "came back on the second commit") {
		t.Fatalf("restored content = %q, want the blob text", content)
	}
	listed = listSourcesByID(t, session, 11)
	requireField(t, "repo", listed["repo"], "documents", float64(2))
	stats = toolPayload(t, session.call(12, "eris.stats", map[string]any{}))
	statsInner, _ = stats["stats"].(map[string]any)
	requireField(t, "stats after retry", statsInner, "documents", float64(2))
}

// TestOfflineIsolatedConfluenceFailureAndRetry removes one crawled page on an isolated
// failure and restores it on retry, checking search, listings, counts and direct reads.
func TestOfflineIsolatedConfluenceFailureAndRetry(t *testing.T) {
	site := newFakeConfluence(t)
	site.setPage(1001, "Runbook", confluenceLinkADF("Child ", 1002))
	site.setPage(1002, "Install", confluenceADF("The installword step."))

	dbPath := filepath.Join(t.TempDir(), "index.db")
	mustIndex(t, site.env(), "index", "--source", "corp:confluence="+site.seedURL(1001), "--db", dbPath, "--rebuild", "--json")

	session := startSession(t, dbPath)
	childID := site.documentID("corp", 1002)
	if rows := searchRows(t, session, 2, map[string]any{"query": "installword", "mode": "lexical"}); len(rows) != 1 {
		t.Fatalf("installword results = %v, want one before the failure", rows)
	}

	// The child page fails on its own: it leaves the index while the seed stays.
	site.failPage(1002, http.StatusBadRequest)
	refresh := mustIndex(t, site.env(), "index", "--source", "corp:confluence="+site.seedURL(1001),
		"--db", dbPath, "--scoped", "--json")
	source := refresh.sourceResult(t, "corp")
	requireField(t, "refresh", source, "outcome", "success_with_warnings")
	requireField(t, "refresh", source, "failedFiles", float64(1))
	requireField(t, "refresh", source, "incomplete", true)
	requireField(t, "refresh", source, "pageCount", float64(1))
	state := sourceState(t, dbPath, "corp")
	requireField(t, "state", state, "outcome", "success_with_warnings")
	requireField(t, "state", state, "hasFailures", true)

	if rows := searchRows(t, session, 3, map[string]any{"query": "installword", "mode": "lexical"}); len(rows) != 0 {
		t.Fatalf("installword results = %v, want none after the failure", rows)
	}
	parentRows := searchRows(t, session, 4, map[string]any{"query": "Runbook", "mode": "lexical", "sources": []string{"corp"}})
	if len(parentRows) != 1 || parentRows[0]["documentId"] != site.documentID("corp", 1001) {
		t.Fatalf("parent results = %v, want the readable seed", parentRows)
	}
	expectToolError(t, session, 5, "eris.get_document", map[string]any{"documentId": childID}, "documentId of a search result")
	listed := listSourcesByID(t, session, 6)
	requireField(t, "corp", listed["corp"], "documents", float64(1))
	stats := toolPayload(t, session.call(7, "eris.stats", map[string]any{}))
	statsInner, _ := stats["stats"].(map[string]any)
	requireField(t, "stats", statsInner, "documents", float64(1))

	// A retry after the page answers again restores it with one hit.
	site.allowPage(1002)
	retry := mustIndex(t, site.env(), "index", "--source", "corp:confluence="+site.seedURL(1001),
		"--db", dbPath, "--scoped", "--json")
	requireField(t, "retry", retry.sourceResult(t, "corp"), "outcome", "success")
	state = sourceState(t, dbPath, "corp")
	requireField(t, "state after retry", state, "outcome", "success")
	requireField(t, "state after retry", state, "hasFailures", false)

	restored := searchRows(t, session, 8, map[string]any{"query": "installword", "mode": "lexical"})
	if len(restored) != 1 || restored[0]["documentId"] != childID {
		t.Fatalf("installword results = %v, want exactly one restored hit", restored)
	}
	requireField(t, "restored", restored[0], "revision", "1")
	if content := fmt.Sprint(getDocument(t, session, 9, childID)["content"]); !strings.Contains(content, "installword") {
		t.Fatalf("restored content = %q, want the page text", content)
	}
	listed = listSourcesByID(t, session, 10)
	requireField(t, "corp", listed["corp"], "documents", float64(2))
}

// TestOfflineFailedLocalReadRetainsText makes one folder file unreadable after it was
// indexed: the refresh keeps its earlier text while its sibling updates, and a retry once
// the file is readable again refreshes it. Skipped on Windows, where a file cannot be made
// unreadable for its owner.
func TestOfflineFailedLocalReadRetainsText(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a file cannot be made unreadable for its owner on Windows")
	}

	folder := writeFiles(t, t.TempDir(), map[string]string{
		"readable.md": "# Readable\n\nThe readableword before.\n",
		"locked.md":   "# Locked\n\nThe lockedword stays.\n",
	})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	mustIndex(t, nil, "index", "--source", "notes:folder="+folder, "--db", dbPath, "--rebuild", "--json")

	session := startSession(t, dbPath)
	locked := filepath.Join(folder, "locked.md")
	if rows := searchRows(t, session, 2, map[string]any{"query": "lockedword", "mode": "lexical"}); len(rows) != 1 {
		t.Fatalf("lockedword results = %v, want one before the failure", rows)
	}

	writeFiles(t, folder, map[string]string{"readable.md": "# Readable\n\nThe readableword after.\n"})
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatalf("make %s unreadable: %v", locked, err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o644) })

	refresh := mustIndex(t, nil, "index", "--source", "notes:folder="+folder, "--db", dbPath, "--scoped", "--json")
	source := refresh.sourceResult(t, "notes")
	requireField(t, "refresh", source, "outcome", "success_with_warnings")
	requireField(t, "refresh", source, "unreadableFiles", float64(1))
	state := sourceState(t, dbPath, "notes")
	requireField(t, "state", state, "outcome", "success_with_warnings")
	requireField(t, "state", state, "hasFailures", true)

	if content := fmt.Sprint(getDocument(t, session, 3, "notes/locked.md")["content"]); !strings.Contains(content, "lockedword stays") {
		t.Fatalf("locked content = %q, want the earlier text", content)
	}
	if rows := searchRows(t, session, 4, map[string]any{"query": "lockedword", "mode": "lexical"}); len(rows) != 1 {
		t.Fatalf("lockedword results = %v, want the retained document", rows)
	}
	if content := fmt.Sprint(getDocument(t, session, 5, "notes/readable.md")["content"]); !strings.Contains(content, "readableword after") {
		t.Fatalf("readable content = %q, want the updated sibling", content)
	}

	// Restore access, change the file and retry: the retained text is replaced.
	if err := os.Chmod(locked, 0o644); err != nil {
		t.Fatalf("make %s readable again: %v", locked, err)
	}
	writeFiles(t, folder, map[string]string{"locked.md": "# Locked\n\nThe lockedword recovered.\n"})
	retry := mustIndex(t, nil, "index", "--source", "notes:folder="+folder, "--db", dbPath, "--scoped", "--json")
	requireField(t, "retry", retry.sourceResult(t, "notes"), "outcome", "success")
	if content := fmt.Sprint(getDocument(t, session, 6, "notes/locked.md")["content"]); !strings.Contains(content, "lockedword recovered") {
		t.Fatalf("recovered content = %q, want the new text", content)
	}
}

// TestOfflineZeroDocumentGitHubCheckpoint scans a repository with no eligible files: the
// run commits a checkpoint, holds no documents and leaves another source listed.
func TestOfflineZeroDocumentGitHubCheckpoint(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.publish("main", "c1", map[string]string{
		"image.png":    "not a supported document",
		".hidden.md":   "hidden",
		"docs/huge.md": "# Huge\n\nThe oversized note.\n",
	})
	gh.reportSize("docs/huge.md", 9<<20)
	notes := writeFiles(t, t.TempDir(), map[string]string{
		"notes.md": "# Notes\n\nThe notesword stays listed.\n",
	})

	dbPath := filepath.Join(t.TempDir(), "index.db")
	first := mustIndex(t, gh.env(), "index",
		"--source", "empty:github=acme/docs@main",
		"--source", "notes:folder="+notes,
		"--db", dbPath, "--rebuild", "--json",
	)
	empty := first.sourceResult(t, "empty")
	requireField(t, "empty scan", empty, "pageCount", float64(0))
	requireField(t, "empty scan", empty, "outcome", "success")
	requireField(t, "empty scan", empty, "skippedFiles", float64(1))
	reasons, _ := empty["skipReasons"].(map[string]any)
	requireField(t, "empty scan", reasons, "too large", float64(1))
	trees := gh.askedOfKind("tree")
	if len(trees) != 1 || trees[0] != "tree c1" {
		t.Fatalf("tree requests = %v, want one listing of c1", trees)
	}
	state := sourceState(t, dbPath, "empty")
	requireField(t, "state", state, "outcome", "success")
	requireField(t, "state", state, "hasFailures", false)
	requireField(t, "state", state, "commitSha", "c1")
	requireField(t, "state", state, "type", "github")

	session := startSession(t, dbPath)
	listed := listSourcesByID(t, session, 2)
	if len(listed) != 1 || listed["notes"] == nil {
		t.Fatalf("list_sources = %v, want only the notes source", listed)
	}
	stats := toolPayload(t, session.call(3, "eris.stats", map[string]any{}))
	statsInner, _ := stats["stats"].(map[string]any)
	requireField(t, "stats", statsInner, "documents", float64(1))

	// A later commit with an eligible file populates the source.
	gh.publish("main", "c2", map[string]string{
		"docs/late.md": "# Late\n\nThe lateword arrives later.\n",
	})
	refresh := mustIndex(t, gh.env(), "index", "--source", "empty:github=acme/docs@main", "--db", dbPath, "--scoped", "--json")
	requireField(t, "refresh", refresh.sourceResult(t, "empty"), "pageCount", float64(1))
	rows := searchRows(t, session, 4, map[string]any{"query": "lateword", "mode": "lexical"})
	if len(rows) != 1 || rows[0]["documentId"] != "empty/docs/late.md" {
		t.Fatalf("lateword results = %v, want the new document", rows)
	}
	listed = listSourcesByID(t, session, 5)
	if len(listed) != 2 {
		t.Fatalf("list_sources = %v, want both sources", listed)
	}
}

// TestOfflineLastRemovalAndSameIDRecovery removes the only source, checks every read path
// is empty, then re-adds it: the same document id comes back with one lexical hit and a
// working vector query.
func TestOfflineLastRemovalAndSameIDRecovery(t *testing.T) {
	folder := writeFiles(t, t.TempDir(), map[string]string{
		"notes.md": "# Notes\n\nThe bananaword note.\n\n## Details\n\nThe second section.\n",
	})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	mustIndex(t, nil, "index", "--source", "notes:folder="+folder, "--db", dbPath, "--rebuild", "--json")

	session := startSession(t, dbPath)
	documentID := "notes/notes.md"
	rows := searchRows(t, session, 2, map[string]any{"query": "bananaword", "mode": "lexical"})
	if len(rows) != 1 || rows[0]["documentId"] != documentID {
		t.Fatalf("results = %v, want the notes document", rows)
	}
	sectionIndex := rows[0]["sectionIndex"]
	if sectionIndex == nil {
		t.Fatalf("result carries no sectionIndex: %v", rows[0])
	}
	if _, isError := toolResult(t, session.call(3, "eris.get_section", map[string]any{"documentId": documentID, "sectionIndex": sectionIndex})); isError {
		t.Fatal("the section must be readable before the removal")
	}

	removed := mustIndex(t, nil, "index", "--remove-source", "notes", "--db", dbPath, "--json").payload(t)
	requireField(t, "remove", removed, "sourceId", "notes")
	requireField(t, "remove", removed, "deleted", float64(1))
	requireField(t, "remove", removed, "remainingDocuments", float64(0))

	if rows := searchRows(t, session, 4, map[string]any{"query": "bananaword", "mode": "lexical"}); len(rows) != 0 {
		t.Fatalf("results after removal = %v, want none", rows)
	}
	expectToolError(t, session, 5, "eris.get_document", map[string]any{"documentId": documentID}, "documentId of a search result")
	expectToolError(t, session, 6, "eris.get_section", map[string]any{"documentId": documentID, "sectionIndex": sectionIndex}, "documentId of a search result")
	stats := toolPayload(t, session.call(7, "eris.stats", map[string]any{}))
	statsInner, _ := stats["stats"].(map[string]any)
	requireField(t, "stats after removal", statsInner, "documents", float64(0))
	requireField(t, "stats after removal", statsInner, "chunks", float64(0))
	if listed := listSourcesByID(t, session, 8); len(listed) != 0 {
		t.Fatalf("list_sources after removal = %v, want none", listed)
	}

	// Re-adding the same source id on the same folder restores the same document id.
	mustIndex(t, nil, "index", "--source", "notes:folder="+folder, "--db", dbPath, "--scoped", "--json")
	restored := searchRows(t, session, 9, map[string]any{"query": "bananaword", "mode": "lexical"})
	if len(restored) != 1 || restored[0]["documentId"] != documentID {
		t.Fatalf("results after re-adding = %v, want exactly one hit with the same document id", restored)
	}
	if content := fmt.Sprint(getDocument(t, session, 10, documentID)["content"]); !strings.Contains(content, "bananaword") {
		t.Fatalf("restored content = %q, want the note text", content)
	}
	if _, isError := toolResult(t, session.call(11, "eris.get_section", map[string]any{"documentId": documentID, "sectionIndex": sectionIndex})); isError {
		t.Fatal("the section must be readable again after the recovery")
	}
	vectors := searchRows(t, session, 12, map[string]any{"query": "bananaword", "mode": "vector"})
	if len(vectors) != 1 || vectors[0]["documentId"] != documentID {
		t.Fatalf("vector results = %v, want the restored document", vectors)
	}
	stats = toolPayload(t, session.call(13, "eris.stats", map[string]any{}))
	statsInner, _ = stats["stats"].(map[string]any)
	requireField(t, "stats after recovery", statsInner, "documents", float64(1))
}

// TestOfflineRebuildRollbackAndSuccess checks that a failed rebuild leaves the live index
// readable through MCP, and that a later rebuild publishes both sources.
func TestOfflineRebuildRollbackAndSuccess(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.publish("main", "c1", map[string]string{
		"docs/a.md": "# A\n\nThe alphaword note.\n",
	})
	added := writeFiles(t, t.TempDir(), map[string]string{
		"extra.md": "# Extra\n\nThe extraword note.\n",
	})

	dbPath := filepath.Join(t.TempDir(), "index.db")
	mustIndex(t, gh.env(), "index", "--source", "repo:github=acme/docs@main", "--db", dbPath, "--rebuild", "--json")

	session := startSession(t, dbPath)
	if rows := searchRows(t, session, 2, map[string]any{"query": "alphaword", "mode": "lexical"}); len(rows) != 1 {
		t.Fatalf("alphaword results = %v, want one before the rebuild", rows)
	}

	// A source that fails as a whole makes the rebuild fail before publication: the live
	// index, its sources and its documents stay exactly as they were.
	gh.abort("tree:c1")
	failed := runIndexer(t, gh.env(), "index",
		"--source", "repo:github=acme/docs@main",
		"--source", "added:folder="+added,
		"--db", dbPath, "--rebuild", "--json",
	)
	if failed.exit == 0 {
		t.Fatalf("a rebuild with an unavailable source must exit non-zero: %s", failed.describe())
	}
	if rows := searchRows(t, session, 3, map[string]any{"query": "alphaword", "mode": "lexical"}); len(rows) != 1 {
		t.Fatalf("alphaword results after the failed rebuild = %v, want the live document", rows)
	}
	if rows := searchRows(t, session, 4, map[string]any{"query": "extraword", "mode": "lexical"}); len(rows) != 0 {
		t.Fatalf("extraword results after the failed rebuild = %v, want nothing published", rows)
	}
	if content := fmt.Sprint(getDocument(t, session, 5, "repo/docs/a.md")["content"]); !strings.Contains(content, "alphaword") {
		t.Fatalf("live document content = %q, want the earlier text", content)
	}
	listed := listSourcesByID(t, session, 6)
	if len(listed) != 1 || listed["repo"] == nil {
		t.Fatalf("list_sources after the failed rebuild = %v, want the live source only", listed)
	}

	// With the origin available again the rebuild publishes both sources at once.
	gh.allow("tree:c1")
	mustIndex(t, gh.env(), "index",
		"--source", "repo:github=acme/docs@main",
		"--source", "added:folder="+added,
		"--db", dbPath, "--rebuild", "--json",
	)
	if rows := searchRows(t, session, 7, map[string]any{"query": "extraword", "mode": "lexical"}); len(rows) != 1 {
		t.Fatalf("extraword results after the rebuild = %v, want the new source", rows)
	}
	listed = listSourcesByID(t, session, 8)
	if len(listed) != 2 {
		t.Fatalf("list_sources after the rebuild = %v, want both sources", listed)
	}
}

// TestOfflineRebuildCarriesARetainedLocalItem corrupts one document and removes another
// before a rebuild: the unreadable item keeps its earlier text, the removed one is gone
// and the readable sibling is updated.
func TestOfflineRebuildCarriesARetainedLocalItem(t *testing.T) {
	folder := writeFiles(t, t.TempDir(), map[string]string{
		"keep.rtf": `{\rtf1\ansi\deff0 The retainedword stays.}`,
		"note.md":  "# Note\n\nThe firstword original.\n",
		"gone.md":  "# Gone\n\nThe goneword will be removed.\n",
	})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	mustIndex(t, nil, "index", "--source", "notes:folder="+folder, "--db", dbPath, "--rebuild", "--json")

	session := startSession(t, dbPath)
	if rows := searchRows(t, session, 2, map[string]any{"query": "retainedword", "mode": "lexical"}); len(rows) != 1 {
		t.Fatalf("retainedword results = %v, want the RTF document", rows)
	}
	if rows := searchRows(t, session, 3, map[string]any{"query": "goneword", "mode": "lexical"}); len(rows) != 1 {
		t.Fatalf("goneword results = %v, want the document to remove", rows)
	}

	writeFiles(t, folder, map[string]string{
		"keep.rtf": "not an rtf document",
		"note.md":  "# Note\n\nThe updatedword replaces the first one.\n",
	})
	if err := os.Remove(filepath.Join(folder, "gone.md")); err != nil {
		t.Fatalf("remove gone.md: %v", err)
	}

	rebuild := mustIndex(t, nil, "index", "--source", "notes:folder="+folder, "--db", dbPath, "--rebuild", "--json")
	source := rebuild.sourceResult(t, "notes")
	requireField(t, "rebuild", source, "outcome", "success_with_warnings")
	requireField(t, "rebuild", source, "unreadableFiles", float64(1))

	if content := fmt.Sprint(getDocument(t, session, 4, "notes/keep.rtf")["content"]); !strings.Contains(content, "retainedword stays") {
		t.Fatalf("retained content = %q, want the earlier text", content)
	}
	if rows := searchRows(t, session, 5, map[string]any{"query": "retainedword", "mode": "lexical"}); len(rows) != 1 {
		t.Fatalf("retainedword results after the rebuild = %v, want the kept document", rows)
	}
	if content := fmt.Sprint(getDocument(t, session, 6, "notes/note.md")["content"]); !strings.Contains(content, "updatedword") {
		t.Fatalf("updated content = %q, want the rebuilt text", content)
	}
	if rows := searchRows(t, session, 7, map[string]any{"query": "goneword", "mode": "lexical"}); len(rows) != 0 {
		t.Fatalf("goneword results after the rebuild = %v, want the removed document gone", rows)
	}
	expectToolError(t, session, 8, "eris.get_document", map[string]any{"documentId": "notes/gone.md"}, "documentId of a search result")
	listed := listSourcesByID(t, session, 9)
	requireField(t, "notes", listed["notes"], "documents", float64(2))
}

// TestOfflineScopedRefreshKeepsWorkspaceStatistics refreshes one source of two and checks
// that the workspace statistics stay an aggregate of every source and match eris stats.
func TestOfflineScopedRefreshKeepsWorkspaceStatistics(t *testing.T) {
	export := writeCorpus(t)
	site := newFakeConfluence(t)
	site.setPage(1001, "Root", confluenceLinkADF("Child ", 1002))
	site.setPage(1002, "Leaf", confluenceADF("The leafword page."))

	dbPath := filepath.Join(t.TempDir(), "index.db")
	mustIndex(t, site.env(), "index",
		"--source", "wiki:confluence2md="+export,
		"--source", "corp:confluence="+site.seedURL(1001),
		"--db", dbPath, "--rebuild", "--json",
	)

	mustIndex(t, site.env(), "index", "--source", "corp:confluence="+site.seedURL(1001),
		"--db", dbPath, "--scoped", "--json")

	session := startSession(t, dbPath)
	stats := toolPayload(t, session.call(2, "eris.stats", map[string]any{}))
	statsInner, _ := stats["stats"].(map[string]any)

	mcpJSON, err := json.Marshal(statsInner)
	if err != nil {
		t.Fatalf("marshal MCP stats: %v", err)
	}
	cliJSON, err := json.Marshal(statsPayload(t, dbPath))
	if err != nil {
		t.Fatalf("marshal CLI stats: %v", err)
	}
	if string(mcpJSON) != string(cliJSON) {
		t.Fatalf("MCP stats differ from eris stats --json:\nMCP: %s\nCLI: %s", mcpJSON, cliJSON)
	}

	requireField(t, "stats", statsInner, "documents", float64(5))
	corpus, ok := statsInner["corpus"].(map[string]any)
	if !ok {
		t.Fatalf("stats carry no corpus snapshot: %v", statsInner)
	}
	requireField(t, "corpus", corpus, "pageCount", float64(5))

	sources, _ := statsInner["sources"].([]any)
	bySource := map[string]map[string]any{}
	for _, raw := range sources {
		entry, _ := raw.(map[string]any)
		bySource[fmt.Sprint(entry["id"])] = entry
	}
	if len(bySource) != 2 {
		t.Fatalf("stats sources = %v, want both sources", statsInner["sources"])
	}
	requireField(t, "wiki", bySource["wiki"], "type", "confluence2md")
	requireField(t, "wiki", bySource["wiki"], "documents", float64(3))
	requireField(t, "corp", bySource["corp"], "type", "confluence")
	requireField(t, "corp", bySource["corp"], "documents", float64(2))

	// The source outside the refresh keeps its documents and its search behaviour.
	if rows := searchRows(t, session, 3, map[string]any{"query": "apple", "mode": "lexical", "sources": []string{"wiki"}}); len(rows) != 2 {
		t.Fatalf("wiki results = %v, want the untouched export documents", rows)
	}
}

// TestOfflineParentAndChildAcrossRefreshAndRebuild repeats the step 07 Confluence case
// through MCP document reads: a failed parent leaves the index while its unvisited child
// stays readable by its previous id, and a later complete crawl removes the child.
func TestOfflineParentAndChildAcrossRefreshAndRebuild(t *testing.T) {
	site := newFakeConfluence(t)
	site.setPage(1001, "Seed", confluenceADF("The seedword root page."))
	site.setPage(1003, "Parent", confluenceADF("The parentword page."))
	site.setPage(1004, "Child", confluenceADF("The childword page."))
	site.setChildren(1001, 1003)
	site.setChildren(1003, 1004)

	seed := site.seedURL(1001)
	parentID := site.documentID("corp", 1003)
	childID := site.documentID("corp", 1004)
	dbPath := filepath.Join(t.TempDir(), "index.db")
	mustIndex(t, site.env(), "index", "--source", "corp:confluence="+seed, "--db", dbPath, "--rebuild", "--json")

	session := startSession(t, dbPath)
	if content := fmt.Sprint(getDocument(t, session, 2, childID)["content"]); !strings.Contains(content, "childword") {
		t.Fatalf("child content = %q, want the page text", content)
	}

	// The parent fails on its own: it leaves the index, while the unvisited child keeps
	// its earlier document and stays readable through get_document.
	site.failPage(1003, http.StatusBadRequest)
	refresh := mustIndex(t, site.env(), "index", "--source", "corp:confluence="+seed, "--db", dbPath, "--scoped", "--json")
	source := refresh.sourceResult(t, "corp")
	requireField(t, "refresh", source, "outcome", "success_with_warnings")
	requireField(t, "refresh", source, "failedFiles", float64(1))
	requireField(t, "refresh", source, "retainedPages", float64(1))
	requireField(t, "refresh", source, "incomplete", true)

	expectToolError(t, session, 3, "eris.get_document", map[string]any{"documentId": parentID}, "documentId of a search result")
	if content := fmt.Sprint(getDocument(t, session, 4, childID)["content"]); !strings.Contains(content, "childword") {
		t.Fatalf("child content after the refresh = %q, want the retained text", content)
	}
	if rows := searchRows(t, session, 5, map[string]any{"query": "parentword", "mode": "lexical"}); len(rows) != 0 {
		t.Fatalf("parentword results = %v, want the failed parent gone", rows)
	}

	// The same state holds through a rebuild: the failed parent is absent and the child
	// is carried over from the live index.
	rebuild := mustIndex(t, site.env(), "index", "--source", "corp:confluence="+seed, "--db", dbPath, "--rebuild", "--json")
	source = rebuild.sourceResult(t, "corp")
	requireField(t, "rebuild", source, "retainedPages", float64(1))
	requireField(t, "rebuild", source, "incomplete", true)
	expectToolError(t, session, 6, "eris.get_document", map[string]any{"documentId": parentID}, "documentId of a search result")
	if content := fmt.Sprint(getDocument(t, session, 7, childID)["content"]); !strings.Contains(content, "childword") {
		t.Fatalf("child content after the rebuild = %q, want the carried-over text", content)
	}

	// The parent recovers and no longer reaches the child; a complete crawl removes the
	// child that is now unreachable from every seed.
	site.allowPage(1003)
	site.setChildren(1003)
	recovered := mustIndex(t, site.env(), "index", "--source", "corp:confluence="+seed, "--db", dbPath, "--scoped", "--json")
	requireField(t, "recovery", recovered.sourceResult(t, "corp"), "outcome", "success")
	if content := fmt.Sprint(getDocument(t, session, 8, parentID)["content"]); !strings.Contains(content, "parentword") {
		t.Fatalf("parent content after recovery = %q, want the page text", content)
	}
	expectToolError(t, session, 9, "eris.get_document", map[string]any{"documentId": childID}, "documentId of a search result")
	if rows := searchRows(t, session, 10, map[string]any{"query": "childword", "mode": "lexical"}); len(rows) != 0 {
		t.Fatalf("childword results = %v, want the unreachable child removed", rows)
	}
}

// TestOfflineSludgeShapedConfigServesTheIndex builds an index from a Sludge-shaped
// workspace config and queries it through MCP with only ERIS_CONFIG set: the sources list
// reflects the index rather than the configured inventory and no acquisition credentials
// or reachable origins are needed.
func TestOfflineSludgeShapedConfigServesTheIndex(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.publish("main", "c1", map[string]string{
		"docs/guide.md": "# Guide\n\nThe notesword github note.\n",
	})
	site := newFakeConfluence(t)
	site.setPage(1001, "Direct", confluenceADF("The notesword confluence page."))
	notes := writeFiles(t, t.TempDir(), map[string]string{
		"notes.md": "# Notes\n\nThe notesword local note.\n",
	})
	export := writeCorpus(t)
	planned := t.TempDir()

	dbPath := filepath.Join(t.TempDir(), "eris.db")
	workspaceConfig := func(topK int, withPlanned bool) string {
		sources := []string{
			fmt.Sprintf("  - id: \"notes\"\n    type: \"folder\"\n    path: %q", filepath.ToSlash(notes)),
			"  - id: \"repo\"\n    type: \"github\"\n    repository: \"acme/docs\"\n    branch: \"main\"",
			fmt.Sprintf("  - id: \"corp\"\n    type: \"confluence\"\n    seeds:\n      - %q", site.seedURL(1001)),
			fmt.Sprintf("  - id: \"wiki\"\n    type: \"confluence2md\"\n    path: %q", filepath.ToSlash(export)),
		}
		if withPlanned {
			sources = append(sources, fmt.Sprintf("  - id: \"planned\"\n    type: \"folder\"\n    path: %q", filepath.ToSlash(planned)))
		}

		return "db:\n  path: " + fmt.Sprintf("%q", filepath.ToSlash(dbPath)) + "\nsources:\n" + strings.Join(sources, "\n") + "\n" +
			"embedding:\n  provider: \"bow-local\"\n  model: \"\"\n  base_url: \"\"\n  dimension: 0\n  api_key_env: \"\"\n  context: \"\"\n" +
			"query:\n  mode: \"hybrid\"\n  fusion: \"weighted\"\n  alpha: 0.7\n  top_k: " + fmt.Sprint(topK) + "\n  candidate_k: 50\n  expand: 0\n  priors: []\n"
	}

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(configPath, []byte(workspaceConfig(10, false)), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	// The index is built with the acquisition credentials; querying needs none of them.
	env := append(gh.env(), site.env()...)
	mustIndex(t, env, "index", "--config", configPath, "--json")
	gh.server.Close()
	site.server.Close()

	session := startSession(t, "",
		"ERIS_DB=",
		"ERIS_CONFIG="+configPath,
		"ERIS_EMBEDDING_PROVIDER=",
		"ERIS_EMBEDDING_MODEL=",
		"ERIS_EMBEDDING_DIM=",
		"ERIS_EMBEDDING_BASE_URL=",
		"ERIS_EMBEDDING_API_KEY_ENV=",
		"ERIS_EMBEDDING_API_KEY=",
		"ERIS_EMBEDDING_SKIP=",
		"GITHUB_TOKEN=",
		"CONFLUENCE_USERNAME=",
		"CONFLUENCE_TOKEN=",
		"CONFLUENCE_AUTH_MODE=",
	)

	search := toolPayload(t, session.call(2, "eris.search", map[string]any{"query": "notesword"}))
	if search["count"] != float64(3) {
		t.Fatalf("count = %v, want the three notesword documents from the configured defaults", search["count"])
	}
	if got, _ := search["dbPath"].(string); got != filepath.ToSlash(dbPath) {
		t.Fatalf("dbPath = %q, want the path from the configuration file", got)
	}

	listed := listSourcesByID(t, session, 3)
	wantTypes := map[string]string{"notes": "folder", "repo": "github", "corp": "confluence", "wiki": "confluence2md"}
	if len(listed) != len(wantTypes) {
		t.Fatalf("list_sources = %v, want the four indexed sources", listed)
	}
	for id, wantType := range wantTypes {
		requireField(t, "source "+id, listed[id], "type", wantType)
	}

	// Reading the documents needs neither credentials nor a reachable origin.
	if content := fmt.Sprint(getDocument(t, session, 4, "repo/docs/guide.md")["content"]); !strings.Contains(content, "notesword") {
		t.Fatalf("github content = %q, want the indexed text", content)
	}
	if content := fmt.Sprint(getDocument(t, session, 5, site.documentID("corp", 1001))["content"]); !strings.Contains(content, "notesword") {
		t.Fatalf("confluence content = %q, want the indexed text", content)
	}

	// The file is read again on every call: an edit applies without a restart, and a source
	// listed only in the configuration is not an indexed source.
	if err := os.WriteFile(configPath, []byte(workspaceConfig(1, true)), 0o644); err != nil {
		t.Fatalf("rewrite config: %v", err)
	}
	narrowed := toolPayload(t, session.call(6, "eris.search", map[string]any{"query": "notesword"}))
	if narrowed["count"] != float64(1) {
		t.Fatalf("count = %v, want the edited top_k of 1", narrowed["count"])
	}
	listed = listSourcesByID(t, session, 7)
	if len(listed) != len(wantTypes) || listed["planned"] != nil {
		t.Fatalf("list_sources = %v, want the indexed sources only", listed)
	}
}

// TestOfflineLexicalSearchNeedsNoEmbeddingProvider checks that lexical search, document
// reads and section reads work with embeddings disabled or a missing API key, while
// hybrid and vector searches report the provider error.
func TestOfflineLexicalSearchNeedsNoEmbeddingProvider(t *testing.T) {
	folder := writeFiles(t, t.TempDir(), map[string]string{
		"notes.md": "# Notes\n\nThe providerword note.\n\n## Details\n\nThe second section.\n",
	})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	mustIndex(t, nil, "index", "--source", "notes:folder="+folder, "--db", dbPath, "--rebuild", "--json")

	documentID := "notes/notes.md"

	t.Run("embeddings disabled", func(t *testing.T) {
		session := startSession(t, dbPath, "ERIS_EMBEDDING_SKIP=true")
		rows := searchRows(t, session, 2, map[string]any{"query": "providerword", "mode": "lexical"})
		if len(rows) != 1 || rows[0]["documentId"] != documentID {
			t.Fatalf("lexical results = %v, want the notes document", rows)
		}
		if content := fmt.Sprint(getDocument(t, session, 3, documentID)["content"]); !strings.Contains(content, "providerword") {
			t.Fatalf("document content = %q, want the note text", content)
		}
		section := toolPayload(t, session.call(4, "eris.get_section", map[string]any{"documentId": documentID, "sectionIndex": 0}))
		if !strings.Contains(fmt.Sprint(section["content"]), "providerword") {
			t.Fatalf("section content = %v, want the first section", section["content"])
		}
		for i, mode := range []string{"hybrid", "vector"} {
			text := expectToolError(t, session, 10+i, "eris.search", map[string]any{"query": "providerword", "mode": mode}, "requires embeddings, but they are disabled")
			for _, want := range []string{"ERIS_EMBEDDING_SKIP", "mode=lexical"} {
				if !strings.Contains(text, want) {
					t.Fatalf("%s error %q does not mention %q", mode, text, want)
				}
			}
		}
	})

	t.Run("missing API key", func(t *testing.T) {
		session := startSession(t, dbPath,
			"ERIS_EMBEDDING_PROVIDER=openai",
			"ERIS_EMBEDDING_MODEL=text-embedding-3-small",
			"ERIS_EMBEDDING_API_KEY_ENV=ERIS_OFFLINE_TEST_KEY",
			"ERIS_EMBEDDING_API_KEY=",
			"ERIS_EMBEDDING_SKIP=",
		)
		rows := searchRows(t, session, 2, map[string]any{"query": "providerword", "mode": "lexical"})
		if len(rows) != 1 {
			t.Fatalf("lexical results = %v, want the notes document", rows)
		}
		for i, mode := range []string{"hybrid", "vector"} {
			expectToolError(t, session, 10+i, "eris.search", map[string]any{"query": "providerword", "mode": mode}, "ERIS_OFFLINE_TEST_KEY")
		}
	})
}
