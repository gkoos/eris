package indexer

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gkoos/eris/connectors/confluence"
	"github.com/gkoos/eris/connectors/confluence/markdown"
)

// Crawl settings a direct confluence source uses when the caller sets none.
const (
	DefaultConfluenceMaxDepth       = 4
	DefaultConfluenceConcurrency    = 4
	DefaultConfluenceQueueSize      = 200
	DefaultConfluenceFollowChildren = true
)

// ConfluenceLoad is what a confluence source needs besides its configuration.
type ConfluenceLoad struct {
	// Clients reaches every host a seed names.
	Clients *confluence.ClientSet
	// Crawl runs the crawl; nil means confluence.Crawl. Tests replace it to shape a result.
	Crawl func(ctx context.Context, opts confluence.Options) (*confluence.Result, error)
	// Indexed returns the document ids the index holds for the source, used to keep pages an
	// incomplete crawl did not reach.
	Indexed func() ([]string, error)
	// OnEvent receives crawl progress; nil is silent.
	OnEvent func(confluence.Event)
	// MaxDepth, Concurrency, QueueSize and FollowChildren tune the crawl.
	MaxDepth       int
	Concurrency    int
	QueueSize      int
	FollowChildren bool
}

// loadConfluence crawls a confluence source from its seeds and renders every reached page in
// memory, with no export directory. An individually failed page is counted as failed and left
// out of the corpus, so the caller removes it and retries on the next run. A failed seed, a
// source-wide failure or a crawl error is returned as an error and the caller commits nothing.
// When discovery did not finish, pages the index already holds that the crawl did not reach
// are retained.
func loadConfluence(ctx context.Context, source Source, chunkSize int, overlap int, opts LoadOptions) (Corpus, error) {
	if opts.Confluence == nil || opts.Confluence.Clients == nil {
		return Corpus{}, fmt.Errorf("source %q has no Confluence client", source.ID)
	}
	load := opts.Confluence

	seeds, err := resolveConfluenceSeeds(ctx, source, load.Clients)
	if err != nil {
		return Corpus{}, err
	}

	crawl := load.Crawl
	if crawl == nil {
		crawl = confluence.Crawl
	}
	started := time.Now().UTC()
	result, err := crawl(ctx, confluence.Options{
		Clients:        load.Clients,
		Seeds:          seeds,
		SpaceKey:       spaceKeyFromSeeds(source.Seeds),
		MaxDepth:       load.MaxDepth,
		Concurrency:    load.Concurrency,
		QueueSize:      load.QueueSize,
		FollowChildren: load.FollowChildren,
		OnEvent:        load.OnEvent,
	})
	completed := time.Now().UTC()
	if err != nil {
		return Corpus{}, err
	}
	if result == nil {
		return Corpus{}, errors.New("the Confluence crawl returned no result")
	}

	chunkSize, overlap = normalizeChunking(chunkSize, overlap)
	keys := sortedConfluenceKeys(result.Pages)
	seedKeys := make(map[string]bool, len(seeds))
	for _, seed := range seeds {
		seedKeys[seed.Key()] = true
	}

	for _, key := range keys {
		page := result.Pages[key]
		if page == nil {
			continue
		}
		for _, cause := range page.DiscoveryErrors {
			if cause != nil && confluence.IsSourceWideFailure(cause) {
				return Corpus{}, fmt.Errorf("discovery on page %s failed: %w", key, cause)
			}
		}
		if page.Status != confluence.PageFailed {
			continue
		}
		cause := page.Err
		if cause == nil {
			cause = errors.New("the page could not be read")
		}
		if seedKeys[key] {
			return Corpus{}, fmt.Errorf("seed page %s could not be read: %w", key, cause)
		}
		if confluence.IsSourceWideFailure(cause) {
			return Corpus{}, fmt.Errorf("page %s could not be read: %w", key, cause)
		}
	}

	incoming := make(map[string]int)
	for _, key := range keys {
		page := result.Pages[key]
		if page == nil {
			continue
		}
		for _, ref := range page.Links.All() {
			incoming[ref.Key()]++
		}
	}

	docs := make([]DocumentInput, 0, len(keys))
	var warnings []string
	failed := 0
	reached := make(map[string]bool, len(keys))
	for _, key := range keys {
		page := result.Pages[key]
		if page == nil {
			continue
		}
		reached[source.ID+"/"+key] = true
		switch page.Status {
		case confluence.PageFetched:
		case confluence.PageDeleted:
			continue
		default:
			failed++
			continue
		}

		doc, reason := confluenceDocument(source, key, page, seedKeys[key], incoming[key], chunkSize, overlap)
		if reason != "" {
			failed++
			warnings = append(warnings, fmt.Sprintf("%s: %s", key, reason))
			continue
		}
		for _, warning := range page.Warnings {
			warnings = append(warnings, fmt.Sprintf("%s: %s", key, warning))
		}
		docs = append(docs, doc)
	}

	var retained []string
	if result.Incomplete && load.Indexed != nil {
		indexed, err := load.Indexed()
		if err != nil {
			return Corpus{}, fmt.Errorf("list indexed pages of source %q: %w", source.ID, err)
		}
		for _, id := range indexed {
			if !reached[id] {
				retained = append(retained, id)
			}
		}
		sort.Strings(retained)
	}

	return Corpus{
		Documents: docs,
		Crawl: CrawlInfo{
			StartedAt:   started.Format(time.RFC3339),
			CompletedAt: completed.Format(time.RFC3339),
			SucceededAt: completed.Format(time.RFC3339),
			Mode:        "direct",
			SeedCount:   len(seeds),
			PageCount:   len(docs),
		},
		Checked:           len(keys),
		Failed:            failed,
		Retained:          retained,
		Incomplete:        result.Incomplete,
		IncompleteReasons: append([]string{}, result.IncompleteReasons...),
		Warnings:          warnings,
	}, nil
}

