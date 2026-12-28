package acquire

import (
	"errors"
	"io/fs"
	"testing"
)

func TestListingCompleteOnlyWithoutGaps(t *testing.T) {
	if !(Listing{}).Complete() {
		t.Fatal("a listing with no gaps must be complete")
	}
	if (Listing{Gaps: []string{"docs"}}).Complete() {
		t.Fatal("a listing with a gap must not be complete")
	}
}

func TestErrorsKeepTheirScope(t *testing.T) {
	source := &SourceError{Root: "/data", Err: fs.ErrPermission}
	item := &ItemError{Key: "a.md", Err: fs.ErrNotExist}

	if !IsSourceError(source) || IsSourceError(item) {
		t.Fatal("only a SourceError stops the source")
	}
	if !errors.Is(source, fs.ErrPermission) || !errors.Is(item, fs.ErrNotExist) {
		t.Fatal("errors must unwrap to their cause")
	}
}
