# Decide what to retry

[Documentation](../README.md#integrators) · [Integration overview](overview.md)

Check three things separately. Did the process finish? Did the intended attempt commit? Is the resulting content acceptable? A committed index can contain warnings or fail a later freshness check.

## Interpret the caller's signal

| Signal | What to do |
| --- | --- |
| CLI exit 0 | Validate the payload. For indexing, inspect each source's outcome, warnings and item counts. |
| CLI exit 2 | Check stderr and any complete stdout result. Validation, missing documents, indexing errors and freshness failures can share this code. |
| Process interrupted, timed out or output lost | State is uncertain. Wait until the writer stops, then [reconcile committed attempts](source-lifecycle.md#reconcile-a-lost-response). |
| Go returns an error | Check wrapped errors with `errors.Is`. Do not consume a response before checking the error. |
| MCP transport succeeds | Check `isError` before parsing the text as JSON. A tool error can be a successful protocol exchange. |

## What happens to existing content

The table assumes an existing compatible index. An individual failure can be part of a committed run. A source-wide failure before publication aborts the whole run, including changes prepared for other sources.

| Condition | Effect | Recovery |
| --- | --- | --- |
| Local item encrypted, corrupt, unsupported, unreadable or timed out | Earlier indexed text and vectors can be retained. New items have no previous text. | Repair access or content and refresh. Check skip reasons. |
| Local item intentionally excluded for size, non-text or no text | Its previous entry is removed on a successful refresh. | Check file eligibility and extraction limits. |
| Missing explicit file, wholly unreadable folder or invalid export manifest | Source fails. A missing explicit file is not an empty collection. | Restore the path or correct the manifest. |
| Listed export page exists but cannot be read | Previous text can remain. A missing or unsafe manifest path instead fails the source. | Repair the export and rerun after the crawler finishes. |
| Partial extraction with usable text | Available text is indexed with a warning. | Inspect partial document details. A warning alone does not imply `hasFailures`. |
| GitHub blob fails in isolation | Failed item is removed and `hasFailures` allows retry at the same commit. | Refresh the source again. Inspect `commitSha` and the failure flag. |
| Every eligible GitHub blob fails individually | The source can commit zero documents with `success_with_warnings`, the commit SHA and `hasFailures: true`. | Retry even when the branch has not moved. |
| GitHub tree truncated, branch or commit unavailable or source-wide outage | No new checkpoint or published changes. | Fix access or wait for recovery, then retry the source. |
| Direct Confluence page fails individually | The failed page can be removed. Incomplete discovery protects previously indexed pages not reached. | Check warnings and recrawl. Confirmed deletions can still apply. |
| Confluence seed failure, invalid credentials, outage or rate limiting aborts the source | Previous published content and source state remain. | Fix credentials or wait before retrying. |
| Jira issue fails on its own: its comment listing is unreadable for that issue or its body is not valid ADF | The failed issue is removed and `hasFailures` allows a retry at the same revision. | Refresh the source again. Inspect warnings and the failure flag. |
| Jira failed listing or pagination, invalid JQL, rejected credentials, outage or exhausted rate limiting aborts the source | Nothing is published or pruned. | Fix the query or credentials, or wait for recovery, then retry the source. |
| Embedding or write failure before commit | Changes roll back. A failed replacement build keeps the live index. | Correct the provider or storage problem. Reconcile if the response was lost. |

These distinctions are covered by the [local file](../../internal/service/files_failure_test.go), [GitHub](../../internal/service/github_source_test.go), [Confluence](../../internal/service/confluence_source_test.go) and [atomic indexing](../../internal/service/atomic_index_test.go) tests.

## Retry policy

- **Busy database.** Readers can coexist with incremental writes. Writers serialise and replacement needs exclusive access. Lock waits can take five seconds. For `indexerapi.ErrBusy`, use bounded backoff and respect the caller deadline. Use the same database path everywhere.
- **Missing document or section.** Check `ErrDocumentNotFound` or `ErrSectionNotFound`. Search again or refresh the section list. Avoid retrying a stale index number indefinitely.
- **Embedding mismatch.** Select the original provider identity or refresh all sources consistently. Lexical queries can still work. A partial refresh that would mix vector identities is rejected.
- **Schema mismatch.** Upgrade an older reader or back up and rebuild an older index. See [upgrade and recovery](../users/operations.md).
- **Failed staged publication.** A validation failure keeps the replacement. Complete missing fills or correct incompatible settings before publishing. Discard deliberately if starting over.
- **Stale crawl.** `--fail-if-stale` compares stored crawl completion with indexing start. The write, JSON and `finished` event can all precede exit 2. Wait for a stable export before refreshing again. A later export cannot be detected until Eris reads it.

A committed source outcome is `success` or `success_with_warnings`. State records the latest commit, so a source-wide failure can leave an earlier success visible. Always compare the requested attempt ID first.
