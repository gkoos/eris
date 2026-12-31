package indexer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gkoos/eris/connectors/local"
	"github.com/gkoos/eris/internal/extract"
)

const (
	DefaultChunkSize    = 1200
	DefaultChunkOverlap = 200
)

// Crawl attribute names the Confluence connectors report. Connector attributes with no
// dedicated column live under Metadata.Attributes at these keys; internal/db uses the same
// names for its filters, priors and coverage. Presence is significant: an absent depth is
// not the same as a reported zero.
const (
	AttrDepth     = "depth"
	AttrIsSeed    = "isSeed"
	AttrLinksIn   = "linksIn"
	AttrLinksOut  = "linksOut"
	AttrCrawledAt = "crawledAt"
)

// Metadata is the crawler metadata stored with a document. Counts are derived from
// the link and attachment lists the crawler writes; a zero value means the field was
// not reported, which is why filters built on it are opt-in. Attributes carries the
// connector-owned values that have no dedicated column, serialized as a JSON object.
type Metadata struct {
	Host           string
	ParentID       string
	CreatedAt      string
	CreatedByName  string
	ModifiedByName string
	Attachments    int
	Comments       int
	Attributes     map[string]any
}

type DocumentInput struct {
	// ID is the page key prefixed with the source id, so it is unique across sources.
	ID string
	// ExternalID is the key the source itself uses for the page.
	ExternalID   string
	SourceID     string
	SourceType   string
	Title        string
	LocalPath    string
	ContainerKey string
	SourceURL    string
	CanonicalURL string
	ModifiedAt   string
	ContentHash  string
	// Revision is the source-native revision the document was indexed at: a repository
	// blob id, a page version or a modification time. It is empty when the source
	// reported none.
	Revision string
	Metadata Metadata
	Chunks   []ChunkInput
	// Content is the document text before chunking, and Sections its parts in order;
	// both are stored so a reader never has to stitch chunks back together.
	Content  string
	Sections []SectionInput
	// Partial is set when the extractor could not read the whole file. The store remembers
	// it so the next run reads the file again and still reports the warning.
	Partial bool
	// Unchanged marks a document the store already holds at this modification time. It
	// carries only identity: the file was not read, so there are no chunks, and the index
	// run keeps what is stored instead of writing it.
	Unchanged bool
}

// fingerprintMetadata is the stable encoding MetadataFingerprint hashes. The struct fixes
// the field order and encoding/json sorts map keys, so the same input always hashes the
// same and the insertion order of an attribute map cannot matter.
type fingerprintMetadata struct {
	Title        string         `json:"title"`
	ContainerKey string         `json:"containerKey"`
	CanonicalURL string         `json:"canonicalUrl"`
	SourceURL    string         `json:"sourceUrl"`
	ModifiedAt   string         `json:"modifiedAt"`
	Host         string         `json:"host"`
	CreatedAt    string         `json:"createdAt"`
	ParentID     string         `json:"parentId"`
	CreatedBy    string         `json:"createdBy"`
	ModifiedBy   string         `json:"modifiedBy"`
	Attachments  int            `json:"attachments"`
	Comments     int            `json:"comments"`
	Attributes   map[string]any `json:"attributes"`
}

// MetadataFingerprint identifies every stored metadata value, including the ones
// that also feed the search index (title, container, URLs, dates) and the connector
// attributes, so an index run can tell "nothing changed" from "metadata changed" from
// "content changed". An attribute map that cannot be serialized is an error rather than
// a hash.
//
// A direct Confluence crawl sets a fresh crawl time on every page each sync. That time is
// still stored, but it cannot make an unchanged page look changed, so it stays out of the
// fingerprint for that source type; the stored map is not mutated.
func (d DocumentInput) MetadataFingerprint() (string, error) {
	attributes := d.Metadata.Attributes
	if d.SourceType == TypeConfluence {
		attributes = withoutAttribute(attributes, AttrCrawledAt)
	}

	encoded, err := json.Marshal(fingerprintMetadata{
		Title:        d.Title,
		ContainerKey: d.ContainerKey,
		CanonicalURL: d.CanonicalURL,
		SourceURL:    d.SourceURL,
		ModifiedAt:   d.ModifiedAt,
		Host:         d.Metadata.Host,
		CreatedAt:    d.Metadata.CreatedAt,
		ParentID:     d.Metadata.ParentID,
		CreatedBy:    d.Metadata.CreatedByName,
		ModifiedBy:   d.Metadata.ModifiedByName,
		Attachments:  d.Metadata.Attachments,
		Comments:     d.Metadata.Comments,
		Attributes:   normalizeAttributes(attributes),
	})
	if err != nil {
		return "", fmt.Errorf("fingerprint metadata for %s: %w", d.ID, err)
	}

	return ContentHash(string(encoded)), nil
}

