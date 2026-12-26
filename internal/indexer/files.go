package indexer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gkoos/eris-connectors/acquire"
	"github.com/gkoos/eris-connectors/local"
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

// sourceFile is one file a files source will index.
type sourceFile struct {
	// RelPath is the path below the source folder, with forward slashes.
	RelPath string
	ModTime time.Time
}

// scanFiles lists the files a files source can read below a folder in path order, and counts
// the ones it left out for a reason worth reporting: a link, a file over its size limit.
//
// Hidden files and folders are skipped, and so are the lock files office programs leave
// next to an open document. Symbolic links are never followed or listed, so a link inside
// the folder cannot lead the walk outside it.
//
// An error is only tolerated for something that has disappeared since the walk reached it.
// Any other failure, such as an unreadable subfolder, stops the scan: a listing that
// silently lacks part of the tree would make the index treat the missing documents as
// deleted and remove them.
func scanFiles(root string, exclude []string) ([]sourceFile, skipCounts, error) {
	listing, err := local.Scan(context.Background(), root, local.Options{Match: matchSourceFile, Exclude: exclude})
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, fmt.Errorf("source folder does not exist: %s", root)
		}
		return nil, nil, fmt.Errorf("scan source folder %s: %w", root, err)
	}

	skips := skipCounts{}
	for reason, count := range listing.Skipped {
		skips[skipReasonOf(reason)] += count
	}

	files := make([]sourceFile, 0, len(listing.Items))
	for _, item := range listing.Items {
		files = append(files, sourceFile{RelPath: item.Key, ModTime: item.ModTime})
	}

	return files, skips, nil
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
// are never read as documents.
func PreflightSource(source Source, exclude []string) (*PreflightSummary, error) {
	if source.Type == TypeFolder {
		return PreflightFiles(source.Folder, exclude...)
	}

	return Preflight(source.Folder)
}

// PreflightFiles checks a files source folder and counts what it holds, leaving out the
// paths in exclude.
func PreflightFiles(folder string, exclude ...string) (*PreflightSummary, error) {
	absFolder, err := filepath.Abs(strings.TrimSpace(folder))
	if err != nil {
		return nil, fmt.Errorf("resolve source folder %q: %w", folder, err)
	}

	files, skips, err := scanFiles(absFolder, exclude)
	if err != nil {
		return nil, err
	}

	// An empty folder is far more likely a mistake than an intent to index nothing, and
	// indexing it would remove everything the source held before. A folder of crawler
	// output that lost its metadata.json looks like this too, so the message says so.
	if len(files) == 0 {
		return nil, fmt.Errorf("no Markdown, text or document files found in %s (a folder of crawler output needs a %s; the source type can be set with id:type=folder)", absFolder, MetadataFileName)
	}

	return &PreflightSummary{FolderPath: absFolder, PageCount: len(files), MarkdownChecked: len(files), SkippedFiles: skips.total()}, nil
}

// loadFiles reads a files source: one document per file, identified by its path below the
// folder. Markdown and text files are read as text; other types go through the extractor
// registered for their extension. A file that is not text, is empty, is over its size limit
// or cannot be extracted is left out and counted with its reason, and one that vanished
// between the scan and the read is simply gone.
//
// Every other read failure stops the run. Leaving the file out would drop its document from
// the corpus, and the index removes documents the corpus no longer holds, so a permission
// or I/O error would delete stored documents. A corpus with no documents at all is
// rejected for the same reason: a folder emptied or made unreadable since the preflight
// must not wipe what the source held.
//
// Files are opened through a local.Root on the source folder, which refuses any path that
// resolves outside it, symbolic links included. The scan already skips links, so this
// only matters if one is swapped in afterwards, and it keeps the containment from
// depending on that earlier check.
func loadFiles(ctx context.Context, source Source, chunkSize int, overlap int, opts LoadOptions) (Corpus, error) {
	chunkSize, overlap = normalizeChunking(chunkSize, overlap)

	files, skips, err := scanFiles(source.Folder, opts.Exclude)
	if err != nil {
		return Corpus{}, err
	}

	root, err := local.Open(source.Folder)
	if err != nil {
		return Corpus{}, fmt.Errorf("open source folder %s: %w", source.Folder, err)
	}
	defer func() { _ = root.Close() }()

	docs := make([]DocumentInput, 0, len(files))
	var partial []PartialDocument
	var retained []string
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return Corpus{}, err
		}

		if extractor, extracted := extract.Lookup(extensionOf(file.RelPath)); extracted {
			doc, outcome, err := loadExtracted(ctx, root, source, file, extractor, chunkSize, overlap, opts)
			switch {
			case err != nil:
				return Corpus{}, err
			case outcome.gone:
				continue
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

		content, err := root.ReadFile(file.RelPath, maxFileSize)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case errors.Is(err, local.ErrTooLarge):
			skips.add(extract.ReasonTooLarge)
			continue
		case errors.Is(err, local.ErrNotRegular):
			skips.add(extract.ReasonNotText)
			continue
		case err != nil:
			return Corpus{}, fmt.Errorf("read %s in source folder %s: %w", file.RelPath, source.Folder, err)
		}
		if !isText(content) {
			skips.add(extract.ReasonNotText)
			continue
		}

		raw := strings.TrimPrefix(string(content), "\ufeff")
		isMarkdown := strings.ToLower(filepath.Ext(file.RelPath)) != ".txt"

		body := raw
		if isMarkdown {
			body = stripFrontMatter(raw)
		}
		clean := normalizeContent(body)
		if strings.TrimSpace(clean) == "" {
			skips.add(extract.ReasonNoText)
			continue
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

		docs = append(docs, DocumentInput{
			ID:          docID,
			PageID:      file.RelPath,
			SourceID:    source.ID,
			SourceType:  TypeFolder,
			Title:       title,
			LocalPath:   file.RelPath,
			ModifiedAt:  file.ModTime.UTC().Format(time.RFC3339),
			ContentHash: ContentHash(clean),
			Chunks:      chunks,
			Content:     clean,
			Sections:    sectionInputs(sections),
		})
	}

	// A source whose every item failed in isolation still has something to report: the
	// caller keeps what the index holds for those items, so it is not an empty source.
	if len(docs) == 0 && len(retained) == 0 {
		return Corpus{}, fmt.Errorf("no indexable files in source folder %s (%d files were empty, not text, unreadable as documents, or over the size limit)", source.Folder, skips.total())
	}

	return Corpus{
		Documents:   docs,
		Crawl:       CrawlInfo{PageCount: len(docs)},
		Skipped:     skips.total(),
		SkipReasons: skips.byName(),
		Partial:     partial,
		Retained:    retained,
	}, nil
}

