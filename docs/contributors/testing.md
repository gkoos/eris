# Test an Eris change

[Contributor guides](../README.md#contributors) · [Development](development.md)

Start with the smallest test that demonstrates the behaviour. Run the complete suite before submitting a change that crosses package boundaries. Commands below assume the repository root.

## Local checks

| Task | What runs | When to use it |
| --- | --- | --- |
| `task build` | Builds both binaries under `bin/` | Changes to entry points, registration or dependencies |
| `task test` | `go test ./...` | Full local suite |
| `task lint` | Checks `gofmt -l .` output and runs `go vet ./...` | Before submitting Go changes |
| `task test:fuzz` | 30 seconds of FTS expression fuzzing | Query parser changes |
| `task smoke:vector` | `go run ./internal/tools/smokevector` | Offline indexing, statistics, vector, hybrid, lexical-only and identity mismatch paths |
| `task test:coverage` | Atomic coverage profile in `coverage.out` | Inspect with `go tool cover -func=coverage.out` |
| `task coverage:check` | Regenerates coverage and runs the [coverage checker](../../internal/tools/coveragecheck/main.go) | Local minimum of 70% by default, configurable with `COVERAGE_MIN` |

The [Taskfile](../../Taskfile.yml) and [CI workflow](../../.github/workflows/ci.yml) run different checks. CI runs the race detector and golangci-lint. The local coverage threshold is not currently a CI gate.

## Check documentation

Run `go test ./docs ./internal/cli ./cmd/eris-mcp -run 'Test(Documentation|CLIReference|DocumentedFirstSearch|DocumentedFlags|MCPReference)

| Change | Command | Check |
| --- | --- | --- |
| Connector | `go test ./connectors/... ./internal/indexer -count=1` | Stable keys, incomplete discovery, bounded reads, cancellation |
| Extraction | `go test ./internal/extract/... ./internal/indexer/... ./cmd/eris` | Synthetic files, registration, partial text, malformed input |
| Publication | `go test ./internal/service -run 'Rollback\|Rebuild\|Scoped\|SourceState\|Failure' -count=1` | Previously visible content, retained IDs and committed state |
| SQLite | `go test ./internal/db -count=1` | Schema refusal, locking, read snapshots and replacement |
| Ranking | `go test ./internal/query ./internal/embedding -count=1` | Fusion, filters, facets, provider identity and weights |
| Public API | `go test ./pkg/indexerapi -count=1` | Settings, wrappers, errors and missing documents |
| CLI | `go test ./internal/cli -count=1` | Flags, output, exit status, stdout and stderr |
| MCP | `go test ./cmd/eris-mcp -count=1` | Offline tool handlers, aliases and the stdio smoke test |

Use `t.TempDir()` for indexes and `t.Setenv` for process settings. Avoid parallel tests that modify shared environment or registries. Use synthetic content and fake origins such as the [GitHub tests](../../internal/service/github_source_test.go) and [Confluence fake](../../internal/service/confluence_fake_test.go). Check both returned errors and a subsequent read from the database.

## Review JSON contract changes

[The end-to-end test](../../internal/cli/e2e_golden_test.go) indexes a [fixture corpus](../../internal/cli/testdata/e2e-corpus/) and compares normalised index, query and stats output against [golden files](../../internal/cli/testdata/golden/).

```sh
go test ./internal/cli -run '^TestE2EGoldenContracts$' -count=1
```

Inspect any mismatch before updating expectations. For an intentional change, check compatibility with the [JSON contracts](../integrators/json-contracts.md). Regenerate only the affected test's fixtures, review the diff, then repeat the test without `UPDATE_GOLDEN`.

**Bash or zsh**

```sh
UPDATE_GOLDEN=1 go test ./internal/cli -run '^TestE2EGoldenContracts$' -count=1
git diff -- internal/cli/testdata/golden
```

**PowerShell**

```powershell
$previous = $env:UPDATE_GOLDEN
try {
  $env:UPDATE_GOLDEN = '1'
  go test ./internal/cli -run '^TestE2EGoldenContracts$' -count=1
} finally {
  $env:UPDATE_GOLDEN = $previous
}
git diff -- internal/cli/testdata/golden
```

The [integration examples](../integrators/examples/) are separate captures. Review them when changing payloads. Regenerating golden files does not update those examples.

## Reproduce CI checks

CI runs on pull requests targeting main, pushes to main, a weekly schedule and manual dispatch. The main Linux job downloads modules, installs and runs `govulncheck`, runs `go test -race ./...`, fuzzes six targets for 30 seconds each, runs the vector smoke program and runs vet. Race builds need a supported toolchain and platform. The vulnerability database changes independently of the repository.

```sh
go test -run='^$' -fuzz='^FuzzBuildMatchExpression$' -fuzztime=30s ./internal/db
go test -run='^$' -fuzz='^FuzzPackages$' -fuzztime=30s ./internal/extract/office
go test -run='^$' -fuzz='^FuzzXMLBodies$' -fuzztime=30s ./internal/extract/office
go test -run='^$' -fuzz='^FuzzRTF$' -fuzztime=30s ./internal/extract/rtf
go test -run='^$' -fuzz='^FuzzDOC$' -fuzztime=30s ./internal/extract/doc
go test -run='^$' -fuzz='^FuzzDOCStreams$' -fuzztime=30s ./internal/extract/doc
```

Reproduce a fuzz failure with the exact command Go prints. Keep the minimised, non-sensitive input as a regression case. Verify normal tests exercise it.

The extraction job runs on Linux amd64, Linux arm64 and Windows for PRs. Other triggers add macOS. The lint job checks PR titles and runs golangci-lint. See [release conventions](releases.md) for title examples.` from the repository root. The normal CI test run includes these checks.

The tests check local links and simple heading anchors, JSON blocks, CLI reference tables and facets, command flags, and MCP tool and search argument coverage. They run the README search against a temporary local note. Keep that command block to one plain Eris invocation per line. Review remote examples against the connector fixtures before release.

## Choose tests by failure mode

| Change | Command | Check |
| --- | --- | --- |
| Connector | `go test ./connectors/... ./internal/indexer -count=1` | Stable keys, incomplete discovery, bounded reads, cancellation |
| Extraction | `go test ./internal/extract/... ./internal/indexer/... ./cmd/eris` | Synthetic files, registration, partial text, malformed input |
| Publication | `go test ./internal/service -run 'Rollback\|Rebuild\|Scoped\|SourceState\|Failure' -count=1` | Previously visible content, retained IDs and committed state |
| SQLite | `go test ./internal/db -count=1` | Schema refusal, locking, read snapshots and replacement |
| Ranking | `go test ./internal/query ./internal/embedding -count=1` | Fusion, filters, facets, provider identity and weights |
| Public API | `go test ./pkg/indexerapi -count=1` | Settings, wrappers, errors and missing documents |
| CLI | `go test ./internal/cli -count=1` | Flags, output, exit status, stdout and stderr |
| MCP | `go test ./cmd/eris-mcp -count=1` | Offline tool handlers, aliases and the stdio smoke test |

Use `t.TempDir()` for indexes and `t.Setenv` for process settings. Avoid parallel tests that modify shared environment or registries. Use synthetic content and fake origins such as the [GitHub tests](../../internal/service/github_source_test.go) and [Confluence fake](../../internal/service/confluence_fake_test.go). Check both returned errors and a subsequent read from the database.

## Review JSON contract changes

[The end-to-end test](../../internal/cli/e2e_golden_test.go) indexes a [fixture corpus](../../internal/cli/testdata/e2e-corpus/) and compares normalised index, query and stats output against [golden files](../../internal/cli/testdata/golden/).

```sh
go test ./internal/cli -run '^TestE2EGoldenContracts$' -count=1
```

Inspect any mismatch before updating expectations. For an intentional change, check compatibility with the [JSON contracts](../integrators/json-contracts.md). Regenerate only the affected test's fixtures, review the diff, then repeat the test without `UPDATE_GOLDEN`.

**Bash or zsh**

```sh
UPDATE_GOLDEN=1 go test ./internal/cli -run '^TestE2EGoldenContracts$' -count=1
git diff -- internal/cli/testdata/golden
```

**PowerShell**

```powershell
$previous = $env:UPDATE_GOLDEN
try {
  $env:UPDATE_GOLDEN = '1'
  go test ./internal/cli -run '^TestE2EGoldenContracts$' -count=1
} finally {
  $env:UPDATE_GOLDEN = $previous
}
git diff -- internal/cli/testdata/golden
```

The [integration examples](../integrators/examples/) are separate captures. Review them when changing payloads. Regenerating golden files does not update those examples.

## Reproduce CI checks

CI runs on pull requests targeting main, pushes to main, a weekly schedule and manual dispatch. The main Linux job downloads modules, installs and runs `govulncheck`, runs `go test -race ./...`, fuzzes six targets for 30 seconds each, runs the vector smoke program and runs vet. Race builds need a supported toolchain and platform. The vulnerability database changes independently of the repository.

```sh
go test -run='^$' -fuzz='^FuzzBuildMatchExpression$' -fuzztime=30s ./internal/db
go test -run='^$' -fuzz='^FuzzPackages$' -fuzztime=30s ./internal/extract/office
go test -run='^$' -fuzz='^FuzzXMLBodies$' -fuzztime=30s ./internal/extract/office
go test -run='^$' -fuzz='^FuzzRTF$' -fuzztime=30s ./internal/extract/rtf
go test -run='^$' -fuzz='^FuzzDOC$' -fuzztime=30s ./internal/extract/doc
go test -run='^$' -fuzz='^FuzzDOCStreams$' -fuzztime=30s ./internal/extract/doc
```

Reproduce a fuzz failure with the exact command Go prints. Keep the minimised, non-sensitive input as a regression case. Verify normal tests exercise it.

The extraction job runs on Linux amd64, Linux arm64 and Windows for PRs. Other triggers add macOS. The lint job checks PR titles and runs golangci-lint. See [release conventions](releases.md) for title examples.