// withoutAttribute returns a copy of attributes without one key, so a value that must
// stay out of the fingerprint is only dropped from the hash input.
func withoutAttribute(attributes map[string]any, key string) map[string]any {
	if len(attributes) == 0 {
		return nil
	}
	copied := make(map[string]any, len(attributes))
	for name, value := range attributes {
		if name != key {
			copied[name] = value
		}
	}

	return normalizeAttributes(copied)
}

// normalizeAttributes maps nil and an empty map to the same empty representation.
func normalizeAttributes(attributes map[string]any) map[string]any {
	if len(attributes) == 0 {
		return nil
	}

	return attributes
}

// CrawlInfo describes the crawl a folder came from, as recorded by the crawler.
type CrawlInfo struct {
	StartedAt   string
	CompletedAt string
	SucceededAt string
	Mode        string
	SeedCount   int
	PageCount   int
}

// Corpus is everything one index run reads from a folder.
type Corpus struct {
	// Documents holds one entry per page, sorted by page id.
	Documents []DocumentInput
	// Crawl captures the crawl that produced the output.
	Crawl CrawlInfo
	// Skipped counts files a files source left out: links, files over the size limit,
	// and files that are empty or not text.
	Skipped int
	// SkipReasons counts the skipped files by reason, nil when none were skipped.
	SkipReasons map[string]int
	// Partial lists documents that were indexed but not read completely.
	Partial []PartialDocument
	// Retained lists the ids of documents the index keeps as they are. For a local source
	// these are items found but not readable as a whole (corrupt, encrypted, timed out,
	// unsupported); for a direct confluence crawl whose discovery did not finish they are
	// pages the crawl did not reach. They are not in Documents, yet a missing result is not
	// evidence of deletion. An item left out on purpose (too large, not text, empty) is not
	// listed, so its earlier version is removed.
	Retained []string
	// Gaps lists paths below the source folder, with forward slashes, that disappeared while
	// the folder was being listed. Whatever the index holds at or below them is not known to
	// be deleted, so the caller keeps it. Empty when the listing was complete.
	Gaps []string
	// CommitSHA is the commit a github source was read at. It is empty for every other type.
	CommitSHA string
	// Checked counts the items a listing offered, whether or not each produced a document.
	Checked int
	// Failed counts the items of a remote source that could not be downloaded or extracted as
	// a whole. They are not in Documents and are not in Retained: a remote source removes what
	// the index holds for them and retries on the next run.
	Failed int
	// KeepAll reports that the source was not read at all: its commit matched the index and
	// the previous result had no item failures, so every document the index holds for the
	// source stays exactly as it is.
	KeepAll bool
	// Incomplete reports that discovery did not finish, so a page the crawl did not reach
	// cannot be taken as deleted.
	Incomplete bool
	// IncompleteReasons names each discovery step that did not finish.
	IncompleteReasons []string
	// Warnings lists problems of pages that were still indexed, such as a comment listing
	// that failed.
	Warnings []string
}

// PartialDocument is a document that was indexed with part of its content missing, such as
// the pages of a PDF that could not be read.
type PartialDocument struct {
	// Path is the path below the source folder.
	Path    string
	Reason  string
	Missing int
	Total   int
}

// LoadOptions tunes how a source is read.
type LoadOptions struct {
	// Unchanged reports whether the store already holds a document at this modification
	// time, complete with its vectors. A document format read through an extractor that is
	// unchanged is returned without being read. Nil means every file is read.
	Unchanged func(documentID string, modifiedAt string) bool
	// Timeout bounds the extraction of one file. Zero means extract.DefaultTimeout.
	Timeout time.Duration
	// Exclude lists absolute paths a files source never reads as documents: the index's own
	// database, sidecars and lock files, which may sit inside the source folder.
	Exclude []string
	// GitHub carries what a github source needs besides its configuration: the client, the
	// checkpoint the index already holds for the source, and the test of whether a blob the
	// source lists is already indexed. It is ignored for every other type.
	GitHub *GitHubLoad
	// Confluence carries what a confluence source needs besides its configuration: the
	// clients that read each host, the crawl settings and the ids the index holds for the
	// source. It is ignored for every other type.
	Confluence *ConfluenceLoad
	// Jira carries what a jira source needs besides its configuration: the client bound to
	// the source's site. It is ignored for every other type.
	Jira *JiraLoad
}

