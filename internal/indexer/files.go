package indexer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gkoos/eris/connectors/acquire"
	"github.com/gkoos/eris/connectors/local"
	"github.com/gkoos/eris/internal/extract"
)

// maxFileSize is the largest text file a files source indexes. A text file this size is almost
// always a log or a data dump, which would flood the index with chunks nobody searches for.
// Document formats read through an extractor have their own limit.
const maxFileSize = 8 << 20

// indexableExtensions are the text file types a files source reads, compared in lower case.
// Document formats join them through the extract registry. Everything else, including
// binaries, databases and configuration, is left alone.
var indexableExtensions = map[string]bool{".md": true, ".markdown": true, ".txt": true}

// extensionOf returns the lower-case extension of a file name, with its dot.
func extensionOf(name string) string {
	return strings.ToLower(filepath.Ext(name))
}

// skipCounts counts the files a scan or a load left out, by the reason.
type skipCounts map[extract.Reason]int

func (s skipCounts) add(reason extract.Reason) { s[reason]++ }

func (s skipCounts) total() int {
	total := 0
	for _, count := range s {
		total += count
	}

	return total
}

// byName returns the counts keyed by the reason text, or nil when nothing was skipped.
func (s skipCounts) byName() map[string]int {
	if len(s) == 0 {
		return nil
	}
	named := make(map[string]int, len(s))
	for reason, count := range s {
		named[string(reason)] = count
	}

	return named
}

// sourceFile is one file a source will index.
type sourceFile struct {
	// RelPath is the path below the source folder, with forward slashes.
	RelPath string
	ModTime time.Time
	// BlobSHA is the blob id a repository source listed the file at. It is empty for a local
	// file, whose identity is its path and modification time.
	BlobSHA string
}

// itemHandle is one open item: its content readable at any offset, closed when the caller is
// done with it.
type itemHandle interface {
	io.ReaderAt
	Close() error
}

// itemReader opens the items of a source. A files source reads them through a root it cannot
// leave; a repository source reads blobs through its API. Either way a failure to open one
// item concerns that item alone, while a *acquire.SourceError concerns the whole source.
type itemReader interface {
	Open(key string, maxSize int64) (itemHandle, int64, error)
}

// localItems opens the files of a files source through its rooted reader.
type localItems struct {
	root *local.Root
}

func (l localItems) Open(key string, maxSize int64) (itemHandle, int64, error) {
	handle, size, err := l.root.Open(key, maxSize)
	if err != nil {
		return nil, 0, err
	}

	return handle, size, nil
}

// readItem reads a whole text item through a source's reader, capped at maxSize. An item
// that grew past the limit after it was listed is refused by size, as one listed over it
// would be.
func readItem(items itemReader, key string, maxSize int64) ([]byte, error) {
	handle, size, err := items.Open(key, maxSize)
	if err != nil {
		return nil, err
	}
	defer func() { _ = handle.Close() }()

	reader := io.Reader(io.NewSectionReader(handle, 0, size))
	if maxSize > 0 {
		reader = io.LimitReader(reader, maxSize+1)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, &acquire.ItemError{Key: key, Err: err}
	}
	if maxSize > 0 && int64(len(data)) > maxSize {
		return nil, &acquire.ItemError{Key: key, Err: acquire.ErrTooLarge}
	}

	return data, nil
}

