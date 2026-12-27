package confluence

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Status values a crawl reports for a page.
const (
	PageFetched   = "fetched"
	PageUnchanged = "unchanged"
	PageDeleted   = "deleted"
	PageFailed    = "failed"
)

// Page is one page a crawl reached.
type Page struct {
	ID     int64
	Host   string
	Status string
	Depth  int
	Title  string
	// Version is the page version number.
	Version int
	// Body is the page body in Atlas doc format, empty for a page that was not fetched.
	Body                string
	CreatedAt           string
	LastModifiedAt      string
	AuthorID            string
	AuthorName          string
	VersionAuthorID     string
	VersionAuthorName   string
	ParentID            *int64
	SpaceKey            string
	SourceURL           string
	CanonicalURL        string
	CrawledAt           time.Time
	Comments            []CommentData
	CommentCount        int
	Attachments         []AttachmentData
	AttachmentSignature string
	Links               LinkSet
	// LinkHosts are the hosts the body links were filtered to.
	LinkHosts     []string
	MacroCQLs     []string
	ChildrenMacro bool
	Err           error
	Warnings      []string
	// DiscoveryErrors holds the causes of failed comment, macro, child and attachment
	// discovery, alongside Warnings, so a caller can classify them with IsSourceWideFailure.
	DiscoveryErrors []error
}

// LinkSet groups the pages a page points at by how the link was found.
type LinkSet struct {
	Content  []PageRef
	Comments []PageRef
	Macro    []PageRef
	Children []PageRef
}

// All is every linked page once, in discovery order.
func (l LinkSet) All() []PageRef {
	all := make([]PageRef, 0, len(l.Content)+len(l.Comments)+len(l.Macro)+len(l.Children))
	all = append(all, l.Content...)
	all = append(all, l.Comments...)
	all = append(all, l.Macro...)
	all = append(all, l.Children...)

	return DedupPageRefs(all)
}

// Previous is what an incremental crawl knows about a page from an earlier crawl.
type Previous struct {
	Title               string
	Version             int
	AttachmentSignature string
	// ContentLinks are the body links, reused while the page is unchanged and the host
	// scope of the crawl is the same as LinkHosts.
	ContentLinks []PageRef
	// LinkHosts are the hosts ContentLinks were filtered to.
	LinkHosts []string
	// MacroCQLs are the contentbylabel queries of the body, run again while the page is
	// unchanged, and ChildrenMacro records whether the body lists its child pages.
	MacroCQLs     []string
	ChildrenMacro bool
}

// Previous is what an incremental crawl remembers about this page.
func (p *Page) Previous() Previous {
	return Previous{
		Title:               p.Title,
		Version:             p.Version,
		AttachmentSignature: p.AttachmentSignature,
		ContentLinks:        p.Links.Content,
		LinkHosts:           p.LinkHosts,
		MacroCQLs:           p.MacroCQLs,
		ChildrenMacro:       p.ChildrenMacro,
	}
}

// Event is one progress message from a crawl.
type Event struct {
	Kind    string
	Host    string
	PageID  int64
	Depth   int
	Title   string
	Status  string
	Message string
}

// Options configures a crawl.
type Options struct {
	// Clients reaches each host in scope.
	Clients *ClientSet
	// Seeds are the pages the crawl starts from.
	Seeds []PageRef
	// SpaceKey is the alphanumeric space key reported with page metadata.
	SpaceKey string
	// MaxDepth bounds how far from a seed pages are crawled.
	MaxDepth int
	// Concurrency is how many pages are in flight at once.
	Concurrency int
	// QueueSize bounds the pages waiting to be crawled.
	QueueSize int
	// FollowChildren makes the crawl follow child pages even without a children macro.
	FollowChildren bool
	// Attachments makes the crawl list attachment metadata.
	Attachments bool
	// Previous switches the crawl to incremental: a page whose title, version and attachment
	// signature match is not fetched again, while its comments, macros and children are.
	Previous map[string]Previous
	// OnEvent receives progress messages; nil is silent.
	OnEvent func(Event)
}

// Result is what one crawl found.
type Result struct {
	// Pages holds every page the crawl reached, keyed by PageKey.
	Pages map[string]*Page
	// Incomplete reports that an enabled discovery step failed somewhere, so a page the
	// crawl did not reach cannot be taken as deleted.
	Incomplete bool
	// IncompleteReasons names each discovery step that did not finish.
	IncompleteReasons []string
}