type ChunkInput struct {
	ID         string
	ChunkIndex int
	Text       string
	ChunkHash  string
	// Section is the heading breadcrumb the chunk sits under, for example
	// "Deployment > Rollback"; it is indexed for matching and is empty for text
	// above the first heading. SectionIndex is the stored section holding it.
	Section      string
	SectionIndex int
}

// SectionInput is one heading-delimited part of a document, kept whole. Index is
// zero-based in document order; breadcrumbs may repeat.
type SectionInput struct {
	Index      int
	Breadcrumb string
	Text       string
}

// LoadDocuments returns just the documents, for callers that do not track crawl
// information.
func LoadDocuments(folder string, chunkSize int, overlap int) ([]DocumentInput, error) {
	corpus, err := LoadCorpus(folder, chunkSize, overlap)
	if err != nil {
		return nil, err
	}

	return corpus.Documents, nil
}

// LoadCorpus reads metadata.json, the markdown files it references, and the crawl
// information the metadata file carries. Documents keep the crawler's own page keys
// as ids and belong to no source; use LoadSource to namespace them.
func LoadCorpus(folder string, chunkSize int, overlap int) (Corpus, error) {
	return loadCorpus(Source{Folder: folder}, chunkSize, overlap)
}

// LoadSource reads one source and namespaces every document id, and the ids of its
// chunks, with the source id.
func LoadSource(source Source, chunkSize int, overlap int) (Corpus, error) {
	return LoadSourceWith(context.Background(), source, chunkSize, overlap, LoadOptions{})
}

// LoadSourceWith is LoadSource with a context, which stops the read of a large folder, and
// options.
func LoadSourceWith(ctx context.Context, source Source, chunkSize int, overlap int, opts LoadOptions) (Corpus, error) {
	switch source.Type {
	case TypeFolder, TypeFile:
		return loadFiles(ctx, source, chunkSize, overlap, opts)
	case TypeGitHub:
		return loadGitHub(ctx, source, chunkSize, overlap, opts)
	case TypeConfluence:
		return loadConfluence(ctx, source, chunkSize, overlap, opts)
	case TypeJira:
		return loadJira(ctx, source, chunkSize, overlap, opts)
	}

	return loadCorpus(source, chunkSize, overlap)
}

// normalizeChunking fills the chunk size default and keeps the overlap smaller than the
// chunk, so a caller passing zero values gets a working configuration.
func normalizeChunking(chunkSize int, overlap int) (int, int) {
	if chunkSize <= 0 {
		chunkSize = DefaultChunkSize
	}
	if overlap < 0 {
		overlap = 0
	}
	if overlap >= chunkSize {
		overlap = chunkSize / 2
	}

	return chunkSize, overlap
}