// scanFiles lists the files a files source can read below a folder in path order, and counts
// the ones it left out for a reason worth reporting: a link, a file over its size limit.
//
// Hidden files and folders are skipped, and so are the lock files office programs leave
// next to an open document. Symbolic links are never followed or listed, so a link inside
// the folder cannot lead the walk outside it.
//
// A path that disappears while the walk reaches it is tolerated and returned as a gap, so
// the caller can tell a complete listing from one that lacks part of the tree. Any other
// failure, such as an unreadable subfolder, stops the scan: a listing that silently lacks
// part of the tree would make the index treat the missing documents as deleted and remove
// them.
func scanFiles(root string, exclude []string) ([]sourceFile, skipCounts, []string, error) {
	listing, err := local.Scan(context.Background(), root, local.Options{Match: matchSourceFile, Exclude: exclude})
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil, fmt.Errorf("source folder does not exist: %s", root)
		}
		return nil, nil, nil, fmt.Errorf("scan source folder %s: %w", root, err)
	}

	skips := skipCounts{}
	for reason, count := range listing.Skipped {
		skips[skipReasonOf(reason)] += count
	}

	files := make([]sourceFile, 0, len(listing.Items))
	for _, item := range listing.Items {
		files = append(files, sourceFile{RelPath: item.Key, ModTime: item.ModTime})
	}

	return files, skips, listing.Gaps, nil
}

// matchSourceFile says whether a file name is something a files source reads, and the
// largest size it may have.
func matchSourceFile(name string) (int64, bool) {
	ext := extensionOf(name)
	extractor, extracted := extract.Lookup(ext)
	switch {
	case extracted && strings.HasPrefix(name, "~$"):
		return 0, false
	case extracted:
		return extractor.MaxSize(), true
	case indexableExtensions[ext]:
		return maxFileSize, true
	default:
		return 0, false
	}
}

// skipReasonOf maps what the connector left out onto the reasons a run reports. A name that
// is not valid UTF-8 cannot be stored as a document identity, so it counts as a file that
// is not indexable text.
func skipReasonOf(reason acquire.SkipReason) extract.Reason {
	switch reason {
	case acquire.SkipLink:
		return extract.ReasonLink
	case acquire.SkipTooLarge:
		return extract.ReasonTooLarge
	default:
		return extract.ReasonNotText
	}
}

// PreflightSource checks a source with the preflight that fits its type. The paths in exclude
// are never read as documents. A github or confluence source has no local root to check: its
// configuration is validated with the source, and its origin is read when the source is loaded.
func PreflightSource(source Source, exclude []string) (*PreflightSummary, error) {
	switch source.Type {
	case TypeFile:
		return PreflightFile(source.Folder, exclude...)
	case TypeFolder:
		return PreflightFiles(source.Folder, exclude...)
	case TypeGitHub, TypeConfluence, TypeJira:
		return &PreflightSummary{}, nil
	}

	return Preflight(source.Folder)
}

// PreflightFile checks a single-file source. A file that is absent or is not a regular file
// is refused, so the source never reads as emptied: a file the user named is not a folder
// whose listing can confirm its absence, and what the index holds for it stays.
func PreflightFile(file string, exclude ...string) (*PreflightSummary, error) {
	absFile, err := filepath.Abs(strings.TrimSpace(file))
	if err != nil {
		return nil, fmt.Errorf("resolve source file %q: %w", file, err)
	}

	_, files, skips, err := singleFile(absFile, exclude)
	if err != nil {
		return nil, err
	}

	return &PreflightSummary{FolderPath: absFile, PageCount: len(files), MarkdownChecked: len(files), SkippedFiles: skips.total()}, nil
}

