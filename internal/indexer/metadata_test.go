package indexer

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// writeMetadataCorpus writes a metadata.json and the page markdown it references.
func writeMetadataCorpus(t *testing.T, metadata string, markdown string) string {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, MetadataFileName), []byte(metadata), 0644); err != nil {
		t.Fatalf("write metadata: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "page.md"), []byte(markdown), 0644); err != nil {
		t.Fatalf("write markdown: %v", err)
	}

	return dir
}

func TestLoadCorpusReadsCrawlerMetadata(t *testing.T) {
	metadata := `{
  "crawl_started_at": "2026-05-22T10:00:00Z",
  "last_completed_crawl_completed_at": "2026-05-22T10:20:03Z",
  "last_completed_crawl_mode": "updates",
  "last_successful_crawl_completed_at": "2026-05-22T10:20:03Z",
  "seed_page_ids": ["org.test/1"],
  "pages": {
    "org.test/1": {
      "id": "org.test/1",
      "host": "org.test",
      "local_path": "page.md",
      "title": "Deployment",
      "space_key": "OPS",
      "version": 7,
      "depth": 0,
      "crawled_at": "2026-05-22T10:16:00Z",
      "created_at": "2024-01-01T00:00:00Z",
      "last_modified_at": "2026-05-20T10:00:00Z",
      "source_url": "https://org.test/wiki/pages/1",
      "canonical_url": "https://org.test/wiki/spaces/OPS/pages/1/Deployment",
      "confluence_parent_id": 99,
      "created_by_name": "Ada Lovelace",
      "last_modified_by_name": "Grace Hopper",
      "outgoing_links": ["org.test/2", "org.test/3"],
      "incoming_links": ["org.test/4"],
      "attachments": ["design.pdf"],
      "comment_count": 2
    }
  }
}`

	corpus, err := LoadCorpus(writeMetadataCorpus(t, metadata, "# Deployment\n\nbody\n"), DefaultChunkSize, DefaultChunkOverlap)
	if err != nil {
		t.Fatalf("load corpus: %v", err)
	}

	if corpus.Crawl.StartedAt != "2026-05-22T10:00:00Z" || corpus.Crawl.CompletedAt != "2026-05-22T10:20:03Z" {
		t.Fatalf("crawl timestamps = %+v, want the crawler values", corpus.Crawl)
	}
	if corpus.Crawl.Mode != "updates" || corpus.Crawl.SeedCount != 1 || corpus.Crawl.PageCount != 1 {
		t.Fatalf("crawl summary = %+v, want mode/seed/page counts", corpus.Crawl)
	}

	if len(corpus.Documents) != 1 {
		t.Fatalf("documents = %d, want 1", len(corpus.Documents))
	}
	doc := corpus.Documents[0]
	if doc.ExternalID != "org.test/1" || doc.ContainerKey != "OPS" || doc.Revision != "7" {
		t.Fatalf("document identity = %q/%q/%q, want org.test/1, OPS and the positive page version",
			doc.ExternalID, doc.ContainerKey, doc.Revision)
	}
	if doc.CanonicalURL != "https://org.test/wiki/spaces/OPS/pages/1/Deployment" {
		t.Fatalf("canonical url = %q, want the manifest value", doc.CanonicalURL)
	}
	got := doc.Metadata
	want := Metadata{
		Host:           "org.test",
		ParentID:       "99",
		CreatedAt:      "2024-01-01T00:00:00Z",
		CreatedByName:  "Ada Lovelace",
		ModifiedByName: "Grace Hopper",
		Attachments:    1,
		Comments:       2,
		Attributes: map[string]any{
			AttrDepth:     0,
			AttrIsSeed:    true,
			AttrLinksIn:   1,
			AttrLinksOut:  2,
			AttrCrawledAt: "2026-05-22T10:16:00Z",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("metadata = %+v, want %+v", got, want)
	}
}

func TestLoadCorpusAcceptsQuotedParentID(t *testing.T) {
	// The crawler writes the identifier as a JSON number; older exports and
	// hand-written fixtures quote it. Both shapes must yield the same stored value,
	// so a representation change cannot make an export unindexable.
	metadata := `{"pages":{"org.test/1":{"id":"org.test/1","local_path":"page.md","title":"Deployment",` +
		`"source_url":"https://org.test/1","confluence_parent_id":"99"}}}`

	corpus, err := LoadCorpus(writeMetadataCorpus(t, metadata, "# Deployment\n\nbody\n"), DefaultChunkSize, DefaultChunkOverlap)
	if err != nil {
		t.Fatalf("load corpus: %v", err)
	}

	if got := corpus.Documents[0].Metadata.ParentID; got != "99" {
		t.Fatalf("parent id = %q, want %q", got, "99")
	}
}

func TestLoadCorpusRetainsAnUnreadablePageAndLoadsItsSiblings(t *testing.T) {
	skipIfPermissionsAreNotEnforced(t)

	metadata := `{"pages":{"1":{"local_path":"page.md","title":"One"},"2":{"local_path":"locked.md","title":"Two"}}}`
	dir := writeMetadataCorpus(t, metadata, "# One\n\nbody\n")
	locked := filepath.Join(dir, "locked.md")
	if err := os.WriteFile(locked, []byte("# Two\n"), 0o000); err != nil {
		t.Fatalf("write locked page: %v", err)
	}

	corpus, err := LoadCorpus(dir, DefaultChunkSize, DefaultChunkOverlap)
	if err != nil {
		t.Fatalf("an unreadable page must not fail the source: %v", err)
	}
	if len(corpus.Documents) != 1 || len(corpus.Retained) != 1 || corpus.Skipped != 1 {
		t.Fatalf("documents=%d retained=%v skipped=%d, want 1, one retained id, 1", len(corpus.Documents), corpus.Retained, corpus.Skipped)
	}
}

func TestLoadCorpusAndPreflightFailOnAPageThatIsNotAFileInsideTheFolder(t *testing.T) {
	outside := t.TempDir()
	writeFileOrFail(t, filepath.Join(outside, "secret.md"), "# Secret\n")

	cases := map[string]func(t *testing.T, dir string) string{
		"a directory": func(t *testing.T, dir string) string {
			if err := os.Mkdir(filepath.Join(dir, "sub.md"), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			return "sub.md"
		},
		"a parent traversal": func(t *testing.T, dir string) string {
			return "../" + filepath.Base(outside) + "/secret.md"
		},
		"a symlink outside the folder": func(t *testing.T, dir string) string {
			if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(dir, "link.md")); err != nil {
				t.Skipf("symlinks are not available: %v", err)
			}
			return "link.md"
		},
	}

	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			dir := writeMetadataCorpus(t, `{"pages":{}}`, "# One\n")
			bad := setup(t, dir)
			metadata := `{"pages":{"1":{"local_path":"page.md"},"2":{"local_path":"` + bad + `"}}}`
			writeFileOrFail(t, filepath.Join(dir, MetadataFileName), metadata)

			if _, err := LoadCorpus(dir, DefaultChunkSize, DefaultChunkOverlap); err == nil {
				t.Fatal("loading must fail rather than retain the page")
			}
			if _, err := Preflight(dir); err == nil {
				t.Fatal("preflight must fail rather than skip the page")
			}
		})
	}
}