func loadCorpus(source Source, chunkSize int, overlap int) (Corpus, error) {
	folder := source.Folder
	chunkSize, overlap = normalizeChunking(chunkSize, overlap)

	absFolder, meta, err := loadMetadata(folder)
	if err != nil {
		return Corpus{}, err
	}

	root, err := local.Open(absFolder)
	if err != nil {
		return Corpus{}, fmt.Errorf("open input folder %s: %w", absFolder, err)
	}
	defer func() { _ = root.Close() }()

	// seed_page_ids is authoritative when the manifest wrote the list, even an empty
	// one; a manifest without the list leaves seed membership to the front matter. The
	// two cases are kept apart by passing a nil map here, so a page can report seed
	// membership, report it as false, or report nothing at all.
	var seeds map[string]bool
	if meta.SeedPageIDs != nil {
		seeds = make(map[string]bool, len(meta.SeedPageIDs))
		for _, id := range meta.SeedPageIDs {
			seeds[strings.TrimSpace(id)] = true
		}
	}

	pageIDs := make([]string, 0, len(meta.Pages))
	for pageID := range meta.Pages {
		pageIDs = append(pageIDs, pageID)
	}
	sort.Strings(pageIDs)

	docs := make([]DocumentInput, 0, len(pageIDs))
	var retained []string
	skips := skipCounts{}
	for _, pageID := range pageIDs {
		page := meta.Pages[pageID]
		localPath := strings.TrimSpace(page.LocalPath)
		if localPath == "" {
			return Corpus{}, fmt.Errorf("metadata.pages[%s].local_path is empty", pageID)
		}

		docID := pageID
		if source.ID != "" {
			docID = source.ID + "/" + pageID
		}

		contentBytes, err := root.ReadFile(filepath.ToSlash(localPath), 0)
		if err != nil {
			if !isolatedPageFailure(err) {
				return Corpus{}, fmt.Errorf("read markdown file %s: %w", filepath.Join(absFolder, filepath.FromSlash(localPath)), err)
			}
			// The page exists but cannot be read now. It says nothing about whether the
			// page is still wanted, so what the index holds for it is kept while the
			// other pages refresh.
			skips.add(extract.ReasonUnreadable)
			retained = append(retained, docID)
			continue
		}

		raw := string(contentBytes)
		clean := normalizeContent(stripFrontMatter(raw))
		sections := storedSections(splitSections(clean))
		drafts := chunkSections(sections, chunkSize, overlap)

		chunks := chunkInputs(docID, drafts)

		front := parseFrontMatter(raw)
		modifiedAt := strings.TrimSpace(page.LastModifiedAt)
		docs = append(docs, DocumentInput{
			ID:           docID,
			ExternalID:   pageID,
			SourceID:     source.ID,
			SourceType:   source.Type,
			Title:        strings.TrimSpace(page.Title),
			LocalPath:    filepath.ToSlash(localPath),
			ContainerKey: strings.TrimSpace(page.SpaceKey),
			SourceURL:    strings.TrimSpace(page.SourceURL),
			CanonicalURL: firstNonEmptyString(page.CanonicalURL, front.CanonicalURL),
			ModifiedAt:   modifiedAt,
			ContentHash:  ContentHash(clean),
			Revision:     pageVersionRevision(page.Version, modifiedAt),
			Metadata:     mergePageMetadata(pageID, page, front, seeds),
			Chunks:       chunks,
			Content:      clean,
			Sections:     sectionInputs(sections),
		})
	}

	return Corpus{
		Documents: docs,
		Crawl: CrawlInfo{
			StartedAt:   strings.TrimSpace(meta.CrawlStartedAt),
			CompletedAt: strings.TrimSpace(meta.LastCompletedCrawlCompletedAt),
			SucceededAt: strings.TrimSpace(meta.LastSuccessfulCrawlCompletedAt),
			Mode:        strings.TrimSpace(meta.LastCompletedCrawlMode),
			SeedCount:   len(meta.SeedPageIDs),
			PageCount:   len(docs),
		},
		Skipped:     skips.total(),
		SkipReasons: skips.byName(),
		Retained:    retained,
	}, nil
}

// isolatedPageFailure tells a page that cannot be read right now from a manifest that does
// not match its folder. A page that is absent, not a regular file or outside the folder
// means the manifest is wrong, which fails the source. A permission or other operating
// system error (an I/O error, say) belongs to that page alone. The rooted reader reports
// a link that escapes the folder with a plain error that is not an operating system one,
// so it fails the source as well.
func isolatedPageFailure(err error) bool {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, local.ErrNotRegular) || errors.Is(err, local.ErrBadKey) {
		return false
	}

	var errno syscall.Errno
	return errors.Is(err, fs.ErrPermission) || errors.As(err, &errno)
}