// singleFile lists the one file of a single-file source, with the folder that holds it, which
// is the root its read is confined to. A file over its size limit is counted and left out. A
// file that exists but cannot be opened now (a permission or I/O error) is still listed, so
// the read reports it as unreadable and the index keeps its earlier version.
func singleFile(absFile string, exclude []string) (string, []sourceFile, skipCounts, error) {
	dir, name := filepath.Split(absFile)
	dir = filepath.Clean(dir)

	info, statErr := os.Stat(absFile)
	if statErr == nil && info.IsDir() {
		return "", nil, nil, fmt.Errorf("source path is not a regular file: %s", absFile)
	}

	maxSize, ok := matchSourceFile(name)
	if !ok {
		return "", nil, nil, fmt.Errorf("source file %s is not a type that can be indexed", absFile)
	}

	if statErr == nil {
		for _, owned := range exclude {
			if ownedInfo, err := os.Stat(owned); err == nil && os.SameFile(info, ownedInfo) {
				return "", nil, nil, fmt.Errorf("source file %s is the index's own file", absFile)
			}
		}
	}

	root, err := local.Open(dir)
	if err != nil {
		return "", nil, nil, fmt.Errorf("open the folder of source file %s: %w", absFile, err)
	}
	defer func() { _ = root.Close() }()

	handle, _, err := root.Open(name, maxSize)
	skips := skipCounts{}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", nil, nil, fmt.Errorf("source file does not exist: %s", absFile)
	case errors.Is(err, local.ErrNotRegular):
		return "", nil, nil, fmt.Errorf("source path is not a regular file: %s", absFile)
	case errors.Is(err, local.ErrBadKey):
		return "", nil, nil, fmt.Errorf("source path is not a file: %s", absFile)
	case errors.Is(err, local.ErrTooLarge):
		skips.add(extract.ReasonTooLarge)
		return dir, nil, skips, nil
	case err != nil && !isolatedPageFailure(err):
		return "", nil, nil, fmt.Errorf("open source file %s: %w", absFile, err)
	case err != nil:
		return dir, []sourceFile{{RelPath: name}}, skips, nil
	}
	defer func() { _ = handle.Close() }()

	stat, err := handle.Stat()
	if err != nil {
		return dir, []sourceFile{{RelPath: name}}, skips, nil
	}

	return dir, []sourceFile{{RelPath: name, ModTime: stat.ModTime()}}, skips, nil
}

// PreflightFiles checks a files source folder and counts what it holds, leaving out the
// paths in exclude.
func PreflightFiles(folder string, exclude ...string) (*PreflightSummary, error) {
	absFolder, err := filepath.Abs(strings.TrimSpace(folder))
	if err != nil {
		return nil, fmt.Errorf("resolve source folder %q: %w", folder, err)
	}

	files, skips, _, err := scanFiles(absFolder, exclude)
	if err != nil {
		return nil, err
	}

	// A folder that was read and holds nothing indexable is a valid source: indexing it
	// clears what the source held, which is what emptying a folder means. A folder that
	// cannot be read at all fails the scan above instead.
	return &PreflightSummary{FolderPath: absFolder, PageCount: len(files), MarkdownChecked: len(files), SkippedFiles: skips.total()}, nil
}

