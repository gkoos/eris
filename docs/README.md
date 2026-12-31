# Eris documentation

[Run your first search](../README.md#try-it-with-one-document) · [Users](#users) · [Integrators](#integrators) · [Contributors](#contributors) · [Reference](#reference)

The `eris` CLI builds and queries a local SQLite index. The [Go API](../pkg/indexerapi/) and [MCP server](reference/mcp.md) read that same index. Run `eris index` again when the source content changes.

## Users

Start with [installation](users/installation.md) and the [offline tutorial](users/quickstart.md). Both examples and expected results use the same two notes. You can then add a policy file and test a shared index.

| Task | Guide | Details |
| --- | --- | --- |
| Pick inputs | [Compare six source types](users/sources.md#compare-sources) · [Jira Cloud](users/sources.md#jira-cloud) | [Document formats and limits](reference/supported-formats.md) |
| Set defaults | [Configuration](users/configuration.md) | [Annotated YAML](../config.example.yaml) |
| Refresh one source or the whole index | [Indexing](users/indexing.md) | [CLI options](reference/cli.md) |
| Find a passage and read it | [Querying](users/querying.md) | [Examples](users/query-examples.md) · [Metadata](reference/metadata.md) |
| Choose local or hosted vectors | [Embedding providers](users/embedding-providers.md) | [Provider recipes and flags](reference/embedding-providers.md) |
| Connect an assistant | [MCP setup and verification](users/mcp.md) | [Tool reference](reference/mcp.md#tools) · [Data flow](platform.md#data-flow) |
| Schedule updates and manage backups | [Operations](users/operations.md) | [Freshness](reference/metadata.md#freshness-and-coverage) · [Sizing](reference/performance.md#estimate-storage) |
| Diagnose failures | [Troubleshooting](users/troubleshooting.md) | [Command output](reference/output.md) |

## Integrators

[Choose an interface and build the sample index](integrators/overview.md) before trying the examples.

| Task | Guide | Reference |
| --- | --- | --- |
| Read an index in process | [Go API](integrators/go-api.md) | [Public package](../pkg/indexerapi/) |
| Automate CLI calls | [JSON contracts and payloads](integrators/json-contracts.md) | [Field definitions](reference/output.md) |
| Schedule multiple writers | [Source lifecycle](integrators/source-lifecycle.md) | [Credential isolation](integrators/credentials.md) |
| Handle interrupted runs | [Failure and retry decisions](integrators/failure-semantics.md) | [Reconcile an attempt](integrators/source-lifecycle.md#reconcile-a-lost-response) |
| Implement an MCP client | [Tool calls and pagination](integrators/mcp-reference.md) | [Tool details](reference/mcp.md#tools) |

## Contributors

[Set up a checkout](contributors/development.md), then [trace the write and read paths](contributors/architecture.md).

| Task | Guide | Related material |
| --- | --- | --- |
| Add a source | [Connector contract and runnable adapter](contributors/connectors.md) | [Source lifecycle](integrators/source-lifecycle.md) |
| Support a format | [Document extraction](contributors/extraction.md) | [Current readers](../internal/extract/) |
| Change persistence | [SQLite schema and publication](contributors/storage.md) | [Metadata](reference/metadata.md) |
| Change search | [Retrieval and ranking](contributors/retrieval.md) | [Vector benchmarks](reference/performance.md) |
| Verify a change | [Tests, fixtures and CI](contributors/testing.md) | [Contribution guidelines](../CONTRIBUTING.md) |
| Prepare a release | [Versioning and publication](contributors/releases.md) | [Build targets](../.goreleaser.yaml) · [Compatibility](reference/compatibility.md) |

For wider context, see the [platform overview](platform.md), [MCP integration decision](decisions/mcp-integration.md) and [server entry point](../cmd/eris-mcp/README.md).

## Reference

| Look up | Reference |
| --- | --- |
| Command syntax, options, defaults and exclusions | [CLI](reference/cli.md) · [Output fields](reference/output.md) |
| Source metadata, filters and ranking | [Metadata](reference/metadata.md) · [Worked queries](users/query-examples.md) |
| File extensions, extraction limits and omissions | [Supported formats](reference/supported-formats.md) |
| Operating systems, architectures and version checks | [Compatibility](reference/compatibility.md) |
| Database size and vector benchmarks | [Performance](reference/performance.md) |
| Model options and environment variables | [Embedding providers](reference/embedding-providers.md) |
| MCP tool arguments and response fields | [MCP reference](reference/mcp.md) · [Integration decision](decisions/mcp-integration.md) |

[Back to Eris](../README.md)