// mergePageMetadata combines what metadata.json says about a page with what its front
// matter says. The JSON wins where both carry a value, because it is the crawler's
// own record, while front matter fills the gaps it leaves (is_seed, authors,
// attachments, comment count, created_at) for whatever a page happens to have. The
// crawl-only values (depth, seed membership, link counts, crawl time) move into
// Attributes, keeping presence: a value the export did not report stays absent.
func mergePageMetadata(pageID string, page pageRecord, front frontMatter, seeds map[string]bool) Metadata {
	attachments := len(page.Attachments)
	if attachments == 0 {
		attachments = len(front.Attachments)
	}

	comments := page.CommentCount
	if comments == 0 {
		comments = front.CommentCount
	}

	return Metadata{
		Host:           strings.TrimSpace(page.Host),
		ParentID:       firstNonEmptyString(page.ConfluenceParentID.String(), front.ConfluenceParentID),
		CreatedAt:      firstNonEmptyString(page.CreatedAt, front.CreatedAt),
		CreatedByName:  firstNonEmptyString(page.CreatedByName, front.CreatedBy),
		ModifiedByName: firstNonEmptyString(page.LastModifiedByName, front.LastModifiedBy),
		Attachments:    attachments,
		Comments:       comments,
		Attributes:     exportAttributes(pageID, page, front, seeds),
	}
}

// exportAttributes builds the crawl attributes a manifest reports. A value the manifest
// omits stays absent, while a reported zero, an explicitly empty link list or a reported
// false seed membership is stored as the value it reported.
func exportAttributes(pageID string, page pageRecord, front frontMatter, seeds map[string]bool) map[string]any {
	attributes := make(map[string]any, 5)

	if page.Depth != nil {
		attributes[AttrDepth] = *page.Depth
	}
	if isSeed, reported := exportIsSeed(pageID, front, seeds); reported {
		attributes[AttrIsSeed] = isSeed
	}
	if page.IncomingLinks != nil {
		attributes[AttrLinksIn] = len(page.IncomingLinks)
	}
	if page.OutgoingLinks != nil {
		attributes[AttrLinksOut] = len(page.OutgoingLinks)
	}
	if crawledAt := firstNonEmptyString(page.CrawledAt, front.CrawledAt); crawledAt != "" {
		attributes[AttrCrawledAt] = crawledAt
	}

	return normalizeAttributes(attributes)
}

// exportIsSeed reports the page's seed membership and whether the export reported it.
// seed_page_ids is authoritative when the manifest wrote it (an empty list still says
// every page is not a seed); a manifest that does not write it leaves the front matter to
// say. Neither present means the attribute is absent.
func exportIsSeed(pageID string, front frontMatter, seeds map[string]bool) (bool, bool) {
	if seeds != nil {
		return seeds[pageID], true
	}
	if front.IsSeed != nil {
		return *front.IsSeed, true
	}

	return false, false
}

// pageVersionRevision is the revision of a page whose source reports a version number: the
// version as text while it is positive, otherwise the modification time, which is the
// order the index has always used.
func pageVersionRevision(version int, modifiedAt string) string {
	if version > 0 {
		return strconv.Itoa(version)
	}

	return strings.TrimSpace(modifiedAt)
}

// firstNonEmptyString returns the first value that carries something other than
// whitespace.
func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}

	return ""
}

// loadMetadata reads and validates the manifest of an export folder through a rooted read. A
// manifest that cannot be read, cannot be parsed or lists no pages fails the source, so the
// index keeps what it held: it is the one file that says which pages exist.
func loadMetadata(folder string) (string, metadataFile, error) {
	absFolder, err := filepath.Abs(strings.TrimSpace(folder))
	if err != nil {
		return "", metadataFile{}, fmt.Errorf("resolve folder %q: %w", folder, err)
	}
	metaPath := filepath.Join(absFolder, MetadataFileName)
	root, err := local.Open(absFolder)
	if err != nil {
		return "", metadataFile{}, fmt.Errorf("open input folder %s: %w", absFolder, err)
	}
	defer func() { _ = root.Close() }()

	metaBytes, err := root.ReadFile(MetadataFileName, 0)
	if err != nil {
		return "", metadataFile{}, fmt.Errorf("read metadata file %s: %w", metaPath, err)
	}
	var meta metadataFile
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		return "", metadataFile{}, fmt.Errorf("parse metadata file %s: %w", metaPath, err)
	}
	if len(meta.Pages) == 0 {
		return "", metadataFile{}, fmt.Errorf("metadata file %s has empty pages corpus", metaPath)
	}
	return absFolder, meta, nil
}

func stripFrontMatter(content string) string {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(content, "---\n") {
		return content
	}
	idx := strings.Index(content[4:], "\n---\n")
	if idx < 0 {
		return content
	}
	start := 4 + idx + len("\n---\n")
	return content[start:]
}

