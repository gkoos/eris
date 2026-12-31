# Read an index from Go

[Documentation](../README.md#integrators) · [Integration overview](overview.md)

Import [github.com/gkoos/eris/pkg/indexerapi](../../pkg/indexerapi/). The package exposes retrieval and inspection. Use the [CLI](source-lifecycle.md) to create and change indexes. External modules cannot import Eris internal packages.

## Run a search and read each matching section

Create the [sample index](overview.md#build-a-small-integration) first. In a separate application module, add the public package with `go get github.com/gkoos/eris/pkg/indexerapi@latest`. Pin the version you test in `go.mod`. For a local checkout, use a Go module replacement pointing at the checkout before running `go get`. This checkout requires Go 1.26.12 or later. Check `go version` **in the application directory** because the active toolchain can differ from the checkout. Follow [go.mod](../../go.mod) for the current minimum.

Save this program as `main.go` beside `team.yaml` and run `go run main.go`. The two sample files should produce two document matches. A missing match is a normal empty result.

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/gkoos/eris/pkg/indexerapi"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := search(ctx); err != nil {
		switch {
		case errors.Is(err, indexerapi.ErrBusy):
			log.Fatal("index busy, retry later")
		case errors.Is(err, indexerapi.ErrDocumentNotFound),
			errors.Is(err, indexerapi.ErrSectionNotFound):
			log.Fatal("match changed, search again")
		default:
			log.Fatal(err)
		}
	}
}

func search(ctx context.Context) error {
	settings, err := indexerapi.LoadSettings("team.yaml")
	if err != nil {
		return err
	}
	path := settings.DBPath()
	if path == "" {
		return errors.New("set db.path in team.yaml")
	}
	req, err := settings.QueryDefaults()
	if err != nil {
		return err
	}
	req.Text = "deployment"
	req.Group = "document"
	req.Facets = []string{"source"}
	if req.Mode != "lexical" {
		req.Embedding, err = settings.ResolveEmbedding(
			indexerapi.EmbeddingOptions{}, indexerapi.EmbeddingPresent{},
		)
		if err != nil {
			return err
		}
	}
	resp, err := indexerapi.Query(ctx, path, req)
	if err != nil {
		return err
	}
	fmt.Printf("%d returned, %d ranked\n", len(resp.Results), resp.Total)
	for _, hit := range resp.Results {
		section, err := indexerapi.GetSection(ctx, path, hit.DocumentID, hit.SectionIndex)
		if err != nil {
			return err
		}
		if hit.Revision != "" && section.Document.Revision != hit.Revision {
			return fmt.Errorf("revision changed for %s", hit.DocumentID)
		}
		fmt.Printf("%s: %s\n", hit.DocumentID, section.Text)
	}
	return nil
}
```

A call reads one snapshot. A later call may observe a refresh. A section index belongs to a particular document revision. Check `Revision` when available and re-query if it changes. An absent revision cannot confirm that two reads saw the same content.

## Settings and request construction

| Call | Result and responsibilities |
| --- | --- |
| `LoadSettings(path)` | Returns `*Settings` and an error. An empty path tries `ERIS_CONFIG`, then `config.yaml` in the working directory. A missing implicit default is allowed. `Path` identifies the loaded file. |
| `settings.DBPath()` | Returns the configured path or an empty string. Supply a fallback yourself if appropriate. |
| `settings.QueryDefaults()` | Returns `QueryRequest` and an error. Applies built-in and configured ranking defaults. Set the text, filters and embeddings separately. |
| `settings.ResolveEmbedding(options, present)` | Returns `EmbeddingOptions` and an error. Explicit fields marked in `EmbeddingPresent` override environment, file and built-ins. |

For an intentional empty prefix, pass `indexerapi.EmbeddingOptions{QueryPrefix: ""}` with `indexerapi.EmbeddingPresent{QueryPrefix: true}`. A zero-valued presence mask leaves lower-priority settings in effect. Reload settings when the file changes. Lexical queries can skip provider setup.

Set filters on the returned request, for example `req.Filters.ContainerKey = "DOCS"`. Use `Mode`, `Fusion`, `Alpha`, `RRFK`, `CandidateK` and `TopK` for ranking. Use `Group`, `MaxPerPage`, `Offset`, `Limit`, `Expand` and `Facets` to shape the response. See [query behaviour](../users/querying.md).

For a caller-supplied attribute filter, call `indexerapi.ValidateAttributes(req.Filters.Attributes)` before querying. It returns an error for unsupported values. Use [scalar values with the stored type](../reference/metadata.md#connector-attributes), for example `map[string]any{"priority": "High"}`.

## Public reads

Every call below takes `context.Context` and a database path first, followed by the arguments shown. Each returns the indicated value and an error.

| Call | Value | Consumer notes |
| --- | --- | --- |
| `Query(ctx, path, req)` | `*QueryResponse` | `Results` contains `QueryResult` values. `Total` counts ranked matches before pagination. `Facets` can be absent. This type lacks the CLI envelope. |
| `Stats(ctx, path)` | `*StatsResponse` | `Stats` points to `IndexStats`. Inspect document counts, sources, corpus freshness and vector readiness. Marshals to the full stats envelope. |
| `SourceStateOf(ctx, path, id)` | `*SourceStateResponse` | `Source` points to the latest committed `SourceState`, including attempt and warnings. Works for zero documents. Missing state is an error. |
| `Containers(ctx, path)` | `[]string` | Sorted distinct nonempty container keys. Local notes may have none. |
| `GetDocument(ctx, path, id)` | `*Document` | Embedded `DocumentInfo`, full `Content`, `Chars` and `Sections` containing `SectionSummary` values. |
| `GetSection(ctx, path, id, index)` | `*Section` | `Document` identifies the parent. `Index`, `Breadcrumb`, `Text` and `Chars` describe the section. Indexes start at zero. |

`DocumentInfo.Metadata` exposes `DocumentMetadata`. Character counts use Unicode code points. Preserve source-native revisions as opaque strings. Avoid marshalling a Go query response as if it were CLI JSON.

## Error handling

Pass a caller context with a deadline. Check errors before dereferencing responses. Use `errors.Is` for `ErrBusy`, `ErrDocumentNotFound` and `ErrSectionNotFound`. A negative section index is invalid input. There is no public missing-source sentinel. Return unknown errors with context and avoid classifying them by message text.

Reads open and verify the database under a shared lock. A busy lock can delay return independently of query cancellation. Use one consistent path across processes and bound retries. See [failure handling](failure-semantics.md).
