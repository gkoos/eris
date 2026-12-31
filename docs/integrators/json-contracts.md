# Consume CLI JSON

[Documentation](../README.md#integrators) · [Integration overview](overview.md)

Use `--json` for the final result. Capture stdout, stderr and the exit code separately. Drain both pipes concurrently for long-running jobs. Eris can print a complete result and still exit 2 after a freshness check. A validation failure may produce no JSON at all.

## Dispatch by command and version

`schemaVersion` is a string scoped to the command. It is independent of the Eris release and SQLite schema. The table links to full captures from the [sample collection](overview.md#build-a-small-integration). Append `--config team.yaml --json` to each invocation. Absolute paths were normalised to `/work/`. IDs, timestamps and scores vary by run.

| Arguments after `eris` | `command` | Version | Example and distinguishing fields |
| --- | --- | --- | --- |
| `index --progress --attempt-id job-17` | `index` | `"2"` | [Index](examples/index.json) has `sources`, `documents`, `embedding` and `dbStats` |
| `stats` | `stats` | `"2"` | [Aggregate](examples/stats.json) has `stats` |
| `stats --source team` | `stats` | `"2"` | [Latest commit](examples/source.json) has `source` |
| `query --q deployment --group document --facets source --limit 1 --explain` | `query` | `"2"` | [Search](examples/query.json) has `results`, `request`, `count`, `total` and `pagination` |
| `document --id team/deploy.txt` | `document` | `"2"` | [Whole document](examples/document.json) has `document.content` and `document.sections` |
| `document --id team/deploy.txt --section 0` | `document` | `"2"` | [Section](examples/section.json) has `section.text` and `section.document` |
| `index --rebuild-init` | `rebuild-init` | `"2"` | [Initialise](examples/init.json) reports `replaced` |
| `index --only team --staged --attempt-id job-18` | `index` | `"2"` | [Fill](examples/staged.json) sets `staged` and `scoped` |
| `index --rebuild-publish` | `rebuild-publish` | `"2"` | [Publish](examples/publish.json) lists `sources` |
| `index --rebuild-discard` | `rebuild-discard` | `"2"` | [Discard](examples/discard.json) reports `discarded` |
| `index --remove-source policy` | `remove-source` | `"2"` | [Removal](examples/remove.json) identifies the source and remaining document count |

These are independent examples. Publication requires a fill for **both** sources. Discard acts on an existing replacement. Removal changes the live collection. Follow the [operation sequence](source-lifecycle.md) when reproducing them.

## Read a committed attempt in PowerShell

Run immediately after the initial `job-17` index operation. This consumer accepts additional fields but requires the expected envelope, source and attempt. It applies a strict application policy to warnings.

```powershell
$raw = & eris stats --config team.yaml --source team --json
$code = $LASTEXITCODE
if ($code -ne 0) { throw "Source lookup failed ($code)" }
$reply = ($raw -join "`n") | ConvertFrom-Json -ErrorAction Stop
if ($reply.command -cne 'stats' -or $reply.schemaVersion -isnot [string] -or
    $reply.schemaVersion -cne '2' -or $reply.source.sourceId -cne 'team') {
  throw 'Unexpected source response'
}
if ($reply.source.attemptId -cne 'job-17') { throw 'Reconcile attempt' }
if ($reply.source.outcome -cne 'success' -or $reply.source.hasFailures) {
  throw 'Review the committed source warnings'
}
$reply.source.runId
```

## Interpret a result

- Validate the expected variant as well as the version. Preserve exact key case. For example, `request.Text` uses a capital letter and `results[].chunkText` uses lower camel case.
- `documents` in an index response counts changes in this run. `dbStats.documents` counts documents stored. A skipped unchanged item is different from a file skipped during extraction.
- A search can return one row with `count: 1` and `total: 2`. Use `count` for this page. Facets count distinct documents in the matching set. Do not sum overlapping buckets to reconstruct `total`.
- Treat missing optional metadata as unknown. Expect optional fields such as `canonicalUrl`, `facets`, `sourceWeight`, `scoped` and `staged` to be absent when unused. Ignore additive keys. Reject an unsupported version before acting on a result.
- `explain` contains diagnostic strings. Avoid parsing their wording. The request echo omits embedding settings and priors, so it cannot reproduce a run on its own.

## Stream progress separately

[Example JSON lines](examples/progress.jsonl) show the event subset from stderr. Decode one line at a time. Preserve ordinary diagnostics such as the version banner separately. A direct Confluence crawl can report pages and warnings before `start`.

| Event | Interpretation |
| --- | --- |
| `crawl` | A page status or discovery warning from a direct Confluence crawl |
| `start` | `total` counts documents to process. Zero counters can be omitted. |
| `document` | `documentId`, `sourceId`, `status`, `done` and `total` describe work in progress |
| `finished` | `summary` reports writes. A staged fill has only changed the replacement. Freshness checks may still fail. |

Never interpret an interrupted stream as a rollback. [Reconcile the attempt](source-lifecycle.md#reconcile-a-lost-response) and use the [field reference](../reference/output.md) for the full command schemas.

## Remote result examples

These illustrative excerpts show selected fields of a single `results[]` entry from CLI query or MCP search. Both can share a container key. Use `sourceId` to disambiguate them and return the complete `documentId` when fetching text.

**Jira Cloud**

```json
{
  "sourceId": "issues",
  "sourceType": "jira",
  "documentId": "issues/10042",
  "externalId": "10042",
  "title": "ENG-42 — Fix deployment",
  "containerKey": "ENG",
  "sourceUrl": "https://acme.atlassian.net/browse/ENG-42",
  "revision": "2026-12-01T09:00:00Z",
  "metadata": {
    "attributes": {"issueKey": "ENG-42", "priority": "High", "labels": ["api"]}
  }
}
```

**Direct Confluence crawl**

```json
{
  "sourceId": "wiki",
  "sourceType": "confluence",
  "documentId": "wiki/acme.atlassian.net/123",
  "externalId": "acme.atlassian.net/123",
  "containerKey": "ENG",
  "revision": "7",
  "metadata": {
    "attributes": {"depth": 0, "isSeed": true, "linksIn": 0, "linksOut": 3}
  }
}
```

Keep `revision` as a string. An explicit zero link count differs from an omitted count. See [connector attributes](../reference/metadata.md#connector-attributes) for supported filters.
