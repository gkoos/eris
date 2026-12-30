# Supported formats and extraction limits

[Documentation](../README.md#reference) · [Source setup](../users/sources.md) · [Adding a reader](../contributors/extraction.md)

Use a `file` source for one local item or a `folder` for a recursive collection. GitHub uses the same registered document extractors. A `confluence2md` export follows its manifest, and a direct Confluence crawl renders pages in memory. Those two sources do not perform a general scan of nearby files.

## File types

Limits are per input file, in MiB (1,048,576 bytes). Extensions are matched without regard to case. These limits apply to the standard build.

| Format | Extensions | MiB | Searchable sections | Title |
| --- | --- | ---: | --- | --- |
| Markdown | `.md`, `.markdown` | 8 | Heading paths. Front matter is excluded from body text. | First heading or filename |
| Plain text | `.txt` | 8 | Plain text. A leading hash is ordinary content. | Filename |
| PDF | `.pdf` | 100 | Text layer, one section per page with `Page N` | Filename |
| Word | `.docx` | 50 | Heading hierarchy by style outline level | Document title or first heading |
| OpenDocument text | `.odt` | 50 | Heading hierarchy by outline level | Document title or first heading |
| PowerPoint | `.pptx` | 50 | `Slide N` and `Slide N > Notes` in slide order | Document title or first slide title |
| Excel | `.xlsx` | 50 | One section per visible sheet | Document title or filename |
| Rich Text | `.rtf` | 50 | Single section without a breadcrumb | Filename |
| Word 97–2003 | `.doc` | 50 | Body, footnotes and text boxes | Filename |

## What the readers omit

- **PDF** requires a text layer. Image-only scans yield `no text`. The standard binary includes PDFium compiled to WebAssembly. First use compiles the runtime module and caches it under `eris/wasm` in the user cache directory. A custom `-tags nopdf` build omits this reader.
- **Word and OpenDocument** skip tracked deletions, comments and generated tables of contents. Footnotes are grouped under `Footnotes`. The legacy Word reader lacks heading styles, headers, footers and comments. Word 95 and earlier and unrelated files renamed to `.doc` are unsupported.
- **PowerPoint** omits dates, slide numbers and footers.
- **Excel** reads shared and inline strings, numbers, booleans, ISO dates and cached formula results. It skips hidden sheets and does not recalculate formulas. A workbook cut off at 2,000,000 cells can still produce a partial document.
- **Legacy binaries** with `.xls` or `.ppt` extensions are ignored. Renaming a binary to a modern Office extension does not convert the file. A mismatched package can be reported as `unsupported`.

The [Office archive reader](../../internal/extract/office/archive.go) also limits archive entries, expanded bytes and compression ratios. A compressed file below the input limit can exceed a parser limit. The [extraction runner](../../internal/extract/extract.go) sets a default 60-second deadline per document. Readers check that deadline between units of work.

## Folder discovery and identity

Folder scans skip dot-prefixed names and do not follow symbolic links. Unrecognised extensions are ignored. Text inputs must contain usable UTF-8 without NUL bytes. Moving `notes/old.md` to `notes/new.md` inside a source changes its document ID. Treat a rename as removal and addition. `localPath` is relative to the source root.

An empty folder can confirm deletion. A missing or inaccessible folder fails. If every candidate is skipped as unusable, the run can fail instead of publishing an empty source. If part of a tree vanishes during discovery, previously indexed descendants beneath the gap are preserved pending a complete scan.

## Interpret an index report

| Outcome | Look for | Consequence on a successful local refresh |
| --- | --- | --- |
| Partial PDF or spreadsheet | `partialDocuments` with reason, missing and total counts | Usable text is indexed |
| Unreadable input | `unreadableFiles`, `skipReasons` including `encrypted`, `corrupt`, `timeout`, `unsupported` or `unreadable` | Prior indexed content can survive |
| Excluded input | `too large`, `not text` or `no text` | An older indexed copy can be removed |

Inspect [index JSON](output.md#json-output-index---json) and [failure semantics](../integrators/failure-semantics.md) before retrying. Remote item failures have different retention rules. After changing reader versions, [rebuild](../users/indexing.md#rebuild-an-index) to force unchanged files through the new parser.
