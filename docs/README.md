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

[Choose an interface and build the sample index](integrators/overview.md) before trying the examples.

| Task | Guide | Reference |
| --- | --- | --- |
| Read an index in process | [Go API](integrators/go-api.md) | [Public package](../pkg/indexerapi/) |
| Automate CLI calls | [JSON contracts and payloads](integrators/json-contracts.md) | [Field definitions](output-reference.md) |
| Schedule multiple writers | [Source lifecycle](integrators/source-lifecycle.md) | [Credential isolation](integrators/credentials.md) |
| Handle interrupted runs | [Failure and retry decisions](integrators/failure-semantics.md) | [Reconcile an attempt](integrators/source-lifecycle.md#reconcile-a-lost-response) |
| Implement an MCP client | [Tool calls and pagination](integrators/mcp-reference.md) | [Tool details](mcp.md#tools) |

## Contributors

[Set up a checkout](contributors/development.md), then [trace the write and read paths](contributors/architecture.md).

| Task | Guide | Related material |
| --- | --- | --- |
| Add a source | [Connector contract and runnable adapter](contributors/connectors.md) | [Source lifecycle](integrators/source-lifecycle.md) |
| Support a format | [Document extraction](contributors/extraction.md) | [Current readers](../internal/extract/) |
| Change persistence | [SQLite schema and publication](contributors/storage.md) | [Metadata](metadata.md) |
| Change search | [Retrieval and ranking](contributors/retrieval.md) | [Vector benchmarks](performance.md) |
| Verify a change | [Tests, fixtures and CI](contributors/testing.md) | [Contribution guidelines](../CONTRIBUTING.md) |
| Prepare a release | [Versioning and publication](contributors/releases.md) | [Build targets](../.goreleaser.yaml) · [Draft support matrix](support-matrix.md) |

For wider context, see the [platform overview](platform.md), [MCP integration decision](mcp-integration-decision.md) and [server entry point](../cmd/eris-mcp/README.md).

[Back to Eris](../README.md)
