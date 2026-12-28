# Compatibility and upgrades

[Documentation](../README.md#reference) · [Install Eris](../users/installation.md) · [Release process](../contributors/releases.md)

## Release targets

The [release configuration](../../.goreleaser.yaml) builds separate `eris` and `eris-mcp` executables for each target below. Both use the same version. Choose the operating system and architecture of the process running the command.

| System | amd64 | arm64 | Archives |
| --- | --- | --- | --- |
| Linux | `linux_amd64` | `linux_arm64` | `.tar.gz` |
| macOS | `darwin_amd64` | `darwin_arm64` | `.tar.gz` |
| Windows | `windows_amd64` | `windows_arm64` | `.zip` |

The standard CLI builds include the [document readers](supported-formats.md), including PDF. The MCP executable reads an existing index. Both are built with `CGO_ENABLED=0`. The default `bow-local` provider needs no model download, network access or key. Hosted providers and remote sources have their own [credentials and connectivity requirements](../integrators/credentials.md).

## What each version means

| Identifier | Where to check | Compatibility decision |
| --- | --- | --- |
| Binary release | `eris --version`, release tag and [changelog](../../CHANGELOG.md) | Install matching CLI and server releases. A local build can report `dev`. |
| SQLite schema | `PRAGMA user_version`, currently 4 | Readers and writers check the stored schema. A mismatched index is refused. |
| CLI JSON | `schemaVersion` string plus `command` and payload shape | Index and staged fills use `"2"`. Other current JSON operations use `"1"`. Check [command contracts](../integrators/json-contracts.md). |
| MCP payload | `schemaVersion` and `tool` inside result text | Current tools emit `"1"`. The MCP protocol version is negotiated separately. |
| Embedding identity | `eris stats --db PATH`, including model identity and dimensions | Vector and hybrid queries need matching settings. Lexical search can work without a provider. |
| Go module | [go.mod](../../go.mod) and the version selected by your application | Build the [public API example](../integrators/go-api.md) with your pinned dependency before upgrading. |

## Choose an upgrade action

1. [Back up the database](../users/operations.md#back-up-and-restore) and record its source list and embedding settings. Stop writers and close clients before replacing binaries.
2. Run `eris stats --db PATH --json` with the new CLI. For a newer database, upgrade the reader. For an older schema, rebuild with every source using the original configuration. An older schema cannot supply retained unreadable files. Restore access to the original inputs first.
3. If only the embedding identity changed, refresh **all** sources together with consistent settings. For changes to extraction or chunk boundaries, use a full rebuild even if the schema is unchanged.
4. Compare document counts, warnings and a known lexical and vector query. Verify a document or section lookup and a [client search](../users/mcp.md#verify-a-complete-lookup) before resuming jobs.

## Test coverage

[CI](../../.github/workflows/ci.yml) tests extraction on Linux amd64, Linux arm64 and Windows for pull requests. Other triggers add macOS. The Linux test job runs the full suite with race detection and the offline vector smoke program. A release build target does not imply a native test runner for each architecture.

For a target-specific acceptance check, verify the archive checksum, run `eris --help` and `eris --version`, complete the [offline tutorial](../users/quickstart.md) and run `eris query --db ./demo.db --mode vector --q deployment`. Compare the JSON envelopes against the [captured examples](../integrators/json-contracts.md). See [local checks and CI](../contributors/testing.md) for the test commands.