// loadFiles reads a files source: one document per file, identified by its path below the
// folder. Markdown and text files are read as text; other types go through the extractor
// registered for their extension. A file that is not text, is empty, is over its size limit
// or cannot be extracted is left out and counted with its reason.
//
// A file that cannot be read at all, whether the read failed or the file vanished between
// the scan and the open, is a failure of that item only. Its earlier version stays in the
// index (it is listed in Retained), the other files refresh, and the next run reads it
// again. Dropping it from the corpus instead would make the index delete its document over
// a permission error, an unplugged drive or an editor's save-by-rename.
//
// A corpus is empty without being an error when the folder was read and lists nothing: the
// source then ends up empty. When part of the tree vanished during the walk, the corpus
// lists those gaps so the caller keeps what the index holds below them.
//
// Files are opened through a local.Root on the source folder, which refuses any path that
// resolves outside it, symbolic links included. The scan already skips links, so this
// only matters if one is swapped in afterwards, and it keeps the containment from
// depending on that earlier check.
func loadFiles(ctx context.Context, source Source, chunkSize int, overlap int, opts LoadOptions) (Corpus, error) {
	chunkSize, overlap = normalizeChunking(chunkSize, overlap)

	rootDir := source.Folder
	var files []sourceFile
	var skips skipCounts
	var gaps []string
	var err error
	if source.Type == TypeFile {
		rootDir, files, skips, err = singleFile(source.Folder, opts.Exclude)
	} else {
		files, skips, gaps, err = scanFiles(source.Folder, opts.Exclude)
	}
	if err != nil {
		return Corpus{}, err
	}

	root, err := local.Open(rootDir)
	if err != nil {
		return Corpus{}, fmt.Errorf("open source folder %s: %w", rootDir, err)
	}
	defer func() { _ = root.Close() }()
	items := localItems{root: root}

	docs := make([]DocumentInput, 0, len(files))
	var partial []PartialDocument
	var retained []string
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return Corpus{}, err
		}

		if extractor, extracted := extract.Lookup(extensionOf(file.RelPath)); extracted {
			doc, outcome, err := loadExtracted(ctx, items, source, file, extractor, chunkSize, overlap, opts)
			switch {
			case err != nil:
				return Corpus{}, err
			case outcome.reason != "":
				skips.add(outcome.reason)
				if isItemFailure(outcome.reason) {
					retained = append(retained, source.ID+"/"+file.RelPath)
				}
				continue
			}
			if outcome.partial != nil {
				partial = append(partial, *outcome.partial)
				doc.Partial = true
			}
			docs = append(docs, doc)
			continue
		}

		content, err := readItem(items, file.RelPath, maxFileSize)
		switch {
		case errors.Is(err, acquire.ErrTooLarge):
			skips.add(extract.ReasonTooLarge)
			continue
		case errors.Is(err, local.ErrNotRegular):
			skips.add(extract.ReasonNotText)
			continue
		case acquire.IsSourceError(err):
			return Corpus{}, err
		case ctx.Err() != nil:
			return Corpus{}, ctx.Err()
		case err != nil:
			skips.add(extract.ReasonUnreadable)
			retained = append(retained, source.ID+"/"+file.RelPath)
			continue
		}

		doc, reason := textDocument(source, file, content, chunkSize, overlap)
		if reason != "" {
			skips.add(reason)
			continue
		}
		docs = append(docs, doc)
	}

	// Files that were found but all left out on purpose, whether by the scan (over the size
	// limit) or by the read (empty, not text), look more like a folder that broke than one
	// that was emptied, so the run fails instead of clearing the source. A folder that
	// lists and skips nothing was read and is empty, which is a valid corpus.
	// The scan's own skips count, but links do not: a link is never a document, so a folder
	// whose last regular file was removed is empty, not broken.
	if len(files)+skips.total()-skips[extract.ReasonLink] > 0 && len(docs) == 0 && len(retained) == 0 {
		return Corpus{}, fmt.Errorf("no indexable files in source folder %s (%d files were empty, not text, unreadable as documents, or over the size limit)", source.Folder, skips.total())
	}

	return Corpus{
		Documents:   docs,
		Crawl:       CrawlInfo{PageCount: len(docs)},
		Skipped:     skips.total(),
		SkipReasons: skips.byName(),
		Partial:     partial,
		Retained:    retained,
		Gaps:        gaps,
	}, nil
}

// textDocument builds the document of one text file. It returns the reason the file is left
// out when its content is not usable text, and an empty reason when it was indexed.
func textDocument(source Source, file sourceFile, content []byte, chunkSize int, overlap int) (DocumentInput, extract.Reason) {
	if !isText(content) {
		return DocumentInput{}, extract.ReasonNotText
	}

	raw := strings.TrimPrefix(string(content), "\ufeff")
	isMarkdown := strings.ToLower(filepath.Ext(file.RelPath)) != ".txt"

	body := raw
	if isMarkdown {
		body = stripFrontMatter(raw)
	}
	clean := normalizeContent(body)
	if strings.TrimSpace(clean) == "" {
		return DocumentInput{}, extract.ReasonNoText
	}

	// Plain text has no headings: a '#' line in it is text, not a section.
	sections := []contentSection{{Text: strings.TrimSpace(clean)}}
	title := strings.TrimSuffix(path.Base(file.RelPath), path.Ext(file.RelPath))
	if isMarkdown {
		sections = splitSections(clean)
		if heading := firstHeading(clean); heading != "" {
			title = heading
		}
	}

	docID := source.ID + "/" + file.RelPath
	sections = storedSections(sections)
	chunks := chunkInputs(docID, chunkSections(sections, chunkSize, overlap))

	return DocumentInput{
		ID:          docID,
		ExternalID:  file.RelPath,
		SourceID:    source.ID,
		SourceType:  source.Type,
		Title:       title,
		LocalPath:   file.RelPath,
		ModifiedAt:  modifiedAtOf(file),
		ContentHash: ContentHash(clean),
		Revision:    fileRevision(file),
		Chunks:      chunks,
		Content:     clean,
		Sections:    sectionInputs(sections),
	}, ""
}

