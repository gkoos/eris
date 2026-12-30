# Troubleshoot Eris

[Documentation](../README.md#users) · [First search](quickstart.md)

Start with the exact database used by the failing command. Substitute your own path and a term known to appear in a document.

```sh
eris --version
eris stats --db ./demo.db --json
eris query --db ./demo.db --mode lexical --q deployment
```

If lexical search works, check filters and embedding settings before rebuilding. For a configured index, use `--config team.yaml` consistently.

## Indexing problems

| Symptom | Check and recovery |
| --- | --- |
| Missing database or unexpected document count | Compare the path printed by indexing with the read command. A folder defaults to a database inside that folder. Use `--db` explicitly. |
| Unknown YAML key or missing config | Check `ERIS_CONFIG`, the working directory and [supported keys](configuration.md). Remove typos and check list indentation. |
| Export fails validation | Finish the export, check `metadata.json` and verify the files referenced by `local_path`. Explicitly choose `folder` for unrelated JSON. |
| Source unavailable | Verify the path, branch, commit or seed URL, then the [credentials](sources.md) available to the indexing process. Read `eris stats --config team.yaml --source team` to see the last committed attempt. |
| Old text remains | Check file modification times and warnings. An unreadable local file can keep previous text. Repair the file and refresh. Use a full rebuild if timestamps stayed unchanged. |
| Content disappeared after a refresh | Check whether an unscoped command omitted a source. Rerun the full configuration or restore a backup. Use `--only` for future partial refreshes. |
| Busy database | Wait for writers and stop active clients before a rebuild. Avoid deleting lock files during use. |
| Staged rebuild pending | [Complete or discard the replacement](operations.md#rebuild-with-separate-credentials) before an ordinary run. |
| Schema mismatch | Use compatible binaries. Back up first and rebuild an older index with all original sources. If the index is newer than the reader, upgrade the reader. |
| Stale index after a successful write | Wait for the crawler to finish and check system clocks. Refresh again and inspect the [stored timestamps](operations.md#schedule-a-refresh). |

## Search and MCP problems

| Symptom | Check and recovery |
| --- | --- |
| No results | Drop filters and try one exact word. Inspect metadata coverage before adding space, author or date restrictions. Use dates like `2026-01-31`. |
| Poor synonym matching | The default provider uses word overlap. Compare a [semantic provider](embedding-providers.md) on a separate index. |
| Embedding mismatch | Compare the stored identity in stats with provider, model, dimension, prefixes and context. Restore matching settings or refresh every source together. |
| Missing vector channel | If embeddings were skipped, use lexical search or refresh all sources with embeddings enabled. |
| MCP cannot launch | Use the full executable path and check that the server process can read the database and create lock files in its directory. |
| Assistant returns different results | Compare `eris.stats` with CLI statistics. Check `ERIS_DB`, `ERIS_CONFIG` and any client overrides. [Verify the tool sequence](mcp.md#verify-a-complete-lookup). |

When reporting an issue, include the version, operating system, source type, redacted command, exit code and relevant warnings. Remove tokens, private text and sensitive paths.