// normalizeContent canonicalises line endings and drops blank edge lines. It must
// not trim leading spaces: heading detection runs on the result, and an indented
// '#' line at the top of a page is code, not a heading.
func normalizeContent(content string) string {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	return strings.Trim(content, "\n")
}

// contentSection is one heading-delimited part of a page together with the heading
// path that leads to it.
type contentSection struct {
	Text       string
	Breadcrumb string
}

// chunkDraft is one chunk before it is stored, carrying the breadcrumb of the
// section it came from and that section's position.
type chunkDraft struct {
	Text         string
	Section      string
	SectionIndex int
}

// heading is one entry of the heading stack a breadcrumb is built from.
type heading struct {
	level int
	title string
}

func splitSections(content string) []contentSection {
	if strings.TrimSpace(content) == "" {
		return nil
	}

	lines := strings.Split(content, "\n")
	sections := make([]contentSection, 0, 8)
	headings := make([]heading, 0, 4)
	fence := &fenceTracker{}
	var current []string

	flush := func() {
		if len(current) == 0 {
			return
		}
		text := strings.TrimSpace(strings.Join(current, "\n"))
		if text != "" {
			sections = append(sections, contentSection{Text: text, Breadcrumb: breadcrumbOf(headings)})
		}
		current = nil
	}

	for _, line := range lines {
		// A fenced code block is content, so a '#' inside it must not split the
		// section or enter the breadcrumb.
		if fence.observe(line) {
			current = append(current, line)
			continue
		}
		if !fence.open() {
			if level, title, isHeading := parseHeading(line); isHeading {
				flush()
				headings = pushHeading(headings, level, title)
			}
		}
		current = append(current, line)
	}
	flush()

	if len(sections) == 0 {
		if text := strings.TrimSpace(content); text != "" {
			sections = append(sections, contentSection{Text: text})
		}
	}

	return sections
}

// fenceTracker follows fenced code blocks so headings inside them stay content.
//
// The rules follow CommonMark closely enough for exported wiki pages: a fence opens
// with three or more backticks or tildes (indentation of up to three spaces is
// allowed, which trimming covers) and closes with a run of the same character that is
// at least as long and carries nothing else. An unclosed fence runs to the end of the
// document, so its remaining text is never read as headings.
type fenceTracker struct {
	// marker is the fence character while a fence is open, and zero otherwise.
	marker byte
	// length counts the characters that opened the current fence.
	length int
}

// observe feeds one line to the tracker and reports whether the line is a fence
// delimiter, which is never a heading or a breadcrumb entry.
func (f *fenceTracker) observe(line string) bool {
	trim := strings.TrimSpace(line)

	char, count, ok := fenceRun(trim)
	if !ok {
		return false
	}

	if f.marker == 0 {
		f.marker, f.length = char, count
		return true
	}
	if char != f.marker || count < f.length {
		return false
	}
	// A closing fence holds nothing but the run itself; anything else is content.
	if strings.TrimSpace(trim[count:]) != "" {
		return false
	}

	f.marker, f.length = 0, 0
	return true
}

// open reports whether a fence is still running.
func (f *fenceTracker) open() bool {
	return f.marker != 0
}

// fenceRun reports the leading fence run of a trimmed line.
func fenceRun(trim string) (byte, int, bool) {
	if trim == "" {
		return 0, 0, false
	}

	char := trim[0]
	if char != '`' && char != '~' {
		return 0, 0, false
	}

	count := 0
	for count < len(trim) && trim[count] == char {
		count++
	}
	if count < 3 {
		return 0, 0, false
	}
	// A backtick fence cannot carry a backtick in its info string, which is what keeps
	// an inline "```" in prose from opening a block.
	if char == '`' && strings.ContainsRune(trim[count:], '`') {
		return 0, 0, false
	}

	return char, count, true
}