// modifiedAtOf is when a file was last changed, as a revision time. A repository blob carries
// none, so its documents leave the field empty rather than claim an epoch.
func modifiedAtOf(file sourceFile) string {
	if file.ModTime.IsZero() {
		return ""
	}

	return file.ModTime.UTC().Format(time.RFC3339)
}

// fileRevision is the source-native revision of one file: the repository blob id when the
// source listed one, otherwise the modification time. It is the single place the shared
// file constructors take the revision from, so a github blob stays its own identity.
func fileRevision(file sourceFile) string {
	if blob := strings.TrimSpace(file.BlobSHA); blob != "" {
		return blob
	}

	return modifiedAtOf(file)
}

// isItemFailure tells a file the extractor could not read as a whole item from one that is
// left out on purpose. A failed item says nothing about whether the document is still
// wanted, so its earlier version is kept; an excluded one is gone from the index.
func isItemFailure(reason extract.Reason) bool {
	switch reason {
	case extract.ReasonCorrupt, extract.ReasonEncrypted, extract.ReasonTimeout, extract.ReasonUnsupported, extract.ReasonUnreadable:
		return true
	default:
		return false
	}
}

// extractedOutcome says what became of an extractor-handled file that produced no document
// or a partly complete one.
type extractedOutcome struct {
	// reason is set when the file is left out.
	reason  extract.Reason
	partial *PartialDocument
}

