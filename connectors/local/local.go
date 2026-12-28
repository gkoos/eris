// Package local lists the files below a directory and reads them back through a root they
// cannot leave.
package local

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/gkoos/eris-connectors/acquire"
)

// Options tunes a scan.
type Options struct {
	// Match reports whether a file name is an item and the largest size it may have; a zero
	// size means no limit and nil accepts every file.
	Match func(name string) (maxSize int64, ok bool)
	// Exclude lists absolute paths that are never listed, with anything below them.
	Exclude []string
}

// Scan lists the files below root in path order, with slash-separated keys relative to root.
// Hidden files, links and excluded paths are skipped. A part of the tree that cannot be listed
// is an *acquire.SourceError; a path that vanishes mid-walk is a gap, not a deletion.
func Scan(ctx context.Context, root string, opts Options) (acquire.Listing, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return acquire.Listing{}, &acquire.SourceError{Root: root, Err: err}
	}

	// A link at the root would scan as empty, so resolve it first.
	absRoot, err = filepath.EvalSymlinks(absRoot)
	if err != nil {
		return acquire.Listing{}, &acquire.SourceError{Root: root, Err: err}
	}

	info, err := os.Stat(absRoot)
	switch {
	case err != nil:
		return acquire.Listing{}, &acquire.SourceError{Root: absRoot, Err: err}
	case !info.IsDir():
		return acquire.Listing{}, &acquire.SourceError{Root: absRoot, Err: errors.New("not a directory")}
	}

	excluded := make([]string, 0, len(opts.Exclude))
	for _, path := range opts.Exclude {
		resolved := resolveExclude(path)
		if isWithin(resolved, absRoot) {
			return acquire.Listing{}, &acquire.SourceError{Root: absRoot, Err: errors.New("the root is excluded")}
		}
		excluded = append(excluded, resolved)
	}

	listing := acquire.Listing{Skipped: map[acquire.SkipReason]int{}}

	walkErr := filepath.WalkDir(absRoot, func(path string, entry fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if path == absRoot {
			// The root itself failing is a source failure, never a gap.
			return err
		}
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				listing.Gaps = append(listing.Gaps, relKey(absRoot, path))
				return nil
			}
			return err
		}

		if isExcluded(excluded, path) {
			return skipEntry(entry)
		}
		if strings.HasPrefix(entry.Name(), ".") {
			return skipEntry(entry)
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			listing.Skipped[acquire.SkipLink]++
			return nil
		}
		if entry.IsDir() {
			return nil
		}

		var limit int64
		if opts.Match != nil {
			maxSize, ok := opts.Match(entry.Name())
			if !ok {
				return nil
			}
			limit = maxSize
		}

		entryInfo, err := entry.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				listing.Gaps = append(listing.Gaps, relKey(absRoot, path))
				return nil
			}
			return err
		}
		if !entryInfo.Mode().IsRegular() {
			listing.Skipped[acquire.SkipNotFile]++
			return nil
		}
		if limit > 0 && entryInfo.Size() > limit {
			listing.Skipped[acquire.SkipTooLarge]++
			return nil
		}

		key := relKey(absRoot, path)
		if !utf8.ValidString(key) {
			// Not valid UTF-8, so there is no usable key.
			listing.Skipped[acquire.SkipBadName]++
			return nil
		}

		listing.Items = append(listing.Items, acquire.Item{
			Key:     key,
			ModTime: entryInfo.ModTime(),
			Size:    entryInfo.Size(),
		})

		return nil
	})
	if walkErr != nil {
		return acquire.Listing{}, &acquire.SourceError{Root: absRoot, Err: walkErr}
	}
	// A root that vanished during the walk is a source failure, not an empty listing.
	if _, err := os.Stat(absRoot); err != nil {
		return acquire.Listing{}, &acquire.SourceError{Root: absRoot, Err: err}
	}

	sort.Slice(listing.Items, func(i, j int) bool { return listing.Items[i].Key < listing.Items[j].Key })
	sort.Strings(listing.Gaps)

	return listing, nil
}