// resolveConfluenceSeeds turns the configured seed URLs into page references through each
// host's client.
func resolveConfluenceSeeds(ctx context.Context, source Source, clients *confluence.ClientSet) ([]confluence.PageRef, error) {
	refs := make([]confluence.PageRef, 0, len(source.Seeds))
	seen := make(map[string]bool, len(source.Seeds))
	for _, seed := range source.Seeds {
		host := confluence.HostForSeed(seed)
		client := clients.ForHost(host)
		if client == nil {
			return nil, fmt.Errorf("resolve seed %q: no client for host %q", seed, host)
		}
		page, err := client.GetPageBySeed(ctx, seed)
		if err != nil {
			return nil, fmt.Errorf("resolve seed %q: %w", seed, err)
		}
		id, err := strconv.ParseInt(strings.TrimSpace(page.ID), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("resolve seed %q: invalid page id %q", seed, page.ID)
		}
		ref := confluence.PageRef{Host: host, ID: id}
		if seen[ref.Key()] {
			continue
		}
		seen[ref.Key()] = true
		refs = append(refs, ref)
	}

	return refs, nil
}

// spaceKeyFromSeeds reads the space key from the first seed URL that names one, such as
// .../spaces/DOCS/pages/123.
func spaceKeyFromSeeds(seeds []string) string {
	for _, seed := range seeds {
		parsed, err := url.Parse(seed)
		if err != nil {
			continue
		}
		parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		for i := 0; i < len(parts)-1; i++ {
			if parts[i] == "spaces" {
				return parts[i+1]
			}
		}
	}

	return ""
}

func sortedConfluenceKeys(pages map[string]*confluence.Page) []string {
	keys := make([]string, 0, len(pages))
	for key := range pages {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	return keys
}

// confluenceDocument renders one crawled page in memory: the body and its comments as
// Markdown, split into sections and chunks. It returns the reason the page cannot be indexed
// when rendering produced no usable text.
func confluenceDocument(source Source, key string, page *confluence.Page, isSeed bool, incoming int, chunkSize int, overlap int) (DocumentInput, string) {
	body, err := markdown.ToMarkdown(page.Body)
	if err != nil {
		return DocumentInput{}, fmt.Sprintf("convert failed: %v", err)
	}
	text := ensureTitleHeading(body, page.Title)
	if len(page.Comments) > 0 {
		if comments := markdown.CommentsToMarkdown(page.Comments); comments != "" {
			text = strings.TrimRight(text, "\n") + "\n\n" + comments
		}
	}

	clean := normalizeContent(text)
	if strings.TrimSpace(clean) == "" {
		return DocumentInput{}, "no text"
	}
	docID := source.ID + "/" + key
	sections := storedSections(splitSections(clean))
	chunks := chunkInputs(docID, chunkSections(sections, chunkSize, overlap))

	parentID := ""
	if page.ParentID != nil {
		parentID = strconv.FormatInt(*page.ParentID, 10)
	}
	crawledAt := ""
	if !page.CrawledAt.IsZero() {
		crawledAt = page.CrawledAt.UTC().Format(time.RFC3339)
	}

	// The crawl always knows how far from a seed a page was reached, whether it is a seed
	// and how many links it has in and out, so these attributes are always present for a
	// directly crawled page. A page whose crawl time is unset reports none.
	attributes := map[string]any{
		AttrDepth:    page.Depth,
		AttrIsSeed:   isSeed,
		AttrLinksIn:  incoming,
		AttrLinksOut: len(page.Links.All()),
	}
	if crawledAt != "" {
		attributes[AttrCrawledAt] = crawledAt
	}

	return DocumentInput{
		ID:           docID,
		ExternalID:   key,
		SourceID:     source.ID,
		SourceType:   source.Type,
		Title:        page.Title,
		ContainerKey: page.SpaceKey,
		SourceURL:    page.SourceURL,
		CanonicalURL: page.CanonicalURL,
		ModifiedAt:   page.LastModifiedAt,
		ContentHash:  ContentHash(clean),
		Revision:     pageVersionRevision(page.Version, page.LastModifiedAt),
		Metadata: Metadata{
			Host:           page.Host,
			ParentID:       parentID,
			CreatedAt:      page.CreatedAt,
			CreatedByName:  page.AuthorName,
			ModifiedByName: page.VersionAuthorName,
			Attachments:    len(page.Attachments),
			Comments:       page.CommentCount,
			Attributes:     attributes,
		},
		Content:  clean,
		Sections: sectionInputs(sections),
		Chunks:   chunks,
	}, ""
}

// ensureTitleHeading puts the page title at the top of the rendered Markdown when the body
// does not already start with it.
func ensureTitleHeading(body string, title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return body
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(body, "\ufeff"))
	if trimmed == "" {
		return "# " + title
	}
	first, _, _ := strings.Cut(trimmed, "\n")
	first = strings.TrimSpace(first)
	if strings.HasPrefix(first, "# ") && strings.EqualFold(strings.TrimSpace(strings.TrimPrefix(first, "# ")), title) {
		return body
	}

	return "# " + title + "\n\n" + body
}
