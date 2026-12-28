# Eris documentation

[Run your first search](../README.md#try-it-with-one-document) · [Users](#users) · [Integrators](#integrators) · [Contributors](#contributors)

The `eris` CLI builds and queries a local SQLite index. The [Go API](../pkg/indexerapi/) and [MCP server](mcp.md) read that same index. Run `eris index` again when the source content changes.

## Users

Start with [installation](users/installation.md) and the [offline tutorial](users/quickstart.md). Both examples and expected results use the same two notes. You can then add a policy file and test a shared index.

| Task | Guide | Details |
| --- | --- | --- |
| Pick inputs | [Five source types](users/sources.md) | [Document formats and limits](usage.md#documents) |
| Set defaults | [Configuration](users/configuration.md) | [Annotated YAML](../config.example.yaml) |
| Refresh one source or the whole index | [Indexing](users/indexing.md) | [CLI options](usage.md#cli-usage) |
| Find a passage and read it | [Querying](users/querying.md) | [Examples](query-examples.md) · [Metadata](metadata.md) |
| Choose local or hosted vectors | [Embedding providers](users/embedding-providers.md) | [Provider recipes and flags](embedding-providers.md) |
| Connect an assistant | [MCP setup and verification](users/mcp.md) | [Tool reference](mcp.md#tools) · [Data flow](mcp-platform.md) |
| Schedule updates and manage backups | [Operations](users/operations.md) | [Freshness](operations.md#index-freshness-and-coverage) · [Sizing](usage.md#limitations-and-sizing-guidance) |
| Diagnose failures | [Troubleshooting](users/troubleshooting.md) | [Command output](output-reference.md) |

## Integrators

Choose an interface according to what your application needs to do.

| Interface | Use it for | Read next |
| --- | --- | --- |
| CLI | Run indexing jobs, refresh individual sources and consume JSON from any language | [Commands and examples](usage.md) · [Output contracts](output-reference.md) |
| Go | Search, read documents and sections, inspect statistics and check committed source state in process | [Go examples](usage.md#go-api) · [Public package](../pkg/indexerapi/) |
| MCP | Let an AI client search and retrieve content over stdio | [Tools](mcp.md#tools) · [Response reference](mcp.md#response-reference) |

For an indexing job, read about [source scope](usage.md#several-sources-in-one-index) before selecting a subset. Check the process exit code as well as [progress events](output-reference.md#progress-events-index---progress). A freshness check can fail after the index has been written.

## Contributors

Use the Go version specified in [go.mod](../go.mod). From the repository root, run `task build` to build both binaries and `task test` to run tests. See the [Taskfile](../Taskfile.yml) for local checks and the [CI workflow](../.github/workflows/ci.yml) for checks run on pull requests.

| Area | Documentation and code |
| --- | --- |
| System overview | [Platform](platform.md) · [Architecture and data flow](architecture.md) · [MCP integration decision](mcp-integration-decision.md) |
| Entry points | [CLI](../cmd/eris/) · [MCP server](../cmd/eris-mcp/README.md) · [Public Go API](../pkg/indexerapi/) |
| Ingestion | [Connector contracts](../connectors/README.md) · [Extraction](../internal/extract/) · [Indexing](../internal/indexer/) |
| Storage and retrieval | [Database](../internal/db/) · [Query engine](../internal/query/) · [Vector benchmarks](performance.md) |
| Delivery | [Contributing](../CONTRIBUTING.md) · [Release Please](../.github/workflows/release-please.yml) · [Publishing binaries](../.github/workflows/release.yml) · [Build targets](../.goreleaser.yaml) · [Draft support matrix](support-matrix.md) |

[Back to Eris](../README.md)
