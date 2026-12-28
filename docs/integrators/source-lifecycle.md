# Manage source state across runs

[Documentation](../README.md#integrators) · [Integration overview](overview.md)

A source ID is the unit of refresh, deletion and reconciliation. Use a unique ID of up to 64 characters. Start with a letter or digit and use letters, digits, dots, underscores or hyphens. A positional folder gets `default`. Repeating a Confluence seed with the same ID on the command line adds a seed to that source.

Keep the ID and type stable. Changing the ID creates a different source. Stored document IDs include the source namespace. A rename can invalidate links and leave the previous source behind on a scoped run. Plan type changes as a full rebuild and refresh any stored references.

## Decide what the run owns

Using the [example configuration](overview.md#build-a-small-integration), choose exactly one operation.

| Operation after `eris index` | Selected content | Other sources |
| --- | --- | --- |
| `--config team.yaml` | Incrementally reconcile all configured sources | Unlisted sources and their state are deleted |
| `--config team.yaml --only team` | Refresh configured `team`. Repeat `--only` for additional IDs. | Preserved |
| `--db ./shared.db --scoped --source team:folder=./notes` | Reconcile the explicit source | Preserved |
| `--db ./shared.db --remove-source policy` | Delete the source, its stored state, text, chunks, FTS rows and vectors without reading the origin | Preserved |
| `--config team.yaml --rebuild` | Build and publish a replacement from all configured sources | Unlisted sources are absent from the replacement |

A positional path or `--source` replaces the configured list for that invocation. An unscoped run with just one explicit source can remove everything else. Scoped runs can still delete missing documents **within** the selected sources. Unknown `--only` IDs fail. Avoid changing embedding identity or switching between text-only and vector coverage for just part of an index.

```mermaid
flowchart TD
    A[Select sources] --> B{Read succeeds?}
    B -->|Source failure| C[Keep previous committed state]
    B -->|Yes or item warnings| D[Resolve each item using connector rules]
    D --> E{Scoped refresh?}
    E -->|Yes| F[Preserve unselected sources]
    E -->|No| G[Remove unlisted sources]
    F --> H[Prepare embeddings and write transaction]
    G --> H
    H -->|Rollback| C
    H -->|Commit| I[New documents and source state visible together]
    I --> J[Check freshness and exit status]
```

See [item and deletion rules](failure-semantics.md#what-happens-to-existing-content) before interpreting a successful run.

## Reconcile a lost response

```sh
eris index --config team.yaml --only team --attempt-id sync-204 --json
eris stats --config team.yaml --source team --json
```

1. Persist a unique attempt ID before starting the process. Record the intended database, selected IDs and start time. Without `--attempt-id`, Eris uses its generated run ID.
2. If the process stops reporting, establish whether it is still running. Wait for completion or reconcile after it stops. A progress event alone cannot prove success.
3. Read `source.attemptId` for each selected source using the second command or [SourceStateOf](go-api.md#public-reads). A match identifies the committed attempt. Check `runId` across sources, `outcome`, `warnings` and `hasFailures` before accepting it.
4. A different ID, missing state or failed lookup cannot establish that the job never committed. A later run can supersede it and removal deletes state. Consult your own job log before retrying. A repeated ID does not deduplicate execution.

The lookup returns the latest committed record even for a source with zero documents. It does not contact the origin, compute aggregate freshness or create a missing index. `indexedAt` identifies run start and `completedAt` records completion. GitHub can report `commitSha` and crawl-bearing sources can report `crawl`. Run `stats --fail-if-stale` separately from `stats --source`.

## Stage a replacement across processes

```mermaid
flowchart TD
    A[Live index] -->|rebuild-init| B[Empty replacement]
    B --> C[Fill selected sources with --staged]
    C --> D{Ready to publish?}
    D -->|More sources or retry| C
    D -->|rebuild-discard| E[Keep live index]
    D -->|rebuild-publish| F{Validation passes?}
    F -->|No| G[Keep both databases]
    G --> C
    F -->|Yes| H[Replacement becomes live]
```

```sh
eris index --config team.yaml --rebuild-init --json
eris index --config team.yaml --only team --staged --attempt-id job-18 --json
eris index --config team.yaml --only policy --staged --attempt-id job-19 --json
eris index --config team.yaml --rebuild-publish --json
eris stats --config team.yaml --source team --json
```

Each fill commits to the replacement. A live lookup still describes the published database until the final switch. Keep each fill response and verify attempt IDs on the live index after publication. Use [separate credential environments](credentials.md) and the same embedding identity. Publication checks source membership, types and compatible vectors. It cannot decide whether warnings are acceptable for your application.

Initialising again clears previous work. A one-shot rebuild also supersedes staging. While staging exists, ordinary updates and removal are refused. Retry a failed fill or abandon the replacement with `eris index --config team.yaml --rebuild-discard --json`. A failed validation preserves the live index and the replacement.
