// Package acquire holds the types every connector shares: what a scan of a source returns,
// and the errors that say how far a failure reaches.
package acquire

import (
	"errors"
	"fmt"
	"time"
)

// Item is one document a scan found. Key is stable across scans: the path below the root, or
// the path inside a repository tree.
type Item struct {
	Key     string
	ModTime time.Time
	Size    int64
	// BlobSHA is the item's content id where the origin gives one, such as a git blob id.
	BlobSHA string
}

// SkipReason names why a scan left an item out on purpose.
type SkipReason string

// Reasons a scan reports.
const (
	SkipLink     SkipReason = "link"
	SkipTooLarge SkipReason = "too_large"
	SkipNotFile  SkipReason = "not_file"
	// SkipBadName is a name that is not valid UTF-8, so it has no usable key.
	SkipBadName SkipReason = "bad_name"
)

// Listing is the result of one scan.
type Listing struct {
	Items   []Item
	Skipped map[SkipReason]int
	// Gaps lists paths that vanished mid-walk: anything below one is missing from Items
	// without being known to be deleted.
	Gaps []string
}

// Complete reports whether the scan saw every part of the source.
func (l Listing) Complete() bool {
	return len(l.Gaps) == 0
}

// SourceError is a failure that stops a whole source.
type SourceError struct {
	Root string
	Err  error
}

func (e *SourceError) Error() string {
	return fmt.Sprintf("source %s: %v", e.Root, e.Err)
}

func (e *SourceError) Unwrap() error { return e.Err }

// ItemError is a failure that concerns one item.
type ItemError struct {
	Key string
	Err error
}

func (e *ItemError) Error() string {
	return fmt.Sprintf("item %s: %v", e.Key, e.Err)
}

func (e *ItemError) Unwrap() error { return e.Err }

// IsSourceError reports whether err stops the whole source.
func IsSourceError(err error) bool {
	var target *SourceError
	return errors.As(err, &target)
}

// ErrTooLarge is wrapped by the error for an item over the size the caller allowed.
var ErrTooLarge = errors.New("file exceeds its size limit")