// isItemFailure tells a file the extractor could not read as a whole item from one that is
// left out on purpose. A failed item says nothing about whether the document is still
// wanted, so its earlier version is kept; an excluded one is gone from the index.
func isItemFailure(reason extract.Reason) bool {
	switch reason {
	case extract.ReasonCorrupt, extract.ReasonEncrypted, extract.ReasonTimeout, extract.ReasonUnsupported:
		return true
	default:
		return false
	}
}

// extractedOutcome says what became of an extractor-handled file that produced no document
// or a partly complete one.
type extractedOutcome struct {
	// gone is set when the file vanished between the scan and the read.
	gone bool
	// reason is set when the file is left out.
	reason  extract.Reason
	partial *PartialDocument
}

// loadExtracted reads one document format through its extractor. A file the extractor cannot
// read is a property of the file and is reported through the outcome; an error is returned
// only when the file itself cannot be opened or read, or the run was cancelled.
func loadExtracted(ctx context.Context, root *local.Root, source Source, file sourceFile, extractor extract.Extractor, chunkSize int, overlap int, opts LoadOptions) (DocumentInput, extractedOutcome, error) {
	docID := source.ID + "/" + file.RelPath
	modifiedAt := file.ModTime.UTC().Format(time.RFC3339)

	// A file the store already holds at this modification time is not read again: for a
	// PDF that is the difference between an index run that costs nothing and one that
	// extracts every document every time.
	if opts.Unchanged != nil && opts.Unchanged(docID, modifiedAt) {
		return DocumentInput{
			ID: docID, PageID: file.RelPath, SourceID: source.ID, SourceType: TypeFolder,
			LocalPath: file.RelPath, ModifiedAt: modifiedAt, Unchanged: true,
		}, extractedOutcome{}, nil
	}

	handle, size, err := root.Open(file.RelPath, extractor.MaxSize())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return DocumentInput{}, extractedOutcome{gone: true}, nil
	case errors.Is(err, local.ErrTooLarge):
		return DocumentInput{}, extractedOutcome{reason: extract.ReasonTooLarge}, nil
	case errors.Is(err, local.ErrNotRegular):
		return DocumentInput{}, extractedOutcome{reason: extract.ReasonNotText}, nil
	case err != nil:
		return DocumentInput{}, extractedOutcome{}, fmt.Errorf("read %s in source folder %s: %w", file.RelPath, source.Folder, err)
	}
	defer func() { _ = handle.Close() }()

	// The section reader keeps an extractor inside the size that was checked, even if the
	// file grows while it is being read. The watch tells a file that cannot be read from one
	// that is bad: only the second is skipped.
	watch := &readWatch{r: io.NewSectionReader(handle, 0, size)}
	result, err := extract.Run(ctx, extractor, watch, size, opts.Timeout)
	if ctx.Err() != nil {
		return DocumentInput{}, extractedOutcome{}, ctx.Err()
	}
	if readErr := watch.failure(); readErr != nil {
		return DocumentInput{}, extractedOutcome{}, fmt.Errorf("read %s in source folder %s: %w", file.RelPath, source.Folder, readErr)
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
		PageID:      file.RelPath,
		SourceID:    source.ID,
		SourceType:  TypeFolder,
		Title:       title,
		LocalPath:   file.RelPath,
		ModifiedAt:  modifiedAt,
		ContentHash: sectionsHash(sections),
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