// resolveExclude resolves an excluded path the way the root was resolved.
func resolveExclude(path string) string {
	path = filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	if resolved, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		return filepath.Join(resolved, filepath.Base(path))
	}

	return path
}

// isWithin reports whether path is parent or lies below it.
func isWithin(parent string, path string) bool {
	if sameFilePath(parent, path) {
		return true
	}

	prefix := strings.TrimSuffix(parent, string(filepath.Separator)) + string(filepath.Separator)
	if len(path) < len(prefix) {
		return false
	}

	return sameFilePath(prefix, path[:len(prefix)])
}

func skipEntry(entry fs.DirEntry) error {
	if entry.IsDir() {
		return filepath.SkipDir
	}

	return nil
}

func relKey(root string, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}

	return filepath.ToSlash(rel)
}

func isExcluded(excluded []string, path string) bool {
	for _, candidate := range excluded {
		if sameFilePath(candidate, path) {
			return true
		}
	}

	return false
}

// sameFilePath compares paths as the platform's file system does.
func sameFilePath(a string, b string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}

	return a == b
}

// ErrTooLarge is wrapped by the error ReadFile returns for a file over its limit.
var ErrTooLarge = acquire.ErrTooLarge

// ErrBadKey is wrapped by the error ReadFile returns for a key outside the root.
var ErrBadKey = errors.New("key is not a path below the root")

// Root reads files below one directory and cannot be steered out of it.
type Root struct {
	path string
	root *os.Root
}

// Open opens a directory for rooted reads. A failure is an *acquire.SourceError.
func Open(path string) (*Root, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, &acquire.SourceError{Root: path, Err: err}
	}

	root, err := os.OpenRoot(absPath)
	if err != nil {
		return nil, &acquire.SourceError{Root: absPath, Err: err}
	}

	return &Root{path: absPath, root: root}, nil
}

// Path is the absolute path of the root.
func (r *Root) Path() string { return r.path }

// Close releases the root.
func (r *Root) Close() error { return r.root.Close() }

// ErrNotRegular is wrapped by the error Open and ReadFile return for a path that is not a
// regular file.
var ErrNotRegular = errors.New("not a regular file")

// Open opens the item with the given key and returns its size. A failure is an
// *acquire.ItemError.
func (r *Root) Open(key string, maxSize int64) (*os.File, int64, error) {
	local, err := filepath.Localize(key)
	if err != nil || key == "." {
		return nil, 0, &acquire.ItemError{Key: key, Err: ErrBadKey}
	}

	file, err := r.root.Open(local)
	if err != nil {
		return nil, 0, &acquire.ItemError{Key: key, Err: err}
	}

	info, err := file.Stat()
	switch {
	case err != nil:
		_ = file.Close()
		return nil, 0, &acquire.ItemError{Key: key, Err: err}
	case !info.Mode().IsRegular():
		_ = file.Close()
		return nil, 0, &acquire.ItemError{Key: key, Err: ErrNotRegular}
	case maxSize > 0 && info.Size() > maxSize:
		_ = file.Close()
		return nil, 0, &acquire.ItemError{Key: key, Err: ErrTooLarge}
	}

	return file, info.Size(), nil
}

// ReadFile returns the content of the item, failing with ErrTooLarge for a file over maxSize.
func (r *Root) ReadFile(key string, maxSize int64) ([]byte, error) {
	file, _, err := r.Open(key, maxSize)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	data, err := readAll(file, maxSize)
	if err != nil {
		return nil, &acquire.ItemError{Key: key, Err: err}
	}

	return data, nil
}

// readAll reads the whole file, stopping one that grew past maxSize.
func readAll(file io.Reader, maxSize int64) ([]byte, error) {
	if maxSize <= 0 || maxSize == math.MaxInt64 {
		return io.ReadAll(file)
	}

	data, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxSize {
		return nil, ErrTooLarge
	}

	return data, nil
}