type queueItem struct {
	host   string
	pageID int64
	depth  int
}

type crawl struct {
	opts      Options
	mu        sync.Mutex
	depths    map[string]int
	pages     map[string]*Page
	queue     chan queueItem
	sem       chan struct{}
	pending   sync.WaitGroup
	drops     int
	cancelled int
	reasons   []string
	seen      map[string]bool
}

// Crawl visits every page the seeds reach, breadth first, up to MaxDepth. A page reachable
// by more than one route is visited once. Each page carries its own outcome: a failure is
// recorded on the page, a confirmed deletion is PageDeleted, and any enabled discovery step
// that did not finish marks the Result Incomplete so a caller never reads a gap as a
// deletion. A seed that fails to authenticate stops the crawl with an error.
func Crawl(ctx context.Context, opts Options) (*Result, error) {
	if opts.Clients == nil {
		return nil, errors.New("crawl requires a client set")
	}
	if len(opts.Seeds) == 0 {
		return nil, errors.New("crawl requires at least one seed")
	}
	if opts.MaxDepth < 0 {
		return nil, errors.New("crawl requires a non-negative max depth")
	}
	if opts.Concurrency < 1 {
		opts.Concurrency = 1
	}
	if opts.QueueSize < 1 {
		opts.QueueSize = 1
	}

	c := &crawl{
		opts:   opts,
		depths: map[string]int{},
		pages:  map[string]*Page{},
		queue:  make(chan queueItem, opts.QueueSize),
		sem:    make(chan struct{}, opts.Concurrency),
		seen:   map[string]bool{},
	}

	seeds := make([]queueItem, 0, len(opts.Seeds))
	c.mu.Lock()
	for _, seed := range opts.Seeds {
		key := seed.Key()
		if _, known := c.depths[key]; known {
			continue
		}
		c.depths[key] = 0
		c.pending.Add(1)
		seeds = append(seeds, queueItem{host: seed.Host, pageID: seed.ID, depth: 0})
	}
	c.mu.Unlock()

	var workers sync.WaitGroup
	for range opts.Concurrency {
		workers.Add(1)
		go func() {
			defer workers.Done()
			c.worker(ctx)
		}()
	}

	for _, seed := range seeds {
		c.queue <- seed
	}

	c.pending.Wait()
	close(c.queue)
	workers.Wait()

	if c.cancelled > 0 {
		c.incomplete("the crawl stopped before every discovered page was visited")
	}
	if c.drops > 0 {
		c.incomplete(fmt.Sprintf("crawl queue saturated: dropped %d discovered page(s)", c.drops))
	}

	res := &Result{
		Pages:             c.pages,
		Incomplete:        len(c.reasons) > 0,
		IncompleteReasons: append([]string{}, c.reasons...),
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if c.drops > 0 {
		return res, fmt.Errorf("crawl queue saturated: dropped %d discovered page(s)", c.drops)
	}
	for _, seed := range opts.Seeds {
		if page := res.Pages[seed.Key()]; page != nil && page.Err != nil && IsAuthFailure(page.Err) {
			return res, page.Err
		}
	}

	return res, nil
}

func (c *crawl) worker(ctx context.Context) {
	for item := range c.queue {
		if ctx.Err() != nil {
			c.mu.Lock()
			c.cancelled++
			c.mu.Unlock()
			c.pending.Done()
			continue
		}
		if item.depth > c.opts.MaxDepth {
			c.pending.Done()
			continue
		}

		select {
		case c.sem <- struct{}{}:
		case <-ctx.Done():
			c.mu.Lock()
			c.cancelled++
			c.mu.Unlock()
			c.pending.Done()
			continue
		}

		page := c.node(ctx, item.host, item.pageID, item.depth)

		key := PageKey(item.host, item.pageID)
		c.mu.Lock()
		depth := item.depth
		if seen, ok := c.depths[key]; ok && seen < depth {
			depth = seen
		}
		page.Depth = depth
		c.pages[key] = page
		c.mu.Unlock()

		if page.Status == PageFailed && depth < c.opts.MaxDepth {
			c.incomplete(failedPageReason(page))
		}

		<-c.sem

		if page.Status == PageFetched || page.Status == PageUnchanged {
			if depth < c.opts.MaxDepth {
				c.enqueue(depth+1, page.Links.All())
			}
		}

		c.mu.Lock()
		depth = page.Depth
		c.mu.Unlock()

		c.emit(page, depth)
		c.pending.Done()
	}
}

// enqueue adds the pages not yet seen. A full queue is counted and fails the run at the end,
// because a silently lost page looks like a deletion. A page reached again at a smaller depth
// has its links expanded at that depth.
func (c *crawl) enqueue(depth int, refs []PageRef) {
	type expansion struct {
		links []PageRef
		depth int
	}
	var expand []expansion
	var failed []*Page

	c.mu.Lock()
	for _, ref := range refs {
		key := ref.Key()
		if seen, ok := c.depths[key]; ok {
			if seen <= depth {
				continue
			}
			c.depths[key] = depth
			page := c.pages[key]
			if page == nil || depth >= c.opts.MaxDepth {
				continue
			}
			page.Depth = depth
			switch page.Status {
			case PageFetched, PageUnchanged:
				expand = append(expand, expansion{links: page.Links.All(), depth: depth})
			case PageFailed:
				failed = append(failed, page)
			}
			continue
		}
		c.depths[key] = depth
		c.pending.Add(1)
		select {
		case c.queue <- queueItem{host: ref.Host, pageID: ref.ID, depth: depth}:
		default:
			c.drops++
			c.pending.Done()
		}
	}
	c.mu.Unlock()

	for _, page := range failed {
		c.incomplete(failedPageReason(page))
	}
	for _, e := range expand {
		c.enqueue(e.depth+1, e.links)
	}
}

// incomplete records a discovery step that did not finish.
func (c *crawl) incomplete(reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.seen[reason] {
		return
	}
	c.seen[reason] = true
	c.reasons = append(c.reasons, reason)
}

func (c *crawl) emit(page *Page, depth int) {
	if c.opts.OnEvent == nil {
		return
	}
	message := ""
	if page.Err != nil {
		message = page.Err.Error()
	}
	c.opts.OnEvent(Event{
		Kind: "page", Host: page.Host, PageID: page.ID, Depth: depth,
		Title: page.Title, Status: page.Status, Message: message,
	})
	for _, warning := range page.Warnings {
		c.opts.OnEvent(Event{
			Kind: "warning", Host: page.Host, PageID: page.ID, Depth: depth,
			Title: page.Title, Status: page.Status, Message: warning,
		})
	}
}

func (c *crawl) node(ctx context.Context, host string, pageID int64, depth int) *Page {
	page := &Page{ID: pageID, Host: host, Depth: depth, CrawledAt: time.Now()}

	client := c.opts.Clients.ForHost(host)
	if client == nil {
		page.Status = PageFailed
		page.Err = fmt.Errorf("no client for host %q", host)
		c.failedPage(page)

		return page
	}

	if previous, ok := c.opts.Previous[PageKey(host, pageID)]; ok && c.opts.Previous != nil {
		c.incremental(ctx, client, page, previous)

		return page
	}

	c.fetch(ctx, client, page)

	return page
}

// incremental reuses a page the server reports unchanged; anything else is fetched in full.
func (c *crawl) incremental(ctx context.Context, client *Client, page *Page, previous Previous) {
	state, err := client.GetPageState(ctx, page.ID, c.opts.Attachments)
	if err != nil {
		if IsNotFound(err) {
			c.markDeleted(page, "")

			return
		}
		c.fetch(ctx, client, page)

		return
	}
	if strings.EqualFold(strings.TrimSpace(state.Status), "trashed") {
		c.markDeleted(page, state.Title)

		return
	}
	if state == nil || strings.TrimSpace(state.Title) == "" || pageDirty(previous, state, c.opts.Attachments, c.opts.Clients.AllowedHosts()) {
		c.fetch(ctx, client, page)

		return
	}

	page.Status = PageUnchanged
	page.Title = state.Title
	page.Version = state.Version
	spaceKey, warning := spaceKeyFor(ctx, client, state.SpaceID, c.opts.SpaceKey)
	page.SpaceKey = spaceKey
	if warning != "" {
		page.Warnings = append(page.Warnings, warning)
	}
	page.SourceURL = pageURL(client, page.ID)
	page.CanonicalURL = page.SourceURL
	page.AttachmentSignature = state.AttachmentSignature
	page.Links.Content = previous.ContentLinks
	page.MacroCQLs = previous.MacroCQLs
	page.ChildrenMacro = previous.ChildrenMacro

	// Comments, macro results and children change without a version bump, so they are still
	// read on an unchanged page.
	c.collectComments(ctx, client, page)
	c.collectMacroLinks(ctx, client, page, previous.MacroCQLs)
	c.collectChildren(ctx, client, page, previous.ChildrenMacro)
}

// pageDirty reports whether an unchanged-looking page still needs a full fetch.
func pageDirty(previous Previous, state *PageStateData, attachments bool, hosts []string) bool {
	if previous.Version != state.Version || previous.Title != state.Title {
		return true
	}
	if !sameHosts(previous.LinkHosts, hosts) {
		return true
	}
	if !attachments {
		return false
	}

	return strings.TrimSpace(previous.AttachmentSignature) == "" ||
		previous.AttachmentSignature != state.AttachmentSignature
}

func sameHosts(a, b []string) bool {
	as := slices.Clone(a)
	bs := slices.Clone(b)
	slices.Sort(as)
	slices.Sort(bs)

	return slices.Equal(as, bs)
}

// fetch reads a page in full: body, metadata, comments, attachments, macros and children.
func (c *crawl) fetch(ctx context.Context, client *Client, page *Page) {
	fetched, err := client.GetPageByID(ctx, page.ID, c.opts.SpaceKey)
	if err != nil {
		if IsNotFound(err) {
			c.markDeleted(page, "")

			return
		}
		page.Status = PageFailed
		page.Err = &pageError{
			message: "fetch failed: " + DescribeAuthFailure(client.Mode(), fmt.Sprintf("page %d", page.ID), err),
			cause:   err,
		}
		c.failedPage(page)

		return
	}
	if strings.EqualFold(strings.TrimSpace(fetched.Status), "trashed") {
		c.markDeleted(page, fetched.Title)

		return
	}

	page.Status = PageFetched
	page.Title = fetched.Title
	page.SourceURL = fetched.Links.Webui
	page.CanonicalURL = fetched.Links.Webui
	page.Version = fetched.Version.Number
	spaceKey, warning := spaceKeyFor(ctx, client, fetched.SpaceID, fetched.Space.Key)
	page.SpaceKey = spaceKey
	if warning != "" {
		page.Warnings = append(page.Warnings, warning)
	}
	page.CreatedAt = fetched.CreatedAt
	page.LastModifiedAt = fetched.Version.CreatedAt
	page.AuthorID = fetched.AuthorID
	page.VersionAuthorID = fetched.Version.AuthorID
	page.Body = fetched.Body.ADF.Value
	if page.AuthorID != "" {
		page.AuthorName = client.GetUserDisplayName(ctx, page.AuthorID)
	}
	if page.VersionAuthorID != "" {
		page.VersionAuthorName = client.GetUserDisplayName(ctx, page.VersionAuthorID)
	}
	if fetched.ParentID != "" {
		if parentID, err := strconv.ParseInt(fetched.ParentID, 10, 64); err == nil {
			page.ParentID = &parentID
		}
	}

	content, _ := ExtractPageIDsFromADFWithStats(page.Body, page.Host, c.opts.Clients.AllowedHosts())
	page.Links.Content = content
	page.LinkHosts = slices.Clone(c.opts.Clients.AllowedHosts())
	page.MacroCQLs = ExtractContentByLabelCQLs(page.Body)
	page.ChildrenMacro = HasChildrenMacro(page.Body)

	c.collectComments(ctx, client, page)
	c.collectAttachments(ctx, client, page)
	c.collectMacroLinks(ctx, client, page, page.MacroCQLs)
	c.collectChildren(ctx, client, page, page.ChildrenMacro)
}

func (c *crawl) markDeleted(page *Page, title string) {
	page.Status = PageDeleted
	page.Title = title
}

// failedPage records a failed page. Below the depth limit its links were never followed, so
// the crawl does not know whether pages behind it exist.
func (c *crawl) failedPage(page *Page) {
	if page.Depth < c.opts.MaxDepth {
		c.incomplete(failedPageReason(page))
	}
}

func failedPageReason(page *Page) string {
	return fmt.Sprintf("page %d of %s could not be fetched, so its links were not followed", page.ID, page.Host)
}

// collectComments reads the footer comments and extracts the links in them.
func (c *crawl) collectComments(ctx context.Context, client *Client, page *Page) {
	comments, err := client.GetPageComments(ctx, page.ID)
	if err != nil {
		page.Warnings = append(page.Warnings, fmt.Sprintf("comments fetch failed: %v", err))
		page.DiscoveryErrors = append(page.DiscoveryErrors, err)
		c.incomplete(fmt.Sprintf("comments of page %d of %s could not be read, so links in them were not followed", page.ID, page.Host))

		return
	}
	page.Comments = comments
	page.CommentCount = len(comments)

	allowed := c.opts.Clients.AllowedHosts()
	var links []PageRef
	for _, comment := range comments {
		refs, _ := ExtractPageIDsFromADFWithStats(comment.Body, page.Host, allowed)
		links = append(links, refs...)
	}
	page.Links.Comments = DedupPageRefs(links)
}

// collectAttachments reads attachment metadata. A failure does not affect discovery.
func (c *crawl) collectAttachments(ctx context.Context, client *Client, page *Page) {
	if !c.opts.Attachments {
		return
	}
	attachments, err := client.GetPageAttachments(ctx, page.ID)
	if err != nil {
		page.Warnings = append(page.Warnings, fmt.Sprintf("attachments fetch failed: %v", err))
		page.DiscoveryErrors = append(page.DiscoveryErrors, err)

		return
	}
	page.Attachments = attachments
	page.AttachmentSignature = ComputeAttachmentSignature(attachments)
}

// collectMacroLinks runs the contentbylabel queries; a failed query hides its pages.
func (c *crawl) collectMacroLinks(ctx context.Context, client *Client, page *Page, cqls []string) {
	if len(cqls) == 0 {
		return
	}
	var refs []PageRef
	for _, cql := range cqls {
		ids, err := client.SearchPagesByCQL(ctx, cql)
		if err != nil {
			page.Warnings = append(page.Warnings, fmt.Sprintf("contentbylabel query failed: %v", err))
			page.DiscoveryErrors = append(page.DiscoveryErrors, err)
			c.incomplete(fmt.Sprintf("a contentbylabel query on page %d of %s failed, so its pages were not followed", page.ID, page.Host))
			continue
		}
		refs = append(refs, refsForHost(page.Host, ids)...)
	}
	page.Links.Macro = DedupPageRefs(refs)
}

// collectChildren lists the child pages; a failed listing hides them.
func (c *crawl) collectChildren(ctx context.Context, client *Client, page *Page, childrenMacro bool) {
	if !childrenMacro && !c.opts.FollowChildren {
		return
	}
	ids, err := client.GetPageChildIDs(ctx, page.ID)
	if err != nil {
		page.Warnings = append(page.Warnings, fmt.Sprintf("child page fetch failed: %v", err))
		page.DiscoveryErrors = append(page.DiscoveryErrors, err)
		c.incomplete(fmt.Sprintf("the children of page %d of %s could not be listed", page.ID, page.Host))

		return
	}
	page.Links.Children = refsForHost(page.Host, ids)
}

func refsForHost(host string, ids []int64) []PageRef {
	refs := make([]PageRef, 0, len(ids))
	for _, id := range ids {
		if id > 0 {
			refs = append(refs, PageRef{Host: host, ID: id})
		}
	}

	return refs
}

// spaceKeyFor resolves the key of the page's own space from its numeric space id, falling
// back to the given key when the page names no space or the lookup fails.
func spaceKeyFor(ctx context.Context, client *Client, spaceID string, fallback string) (string, string) {
	if strings.TrimSpace(spaceID) == "" {
		return fallback, ""
	}
	key, err := client.GetSpaceKey(ctx, spaceID)
	if err != nil {
		return fallback, fmt.Sprintf("space key lookup failed: %v", err)
	}

	return key, ""
}

func pageURL(client *Client, pageID int64) string {
	return fmt.Sprintf("%s/wiki/pages/viewpage.action?pageId=%d", client.SiteURL(), pageID)
}

// pageError carries a page's failure message while keeping the cause reachable, so a caller
// can tell a rejected credential from any other failure.
type pageError struct {
	message string
	cause   error
}

func (e *pageError) Error() string { return e.message }
func (e *pageError) Unwrap() error { return e.cause }