func TestPreflightSkipsAnUnreadablePageWithoutCountingIt(t *testing.T) {
	skipIfPermissionsAreNotEnforced(t)

	dir := writeMetadataCorpus(t, `{"pages":{"1":{"local_path":"page.md"},"2":{"local_path":"locked.md"}}}`, "# One\n")
	writeFileOrFail(t, filepath.Join(dir, "locked.md"), "# Two\n")
	if err := os.Chmod(filepath.Join(dir, "locked.md"), 0o000); err != nil {
		t.Fatalf("chmod: %v", err)
	}

	summary, err := Preflight(dir)
	if err != nil {
		t.Fatalf("preflight: %v", err)
	}
	if summary.MarkdownChecked != 1 {
		t.Fatalf("markdown checked = %d, want 1", summary.MarkdownChecked)
	}
}

func writeFileOrFail(t *testing.T, path string, content string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestLoadCorpusFailsOnAMissingPageFile(t *testing.T) {
	metadata := `{"pages":{"1":{"local_path":"page.md"},"2":{"local_path":"gone.md"}}}`
	if _, err := LoadCorpus(writeMetadataCorpus(t, metadata, "# One\n"), DefaultChunkSize, DefaultChunkOverlap); err == nil {
		t.Fatal("expected an error for a page the manifest lists but the folder lacks")
	}
}

func TestLoadCorpusRejectsEmptyPagesWithoutPreflight(t *testing.T) {
	_, err := LoadCorpus(writeMetadataCorpus(t, `{"pages":{}}`, "# One\n"), DefaultChunkSize, DefaultChunkOverlap)
	if err == nil || !strings.Contains(err.Error(), "empty pages corpus") {
		t.Fatalf("err = %v, want an empty pages corpus error", err)
	}
}

func TestLoadCorpusFillsGapsFromFrontMatter(t *testing.T) {
	// metadata.json carries only what an older crawler wrote; the front matter holds
	// the rest.
	metadata := `{"pages":{"1":{"local_path":"page.md","title":"Deployment","space_key":"OPS","last_modified_at":"2026-05-20T10:00:00Z","source_url":"https://org.test/1"}}}`
	markdown := "---\n" +
		"page_id: 1\n" +
		"title: Deployment\n" +
		"space_key: OPS\n" +
		"canonical_url: https://org.test/wiki/spaces/OPS/pages/1\n" +
		"is_seed: true\n" +
		"crawled_at: 2026-05-22T10:16:00Z\n" +
		"created_at: 2024-01-01T00:00:00Z\n" +
		"created_by: Ada Lovelace\n" +
		"last_modified_by: Grace Hopper\n" +
		"confluence_parent_id: 99\n" +
		"comment_count: 3\n" +
		"attachments:\n  - design.pdf\n" +
		"---\n\n# Deployment\n\nbody\n"

	corpus, err := LoadCorpus(writeMetadataCorpus(t, metadata, markdown), DefaultChunkSize, DefaultChunkOverlap)
	if err != nil {
		t.Fatalf("load corpus: %v", err)
	}

	doc := corpus.Documents[0]
	if doc.CanonicalURL != "https://org.test/wiki/spaces/OPS/pages/1" {
		t.Fatalf("canonical url = %q, want the front matter value", doc.CanonicalURL)
	}
	// No page version was reported, so the revision falls back to the modification time.
	if doc.Revision != "2026-05-20T10:00:00Z" {
		t.Fatalf("revision = %q, want the modification time fallback", doc.Revision)
	}
	want := Metadata{
		CreatedAt:      "2024-01-01T00:00:00Z",
		CreatedByName:  "Ada Lovelace",
		ModifiedByName: "Grace Hopper",
		ParentID:       "99",
		Attachments:    1,
		Comments:       3,
		Attributes: map[string]any{
			AttrIsSeed:    true,
			AttrCrawledAt: "2026-05-22T10:16:00Z",
		},
	}
	if got := doc.Metadata; !reflect.DeepEqual(got, want) {
		t.Fatalf("metadata = %+v, want %+v", got, want)
	}
	if content := doc.Chunks[0].Text; content != "# Deployment\n\nbody" {
		t.Fatalf("chunk text = %q, want the front matter stripped", content)
	}
}

func TestLoadCorpusKeepsCrawlAttributePresence(t *testing.T) {
	// Page 1 reports nothing the crawler could omit; page 2 reports a zero depth, an empty
	// incoming-link list and one outgoing link. The manifest wrote an empty seed list, so
	// every page reports its seed membership as false rather than reporting nothing.
	metadata := `{
  "seed_page_ids": [],
  "pages": {
    "1": {"local_path": "page.md", "title": "One"},
    "2": {"local_path": "page.md", "title": "Two", "depth": 0, "incoming_links": [], "outgoing_links": ["3"]}
  }
}`

	corpus, err := LoadCorpus(writeMetadataCorpus(t, metadata, "# Title\n\nbody\n"), DefaultChunkSize, DefaultChunkOverlap)
	if err != nil {
		t.Fatalf("load corpus: %v", err)
	}
	if len(corpus.Documents) != 2 {
		t.Fatalf("documents = %d, want 2", len(corpus.Documents))
	}

	reported := corpus.Documents[0]
	if _, ok := reported.Metadata.Attributes[AttrDepth]; ok {
		t.Fatalf("depth = %v, want the attribute absent when the manifest omits it", reported.Metadata.Attributes[AttrDepth])
	}
	if _, ok := reported.Metadata.Attributes[AttrLinksIn]; ok {
		t.Fatalf("linksIn = %v, want the attribute absent when the manifest omits it", reported.Metadata.Attributes[AttrLinksIn])
	}
	if _, ok := reported.Metadata.Attributes[AttrLinksOut]; ok {
		t.Fatalf("linksOut = %v, want the attribute absent when the manifest omits it", reported.Metadata.Attributes[AttrLinksOut])
	}
	if seed, ok := reported.Metadata.Attributes[AttrIsSeed].(bool); !ok || seed {
		t.Fatalf("isSeed = %v, want a reported false from the empty seed list", reported.Metadata.Attributes[AttrIsSeed])
	}

	zero := corpus.Documents[1]
	if depth, ok := zero.Metadata.Attributes[AttrDepth].(int); !ok || depth != 0 {
		t.Fatalf("depth = %v, want a reported zero", zero.Metadata.Attributes[AttrDepth])
	}
	if in, ok := zero.Metadata.Attributes[AttrLinksIn].(int); !ok || in != 0 {
		t.Fatalf("linksIn = %v, want a reported zero from the empty list", zero.Metadata.Attributes[AttrLinksIn])
	}
	if out, ok := zero.Metadata.Attributes[AttrLinksOut].(int); !ok || out != 1 {
		t.Fatalf("linksOut = %v, want 1", zero.Metadata.Attributes[AttrLinksOut])
	}
}

func TestMergePageMetadataPrefersTheCrawlerRecord(t *testing.T) {
	page := pageRecord{CreatedByName: "JSON Author", CommentCount: 5}
	front := frontMatter{CreatedBy: "Front Author", CommentCount: 9}
	seeds := map[string]bool{"1": true}

	got := mergePageMetadata("1", page, front, seeds)
	if got.CreatedByName != "JSON Author" || got.Comments != 5 {
		t.Fatalf("metadata = %+v, want the metadata.json values", got)
	}

	// seed_page_ids is authoritative: a page missing from it is not a seed even when
	// its front matter claims otherwise, and the reported value is false, not absent.
	frontSeed := frontMatter{IsSeed: new(true)}
	notSeed := mergePageMetadata("2", pageRecord{}, frontSeed, seeds)
	if seed, ok := notSeed.Attributes[AttrIsSeed].(bool); !ok || seed {
		t.Fatalf("isSeed = %v, want a reported false for a page outside seed_page_ids", notSeed.Attributes[AttrIsSeed])
	}

	// Without seed_page_ids the front matter is the only source.
	if seed, ok := mergePageMetadata("2", pageRecord{}, frontSeed, nil).Attributes[AttrIsSeed].(bool); !ok || !seed {
		t.Fatal("front matter is_seed must be honoured when the crawler writes no seed list")
	}

	// With neither, seed membership is reported by nobody and the attribute is absent.
	if _, ok := mergePageMetadata("2", pageRecord{}, frontMatter{}, nil).Attributes[AttrIsSeed]; ok {
		t.Fatal("an export that reports no seed membership must leave the attribute absent")
	}
}

func TestFrontMatterBlockHandlesEdgeCases(t *testing.T) {
	cases := map[string]struct {
		content string
		want    string
		ok      bool
	}{
		"plain block":  {"---\nsource_url: https://x\n---\n\nbody", "source_url: https://x", true},
		"crlf block":   {"---\r\nsource_url: https://x\r\n---\r\n\r\nbody", "source_url: https://x", true},
		"unterminated": {"---\nsource_url: https://x\n\nbody", "", false},
		"no block":     {"# Title\n\nbody", "", false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, ok := frontMatterBlock(tc.content)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("frontMatterBlock(%q) = (%q, %t), want (%q, %t)", tc.content, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestParseFrontMatterIgnoresBrokenYAML(t *testing.T) {
	parsed := parseFrontMatter("---\nsource_url: [unclosed\n---\n\nbody")
	if parsed.SourceURL != "" || parsed.IsSeed != nil || len(parsed.Attachments) != 0 {
		t.Fatalf("parsed = %+v, want an empty front matter", parsed)
	}
}

func TestMetadataFingerprintTracksEveryStoredValue(t *testing.T) {
	base := DocumentInput{
		ID:           "docs/1",
		Title:        "Deployment",
		ContainerKey: "OPS",
		CanonicalURL: "https://org.test/canonical/1",
		SourceURL:    "https://org.test/1",
		ModifiedAt:   "2026-05-20T10:00:00Z",
		Metadata: Metadata{
			CreatedByName: "Ada Lovelace",
			Attributes:    map[string]any{AttrDepth: 1, AttrIsSeed: false},
		},
	}
	baseFingerprint, err := base.MetadataFingerprint()
	if err != nil {
		t.Fatalf("fingerprint: %v", err)
	}

	again, err := base.MetadataFingerprint()
	if err != nil || again != baseFingerprint {
		t.Fatalf("the same document must produce the same fingerprint: %q then %q (%v)", baseFingerprint, again, err)
	}

	// The insertion order of an attribute map cannot matter.
	reordered := base
	reordered.Metadata.Attributes = map[string]any{AttrIsSeed: false, AttrDepth: 1}
	if fingerprint, err := reordered.MetadataFingerprint(); err != nil || fingerprint != baseFingerprint {
		t.Fatalf("attribute order changed the fingerprint: %q, want %q (%v)", fingerprint, baseFingerprint, err)
	}

	// Nil and empty attributes are the same document as far as the fingerprint goes.
	nilAttributes := base
	nilAttributes.Metadata.Attributes = nil
	emptyAttributes := base
	emptyAttributes.Metadata.Attributes = map[string]any{}
	nilPrint, err := nilAttributes.MetadataFingerprint()
	if err != nil {
		t.Fatalf("fingerprint without attributes: %v", err)
	}
	if emptyPrint, err := emptyAttributes.MetadataFingerprint(); err != nil || emptyPrint != nilPrint {
		t.Fatalf("empty attributes fingerprint = %q, want the nil-attributes %q (%v)", emptyPrint, nilPrint, err)
	}

	changes := map[string]func(*DocumentInput){
		"title":             func(d *DocumentInput) { d.Title = "Deployment renamed" },
		"container":         func(d *DocumentInput) { d.ContainerKey = "ENG" },
		"canonical url":     func(d *DocumentInput) { d.CanonicalURL = "https://org.test/canonical/2" },
		"source url":        func(d *DocumentInput) { d.SourceURL = "https://org.test/2" },
		"modified at":       func(d *DocumentInput) { d.ModifiedAt = "2026-05-21T10:00:00Z" },
		"author":            func(d *DocumentInput) { d.Metadata.CreatedByName = "Grace Hopper" },
		"attribute changed": func(d *DocumentInput) { d.Metadata.Attributes[AttrDepth] = 2 },
		"attribute removed": func(d *DocumentInput) { delete(d.Metadata.Attributes, AttrIsSeed) },
		"attribute added":   func(d *DocumentInput) { d.Metadata.Attributes[AttrLinksIn] = 3 },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			changed := base
			changed.Metadata.Attributes = map[string]any{AttrDepth: 1, AttrIsSeed: false}
			change(&changed)
			fingerprint, err := changed.MetadataFingerprint()
			if err != nil {
				t.Fatalf("fingerprint: %v", err)
			}
			if fingerprint == baseFingerprint {
				t.Fatalf("a changed %s must change the fingerprint", name)
			}
		})
	}

	t.Run("unserializable attributes", func(t *testing.T) {
		broken := base
		broken.Metadata.Attributes = map[string]any{"bad": func() {}}
		if _, err := broken.MetadataFingerprint(); err == nil {
			t.Fatal("attributes that cannot be serialized must be an error, not a fingerprint")
		}
	})

	t.Run("direct crawl timestamp", func(t *testing.T) {
		direct := DocumentInput{
			ID:         "docs/1",
			SourceType: TypeConfluence,
			Metadata:   Metadata{Attributes: map[string]any{AttrCrawledAt: "2026-05-22T10:16:00Z"}},
		}
		later := direct
		later.Metadata.Attributes = map[string]any{AttrCrawledAt: "2026-05-22T11:00:00Z"}
		first, err := direct.MetadataFingerprint()
		if err != nil {
			t.Fatalf("fingerprint: %v", err)
		}
		second, err := later.MetadataFingerprint()
		if err != nil || second != first {
			t.Fatalf("a fresh crawl time must not change a direct crawl fingerprint: %q then %q (%v)", first, second, err)
		}
		// The stored map keeps its value: only the hash input left it out.
		if direct.Metadata.Attributes[AttrCrawledAt] != "2026-05-22T10:16:00Z" {
			t.Fatalf("fingerprinting mutated the stored attributes: %v", direct.Metadata.Attributes)
		}

		export := direct
		export.SourceType = TypeConfluence2md
		exportLater := later
		exportLater.SourceType = TypeConfluence2md
		exportFirst, err := export.MetadataFingerprint()
		if err != nil {
			t.Fatalf("fingerprint: %v", err)
		}
		if exportSecond, err := exportLater.MetadataFingerprint(); err != nil || exportSecond == exportFirst {
			t.Fatalf("an export crawl time is stored metadata and must change the fingerprint: %q then %q (%v)", exportFirst, exportSecond, err)
		}
	})
}
