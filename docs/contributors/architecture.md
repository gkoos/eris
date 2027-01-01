# How Eris indexes and serves documents

[Contributor guides](../README.md#contributors) · [Development](development.md) · [Testing](testing.md)

Eris has one writer interface, the `eris` CLI, and three ways to read an index. The CLI, Go callers and MCP server share the public read implementation. Start with [development setup](development.md) to build the commands locally.

## Package boundaries

The diagram follows the main indexing and search paths. The CLI and public API share configuration loading. During startup the CLI imports the format registrations. During indexing the service also calls the embedding provider directly.

```mermaid
flowchart TD
    CLI[cmd/eris] --> flags[internal/cli]
    flags --> svc[internal/service]
    svc --> ingest[internal/indexer]
    ingest --> origin[connectors]
    ingest --> extract[internal/extract]
    svc --> db[internal/db]
    svc --> api[pkg/indexerapi]
    mcp[cmd/eris-mcp] --> api
    app[Go application] --> api
    api --> query[internal/query]
    query --> db
    query --> embed[internal/embedding]
    query --> ranking[internal/ranking]
    ranking --> db
    db --> sqlite[(SQLite)]
```

| Package | Owns | Example change |
| --- | --- | --- |
| [cmd/eris](../../cmd/eris/) and [internal/cli](../../internal/cli/) | Startup, version, flag parsing, output and exits | A new command flag or JSON field |
| [internal/config](../../internal/config/) | File discovery, key validation, typed settings and precedence | A new optional YAML default |
| [internal/service](../../internal/service/) | Source selection, locks, indexing, removal, staged publication and read delegation | Refresh semantics |
| [connectors](../../connectors/) | Source discovery, native identities, bounded reads and scoped errors | A remote API client |
| [internal/indexer](../../internal/indexer/) | Source adapters, metadata, sections and chunks | A heading or source-key rule |
| [internal/extract](../../internal/extract/) | Parser registry, format readers and extraction outcomes | A document format |
| [internal/embedding](../../internal/embedding/) | Providers, input preparation, vector identity and capabilities | A model adapter |
| [internal/db](../../internal/db/) | Schema, transactions, persistence, locking and candidate searches | An indexed filter column |
| [internal/query](../../internal/query/) | Candidate retrieval and orchestration, facets, result shaping and expansion | Retrieval orchestration or pagination |
| [internal/ranking](../../internal/ranking/) | In-memory scoring: source weights, fusion, metadata priors and ordering | A scoring default or a prior |
| [pkg/indexerapi](../../pkg/indexerapi/) | Public settings and reads, database verification and typed responses | A public document field |
| [cmd/eris-mcp](../../cmd/eris-mcp/) | Stdio protocol, argument mapping, tool responses and paging | A new tool argument |

## Trace an incremental write

The following sequence follows [service.Index](../../internal/service/index.go) for a normal successful refresh. Rebuilds have an additional file publication step.

```mermaid
sequenceDiagram
    participant CLI as CLI
    participant S as Service
    participant I as Indexer
    participant E as Embeddings
    participant D as Database
    CLI->>S: Index request and source selection
    S->>D: Acquire locks and identify owned paths
    S->>I: Normalise and preflight sources
    S->>D: Open, check schema and begin run
    loop Each source
        S->>I: Load documents, warnings and gaps
        I-->>S: Document inputs and retention information
    end
    loop Each changed document
        S->>D: Plan document changes
        opt Vectors needed
            S->>E: Embed document inputs
            E-->>S: Vectors
        end
    end
    S->>D: Begin publication transaction
    S->>D: Apply plans, vectors and scoped deletions
    S->>D: Complete run and record source states
    S->>D: Read summary and commit
    S-->>CLI: Index response
    CLI->>CLI: Render output and check freshness
```

A run record can exist before any document changes commit. The service prepares provider calls before opening the publication transaction. A later failure can leave an incomplete run while readers still see the prior documents. The CLI can also return a stale-crawl failure after commit. Keep these cases distinct in [recovery logic](../integrators/failure-semantics.md).

## Trace a read

1. CLI handlers resolve flags and configuration. The MCP server resolves tool arguments and settings per request. Go applications can build a request directly.
2. [Public reads](../integrators/go-api.md) open the database under a shared lock and verify the schema. Statistics and document reads use their own access paths. A source lookup reads the latest committed result without rescanning the origin.
3. Search prepares a query vector when necessary, then retrieves and shapes candidates in a single read snapshot. Scoring is a separate in-memory step in [internal/ranking](../../internal/ranking/), which needs no database or provider. The [retrieval guide](retrieval.md) explains the order of operations.
4. Each adapter builds its own envelope. Keep [CLI contracts](../integrators/json-contracts.md) and [MCP responses](../integrators/mcp-reference.md) covered when changing shared types.

## Follow a change across packages

For a new metadata filter, trace discovery through the connector, document mapping, schema and SQL predicates, query request, CLI and MCP adapters. Test missing values and both retrieval channels. For a new reader, follow [extraction](extraction.md) and verify the [storage](storage.md) and [source retention](connectors.md) consequences. See the [MCP integration decision](../decisions/mcp-integration.md) for the rationale behind shared in-process reads.
