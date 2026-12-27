# eris-connectors

Source connectors for [Eris](https://github.com/gkoos/eris). A connector discovers the
items of a source and reads them. It returns stable keys, metadata and scoped errors, and
leaves extraction, chunking and indexing to Eris.

The module imports nothing from Eris. Eris defines the interface it consumes and
registers the bundled packages.

| Package | Purpose |
|---|---|
| `acquire` | Shared types: items, listings, skip reasons, and source-wide versus item-level errors |
| `local` | Lists the files below a directory and reads them back through a root they cannot leave |
| `github` | Lists the files of a repository at one commit and reads them back through the GitHub API, with no clone and no git executable |
| `confluence` | Reads Confluence Cloud pages, comments, attachments and children through the REST API, and crawls a site from one or more seed pages |
| `confluence/markdown` | Renders Confluence Atlas doc format (ADF) and page comments to Markdown |

## Deletion

A listing says whether the scan was complete. Only a complete listing is evidence that an
item absent from it was deleted. A source-wide failure is a `SourceError` and is reported
apart from the failures of individual items.

## Development

```sh
task build
task test
task lint
```

CI also runs `go test -race ./...`, govulncheck and golangci-lint v2.12.2. See
[CONTRIBUTING.md](CONTRIBUTING.md).

## Licence

MIT. See [LICENSE](LICENSE).
