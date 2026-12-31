package indexer

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/gkoos/eris/connectors/local"
)

const MetadataFileName = "metadata.json"

type metadataFile struct {
	Pages map[string]pageRecord `json:"pages"`
	// Root fields describe the crawl that produced the pages. They are stored with
	// the index so stats can report how stale it is.
	SeedPageIDs                    []string `json:"seed_page_ids"`
	CrawlStartedAt                 string   `json:"crawl_started_at"`
	LastCompletedCrawlCompletedAt  string   `json:"last_completed_crawl_completed_at"`
	LastCompletedCrawlMode         string   `json:"last_completed_crawl_mode"`
	LastSuccessfulCrawlCompletedAt string   `json:"last_successful_crawl_completed_at"`
}

// pageRecord is one entry of metadata.json. Only the fields the indexer stores are
// decoded; the crawler writes more, and unknown keys are ignored on purpose so a
// newer crawler keeps working with an older indexer.
type pageRecord struct {
	ID        string `json:"id"`
	Host      string `json:"host"`
	LocalPath string `json:"local_path"`
	Title     string `json:"title"`
	SpaceKey  string `json:"space_key"`
	Version   int    `json:"version"`
	// Depth is a pointer so a manifest that omits it stays distinguishable from one that
	// reports a depth of zero: the stored attribute is absent only when the manifest is.
	Depth              *int     `json:"depth"`
	CrawledAt          string   `json:"crawled_at"`
	CreatedAt          string   `json:"created_at"`
	LastModifiedAt     string   `json:"last_modified_at"`
	SourceURL          string   `json:"source_url"`
	CanonicalURL       string   `json:"canonical_url"`
	ConfluenceParentID pageID   `json:"confluence_parent_id"`
	CreatedByName      string   `json:"created_by_name"`
	LastModifiedByName string   `json:"last_modified_by_name"`
	OutgoingLinks      []string `json:"outgoing_links"`
	IncomingLinks      []string `json:"incoming_links"`
	Attachments        []string `json:"attachments"`
	CommentCount       int      `json:"comment_count"`
	FetchError         string   `json:"fetch_error"`
}

type PreflightSummary struct {
	FolderPath      string `json:"folderPath"`
	MetadataPath    string `json:"metadataPath"`
	PageCount       int    `json:"pageCount"`
	MarkdownChecked int    `json:"markdownChecked"`
	// SkippedFiles is set for a files source: links and oversized files left out.
	SkippedFiles int `json:"skippedFiles,omitempty"`
}

func Preflight(folder string) (*PreflightSummary, error) {
	folder = strings.TrimSpace(folder)
	if folder == "" {
		folder = "."
	}

	absFolder, err := filepath.Abs(folder)
	if err != nil {
		return nil, fmt.Errorf("resolve input folder %q: %w", folder, err)
	}

	folderInfo, err := os.Stat(absFolder)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("input folder does not exist: %s", absFolder)
		}
		return nil, fmt.Errorf("stat input folder %s: %w", absFolder, err)
	}
	if !folderInfo.IsDir() {
		return nil, fmt.Errorf("input path is not a directory: %s", absFolder)
	}

	metaPath := filepath.Join(absFolder, MetadataFileName)
	_, meta, err := loadMetadata(absFolder)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("missing required file %s", metaPath)
		}
		return nil, err
	}

	root, err := local.Open(absFolder)
	if err != nil {
		return nil, fmt.Errorf("open input folder %s: %w", absFolder, err)
	}
	defer func() { _ = root.Close() }()

	checked := 0
	for pageID, page := range meta.Pages {
		localPath := strings.TrimSpace(page.LocalPath)
		if localPath == "" {
			return nil, fmt.Errorf("metadata.pages[%s].local_path is empty", pageID)
		}

		mdPath := filepath.Join(absFolder, filepath.FromSlash(localPath))
		handle, _, err := root.Open(filepath.ToSlash(localPath), 0)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, fmt.Errorf("markdown file referenced by metadata.pages[%s].local_path not found: %s", pageID, mdPath)
		case errors.Is(err, local.ErrNotRegular):
			return nil, fmt.Errorf("metadata.pages[%s].local_path points to a directory or other file that is not a regular file, expected markdown file: %s", pageID, mdPath)
		case errors.Is(err, local.ErrBadKey):
			return nil, fmt.Errorf("metadata.pages[%s].local_path is not a path inside the folder: %s", pageID, localPath)
		case err != nil && !isolatedPageFailure(err):
			return nil, fmt.Errorf("open markdown file %s: %w", mdPath, err)
		case err != nil:
			// A page that cannot be opened now is that page's failure: the run keeps what
			// the index holds for it and refreshes the others.
			continue
		}
		_ = handle.Close()
		checked++
	}

	return &PreflightSummary{
		FolderPath:      absFolder,
		MetadataPath:    metaPath,
		PageCount:       len(meta.Pages),
		MarkdownChecked: checked,
	}, nil
}
