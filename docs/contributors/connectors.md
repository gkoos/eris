# Add a source connector

[Contributor guides](../README.md#contributors) · [Development](development.md) · [Testing](testing.md)

A connector discovers items and reads their content. The indexer decides how to interpret that content. The service decides what becomes visible in SQLite. Keep new acquisition packages independent of `internal/` and `pkg/indexerapi` so other projects can reuse them.

## Choose the right boundary

| Source | Acquisition package | How Eris consumes it |
| --- | --- | --- |
| File or folder | [local](../../connectors/local/) | [files.go](../../internal/indexer/files.go) adapts a rooted reader to `itemReader` |
| GitHub | [github](../../connectors/github/) | [github.go](../../internal/indexer/github.go) defines `githubSource` with `Resolve`, `Tree` and `Open`. The adapter maps paths to pinned blob IDs. |
| Confluence Cloud | [confluence](../../connectors/confluence/) | [confluence.go](../../internal/indexer/confluence.go) consumes a crawl and rendered page content |
| Export | Existing local files and crawler manifest | [Indexer](../../internal/indexer/) merges page metadata with local content |

There is no universal connector registration function. Define the narrow interface at its consumer. For a new origin, put transport and authentication in the connector and adapt it to the indexer's needs. A new file format usually needs an [extractor](extraction.md) instead.

## Model a scan

Use [acquire](../../connectors/acquire/acquire.go) for file-like sources.

- `Item.Key` must identify the same logical item across scans. Use a normalised path within the source. Keep revisions in `ModTime` or `BlobSHA`. Record size in bytes and return items in a predictable order.
- Count intentional exclusions in `Listing.Skipped` using `SkipLink`, `SkipTooLarge`, `SkipNotFile` or `SkipBadName`. Record unobserved paths separately in `Gaps`. `Complete()` means there are no gaps.
- Wrap isolated failures with `*acquire.ItemError` and failures that invalidate a scan with `*acquire.SourceError`. Preserve the underlying error so `errors.Is` and `acquire.IsSourceError` still work. Keep credentials out of errors.
- Pin a remote snapshot before listing and reading. Propagate cancellation. Recheck size when opening a listed item. The returned handle supports `io.ReaderAt` and `Close`. The consumer owns closing it.

## A runnable one-item connector

Save the following as `internal/indexer/note_source_test.go` in a development checkout. It implements the existing package-private `itemReader` and exercises the real `readItem` function. `List` is the example's discovery method. A production connector can return its own handle type and use an adapter in `internal/indexer` to return `itemHandle`.

```go
package indexer

import (
	"bytes"
	"errors"
	"io/fs"
	"testing"

	"github.com/gkoos/eris/connectors/acquire"
)

type noteSource struct {
	key  string
	data []byte
}

func (s noteSource) List() (acquire.Listing, error) {
	if s.key == "" {
		return acquire.Listing{}, &acquire.SourceError{Root: "notes", Err: fs.ErrInvalid}
	}
	item := acquire.Item{Key: s.key, Size: int64(len(s.data))}
	return acquire.Listing{Items: []acquire.Item{item}}, nil
}

type noteHandle struct{ *bytes.Reader }

func (noteHandle) Close() error { return nil }

func (s noteSource) Open(key string, maxSize int64) (itemHandle, int64, error) {
	if key != s.key {
		return nil, 0, &acquire.ItemError{Key: key, Err: fs.ErrNotExist}
	}
	size := int64(len(s.data))
	if maxSize > 0 && size > maxSize {
		return nil, 0, &acquire.ItemError{Key: key, Err: acquire.ErrTooLarge}
	}
	return noteHandle{bytes.NewReader(s.data)}, size, nil
}

var _ itemReader = noteSource{}

func TestNoteSourceContract(t *testing.T) {
	s := noteSource{key: "deploy.md", data: []byte("deploy")}
	list, err := s.List()
	if err != nil || !list.Complete() || len(list.Items) != 1 {
		t.Fatalf("listing: %+v, %v", list, err)
	}
	item := list.Items[0]
	got, err := readItem(s, item.Key, item.Size)
	if err != nil || !bytes.Equal(got, s.data) {
		t.Fatalf("read: %q, %v", got, err)
	}
	if _, err := readItem(s, item.Key, 2); !errors.Is(err, acquire.ErrTooLarge) {
		t.Fatalf("size check: %v", err)
	}
	if _, err := readItem(s, "gone.md", 0); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing item: %v", err)
	}
	if _, err := (noteSource{}).List(); !acquire.IsSourceError(err) {
		t.Fatalf("source error: %v", err)
	}
}
```

```sh
go test ./internal/indexer -run '^TestNoteSourceContract$' -count=1
```

This fixture reads immutable bytes and has no checkpoint. It exercises listing, size enforcement and error scope. Making it a selectable source requires the steps below.

## Wire a production source

1. Add source type validation, identity rules and accepted fields in [source.go](../../internal/indexer/source.go), [configuration](../../internal/config/) and [CLI parsing](../../internal/cli/app.go). Reject irrelevant fields and ambiguous IDs.
2. Construct the client in [service indexing](../../internal/service/index.go). Keep its configuration injectable for tests. Resolve credentials in the worker environment. Add a loader in `internal/indexer` and route it through `LoadSourceWith`.
3. Map native identity, revision, URLs and metadata to document inputs. For file-like data, reuse existing text and document readers. Preserve warnings, failed counts, gaps and retained IDs through publication.
4. Decide when a checkpoint proves that content is current. A GitHub run with `hasFailures` must retry at the same commit. A truncated tree fails the source. A local gap protects previously indexed descendants. Never turn incomplete discovery into an empty successful scan.
5. Check [source lifecycle](../integrators/source-lifecycle.md), staged type validation, source removal, counts, filters and [credential documentation](../integrators/credentials.md). Update the example configuration and user guide.

The [Jira connector](../../connectors/jira/) is the worked example of a query-driven remote source: a list endpoint that paginates on an opaque token instead of a tree, credentials validated by a read-only probe before any corpus is accepted, and a per-issue/per-source error split of its own (a 404 for one issue is that issue's failure; a rejected credential, a rate limit or a server error aborts the source). Its document bodies reuse the shared ADF renderer in [connectors/atlassian/adf](../../connectors/atlassian/adf), which the Confluence Markdown package delegates to.

## Contract tests

Start from [GitHub](../../internal/service/github_source_test.go) or [Confluence](../../internal/service/confluence_source_test.go) fixtures. Test the initial scan, unchanged scan, content change, confirmed deletion, incomplete scan, isolated read failure, recovery at the same revision, authentication failure and cancellation. Check stored text and committed state after each operation. Repeat with a second source sharing the same item key and verify a scoped refresh leaves it untouched.
