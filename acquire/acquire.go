// Package acquire holds the types every connector shares: what a scan of a source
// returns, and the errors that say how far a failure reaches. It imports nothing from
// Eris, so a connector can be built and tested without the indexer.
package acquire

import (
	"errors"
	"fmt"
	"time"
)

// Item is one document a scan found. Key is stable for the item across scans: for a
// local source it is the slash-separated path below the root.
type Item struct {
	Key     string
	ModTime time.Time
	Size    int64
}

// SkipReason names why a scan left an item out on purpose.
type SkipReason string

// Reasons a scan reports. A skipped item is intentionally excluded, which differs from an
// item that failed to read and from one that was absent from the listing.
const (
	SkipLink     SkipReason = "link"
	SkipTooLarge SkipReason = "too_large"
	SkipNotFile  SkipReason = "not_file"
	// SkipBadName is a file whose name is not valid UTF-8, so it has no usable key.
	SkipBadName SkipReason = "bad_name"
)

// Listing is the result of one scan.
type Listing struct {
	Items   []Item
	Skipped map[SkipReason]int
	// Gaps lists paths that disappeared while the scan was walking them. Anything below a
	// gap is missing from Items without being known to be deleted.
	Gaps []string
}

// Complete reports whether the scan saw every part of the source. Only a complete
// listing is evidence that an item absent from it was deleted.
func (l Listing) Complete() bool {
	return len(l.Gaps) == 0
}

// SourceError is a failure that stops a whole source: the root cannot be reached, or part
// of it cannot be listed. The previous index for the source is kept.
type SourceError struct {
	Root string
	Err  error
}

func (e *SourceError) Error() string {
	return fmt.Sprintf("source %s: %v", e.Root, e.Err)
}

func (e *SourceError) Unwrap() error { return e.Err }

// ItemError is a failure that concerns one item. Other items of the source are unaffected.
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
