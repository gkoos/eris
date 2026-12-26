package github

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/gkoos/eris-connectors/acquire"
)

// TreeOptions tunes how a tree is listed.
type TreeOptions struct {
	// Match reports whether a file name is an item and the largest size it may have.
	Match func(name string) (maxSize int64, ok bool)
}

// maxTreeDepth bounds how far a truncated tree is descended.
const maxTreeDepth = 16

// treeEntry is one row of a tree response. Size is a pointer so a missing one is told apart
// from zero.
type treeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
	Size *int64 `json:"size"`
}

// treeResponse is the answer of the trees endpoint.
// treeResponse is the answer of the trees endpoint. Truncated is a pointer so a missing flag
// is told apart from false.
type treeResponse struct {
	SHA       string      `json:"sha"`
	Tree      []treeEntry `json:"tree"`
	Truncated *bool       `json:"truncated"`
}

// Tree lists the files of one commit in path order, each with its blob id, descending into
// subtrees when the recursive answer is truncated. Hidden paths are skipped; an answer it
// cannot read completely is an *acquire.SourceError.
func (c *Client) Tree(ctx context.Context, repo string, commit string, opts TreeOptions) (acquire.Listing, error) {
	target := ref(repo, commit)
	if err := checkRepo(repo); err != nil {
		return acquire.Listing{}, c.sourceFailure(target, err)
	}
	commit = strings.TrimSpace(commit)
	if commit == "" {
		return acquire.Listing{}, c.sourceFailure(target, errors.New("commit is empty"))
	}

	entries, err := c.treeEntries(ctx, repo, commit, "", 0)
	if err != nil {
		return acquire.Listing{}, err
	}

	listing := acquire.Listing{Skipped: map[acquire.SkipReason]int{}}
	for _, entry := range entries {
		if !includeItem(entry, opts, &listing) {
			continue
		}
		listing.Items = append(listing.Items, acquire.Item{Key: entry.Path, Size: *entry.Size, BlobSHA: entry.SHA})
	}
	sort.Slice(listing.Items, func(i, j int) bool { return listing.Items[i].Key < listing.Items[j].Key })

	return listing, nil
}

// treeEntries lists one tree, descending into its subtrees when the answer is truncated.
func (c *Client) treeEntries(ctx context.Context, repo string, sha string, prefix string, depth int) ([]treeEntry, error) {
	response, err := c.tree(ctx, repo, sha, true)
	if err != nil {
		return nil, err
	}
	if !*response.Truncated {
		return prefixed(response.Tree, prefix), nil
	}

	if depth >= maxTreeDepth {
		return nil, c.sourceFailure(ref(repo, sha), fmt.Errorf("the tree is nested deeper than %d levels", maxTreeDepth))
	}

	// A truncated answer cannot be trusted to name every entry, so the level is listed
	// without recursion and each subtree is then asked for on its own.
	level, err := c.tree(ctx, repo, sha, false)
	if err != nil {
		return nil, err
	}
	if *level.Truncated {
		return nil, c.sourceFailure(ref(repo, sha), errors.New("a single tree level was too large to list"))
	}

	entries := make([]treeEntry, 0, len(level.Tree))
	for _, entry := range level.Tree {
		if entry.Type != "tree" {
			entries = append(entries, withPrefix(prefix, entry))
			continue
		}
		// Nothing below a hidden folder is ever an item, so its subtree is not listed.
		path := prefix + entry.Path
		if isHiddenPath(path) {
			continue
		}
		children, err := c.treeEntries(ctx, repo, entry.SHA, path+"/", depth+1)
		if err != nil {
			return nil, err
		}
		entries = append(entries, children...)
	}

	return entries, nil
}

// tree asks for one tree, recursively when asked.
func (c *Client) tree(ctx context.Context, repo string, sha string, recursive bool) (treeResponse, error) {
	path := treePath(repo, sha)
	if recursive {
		path += "?recursive=1"
	}

	var response treeResponse
	if err := c.getJSON(ctx, path, sourceRequest, ref(repo, sha), &response); err != nil {
		return treeResponse{}, err
	}
	// A response with no tree, no completeness flag or a malformed row would read as a
	// complete listing, so it is refused.
	if strings.TrimSpace(response.SHA) == "" || response.Tree == nil {
		return treeResponse{}, c.sourceFailure(ref(repo, sha), errors.New("the tree response named no tree"))
	}
	if response.Truncated == nil {
		return treeResponse{}, c.sourceFailure(ref(repo, sha), errors.New("the tree response did not say whether it was complete"))
	}
	if err := checkTreeEntries(response.Tree); err != nil {
		return treeResponse{}, c.sourceFailure(ref(repo, sha), err)
	}

	return response, nil
}

// checkTreeEntries refuses a row without a known type, a path, an id or a mode: dropping it
// would make the rest of the tree look like the whole tree.
func checkTreeEntries(entries []treeEntry) error {
	for _, entry := range entries {
		switch {
		case entry.Type == "":
			return errors.New("a tree entry has no type")
		case entry.Type != "blob" && entry.Type != "tree" && entry.Type != "commit":
			return fmt.Errorf("a tree entry is of an unknown type %q", entry.Type)
		case entry.Path == "":
			// Compared exactly: a name may be a space.
			return errors.New("a tree entry has no path")
		case strings.TrimSpace(entry.SHA) == "":
			return fmt.Errorf("the tree entry %q has no id", entry.Path)
		case entry.Mode == "":
			return fmt.Errorf("the tree entry %q has no mode", entry.Path)
		case entry.Type == "blob" && entry.Size == nil:
			return fmt.Errorf("the tree entry %q has no size", entry.Path)
		case entry.Type == "blob" && *entry.Size < 0:
			return fmt.Errorf("the tree entry %q has a negative size", entry.Path)
		}
	}

	return nil
}

// prefixed returns the entries with the prefix put in front of every path.
func prefixed(entries []treeEntry, prefix string) []treeEntry {
	if prefix == "" {
		return entries
	}

	out := make([]treeEntry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, withPrefix(prefix, entry))
	}

	return out
}

func withPrefix(prefix string, entry treeEntry) treeEntry {
	entry.Path = prefix + entry.Path

	return entry
}

// includeItem says whether a tree entry is an item the caller asked for, counting the ones
// left out for a reason worth reporting. A hidden path is left out without being counted
// whatever it holds, as a local scan leaves it out, so a link or a submodule below a hidden
// folder is not reported as one.
func includeItem(entry treeEntry, opts TreeOptions, listing *acquire.Listing) bool {
	switch {
	case isHiddenPath(entry.Path):
		return false
	case entry.Type == "commit":
		// A submodule points at another repository; it is not a file of this one.
		listing.Skipped[acquire.SkipNotFile]++
		return false
	case entry.Type != "blob":
		return false
	case entry.Mode == "120000":
		// A link is never followed, so it is never an item.
		listing.Skipped[acquire.SkipLink]++
		return false
	}

	var limit int64
	if opts.Match != nil {
		maxSize, ok := opts.Match(path.Base(entry.Path))
		if !ok {
			return false
		}
		limit = maxSize
	}
	if limit > 0 && *entry.Size > limit {
		listing.Skipped[acquire.SkipTooLarge]++
		return false
	}

	return true
}

// isHiddenPath reports whether a file or any folder above it has a name starting with a dot,
// the paths a local scan leaves out without counting them.
func isHiddenPath(key string) bool {
	for _, segment := range strings.Split(key, "/") {
		if strings.HasPrefix(segment, ".") {
			return true
		}
	}

	return false
}
