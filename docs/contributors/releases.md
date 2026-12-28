# Follow a release from pull request to binaries

[Contributor guides](../README.md#contributors) · [Development](development.md) · [Testing](testing.md)

Eris uses one root Go module and releases `eris` and `eris-mcp` together. Release Please manages the version and changelog. GoReleaser builds and attaches the binaries after GitHub publishes the release.

```mermaid
flowchart TD
    A[PR title checked in CI] --> B[Squash merge to main]
    B --> C[Release Please evaluates commits]
    C --> D{Releasable changes?}
    D -->|No| E[Wait for another push]
    D -->|Yes| F[Create or update release PR]
    F --> G[Review version and changelog]
    G --> H[Merge release PR into main]
    H --> I[Release Please creates tag and GitHub release]
    I --> J[Published release triggers binary workflow]
    J --> K[Run govulncheck]
    K --> L[GoReleaser builds both commands]
    L --> M[Verify archives and checksums]
```

## Write a useful squash title

The [CI title check](../../.github/workflows/ci.yml) accepts `feat`, `fix`, `docs`, `chore`, `ci`, `refactor`, `test`, `perf`, `build` and `revert`. An optional scope and breaking-change marker precede the colon and space. Use a meaningful subject.

| Example title | Intent |
| --- | --- |
| `fix(indexer): retain unreadable local documents` | Correct existing behaviour, normally a patch |
| `feat(query): group matches by document` | Add compatible functionality, normally a minor version |
| `feat(api)!: change the source state response` | Signal a breaking change and document migration, normally a major version for a stable release |
| `docs: explain staged rebuilds` | Documentation maintenance. A valid title alone does not guarantee a release PR. |

The squash commit on main is what release automation reads. Confirm its subject at merge. Check the version proposed by the automation across all pending commits.

## Review the release PR

[Release Please](../../.github/workflows/release-please.yml) runs on pushes to main with the `RELEASE_PLEASE_TOKEN` secret. The [configuration](../../.release-please-config.json) selects the Go release type for the repository root and a `v` tag prefix. The [manifest](../../.release-please-manifest.json) tracks the root version.

- Check that the proposed version and [changelog](../../CHANGELOG.md) account for both binaries and the public Go API.
- Explain any schema rebuild, embedding identity change or incompatible JSON response. A release version does not automatically change contract or storage versions.
- Review CI and the upgrade path. Merging the release PR starts publication through the subsequent push to main.

## Verify published assets

[The binary workflow](../../.github/workflows/release.yml) listens for a GitHub release with action `published`. It checks out full history, selects Go from `go.mod`, runs `govulncheck ./...` and invokes GoReleaser with `release --clean` and the workflow's `GITHUB_TOKEN`. [GoReleaser configuration](../../.goreleaser.yaml) disables its changelog generation and stamps `main.version` on each binary.

| Dimension | Expected values |
| --- | --- |
| Command | `eris`, `eris-mcp` |
| OS | `linux`, `darwin`, `windows` |
| Architecture | `amd64`, `arm64` |
| Archive | Windows `zip`, Linux and macOS `tar.gz` |
| Filename | `<command>_<version>_<os>_<arch>.<extension>` with no leading `v` in the version |
| Checksums | Shared `checksums.txt` for the release |

Expect 12 binary archives across the two commands. Both builds use `CGO_ENABLED=0`. The CLI archive explicitly includes the licence, README and third-party notices. Check the [release page](https://github.com/gkoos/eris/releases), verify hashes using the [installation guide](../users/installation.md), then exercise the downloaded CLI with the [offline tutorial](../users/quickstart.md). Connect the matching server and check [MCP tool responses](../users/mcp.md#verify-a-complete-lookup).

## Diagnose a stalled release

| Symptom | First place to inspect |
| --- | --- |
| No release PR | Push workflow on main, token access, manifest and commit subjects since the last release |
| Release PR merged but no release | Release Please run for the merge commit and its tag creation step |
| Release exists without binaries | Published event, binary workflow logs, vulnerability scan and archive upload permissions |
| Missing target or wrong executable | Build IDs, archive ID selection and platform matrix in the GoReleaser file |

Before retrying, compare the tag, release commit and existing assets. Avoid moving an already published tag or silently replacing a release with binaries built from another commit.
