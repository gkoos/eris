# Add a document reader

[Contributor guides](../README.md#contributors) · [Development](development.md) · [Testing](testing.md)

Eris reads Markdown and plain text directly. For other supported extensions the indexer looks up a registered extractor. [cmd/eris](../../cmd/eris/main.go) imports [formats](../../internal/extract/formats/) for registration. This keeps document parsers out of applications that only query an index.

## Follow the data

1. The connector lists a candidate. The indexer checks eligibility and chooses the reader using the extension. `extract.Lookup` normalises case.
2. The item adapter opens a bounded random-access handle. Recheck size at open time because a file can change after discovery. The caller closes the handle.
3. [extract.Run](../../internal/extract/extract.go) checks the byte limit, derives a context with a per-document timeout and invokes `Extract`. It trims titles, breadcrumbs and text, drops empty sections and rejects a result with no usable text.
4. The indexer converts ordered sections into searchable chunks. A breadcrumb such as `Chapter 2 > Recovery` supplies context for search and expansion. See [storage](storage.md) for the document and section relationship.

## Implement the contract

Implement the following interface from [extract.go](../../internal/extract/extract.go) in a format-specific package.

```go
type Extractor interface {
	Extensions() []string
	MaxSize() int64
	Extract(ctx context.Context, r io.ReaderAt, size int64) (Result, error)
}
```

- Return lowercase extensions with leading dots. Pick a maximum input size in bytes. Read at most `size` bytes and bound decompressed data and parser work separately.
- Check `ctx.Err()` between units of work such as pages, archive entries or XML subtrees. The default deadline is 60 seconds. It relies on cooperation from the parser. A result returned after the deadline is rejected.
- Return `extract.Result` with an optional title and ordered `extract.Section` entries. Set `Partial` with the reason, missing count and total when usable content survives an incomplete read.
- Register the reader in an `init` function in `internal/extract/formats` following [office.go](../../internal/extract/formats/office.go). Invalid or duplicate extensions panic during registration. In a test, `t.Cleanup(extract.Register(reader))` removes a temporary registration. Avoid parallel tests that mutate the same extension.

## Choose an outcome

| Condition | Return or report | Why it matters |
| --- | --- | --- |
| Unusable encrypted or malformed input | `extract.Fail` with `ReasonEncrypted` or `ReasonCorrupt` | Keeps the failure reason available to the indexer |
| Parser panic or unclassified parse error | `Run` maps it to `corrupt` | One bad input remains diagnosable |
| No usable text | `ReasonNoText` | Intentional exclusion can remove a previous local copy |
| Some pages failed or a cell cap was reached | A usable result and `Partial`, with `ReasonPagesFailed` or `ReasonCellLimit` | The document can be indexed with a visible warning |
| File deadline expired | `ReasonTimeout` | The indexer can continue with other files |
| Parent context cancelled | Return the context error | The caller can stop the run |

Read [source-specific failure rules](../integrators/failure-semantics.md) before changing classifications. Local retention and remote retry policies differ.

## Choose fixtures and tests

Use the [Office helpers](../../internal/extract/office/officetest/), [legacy Word helpers](../../internal/extract/doc/doctest/) or [PDF helpers](../../internal/extract/pdf/pdftest/) to generate small synthetic inputs. The [PDF registration](../../internal/extract/formats/pdf.go) is excluded by the `nopdf` build tag. Run the normal build to exercise PDF support.

```sh
go test ./internal/extract/... ./internal/indexer/... ./cmd/eris
go test ./internal/service -run 'Document|Files|GitHub' -count=1
```

Check valid input, malformed and encrypted data, size boundaries, no text, partial output, cancellation and deadlines. Verify the resulting section text through a public read. Add a fuzz target for new parsers and document extensions and limits in the [format reference](../reference/supported-formats.md). Explain whether existing indexes need a rebuild because unchanged files can be skipped.
