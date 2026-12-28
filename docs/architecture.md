# Architecture and data flow

The [contributor architecture guide](contributors/architecture.md) contains the package diagram and indexing sequence. The links below preserve the original entry points.

## Design Summary

Read [how Eris indexes and serves documents](contributors/architecture.md) for the shared CLI, Go and MCP paths.

## Package Roles

See [package boundaries](contributors/architecture.md#package-boundaries), [connectors](contributors/connectors.md) and [document readers](contributors/extraction.md).

## Index Command Flow

Follow [an incremental write](contributors/architecture.md#trace-an-incremental-write) and [staged rebuild publication](integrators/source-lifecycle.md#stage-a-replacement-across-processes).

## Query Command Flow

Trace [retrieval and ranking](contributors/retrieval.md) and review the [vector benchmarks](reference/performance.md).

## Stats Command Flow

See [public reads](integrators/go-api.md#public-reads) and [stats output](reference/output.md#stats-output).

## Data Stores

See [SQLite schema and transactions](contributors/storage.md) and [metadata](reference/metadata.md).

## Embedding Resolution

See [provider precedence and identity](reference/embedding-providers.md#resolution-order).

## Output Contract Stability

See [JSON contracts](integrators/json-contracts.md) and [golden tests](contributors/testing.md#review-json-contract-changes).

## Related Docs

[Documentation index](README.md) · [MCP integration decision](decisions/mcp-integration.md)
