# `eris-mcp` - MCP Server for Eris Indexes

[Documentation](../README.md#reference) · [CLI reference](cli.md)

> **Formerly known as `confluence2md-mcp`.** The project was renamed to **eris-mcp** in v1.0.0 and moved into the [eris repository](https://github.com/gkoos/eris) as `cmd/eris-mcp`; releases are published with the [eris releases](https://github.com/gkoos/eris/releases).

MCP server that exposes [eris](https://github.com/gkoos/eris) search to any MCP-compatible AI client. Runs as a local stdio server, queries a SQLite index built from [confluence2md](https://github.com/gkoos/confluence2md) exports, folders of Markdown/text files or PDF/Office/RTF documents, and returns ranked results with score metadata.

## Part of the Eris Platform

See the [platform overview](../platform.md) and [MCP client integration guide](../integrators/mcp-reference.md).

## Requirements

Install matching binaries and build an index with the [compatible schema](compatibility.md). The server reads all six [source types](../users/sources.md) from that database.

## Environment Variables

| Variable | Required | Description |
|---|---|---|
| `ERIS_DB` | recommended | Path to the SQLite DB file. Overrides `db.path` of the configuration file; falls back to `eris.db` in the current working directory if neither is set. |
| `ERIS_CONFIG` | optional | Path to an `eris` `config.yaml` — the same variable the indexer CLI reads, so one exported path serves both tools. See [Configuration File](#configuration-file). |
| `ERIS_EMBEDDING_PROVIDER` | optional | `bow-local` (default: local, offline, no API key), `openai`, or `openai-compatible`. |
| `ERIS_EMBEDDING_MODEL` | optional | Model id, for example `text-embedding-3-small`. |
| `ERIS_EMBEDDING_DIM` | optional | Vector dimension such as `1024`. Part of the embedding identity. |
| `ERIS_EMBEDDING_BASE_URL` | optional | Endpoint for an `openai-compatible` provider. |
| `ERIS_EMBEDDING_API_KEY_ENV` | optional | Name of the variable that holds the API key (preferred over a literal key). |
| `ERIS_EMBEDDING_API_KEY` | optional | Literal API key. |
| `ERIS_EMBEDDING_SKIP` | optional | `true` disables the vector channel and leaves lexical search. |
| `ERIS_EMBEDDING_CONTEXT` | optional | Document context header the index was built with, for example `title,space`; it must match the index or the query fails with an identity mismatch. |

The remaining `ERIS_EMBEDDING_*` variables of the indexer are honoured too — `AUTH_HEADER`, `AUTH_SCHEME`, `HEADERS`, `QUERY_PARAMS`, `DOCUMENT_PREFIX`, `QUERY_PREFIX`, `BATCH_SIZE`, `TIMEOUT`, `MAX_RETRIES` — see the indexer's [provider reference](embedding-providers.md).

> **The index and the query must agree on the embedding configuration.** An index records the identity of the vectors it holds (`provider:variant@dimension`, for example `bow-local:fnv1a@256`), while a hybrid or vector query resolves its own identity from these variables. When the two differ, the query fails with `embedding mismatch: ...` instead of returning weak results; the tool error names both identities and how to fix it. Use `mode: "lexical"` to search without embeddings at all.

### Configuration File

Set `ERIS_CONFIG` to the `config.yaml` the indexer used and the server applies the same settings, so a query is answered the way `eris query` would answer it. Without the variable no file is read: unlike the indexer CLI, the server never picks up a `config.yaml` from its working directory.

The file supplies:

- `db.path`, the index to open;
- the `embedding` section, so the query resolves the identity the index was built with;
- the `query` section: `mode`, `fusion`, `alpha`, `top_k`, `candidate_k`, `expand`, `priors`, `prior_strength`, `recency_half_life` and `source_weights`.

Precedence, highest first: a tool argument, an environment variable, the file, the built-in default. The file is read again on every tool call, so an edit applies to the next call and **no restart is needed**; an unreadable or invalid file is reported as a tool error naming the file. The `sources` list of the file concerns indexing and is ignored. An embedding argument counts as set whenever the call supplies it, whatever its value, so `embeddingQueryPrefix: ""`, `embeddingDim: 0` or `embeddingSkip: false` clear or reset the configured value for that call.

Configured `priors` and `source_weights` apply to every search and facets call, and a search then reports `metadataBoost`, `metadataFactors` and `sourceWeight` on its results. They are not tool arguments.

## Upgrading an Index

This server is built from the same source as `eris` in this repository, which writes schema version 4: it stores each document's full text, its sections and the source-native revision it was indexed at, which `get_document` and `get_section` read. **An index written by an older schema is refused** and has to be rebuilt once, using all original sources. For the [shared index example](../users/configuration.md), run the following.

```bash
eris index --config team.yaml --rebuild
```

## Installation

Follow the [installation guide](../users/installation.md), then [connect and verify your client](../users/mcp.md). The client starts the server over stdio.

### VS Code

[Workspace server configuration](../users/mcp.md#vs-code)

### Claude Code

[Register the stdio server](../users/mcp.md#claude-code)

### Codex CLI

[Register Eris with Codex](../users/mcp.md#codex-cli)

## Tools

For [client implementation guidance](../integrators/mcp-reference.md), see tool result decoding, per-call settings and safe text pagination.

Each tool is registered under two names that behave identically: the prefixed `eris.search`, `eris.list_containers`, `eris.list_sources`, `eris.stats`, `eris.facets`, `eris.get_document` and `eris.get_section`, and the bare `search`, `list_containers`, `list_sources`, `stats`, `facets`, `get_document` and `get_section`. The `tool` field of a response echoes the name the client called. The sections below use the `eris.*` names.

### `eris.search`

Search the indexed content from a local SQLite DB. Results are excerpts (chunks), not whole pages: an excerpt can lack its surrounding context, the page's decision status, or qualifications stated elsewhere. Read the whole section around one with `eris.get_section`, or the whole page with `eris.get_document`.

| Argument | Required | Description |
|---|---|---|
| `query` | ✓ | Search query text |
| `dbPath` | | Override DB path. Falls back to `ERIS_DB`, then to `db.path` of the configuration file, then to `eris.db` in the current working directory. |
| `mode` | | `hybrid` (default) \| `lexical` \| `vector` |
| `fusion` | | `weighted` (default) \| `rrf` |
| `alpha` | | Weighted fusion alpha `[0..1]`, default `0.70` |
| `rrfK` | | RRF k constant, default `60` |
| `topK` | | How many ranked results to consider; also the default for `limit`. Default `10` |
| `limit` | | Max results to return. Defaults to `topK` (`10`); `0` inherits `topK` — it does not mean unlimited (that is `maxPerPage`) |
| `offset` | | Result offset |
| `candidateK` | | Candidates per retrieval channel, default `50` |
| `expand` | | Context expansion chunk count |
| `group` | | `document` returns one result per page (page score, `chunkCount`); default chunk-level |
| `maxPerPage` | | Cap chunks per document in the results; `0` (default) means unlimited |
| `containerKey` | | Filter by container key; discover keys with `eris.list_containers` |
| `externalId` | | Match the returned external ID, such as a host-qualified Confluence page or a numeric Jira issue ID (string) |
| `attributes` | | JSON object of [exact attribute matches](metadata.md#connector-attributes), for example `{"priority":"High"}`. All keys must match. Use strings, numbers or booleans. |
| `parentId` | | Keep only the direct children of this page ID |
| `fromDate` | | Lower bound `YYYY-MM-DD` |
| `toDate` | | Upper bound `YYYY-MM-DD` |
| `containers` | | Filter by any of these container keys; wins over `containerKey` |
| `sources` | | Filter by any of several source ids; read them with `eris.list_sources` |
| `host` | | Filter by site host |
| `author` | | Creator or last modifier name, case-insensitive |
| `createdBy` | | Creator name only |
| `modifiedBy` | | Last modifier name only |
| `depthMin` / `depthMax` | | Crawl depth bounds; `depthMin: 1` excludes seed pages |
| `seedOnly` | | Only the pages the crawl started from |
| `hasAttachments` | | Only documents that carry at least one attachment |
| `updatedSince` | | Modified within an age (`30d`, `2w`, `12h`) or after an absolute date (`2026-01-01`) |
| `facets` | | Count documents per bucket over the ranked candidate set (bounded by `candidateK`), before `topK`: `container`, `author`, `source` |
| `embeddingProvider` | | Override the provider for this call: `bow-local` \| `openai` \| `openai-compatible` |
| `embeddingModel` | | Override the embedding model |
| `embeddingDim` | | Override the embedding dimension |
| `embeddingBaseURL` | | Override the embedding endpoint |
| `embeddingApiKeyEnv` | | Name of the environment variable that holds the API key |
| `embeddingAuthHeader` / `embeddingAuthScheme` | | Override the authentication header and scheme |
| `embeddingSkip` | | Disable the vector channel for this call |
| `embeddingDocumentPrefix` / `embeddingQueryPrefix` | | Text prefixes for asymmetric models |
| `embeddingContext` | | Document context header the index was built with: `title`, `space`, `section`. An index built with one only matches when the query names the same selection |

Metadata filters apply to lexical, vector and hybrid retrieval alike. Arguments win over environment variables: the indexer fills only the embedding fields that the arguments leave unset, so `embeddingModel` overrides `ERIS_EMBEDDING_MODEL` for that call. A literal API key is deliberately **not** an argument — it would travel through the client conversation and the server log — so set `ERIS_EMBEDDING_API_KEY` or name another variable with `embeddingApiKeyEnv`.

Response fields:

| Field | Description |
|---|---|
| `schemaVersion` | Schema version string for contract stability |
| `tool` | Always `"eris.search"` |
| `dbPath` | Resolved DB path used for the query |
| `request` | Echoed request parameters |
| `count` | Number of results returned in this response |
| `total` | Results available after ranking — `topK` caps it — and before `offset`/`limit`; in `group: "document"` mode it counts documents. It is not the number of matching documents when `topK` truncates: read `facets` for that |
| `results` | Array of result objects with chunk text and score breakdown |
| `facets` | Present only when `facets` was requested: `{ "container": {...}, "author": {...}, "source": {...} }` with document counts |

Result objects carry `canonicalUrl` when the crawler recorded one, `revision` when the source reported one (a GitHub blob id, otherwise the page version, otherwise the modification time), `chunkCount` in `group: "document"` mode, and an optional `metadata` object with common fields and connector attributes.

Failures are returned as tool errors that keep the indexer's message and add the fix when the cause is actionable: an embedding mismatch names both identities, a missing or vector-less index names the rebuild command, and a disabled vector channel points at `ERIS_EMBEDDING_SKIP`. An index that another process holds locked past the busy timeout — typically an indexing run that is rewriting it — is reported as temporary, with advice to retry; every tool that reads the index does this. `mode: "lexical"` works without any embedding configuration.

### `eris.list_containers`

Discover Confluence space keys and Jira project keys in the index. A shared key appears once. Combine `sources` and `containers` to select a particular collection.

| Argument | Required | Description |
|---|---|---|
| `dbPath` | | Override DB path. Falls back to `ERIS_DB`, then to `db.path` of the configuration file, then to `eris.db` in the current working directory. |

Response fields: `schemaVersion`, `tool`, `dbPath`, `count`, and `containers` — a sorted array of container key strings, empty when the index holds no containers.

### `eris.list_sources`

List the sources the index holds, so a client can scope a search with `sources` without knowing the ids in advance. An index built from a Confluence crawl and a folder of notes has two sources with different types.

| Argument | Required | Description |
|---|---|---|
| `dbPath` | | Override DB path. Falls back to `ERIS_DB`, then to `db.path` of the configuration file, then to `eris.db` in the current working directory. |

Response fields: `schemaVersion`, `tool`, `dbPath`, `count`, and `sources` — an array ordered by id of `{ "id", "type", "documents", "chunks" }`, empty when the index holds no documents. `type` is one of `file`, `folder`, `confluence2md`, `confluence`, `github` or `jira`. A result carries the same `sourceId` and `sourceType`, and its `documentId` is prefixed with the source id.

### `eris.stats`

Report what an index holds, the crawl it was built from and the embedding identity behind its vectors. This is the tool that turns a failed or empty search into an answer: the index is empty, it is older than the crawl, or it was built with another provider.

| Argument | Required | Description |
|---|---|---|
| `dbPath` | | Override DB path. Falls back to `ERIS_DB`, then to `db.path` of the configuration file, then to `eris.db` in the current working directory. |

Response fields: `schemaVersion`, `tool`, `dbPath`, and `stats`. The `stats` object is the indexer's `stats --json` object unchanged — only the envelope is this server's (`tool` here, `command` there) — and it carries:

- `stats.documents`, `stats.chunks`, `stats.embeddings`, `stats.runs`
- `stats.vectorReady`, `stats.vectorName` (the stored embedding identity), `stats.vectorCapability`
- `stats.embeddingModels` — one entry per identity present: `name`, `dimension`, `chunks`
- `stats.metadata` — coverage: `documents`, `withAuthors`, `withLinks`, `withAttachments`, `withComments`, `seeds`, `nested`, `hosts`
- `stats.corpus` — the crawl the index was built from: `runId`, `crawlStartedAt`, `crawlCompletedAt`, `crawlSucceededAt`, `crawlMode`, `seedCount`, `pageCount`, `indexedAt`. A `crawlCompletedAt` later than `indexedAt` means the indexing run read a moving corpus; the indexer's `--fail-if-stale` is the CLI equivalent.

`stats.corpus` is omitted when the index holds no crawl snapshot, which is what a content folder indexed without a `metadata.json` produces; `stats.metadata` is always present. `crawlStartedAt`, `crawlSucceededAt`, `crawlMode` and `seedCount` stay empty when the corpus only carried a completion timestamp.

### `eris.facets`

Count the documents a query matches per container, author and source, without returning them. It takes the same arguments as `eris.search` and defaults `facets` to `["container", "author", "source"]`.

Response fields: `schemaVersion`, `tool`, `dbPath`, `request`, `total` (matching documents), and `facets`; there are no result rows. The tool groups by page internally, so `total` counts documents even when a page has several matching chunks, and counts describe the ranked candidate set before `topK` — bounded by `candidateK`, not every document in the corpus.

### `eris.get_document`

Read a whole indexed document by the `documentId` of a search result: its full text as it was before chunking, its metadata and the list of its sections. It establishes what a search excerpt leaves out: the surrounding context, the status and date of a decision, and qualifications or amendments elsewhere on the page.

| Argument | Required | Description |
|---|---|---|
| `documentId` | ✓ | The `documentId` of a search result |
| `dbPath` | | Override DB path, resolved as for `eris.search` |
| `maxChars` | | Most characters of text to return, `0`–`100000`, default `20000`. `0` returns only the metadata and the section list |
| `offset` | | Character offset to start from, default `0`. Pass the previous call's `nextOffset` to read on |

Response fields: `schemaVersion`, `tool`, `dbPath`, `document` (`documentId`, `externalId`, `title`, `sourceId`, `sourceType`, `containerKey`, `localPath`, `sourceUrl`, `canonicalUrl`, `revision`, `metadata`, each optional one omitted when empty), `sections` (`index`, `breadcrumb`, `chars` for every section), `content`, `offset`, `totalChars`, and `nextOffset` only while text remains.

### `eris.get_section`

Read one whole section of a document: the heading a search result's chunk sits under and the text up to the next heading of any level, including the conditions and caveats stated there. Subsections are separate sections.

| Argument | Required | Description |
|---|---|---|
| `documentId` | ✓ | The `documentId` of a search result |
| `sectionIndex` | ✓ | The `sectionIndex` of a search result, or an `index` from `eris.get_document`'s `sections` |
| `dbPath`, `maxChars`, `offset` | | As for `eris.get_document` |

Response fields: `schemaVersion`, `tool`, `dbPath`, `document`, `sectionIndex`, `breadcrumb` (omitted for text before the first heading), `content`, `offset`, `totalChars`, and `nextOffset` only while text remains.

Character counts and offsets are Unicode code points, so a page never splits a character. An offset equal to `totalChars` returns empty `content`; a larger one, a negative value, a fractional number or a `maxChars` outside its range is an error. With `maxChars: 0` the response carries no text, and `nextOffset` equals the requested offset if text remains. Stop after a metadata-only call to avoid a loop. An unknown `documentId` or `sectionIndex` is an error that says which to look up. Section indexes are only valid for the revision of the document that was indexed.

## Query semantics

The tool schemas cover the argument names and types; this section covers what the arguments do once they reach the indexer.

### Defaults and how they interact

The server sends the ranking arguments explicitly rather than leaving them empty, so a client sees the same numbers the CLI's defaults produce: `mode` `hybrid`, `fusion` `weighted`, `alpha` `0.70`, `rrfK` `60`, `topK` `10`, `candidateK` `50`.

Three of them bound each other:

- `candidateK` is how many candidates each retrieval channel fetches before fusion.
- `topK` truncates the fused ranking, so it caps everything downstream. Asking for more than `topK` rows cannot return more rows, however large `limit` is.
- `limit` pages through that truncated set, starting at `offset`. `limit: 0` inherits `topK`; it does not mean unlimited.

`total` therefore reports the size of the truncated set, not the number of matching documents. A query with two matching pages and `topK: 1` answers `total: 1` while the facets count both.

### What is rejected, and what is silently defaulted

Returned as a tool error: `group` set to anything but `document`; an invalid `depthMin`, `depthMax` or `embeddingDim` (including `null` or a non-integer); a negative `maxPerPage`, `depthMin`, `depthMax` or `embeddingDim`; `depthMin` greater than `depthMax`; an `updatedSince` that is neither an age (`30d`, `2w`, `12h`) nor a date; an unknown facet dimension (`unknown facet "x" (available: container, author, source)`).

Not rejected: values are coerced where they can be. A number or boolean sent as a string is parsed when it parses — `limit: "5"` is 5, `alpha: "0.4"` is 0.4, `seedOnly: "true"` is true — and a list accepts a comma-separated string as well as an array (`containers: "ENG,OPS"`). Invalid `attributes` objects return a tool error. For some other arguments, an unparseable value silently falls back to its default: `limit: "ten"` behaves like `limit: 0`, which inherits `topK`; `alpha: "high"` behaves like `0.70`; `seedOnly: "yes"` behaves like `false`.

For `depthMin`, `depthMax` and `embeddingDim`, integer strings such as `"5"` are accepted. Omit a depth bound to leave it open; `depthMax: 0` keeps only seed pages.

A query that is empty or only whitespace returns an empty result set, not an error; a missing `query` (or a non-string one) is rejected. Whitespace is trimmed before matching.

### `expand`

`expand: N` widens each result to a window of up to `N` chunks on either side of the match. `chunkText` becomes that window, `baseChunkText` keeps the matched chunk, and `contextStartIndex`, `contextEndIndex` and `contextChunkCount` describe the window (a start index of `0` is omitted, like every other zero-valued optional field).

### `group: "document"`

One result per page, carrying the page's best-scoring chunk: `fusedScore` is that chunk's score, `chunkIndex` is its position, and `chunkCount` is how many of the page's chunks matched. `total` counts documents. `maxPerPage` has no effect here — there is already one row per page.

### Facet counting

Counts are document counts over the ranked candidate set, taken before `topK` but after each retrieval channel has been capped by `candidateK`. They are wider than the results page and not necessarily exhaustive for the corpus: a query whose lexical channel returns only `candidateK` hits counts only the documents among those hits. Rules worth knowing:

- A page counts once per bucket however many of its chunks matched.
- `author` counts a page for its creator *and* for its last modifier, so the buckets can sum to more than `total`. That matches the `author` filter, which also matches either name.
- A page whose metadata has no value for the dimension adds no bucket, so buckets can sum to less than `total`.
- Only the dimensions asked for are counted; the `eris.facets` tool defaults to `container`, `author` and `source`.
- `topK` does not change the counts — it only changes how many rows come back. `candidateK` is what bounds them.

## Response reference

On success, each tool returns one JSON document as text. Check `isError` before decoding. The envelope below is this server's; `results` and `facets` are the indexer's payloads, unchanged.

### Result objects

Each `results[]` entry is the indexer's `Result` object: see [Output Reference → *JSON Output (`query --json`)*](output.md#json-output-query---json) for the field list and how the scores are computed. Which fields appear:

| Field | When |
|---|---|
| `rank`, `chunkId`, `documentId`, `externalId`, `title`, `localPath`, `sourceId`, `sourceType`, `sourceUrl`, `chunkText`, `chunkIndex`, `lexicalScore`, `vectorScore`, `fusedScore`, `fusion` | always |
| `containerKey` | when reported, such as a Jira project key or Confluence space key |
| `canonicalUrl` | when the crawler recorded one; it is the link to open, never reconstructed from `sourceUrl` |
| `revision` | when the source reported one: a GitHub blob id, otherwise the page version, otherwise the modification time |
| `baseChunkText`, `contextStartIndex`, `contextEndIndex`, `contextChunkCount` | when `expand` widened the result |
| `chunkCount` | in `group: "document"` mode |
| `section`, `sectionIndex` | `sectionIndex` always; `section`, the heading breadcrumb, when the chunk sits under a heading. Pass `documentId` and `sectionIndex` to `eris.get_section` |
| `metadata` | when available. Common fields include `lastModifiedAt`, `createdAt`, `parentId`, `host`, `createdBy`, `modifiedBy`, `attachments` and `comments`. Read [connector attributes](metadata.md#connector-attributes) such as `depth` under `metadata.attributes`. Preserve explicit `0` and `false` there. |
| `metadataBoost`, `metadataFactors`, `sourceWeight` | when the configuration file enables `priors` or `source_weights` |

An empty result set is `[]`, never `null`, so a client can iterate it without a nil check. The `facets` block appears in a search payload only when the call asked for facets.

### The `request` echo

`request` shows what the server sent to the indexer, not the arguments as you typed them:

- Keys are the indexer's Go field names — `Text`, `Mode`, `RRFK`, `TopK`, `Limit`, `Filters.ContainerKey` — not the MCP argument names.
- Embedding overrides are never echoed; the indexer tags them out of its request contract. Priors are excluded the same way, so configured priors do not appear in it.
- `Filters` always carries `ContainerKey`, `ExternalID`, `FromDate`, `ToDate` and the internal `Candidate` limit. The metadata filters (`Containers`, `Attributes`, `ParentID`, `Host`, `Author`, `CreatedBy`, `ModifiedBy`, `DepthMin`, `DepthMax`, `SeedOnly`, `HasAttachments`, `UpdatedSince`) use `omitempty`, so an unused one is absent rather than empty.
- Values are as sent: `Limit` reads `0` even though the effective page size is `topK`.
- `Group`, `MaxPerPage` and `Facets` are omitted when unset, so a default call's echo has no trace of them.

### Sample payloads

These are the JSON objects inside the text blocks of successful tool results. They were captured from the [two-source integration example](../integrators/overview.md#build-a-small-integration) with `ERIS_CONFIG` pointing at `team.yaml`. The client and server ran in the directory containing that file. Timestamps will differ on your machine.

The [search and section requests](../integrators/mcp-reference.md#search-then-expand-a-result) show how to reproduce the first two responses. Search is restricted to `team`. The facets example queries both sources.

**`eris.search`**

The grouped match supplies both the document ID and the zero-based section index.

```json
{
  "count": 1,
  "dbPath": "./shared.db",
  "facets": {
    "source": {
      "team": 1
    }
  },
  "request": {
    "Text": "deployment",
    "Mode": "hybrid",
    "Fusion": "weighted",
    "Alpha": 0.7,
    "RRFK": 60,
    "TopK": 5,
    "Offset": 0,
    "Limit": 1,
    "CandidateK": 30,
    "Expand": 0,
    "Group": "document",
    "Facets": [
      "source"
    ],
    "Filters": {
      "ContainerKey": "",
      "ExternalID": "",
      "FromDate": "",
      "ToDate": "",
      "Sources": [
        "team"
      ],
      "Candidate": 0
    },
    "SourceWeights": {
      "policy": 1.25
    }
  },
  "results": [
    {
      "rank": 1,
      "chunkId": "team/deploy.txt:000000",
      "documentId": "team/deploy.txt",
      "externalId": "deploy.txt",
      "title": "deploy",
      "localPath": "deploy.txt",
      "sourceId": "team",
      "sourceType": "folder",
      "sourceUrl": "",
      "revision": "2026-12-28T14:12:31Z",
      "chunkText": "After deployment, run the smoke tests.",
      "chunkIndex": 0,
      "sectionIndex": 0,
      "lexicalScore": 1,
      "vectorScore": 1,
      "fusedScore": 1,
      "fusion": "weighted",
      "chunkCount": 1,
      "metadata": {
        "lastModifiedAt": "2026-12-28T14:12:31Z"
      }
    }
  ],
  "schemaVersion": "2",
  "tool": "eris.search",
  "total": 1
}
```

**`eris.get_section`**

The section request reads the text using the identifiers from the search hit. No further page is needed.

```json
{
  "content": "After deployment, run the smoke tests.",
  "dbPath": "./shared.db",
  "document": {
    "documentId": "team/deploy.txt",
    "externalId": "deploy.txt",
    "title": "deploy",
    "sourceId": "team",
    "sourceType": "folder",
    "localPath": "deploy.txt",
    "revision": "2026-12-28T14:12:31Z",
    "metadata": {
      "lastModifiedAt": "2026-12-28T14:12:31Z"
    }
  },
  "offset": 0,
  "schemaVersion": "2",
  "sectionIndex": 0,
  "tool": "eris.get_section",
  "totalChars": 38
}
```

**`eris.get_document`**

A request with only `documentId` returns the full short document and its section list.

```json
{
  "content": "After deployment, run the smoke tests.",
  "dbPath": "./shared.db",
  "document": {
    "documentId": "team/deploy.txt",
    "externalId": "deploy.txt",
    "title": "deploy",
    "sourceId": "team",
    "sourceType": "folder",
    "localPath": "deploy.txt",
    "revision": "2026-12-28T14:12:31Z",
    "metadata": {
      "lastModifiedAt": "2026-12-28T14:12:31Z"
    }
  },
  "offset": 0,
  "schemaVersion": "2",
  "sections": [
    {
      "index": 0,
      "chars": 38
    }
  ],
  "tool": "eris.get_document",
  "totalChars": 38
}
```

**`eris.facets`**

With `query` set to `deployment` and no source filter, the matching set contains two documents. The tool selects all three facet dimensions by default.

```json
{
  "dbPath": "./shared.db",
  "facets": {
    "source": {
      "policy": 1,
      "team": 1
    }
  },
  "request": {
    "Text": "deployment",
    "Mode": "hybrid",
    "Fusion": "weighted",
    "Alpha": 0.7,
    "RRFK": 60,
    "TopK": 5,
    "Offset": 0,
    "Limit": 0,
    "CandidateK": 30,
    "Expand": 0,
    "Group": "document",
    "Facets": [
      "container",
      "author",
      "source"
    ],
    "Filters": {
      "ContainerKey": "",
      "ExternalID": "",
      "FromDate": "",
      "ToDate": "",
      "Candidate": 0
    },
    "SourceWeights": {
      "policy": 1.25
    }
  },
  "schemaVersion": "2",
  "tool": "eris.facets",
  "total": 2
}
```

**`eris.stats`**

The index contains one chunk and one offline embedding per document.

```json
{
  "dbPath": "./shared.db",
  "schemaVersion": "2",
  "stats": {
    "runs": 1,
    "documents": 2,
    "chunks": 2,
    "embeddings": 2,
    "vectorReady": true,
    "vectorName": "bow-local:fnv1a@256",
    "vectorCapability": "lexical",
    "embeddingModels": [
      {
        "name": "bow-local:fnv1a@256",
        "dimension": 256,
        "chunks": 2
      }
    ],
    "metadata": {
      "documents": 2,
      "withAuthors": 0,
      "withLinks": 0,
      "withAttachments": 0,
      "withComments": 0,
      "seeds": 0,
      "nested": 0,
      "hosts": 0
    },
    "sources": [
      {
        "id": "policy",
        "type": "file",
        "documents": 1,
        "chunks": 1
      },
      {
        "id": "team",
        "type": "folder",
        "documents": 1,
        "chunks": 1
      }
    ]
  },
  "tool": "eris.stats"
}
```

**`eris.list_containers`**

Neither local source supplies a container key, so the tool returns an empty array.

```json
{
  "count": 0,
  "dbPath": "./shared.db",
  "schemaVersion": "2",
  "containers": [],
  "tool": "eris.list_containers"
}
```

**`eris.list_sources`**

The source inventory distinguishes the policy file from the team folder.

```json
{
  "count": 2,
  "dbPath": "./shared.db",
  "schemaVersion": "2",
  "sources": [
    {
      "id": "policy",
      "type": "file",
      "documents": 1,
      "chunks": 1
    },
    {
      "id": "team",
      "type": "folder",
      "documents": 1,
      "chunks": 1
    }
  ],
  "tool": "eris.list_sources"
}
```

## Known limitations

- **Search excerpts.** Use `get_section` or `get_document` to retrieve complete text, following pagination as needed.
- **Attachments and comments.** Counts can be present in metadata. Direct crawls can include comments in the indexed text. There is no separate tool for downloading attachments.
- **Ranking priors come from the configuration file only.** Recency, authority, seed, depth and richness weighting, and per-source weights, are set in `config.yaml` and are not tool arguments; see gkoos/eris#59.
- **No index build or refresh.** The server only reads. Building is `eris index <folder>`, and `stats.corpus.crawlCompletedAt` is the crawl timestamp *stored at index time* — it cannot see a later crawl. To tell whether the index is behind, compare it with the crawler's current `metadata.json` (`last_completed_crawl_completed_at`).
- **stdio only.** There is no HTTP or SSE transport.
- **`eris.list_containers` returns keys only** — no titles, counts or hierarchy. Sources without containers, such as a folder of plain files, contribute no keys.
- **The caller owns the trust boundary.** `dbPath` opens any SQLite file the process can read, and `embeddingBaseURL` with `embeddingApiKeyEnv` can send a named environment variable's value to any host. Where the indexed content is untrusted, treat those two as privileged.

## Development

### Build

```bash
# Linux / macOS / WSL
go build -o bin/eris-mcp ./cmd/eris-mcp

# Windows
go build -o bin/eris-mcp.exe ./cmd/eris-mcp

# Cross-compile a Linux binary (PowerShell)
$env:GOOS = "linux"; $env:GOARCH = "amd64"
go build -o bin/eris-mcp-linux-amd64 ./cmd/eris-mcp

# The same in bash, WSL or macOS
GOOS=linux GOARCH=amd64 go build -o bin/eris-mcp-linux-amd64 ./cmd/eris-mcp
```

See [development setup](../contributors/development.md) for prerequisites.

### Test

```bash
go test ./... -v
```

The suite builds the server and drives it over stdio. Offline end-to-end tests build the indexer from this repository (`go build ./cmd/eris`), build an index from a temporary corpus with the default `bow-local` provider, and check:

- the tool list, `eris.list_containers`, and a search narrowed by container;
- an index of plain files only: `list_containers` returns an empty array and results omit `containerKey`;
- result shaping: `group: "document"` with `chunkCount`, `maxPerPage`, and `canonicalUrl`;
- facet counts attached to a search payload;
- `eris.stats`: size, stored embedding identity, metadata coverage and the crawl timestamp; then `eris.facets`, including the document total for a page with several matching chunks;
- a multi-source index (a Confluence corpus plus a folder of files): `eris.list_sources`, the `sources` filter and the `source` facet;
- `get_document` and `get_section`: whole sections from a search hit, code-point paging, the `parentId` filter, and the errors for unknown ids and bad paging arguments;
- provenance across all six source kinds (`file`, `folder`, `confluence2md`, `confluence`, `github`, `jira`): `sourceId`, `sourceType`, `documentId`, `localPath` or `sourceUrl`/`canonicalUrl`, and `revision`, with grouping, sections, counts and pagination preserved;
- identical filenames from two GitHub branches, separated by the `sources` filter and read back by each document id;
- a source-wide failure preserves the index, an isolated GitHub or Confluence failure removes only the failed item and a retry restores it, and a failed local read retains its last text (skipped on Windows, where a file cannot be made unreadable);
- a zero-document GitHub checkpoint, the last removal and same-ID recovery, rebuild rollback, a scoped refresh that stays out of workspace statistics, and a retained local item across a rebuild;
- the step 07 parent/child Confluence case through `get_document`: the failed parent is absent and the unvisited child stays readable by its previous id until a complete crawl removes it;
- a Sludge-shaped configuration file read through `ERIS_CONFIG`, with indexed source counts separate from the configured inventory and no acquisition credentials needed to query;
- lexical search, document reads and section reads without an embedding provider, with hybrid and vector searches reporting the provider error.

The source tests drive in-process fake GitHub and Confluence API servers through `ERIS_GITHUB_API_URL` and the `CONFLUENCE_*` variables, so they need no network beyond the first build.

Set `ERIS_BIN` to a prebuilt indexer CLI to build the fixture indexes with it instead of building one from this repository.

One of them covers the actionable failure — an index built with a different embedding identity — and a separate smoke test starts the server with no index at all to check the tool list and the missing-database error. Nothing needs an API key or a running service, and the offline tests skip only when the indexer CLI cannot be built.

### Version

Release builds stamp the binary through `ldflags`; the version is reported in the MCP `initialize` response and written to the startup log. An unstamped `go build` reports `dev`.

## Troubleshooting

- **No results:** verify `ERIS_DB` points to a built index containing the `chunks_fts` and `embeddings` tables.
- **No results although `stats` counts documents:** a filter is excluding everything — `containerKey` is an exact match (read the keys with `eris.list_containers`), `updatedSince` is relative to now, and `depthMin: 1` drops seed pages. Also compare `stats.corpus.crawlCompletedAt` with `stats.corpus.indexedAt`: a later completion means the indexing run read a moving corpus. Neither timestamp can see a crawl that happened *after* indexing, so compare them with the crawler's current `metadata.json` to judge staleness.
- **`facets` missing from a search payload:** only `eris.facets` always returns the block. A search omits it unless the call passes `facets`.
- **A facet bucket sum that disagrees with `total`:** both numbers can be right. Author buckets count a page once per writer — creator and last modifier — so they sum above `total`; and the counts come from at most `candidateK` hits per channel, so they can fall short of the real match count. Raise `candidateK` to widen the counts; `topK` only changes how many rows are returned.
- **A filter or limit had no effect:** some arguments fall back to their defaults when they cannot be parsed. Invalid `depthMin`, `depthMax` and `embeddingDim` values return a tool error — see [Query semantics](#what-is-rejected-and-what-is-silently-defaulted).
- **WSL + Windows binary:** use the Linux binary with a native Linux DB path — see the WSL note above.
- **Tools not appearing in chat:** restart your MCP client after registration.
