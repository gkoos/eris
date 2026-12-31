# Eris CLI reference

[Documentation](../README.md#reference) · [First search](../users/quickstart.md) · [JSON output](output.md) · [Configuration](../users/configuration.md)

Run `eris help` (`-h`, `--help`) for the command summary. `eris version` (`-v`, `--version`) prints the build version without opening a database. Local builds default to `dev`.

| Command | Purpose | Example |
| --- | --- | --- |
| [index](#index) | Create, update or replace an index | `eris index ./notes --db ./demo.db` |
| [query](#query) | Rank passages or documents | `eris query --db ./demo.db --q deployment` |
| [stats](#stats) | Check coverage or a committed source | `eris stats --db ./demo.db --json` |
| [document](#document) | Read indexed text | `eris document --db ./demo.db --id default/deploy.txt` |

## Shared options

| Option | Behaviour |
| --- | --- |
| `--config FILE` | Load this file. Otherwise try `ERIS_CONFIG`, then `config.yaml` in the working directory. A named file must exist. |
| `--db PATH` | Override `db.path`. Read commands default to `./eris.db`. Indexing a folder or export defaults to `eris.db` inside it. Specify the database for a file, remote source or multiple sources. |
| `--json` | Write a single result to stdout on success. The version banner, diagnostics and progress go to stderr. |

Flags below show built-in defaults. Configuration can change query and embedding defaults. Quote values with spaces. Use boolean flags alone to enable them or write `--progress=false`. Repeatable options can be supplied more than once.

## Index

```text
eris index [PATH] [OPTIONS]
eris index --source ID[:TYPE]=LOCATION [--source ...] [OPTIONS]
eris index --config FILE [--only ID ...] [OPTIONS]
```

Without a path or source flags, Eris uses configured sources. An ordinary unscoped run with no configured sources falls back to the current directory. A positional path uses the source ID `default`. A path and explicit source flags are mutually exclusive.

**A normal refresh reconciles the whole collection.** Sources omitted from the effective list are removed. For a partial update use `--only` or `--scoped`.

| Option | Effect |
| --- | --- |
| `--source SPEC` | Repeatable. Replaces the configured list. Use the forms below. |
| `--only ID` | Repeatable. Select configured IDs and imply scoped refresh. Unknown IDs fail. Omit the positional path and `--source`. |
| `--scoped` | Restrict updates and deletions to selected sources. Requires an explicit or configured selection. |
| `--attempt-id ID` | Record a caller-supplied correlation ID. Defaults to the generated run ID. Reusing an ID does not suppress a run. |
| `--progress` | Emit [JSON progress events](../integrators/json-contracts.md#stream-progress-separately) on stderr alongside diagnostics. |
| `--fail-if-stale` | Exit 2 when stored crawl completion is later than indexing start. A write can already have committed. |
| `--skip-embeddings` | Index text without vectors. Search that index with `--mode lexical`. |
| `--rebuild` | Build a replacement from all selected sources. Incompatible with scoped selection. |

### Source specifications

| Type | Example value for `--source` |
| --- | --- |
| Auto-detect local input | `notes=./notes` |
| Single file | `guide:file=./notes/deploy.txt` |
| Recursive folder | `team:folder=./notes` |
| Export with manifest | `archive:confluence2md=./output` |
| GitHub branch | `handbook:github=acme/handbook@main` |
| GitHub commit (pinned) | `handbook:github=acme/handbook@9f1c2e7a4b6d8e0f3a5c7e9b1d3f5a7c9e1b3d5f` |
| Confluence Cloud seed | `wiki:confluence=https://acme.atlassian.net/wiki/spaces/DOCS/pages/123/Page` |
| Jira Cloud site and JQL | `'eng:jira=https://acme.atlassian.net\|project = ENG'` |

Repeat a Confluence ID to add seed URLs to that crawl. Other IDs must be unique. A full 40-character commit SHA after `@` pins the source to that commit instead of naming a branch. See [source setup](../users/sources.md) and [credential scope](../integrators/credentials.md).

### Removal and staged rebuilds

Choose one operation per invocation. Use `--db` or a configured `db.path`. For a staged rebuild keep the same database and provider settings across processes.

| Arguments after `eris index` | Effect |
| --- | --- |
| `--remove-source ID` | Remove one stored source without contacting its origin. Cannot be combined with source selection or rebuild operations. |
| `--rebuild-init` | Initialise a replacement, clearing any previous staging work. |
| `--config FILE --only ID --staged` | Fill the replacement for one or more configured IDs. Repeat `--only` as needed. Omit explicit `--scoped`. |
| `--config FILE --rebuild-publish` | Validate the replacement against the configured source list and switch it into service. |
| `--rebuild-discard` | Abandon the replacement without changing the live index. |

Initialisation, publication and discard reject paths and source selectors. A pending replacement blocks ordinary refresh and removal. A one-shot rebuild supersedes it. See [staged publication](../integrators/source-lifecycle.md#stage-a-replacement-across-processes).

## Query

```text
eris query --q TEXT [OPTIONS]
```

Supply nonempty `--q` text. Search terms can match different passages. For phrase syntax and matching rules see [lexical search](metadata.md#the-lexical-query).

### Ranking and results

| Option | Default and accepted values |
| --- | --- |
| `--mode MODE` | `hybrid` (default), `lexical` or `vector` |
| `--lexical-only` | Force lexical retrieval without an embedding provider |
| `--fusion METHOD` | `weighted` (default) or `rrf` for hybrid retrieval |
| `--alpha N` | Lexical weight, 0 through 1. Default 0.70 |
| `--rrf-k N` | Positive rank constant, default 60 |
| `--candidate-k N` | Positive candidates per channel, default 50 |
| `--top-k N` | Positive ranked result cap, default 10 |
| `--offset N`, `--limit N` | Nonnegative row offset and page size. Both default to 0. A zero limit uses top K. The top K cutoff applies before the offset. |
| `--max-per-page N` | Cap chunks per document before top K. Zero means unlimited. |
| `--group document` | Return one best chunk per document. By default each hit is a chunk. |
| `--facets LIST` | Comma-separated `container`, `author`, `source`. Count documents before top K. |
| `--expand N` | Include N adjacent chunks on each side. Default 0. |
| `--source-weight ID=N` | Repeatable per-source multiplier from 0.000001 to 1000000. Overrides the configured weight for that ID. |
| `--priors LIST` | Comma-separated `recency`, `authority`, `seed`, `depth`, `richness`. Empty disables priors. |
| `--prior-strength N` | Relative adjustment bound from 0 to 1. Zero selects 0.15 when priors are active. |
| `--recency-half-life AGE` | Age such as `90d` or `6w`. Zero duration selects 180 days. |
| `--explain` | Include human-readable ranking diagnostics. |

### Filters

| Option | Matches |
| --- | --- |
| `--source ID`, `--container KEY` | Repeatable. Any specified ID within the source filter and any specified key within the container filter. |
| `--host HOST`, `--external-id ID`, `--parent ID`, `--attributes JSON` | Site host, the source's own document id, direct children of a parent, or exact attribute matches |
| `--author NAME` | Creator or last modifier |
| `--created-by NAME`, `--modified-by NAME` | Creator only or last modifier only |
| `--depth-min N`, `--depth-max N` | Inclusive nonnegative crawl depth bounds. Minimum cannot exceed maximum. Only crawl pages with a reported depth qualify |
| `--seed-only`, `--has-attachments` | Require seed status or attachments respectively |
| `--from DATE`, `--to DATE` | Last-modified date bounds in `YYYY-MM-DD` format |
| `--updated-since AGE` | Last-modified cutoff such as `30d`, `2w` or `12h` |

Combine filters to narrow the matching set. Check [metadata coverage](metadata.md#freshness-and-coverage) and [worked queries](../users/query-examples.md) when a filter returns nothing.

## Embedding options

Both `index` and `query` accept these options. `eris index --embedding list` lists registered providers. The offline default is `bow-local`. Match indexing and query identities for vector or hybrid retrieval.

| Option | Meaning |
| --- | --- |
| `--embedding ID`, `--embedding-model NAME`, `--embedding-dim N` | Provider, model and dimension |
| `--embedding-base-url URL`, `--embedding-path PATH` | HTTP endpoint base and request path |
| `--embedding-api-key-env VAR` | Name of the environment variable holding the key |
| `--embedding-auth-header NAME`, `--embedding-auth-scheme SCHEME` | Authentication header and scheme. Use `none` for a raw key. |
| `--embedding-header KEY=VALUE`, `--embedding-query-param KEY=VALUE` | Repeatable extra headers and URL parameters |
| `--embedding-document-prefix TEXT`, `--embedding-query-prefix TEXT` | Prefix document inputs or queries |
| `--embedding-context LIST` | Comma-separated document fields `title`, `space`, `section` |
| `--embedding-batch-size N` | Inputs per request, default 64 subject to provider limits |
| `--embedding-timeout DURATION` | Per-request timeout, default `45s` |
| `--embedding-max-retries N` | Retries after the initial attempt. Default 3. Use -1 to disable. |

See [provider flags and environment variables](embedding-providers.md#flag-and-environment-reference) for configuration details.

## Stats

```text
eris stats [--fail-if-stale] [OPTIONS]
eris stats --source ID [OPTIONS]
```

The aggregate response includes counts, vector readiness and available crawl and metadata summaries. `--source ID` reads the most recent committed state for one source. It cannot be combined with `--fail-if-stale`. The freshness check only compares recorded timestamps.

## Document

```text
eris document --id DOCUMENT_ID [--section N] [OPTIONS]
```

Use a query result's `documentId` for `--id`. Omit `--section` to read the full document and its section list. Pass its nonnegative `sectionIndex` to read a single section. Section numbers can change with each revision.

## Exit status

Successful commands return 0. Usage, configuration, missing document, database and freshness errors can all return 2. Check stderr and [committed source state](../integrators/failure-semantics.md) before retrying. See [machine-readable responses](../integrators/json-contracts.md).