// loadExtracted reads one document format through its extractor. A file the extractor cannot
// read, and one that cannot be opened or read at all, are properties of that file and are
// reported through the outcome; an error is returned when the run was cancelled or when the
// source itself failed.
func loadExtracted(ctx context.Context, items itemReader, source Source, file sourceFile, extractor extract.Extractor, chunkSize int, overlap int, opts LoadOptions) (DocumentInput, extractedOutcome, error) {
	docID := source.ID + "/" + file.RelPath
	modifiedAt := modifiedAtOf(file)

	// A file the store already holds at this modification time is not read again: for a
	// PDF that is the difference between an index run that costs nothing and one that
	// extracts every document every time.
	if opts.Unchanged != nil && modifiedAt != "" && opts.Unchanged(docID, modifiedAt) {
		return DocumentInput{
			ID: docID, ExternalID: file.RelPath, SourceID: source.ID, SourceType: source.Type,
			LocalPath: file.RelPath, ModifiedAt: modifiedAt, Revision: fileRevision(file), Unchanged: true,
		}, extractedOutcome{}, nil
	}

	handle, size, err := items.Open(file.RelPath, extractor.MaxSize())
	switch {
	case errors.Is(err, acquire.ErrTooLarge):
		return DocumentInput{}, extractedOutcome{reason: extract.ReasonTooLarge}, nil
	case errors.Is(err, local.ErrNotRegular):
		return DocumentInput{}, extractedOutcome{reason: extract.ReasonNotText}, nil
	case acquire.IsSourceError(err):
		return DocumentInput{}, extractedOutcome{}, err
	case ctx.Err() != nil:
		return DocumentInput{}, extractedOutcome{}, ctx.Err()
	case err != nil:
		return DocumentInput{}, extractedOutcome{reason: extract.ReasonUnreadable}, nil
	}
	defer func() { _ = handle.Close() }()

	// The section reader keeps an extractor inside the size that was checked, even if the
	// file grows while it is being read. The watch tells a file that cannot be read from one
	// that is bad: the first is retained as unreadable, the second as the extractor's reason.
	watch := &readWatch{r: io.NewSectionReader(handle, 0, size)}
	result, err := extract.Run(ctx, extractor, watch, size, opts.Timeout)
	if ctx.Err() != nil {
		return DocumentInput{}, extractedOutcome{}, ctx.Err()
	}
	if watch.failure() != nil {
		return DocumentInput{}, extractedOutcome{reason: extract.ReasonUnreadable}, nil
	}
	if err != nil {
		return DocumentInput{}, extractedOutcome{reason: extract.ReasonOf(err)}, nil
	}

	sections := make([]contentSection, 0, len(result.Sections))
	for _, section := range result.Sections {
		sections = append(sections, contentSection{Text: strings.TrimSpace(normalizeContent(section.Text)), Breadcrumb: section.Breadcrumb})
	}

	title := result.Title
	if title == "" {
		title = strings.TrimSuffix(path.Base(file.RelPath), path.Ext(file.RelPath))
	}

	// The hash keeps covering every extracted section, so dropping the empty ones for
	// storage does not change when a document counts as modified.
	stored := storedSections(sections)

	drafts := chunkSections(stored, chunkSize, overlap)
	chunks := chunkInputs(docID, drafts)

	outcome := extractedOutcome{}
	if result.Partial != nil {
		outcome.partial = &PartialDocument{
			Path: file.RelPath, Reason: string(result.Partial.Reason),
			Missing: result.Partial.Missing, Total: result.Partial.Total,
		}
	}

	return DocumentInput{
		ID:          docID,
		ExternalID:  file.RelPath,
		SourceID:    source.ID,
		SourceType:  source.Type,
		Title:       title,
		LocalPath:   file.RelPath,
		ModifiedAt:  modifiedAt,
		ContentHash: sectionsHash(sections),
		Revision:    fileRevision(file),
		Chunks:      chunks,
		Content:     joinSections(stored),
		Sections:    sectionInputs(stored),
	}, outcome, nil
}

// sectionsHash identifies a document by its sections and the path that leads to each one.
// The hash of the text alone would miss a structural change (a page inserted before the
// others, a renamed sheet, another heading level), and the store only rewrites chunks when
// the hash moves, so the stored breadcrumbs would go stale.
func sectionsHash(sections []contentSection) string {
	var builder strings.Builder
	for _, section := range sections {
		builder.WriteString(section.Breadcrumb)
		builder.WriteByte(0)
		builder.WriteString(section.Text)
		builder.WriteByte(0)
	}

	return ContentHash(builder.String())
}

// readWatch remembers the first error of a read that is not the end of the file.
type readWatch struct {
	r   io.ReaderAt
	mu  sync.Mutex
	err error
}

func (w *readWatch) ReadAt(p []byte, off int64) (int, error) {
	n, err := w.r.ReadAt(p, off)
	if err != nil && !errors.Is(err, io.EOF) {
		w.mu.Lock()
		if w.err == nil {
			w.err = err
		}
		w.mu.Unlock()
	}

	return n, err
}

func (w *readWatch) failure() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.err
}

// isText reports whether bytes look like text: valid UTF-8 with no NUL byte. A NUL near the
// start is the usual sign of a binary file that happens to carry a text extension.
func isText(content []byte) bool {
	head := content
	if len(head) > 8000 {
		head = head[:8000]
	}

	return !bytes.Contains(head, []byte{0}) && utf8.Valid(content)
}

// firstHeading returns the title of the first heading outside a fenced code block.
func firstHeading(content string) string {
	fence := &fenceTracker{}
	for line := range strings.SplitSeq(content, "\n") {
		if fence.observe(line) || fence.open() {
			continue
		}
		if _, title, ok := parseHeading(line); ok && title != "" {
			return title
		}
	}

	return ""
}