// parseHeading reports whether a line is an ATX heading and returns its level and
// title. It follows CommonMark: at most three leading spaces, one to six '#', then
// a space, a tab or the end of the line. Four columns of indentation start an
// indented code block and seven or more '#' is a paragraph, so neither opens a
// section. Callers still skip lines inside a fence, which this rule cannot see.
func parseHeading(line string) (int, string, bool) {
	indent := 0
	for indent < len(line) && (line[indent] == ' ' || line[indent] == '\t') {
		if line[indent] == '\t' {
			indent += 4 - indent%4
		} else {
			indent++
		}
		if indent > 3 {
			return 0, "", false
		}
	}

	rest := line[indent:]
	level := 0
	for level < len(rest) && rest[level] == '#' {
		level++
	}
	if level == 0 || level > 6 {
		return 0, "", false
	}

	// The hashes must be followed by a space, a tab or the end of the line, so
	// "#TODO" and "#hashtag" stay prose instead of opening a section.
	if level < len(rest) && rest[level] != ' ' && rest[level] != '\t' {
		return 0, "", false
	}

	// A title that starts with extra '#' or spaces would read badly in a
	// breadcrumb, so both are trimmed.
	title := strings.TrimSpace(rest[level:])
	title = strings.TrimSpace(strings.TrimLeft(title, "#"))

	return level, title, true
}

// pushHeading keeps the heading stack in document order: a heading closes every
// heading at its own level or deeper. A heading without a title closes them too but
// contributes nothing to the breadcrumb.
func pushHeading(stack []heading, level int, title string) []heading {
	for len(stack) > 0 && stack[len(stack)-1].level >= level {
		stack = stack[:len(stack)-1]
	}
	if title == "" {
		return stack
	}

	return append(stack, heading{level: level, title: title})
}

// breadcrumbOf joins the heading stack, for example "Deployment > Rollback".
func breadcrumbOf(stack []heading) string {
	titles := make([]string, 0, len(stack))
	for _, item := range stack {
		if item.title != "" {
			titles = append(titles, item.title)
		}
	}

	return strings.Join(titles, " > ")
}

// storedSections drops the sections that hold no text, so the remaining positions are the
// section indexes chunks refer to and every stored section has content.
func storedSections(sections []contentSection) []contentSection {
	kept := make([]contentSection, 0, len(sections))
	for _, section := range sections {
		if text := strings.TrimSpace(section.Text); text != "" {
			kept = append(kept, contentSection{Text: text, Breadcrumb: section.Breadcrumb})
		}
	}

	return kept
}

// sectionInputs numbers stored sections in document order.
func sectionInputs(sections []contentSection) []SectionInput {
	out := make([]SectionInput, 0, len(sections))
	for i, section := range sections {
		out = append(out, SectionInput{Index: i, Breadcrumb: section.Breadcrumb, Text: section.Text})
	}

	return out
}

// joinSections is the content of a document that has no text outside its sections, such
// as one an extractor read.
func joinSections(sections []contentSection) string {
	texts := make([]string, 0, len(sections))
	for _, section := range sections {
		texts = append(texts, section.Text)
	}

	return strings.Join(texts, "\n\n")
}

// chunkInputs numbers a document's chunk drafts and gives each its id and hash.
func chunkInputs(docID string, drafts []chunkDraft) []ChunkInput {
	chunks := make([]ChunkInput, 0, len(drafts))
	for i, draft := range drafts {
		chunks = append(chunks, ChunkInput{
			ID:           ChunkID(docID, i),
			ChunkIndex:   i,
			Text:         draft.Text,
			ChunkHash:    ContentHash(draft.Text),
			Section:      draft.Section,
			SectionIndex: draft.SectionIndex,
		})
	}

	return chunks
}

// chunkSections splits sections into chunks. A chunk's SectionIndex is the position of its
// section in the slice, so callers pass the list storedSections returned.
func chunkSections(sections []contentSection, chunkSize int, overlap int) []chunkDraft {
	if len(sections) == 0 {
		return nil
	}

	out := make([]chunkDraft, 0, len(sections))
	step := chunkSize - overlap
	if step <= 0 {
		step = chunkSize
	}

	for index, section := range sections {
		text := strings.TrimSpace(section.Text)
		if text == "" {
			continue
		}
		runes := []rune(text)
		if len(runes) <= chunkSize {
			out = append(out, chunkDraft{Text: text, Section: section.Breadcrumb, SectionIndex: index})
			continue
		}
		for start := 0; start < len(runes); start += step {
			end := min(start+chunkSize, len(runes))
			chunk := strings.TrimSpace(string(runes[start:end]))
			if chunk != "" {
				out = append(out, chunkDraft{Text: chunk, Section: section.Breadcrumb, SectionIndex: index})
			}
			if end == len(runes) {
				break
			}
		}
	}

	return out
}
