# Integrate Eris

[Documentation](../README.md#integrators)

Use the CLI to publish an index. Then choose a read interface that fits your application. All three interfaces work with a local SQLite database.

| Interface | Write operations | Read operations | Boundary |
| --- | --- | --- | --- |
| [CLI JSON](json-contracts.md) | Index, scope, rebuild, remove | Query, stats, source state, document, section | One process per command, JSON on stdout |
| [Go API](go-api.md) | None | Query, stats, source state, containers, document, section | Typed calls in the host process |
| [MCP](mcp-reference.md) | None | Search, facets, sources, containers, stats, document, section | Local stdio server, JSON inside tool result text |

The read interfaces need filesystem access to the database and its lock files. An MCP client can ask for source counts. To determine whether a specific indexing attempt committed, use CLI or Go source state.

## Build a small integration

1. [Install Eris](../users/installation.md). In a new directory create `notes/deploy.txt` containing “After deployment, run the smoke tests.” and `policy.txt` containing “Deployment requires approval.”
2. Save the following as `team.yaml`. Run the examples from that directory with default environment settings.

```yaml
db:
  path: ./shared.db
sources:
  - id: team
    type: folder
    path: ./notes
  - id: policy
    type: file
    path: ./policy.txt
embedding:
  provider: bow-local
query:
  mode: hybrid
  top_k: 5
  candidate_k: 30
  source_weights:
    - id: policy
      weight: 1.25
```

3. Publish the collection and check both the run and the stored result.

```sh
eris index --config team.yaml --attempt-id job-17 --progress --json
eris stats --config team.yaml --source team --json
eris query --config team.yaml --q deployment --group document --facets source --json
```

Expect `source.attemptId` to be `job-17` and matches from both sources. Use `documentId` from a search result to read the stored document. A source ID such as `team` names a collection. A document ID such as `team/deploy.txt` identifies an item within it. Keep returned IDs intact.

## Moving to a scheduled job

- Decide whether the job owns the entire index or [only selected sources](source-lifecycle.md). A full refresh can remove other sources.
- Give the writer the [credentials](credentials.md) for this run. Keep the reader's environment separate.
- Record a unique attempt ID, selected sources, database path and exit status. Read [failure semantics](failure-semantics.md) before implementing retries.
- Pin the tested binary and Go module versions. Before upgrading, exercise your parser with the [example payloads](json-contracts.md), then check a copy of the index. Database, JSON and release versions have different meanings.
