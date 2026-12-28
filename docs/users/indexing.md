# Build and refresh an index

[Documentation](../README.md#users) · [First search](quickstart.md) · [Troubleshooting](troubleshooting.md)

Two choices determine what changes. **Scope** selects the sources Eris can change. **Rebuild** controls whether Eris constructs a replacement database. An incremental run can still delete content.

## Pick the right command

These commands assume the [two-source configuration](configuration.md).

| Goal | Command | What happens to other sources |
| --- | --- | --- |
| Create or refresh the whole collection | `eris index --config team.yaml` | Sources absent from the list are removed |
| Refresh a configured source | `eris index --config team.yaml --only team` | Other sources are preserved |
| Refresh an explicit path | `eris index --db ./shared.db --scoped --source team:folder=./notes` | Other sources are preserved |
| Inspect a committed result | `eris stats --config team.yaml --source team` | Reads stored state without contacting the origin |
| Remove one source | `eris index --db ./shared.db --remove-source policy` | Deletes the policy documents, chunks and vectors only |

The explicit path example assumes default embedding settings. Use `--config team.yaml` when settings differ. Repeat `--only` to select several IDs. Within the selected sources, deletions still apply. If you remove a source permanently, remove its entry from the configuration too, or the next complete run will add it back.

## Follow a refresh

```sh
eris index --config team.yaml --only team --progress --json
eris stats --config team.yaml --json
```

Progress goes to standard error. The final JSON goes to standard output. Check the exit code, then review the document counters, source warnings and partial reads. Unchanged local files can be skipped by modification time. After a scoped refresh, the policy document should still appear in the statistics.

- A local document that becomes unreadable can retain its earlier text. A file deliberately excluded for size or lack of text can lose its old copy.
- Remote sources have [different retry and deletion rules](sources.md). Check the outcome even when the process succeeds.
- `--skip-embeddings` builds a text-only index. Query it with `--mode lexical`. A scoped refresh cannot leave incompatible or incomplete vectors across sources.

## Rebuild an index

Use a rebuild when Eris requests a schema upgrade, when extraction or chunking changes, or when local timestamps conceal changes. First check that the configuration lists every required source. Stop active clients and allow disk space for both databases.

```sh
eris index --config team.yaml --rebuild
eris stats --config team.yaml
eris query --config team.yaml --q deployment
```

Eris builds a replacement alongside the original and switches it in after successful publication. A failed build preserves the live index. Where the existing schema permits, unreadable documents can carry over even on rebuild. A rebuild cannot be scoped.

Changing embedding identity usually needs a complete refresh of every source. For isolated credentials, use a [staged rebuild](operations.md#rebuild-with-separate-credentials).

[Next: search the index](querying.md)
