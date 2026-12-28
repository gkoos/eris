# connectors

Source connectors for Eris. A connector discovers the items of a source and reads them; it returns stable keys, metadata and scoped errors, and leaves extraction, chunking and indexing to the indexer. The packages import nothing from the rest of the repository: Eris defines the interface it consumes and registers the bundled connectors.

| Package | Purpose |
|---|---|
| `acquire` | Shared types: items, listings, skip reasons, and source-wide versus item-level errors |
| `local` | Lists the files below a directory and reads them back through a root they cannot leave |
| `github` | Lists the files of a repository at one commit and reads them back through the GitHub API, with no clone and no Git executable |
| `confluence` | Reads Confluence Cloud pages, comments, attachments and children through the REST API, and crawls a site from one or more seed pages |
| `confluence/markdown` | Renders Confluence Atlas doc format (ADF) and page comments to Markdown |

The import path is `github.com/gkoos/eris/connectors/...`; `confluence` and `confluence/markdown` are also imported by [confluence2md](https://github.com/gkoos/confluence2md).

See the [connector implementation guide](../docs/contributors/connectors.md) for a runnable adapter, wiring steps and contract tests.

## Deletion

A listing says whether the scan was complete. Only a complete listing is evidence that an item absent from it was deleted. A source-wide failure is a `SourceError` and is reported apart from the failures of individual items.
