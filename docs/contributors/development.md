# Set up a development checkout

[Contributor guides](../README.md#contributors) · [Testing](testing.md)

Use a working branch in [gkoos/eris](https://github.com/gkoos/eris). Run commands from the repository root. The checkout contains both executables, the public Go package and the source connectors.

## Build both commands

Install a Go toolchain compatible with [go.mod](../../go.mod) and optionally [Task](https://taskfile.dev/) for the [Taskfile](../../Taskfile.yml). Go module downloads need network access on a fresh machine.

```sh
go version
go mod download
task build
```

Without Task, use `go build -o bin/eris ./cmd/eris` and `go build -o bin/eris-mcp ./cmd/eris-mcp`. Append `.exe` to output names on Windows. A source build reports `dev` unless a linker flag sets the version.

## Exercise your build

Use the binary under `bin` to avoid accidentally running an installed release. In a scratch directory create `notes/deploy.txt` containing “After deployment, run smoke tests.” Substitute the absolute path of your checkout below. Use default provider settings and check that no `ERIS_CONFIG` or `ERIS_EMBEDDING_*` overrides are active.

```sh
/path/to/eris/bin/eris index ./notes --db ./demo.db
/path/to/eris/bin/eris query --db ./demo.db --q deployment --mode lexical
/path/to/eris/bin/eris stats --db ./demo.db --json
```

Expect one document and a match from `default/deploy.txt`. For the server, point an [MCP client](../users/mcp.md) at the freshly built executable or run `go test ./cmd/eris-mcp -run TestMCPStdioSmoke -count=1` from the checkout. The server speaks stdio and waits for a client.

## Choose a starting point

| Change | Start with | Check across the boundary |
| --- | --- | --- |
| CLI flag or configuration | [CLI](../../internal/cli/) and [config](../../internal/config/) | Precedence, help, [example YAML](../../config.example.yaml) and error output |
| Source acquisition | [Connector guide](connectors.md) | Source state, incomplete listings, refresh and rebuild |
| New document format | [Extraction](extraction.md) | Registered builds, limits and skip reasons |
| Persistence | [Storage](storage.md) | Old indexes, rollback and readers during refresh |
| Ranking or filters | [Retrieval](retrieval.md) | CLI, public Go API and MCP results |
| Wire format | [CLI contracts](../integrators/json-contracts.md) and [MCP reference](../integrators/mcp-reference.md) | Optional fields, versions, fixtures and consumers |

## Prepare a pull request

1. Add a focused regression test. Run the [checks for that area](testing.md) and format changed Go files with `gofmt`.
2. Review `git diff --check` and `git status --short`. Keep local databases, secrets, coverage profiles and scratch fixtures out of the change. Run `task tidy` only when intentionally updating module metadata.
3. Use a conventional PR title, for example `fix(indexer): retain files below incomplete listings`. The squash title feeds [release automation](releases.md).
4. Describe the behaviour, why it changes, tests run, and any compatibility, rebuild or rollout implications. Note any checks that require CI or another platform.
