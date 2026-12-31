# SQLite storage and publication

[Contributor guides](../README.md#contributors) · [Development](development.md) · [Testing](testing.md)

Start with [the schema and document plans](../../internal/db/db.go), [transaction helpers](../../internal/db/tx.go) and [the indexing service](../../internal/service/index.go). The database is an implementation detail. Applications should use the [public read API](../integrators/go-api.md) or [CLI contracts](../integrators/json-contracts.md).

## Data model

Solid relationships below follow foreign keys. Dotted relationships are logical associations maintained by the application. A source can have a committed result with no documents.

```mermaid
erDiagram
    runs ||--o| embedding_runs : records
    runs ||..o{ source_state : published
    source_state ||..o{ documents : identifies
    documents ||--o{ sections : contains
    documents ||--o{ chunks : owns
    sections ||--o{ chunks : groups
    chunks ||--o{ embeddings : has
    chunks ||..o| chunks_fts : indexes
```

| Table | Identity and responsibility |
| --- | --- |
| `runs` | Run ID, start, optional completion and mode. A started run can fail before completion. |
| `embedding_runs` | Run ID links to provider identity, dimensions and capability. |
| `source_state` | Source ID selects the latest committed run and attempt, outcome, warnings, optional Git commit and crawl fields. |
| `documents` | Source-qualified document ID, source and page identifiers, full content, hashes and metadata. |
| `sections` | Document ID plus section index, with breadcrumb and text. Section numbering can change on a new revision. |
| `chunks` | Chunk ID, parent document and section, position, text, hash and breadcrumb. |
| `embeddings` | Chunk ID plus identity name, with dimension and vector bytes. |
| `chunks_fts` | FTS5 virtual table over text, title and section. The chunk ID is stored unindexed. |

Foreign-key cascades cover sections, chunks and vectors. Keep FTS rows in sync explicitly. A document update can also change searchable title or section context. When changing metadata, consider filter predicates, document fingerprints, embedding context and the [metadata contract](../reference/metadata.md).

## What commits together

1. The service starts a run and reads the selected sources. It tracks current items and previous documents that must survive unreadable inputs or gaps.
2. `PlanDocument` determines which content and metadata need updating. Document embeddings are prepared before the publication transaction. Retained content needs compatible vectors as well.
3. `db.InTransaction` applies the plans, vector updates and deletions. A scoped refresh limits deletion to selected IDs. Full runs also remove unlisted source states. The transaction records embedding information, marks the run complete, records per-source outcomes and reads summary data.
4. An error during publication rolls the transaction back. A started but incomplete run can remain. Use [source state](../../internal/db/source_state.go) to establish what committed. Aggregate crawl freshness is computed from the contributing sources.

On a rebuild, publication to the work database and replacement of the live database are separate operations. [Replacement helpers](../../internal/db/rebuild.go) handle files and SQLite sidecars. A staged fill only updates the replacement. See [the lifecycle diagrams](../integrators/source-lifecycle.md).

## Concurrency rules

- WAL allows readers to keep using the index during an incremental write. [Read snapshots](../../internal/db/tx.go) keep candidate selection, facets and expansion consistent.
- [Path-based locks](../../internal/db/lock.go) coordinate participating processes. Shared access uses `<db>.lock`. A rebuild needs exclusive access when replacing live files. Incremental writes and removal also use `<db>.writer.lock` to serialise writers.
- Treat the database path consistently. Symlink aliases and direct external database writes can bypass coordination. Avoid holding SQLite transactions across network calls.

## Changing the schema

The current version is 5 in `PRAGMA user_version`. `Migrate` initialises an empty unversioned database and accepts the current version. It refuses other existing schemas. `Verify` checks compatibility on reads. Neither the release tag nor CLI JSON version determines SQLite compatibility.

Schema 5 stores the normalized document fields (`external_id`, `container_key`, `revision`) and the connector attributes as one JSON object in `attributes_json`, replacing the per-field `page_id`, `space_key`, `blob_sha`, `version`, `depth`, `is_seed`, `link_in`, `link_out` and `crawled_at` columns. The crawl filters, the crawl priors and the coverage report read the attributes through `json_each` on the bound key and type, and only for the crawl source types.

For a schema change, update initialisation and all affected reads, writes, retained-document copies, FTS cleanup and test fixtures. Decide whether a rebuild is required and document the upgrade path. Test both older and newer schema refusals, rollback and a failed file swap using [rebuild tests](../../internal/db/rebuild_test.go) and [atomic indexing tests](../../internal/service/atomic_index_test.go).
