# Metadata, filters and ranking

[Documentation](../README.md#reference) · [CLI filters](cli.md#filters) · [Source lifecycle](../integrators/source-lifecycle.md)

| Source | Document key within the source | Revision and metadata |
| --- | --- | --- |
| Local file or folder | Filename or relative path | File modification time, title and section information |
| GitHub | Path in the pinned tree | Blob ID for the document and commit SHA for the source |
| Confluence export | Host and page ID when available | Manifest and front matter as described below |
| Direct Confluence crawl | Host and page ID | Page version, hierarchy, authors, links and timestamps from the crawl |
| Jira Cloud (JQL) | Issue numeric ID | Issue key, project key, update time and the standard Jira attributes below |

Use the returned `documentId` as an opaque identifier. The same native item key can occur in several sources. A section number is specific to a document revision.

## What is read

For a Confluence export, Eris merges two inputs per page.

1. **`metadata.json`** (authoritative). Per page: `title`, `space_key`, `local_path`,
   `last_modified_at`, `source_url`, `canonical_url`, `host`, `version`, `depth`,
   `confluence_parent_id`, `created_at`, `crawled_at`, `created_by_name`,
   `last_modified_by_name`, `outgoing_links`, `incoming_links`, `attachments`,
   `comment_count`. At the root: `seed_page_ids`, `crawl_started_at`,
   `last_completed_crawl_completed_at`, `last_completed_crawl_mode`,
   `last_successful_crawl_completed_at`.
2. **Markdown front matter** (fills gaps). `canonical_url`, `is_seed`, `crawled_at`,
   `created_at`, `created_by`, `last_modified_by`, `confluence_parent_id`,
   `comment_count`, `attachments`. A page whose `metadata.json` record already carries
   a value keeps the JSON value.

Derived values:

- `linksIn` and `linksOut` are the lengths of `incoming_links` and `outgoing_links`.
- `attachments` and `comments` prefer the JSON record and fall back to the front matter.
- `isSeed` comes from `seed_page_ids`; when a manifest writes no seed list, the front
  matter's `is_seed` is used instead.
- `revision` is the page `version` while it is positive, otherwise `last_modified_at`.
- `canonical_url` is the JSON value, falling back to the front matter.

Presence is kept for the crawl-only values. `depth` is stored only when the manifest
writes it (a reported `0` is a depth; an omitted key is no depth at all), and `linksIn`
/ `linksOut` only when the manifest writes the list (an empty list is a reported `0`).
A manifest that never wrote a value leaves the attribute **absent** rather than storing a
zero, so `--depth-min 0` and `--depth-max N` match only pages that report a depth, and
`--seed-only` only pages that report seed membership.

## What is stored

`documents` stores the common metadata in its own columns (`canonical_url`, `host`,
`created_at`, `parent_id`, `created_by_name`, `modified_by_name`, `attachment_count`,
`comment_count`, `last_modified_at`), the normalized document fields (`external_id`,
`container_key`, `revision`), and the connector attributes as one JSON object in
`attributes_json` (`'{}'` when there are none), plus `metadata_hash`. Indexes cover
`container_key`, `external_id`, `last_modified_at`, `host` and the two author columns
(case-insensitive); no index is created for an individual attribute.

### Connector attributes

Read these values under `metadata.attributes`. Use the same keys in the CLI `--attributes` JSON object, MCP `attributes` or Go `Filters.Attributes`. Every supplied key must match. Missing values fail the filter. See [example results](../integrators/json-contracts.md#remote-result-examples).

| Source | Keys | JSON type and examples | Exact filter |
| --- | --- | --- | --- |
| Confluence and exports | `depth`, `linksIn`, `linksOut` | Number, e.g. `0` | Yes |
| Confluence and exports | `isSeed` | Boolean, e.g. `false` | Yes |
| Confluence and exports | `crawledAt` | Timestamp string, e.g. `"2026-12-01T09:00:00Z"` | Yes |
| Jira | `issueKey`, `issueType` | Strings, e.g. `"ENG-42"`, `"Bug"` | Yes |
| Jira | `status`, `statusCategory` | Status name and category key, e.g. `"Closed"`, `"done"` | Yes |
| Jira | `priority`, `resolution` | Name strings, e.g. `"High"`, `"Fixed"` | Yes |
| Jira | `resolvedAt` | Timestamp string, e.g. `"2026-12-01T09:00:00Z"` | Yes |
| Jira | `assignee`, `reporter` | Display name strings, e.g. `"Alex Smith"` | Yes |
| Jira | `labels`, `components` | Sorted arrays of strings, e.g. `["api","web"]` | No. Search the text or select issues with JQL. |

Files, folders and GitHub have no standard connector attributes. Direct crawls always report depth, seed status and link counts, including zero or false. Crawl time and export fields can be absent. Only Confluence and exports contribute to crawl filters, priors and coverage.

The [source_state table](../contributors/storage.md#data-model) holds the latest committed result of each source, including crawl timestamps when present. Eris derives the corpus summary at read time.

`canonical_url` is read back out on the query path: every result carries `canonicalUrl`
when the crawler stored one, and omits the field when it did not. `sourceUrl` is
unchanged, so a caller that wants the page the crawler considered authoritative no longer
has to reconstruct it.

The other stored values come back in each result's `metadata` object, with the connector
attributes under `metadata.attributes`. Common metadata fields omit zero values. Connector attributes preserve explicit zero and false values. See the
[output reference](output.md#document-metadata).

### Freshness and coverage

`stats` answers two questions about an index:

- **How stale is it?** The `corpus` block reports the crawl the index was built from
  (`crawlMode`, `crawlStartedAt`, `crawlCompletedAt`, `crawlSucceededAt`, `seedCount`,
  `pageCount`) beside `indexedAt`, the moment the indexing run started. A
  `crawlCompletedAt` later than `indexedAt` means the crawl finished after indexing started. Refresh after the export settles.
- **How much metadata does it hold?** The `metadata` block counts the pages carrying each
  value: `withAuthors`, `withLinks`, `withAttachments`, `withComments`, `seeds`, `nested`
  (pages below the seed level) and the number of distinct `hosts`. The link, seed and
  nested counts read the crawl attributes and count only the crawl sources
  (`confluence`, `confluence2md`), so an ordinary connector attribute cannot be counted as
  crawl metadata. Zero means "none, or the crawler did not report it", so compare the
  counts with the crawler output before reading anything into a filter that matches nothing.

```text
metadata: authors=3 links=0 attachments=2 comments=0 seeds=1 nested=2 hosts=2
corpus: mode=updates pages=3 seeds=1 indexed 2026-09-20T19:04:13Z crawl completed 2026-05-22T10:20:03Z
```

For multiple crawl-bearing sources, Eris keeps each completion timestamp paired with its own index start. A stale pair takes priority, then the later completion wins within the same freshness class. Seed and page counts are summed. The summary only reports a last-success time when every contributing source has one, using the earliest success. Without crawl data there is no corpus summary.

Use `stats --source ID` to inspect one committed result. Use `stats --fail-if-stale` separately to check the aggregate. A crawl completed after the last index run cannot be discovered from the database alone. See [scheduling](../users/operations.md#schedule-a-refresh).

`chunks_fts` indexes `text`, `title` and `section`, where `section` is the heading
breadcrumb the chunk sits under (`Deployment > Rollback`). Headings inside fenced code
blocks are content, so they neither split a section nor enter the breadcrumb. External id
and container are **not** indexed: they are filters, and indexing them made a container key
match every page in that container.

After a change to heading detection or chunk boundaries, rebuild to populate the new breadcrumbs even for files whose text has not changed.

`metadata_hash` fingerprints every stored metadata value, including the ones that also
feed the search index (title, container, URLs, dates) and the connector attributes, so a
run can distinguish three cases. The revision is compared separately, so a revision-only
change still reaches the stored row.

## How a run decides what to do

| Text (`content_hash`) | Metadata (`metadata_hash`) | Vectors | Result |
| --- | --- | --- | --- |
| changed | any | any | full rewrite: chunks, full-text rows and embeddings (`updated`, or `inserted` when new) |
| unchanged | changed | complete, embedded context unchanged | metadata refresh only: the document row and the indexed title (`metadata`) |
| unchanged | unchanged | complete | nothing (`skipped`) |
| unchanged | changed or not | incomplete | full rewrite, so the missing vectors are recreated |

If a title or container used in the embedding context changes, Eris regenerates vectors even when the body is unchanged (the context option is still called `space`; it carries the document's container). Other metadata-only updates, including an attribute addition, change or removal, avoid provider calls. When only the title moved, the title
copy in the full-text index is updated in the same transaction, so the new name is
searchable immediately. Index output counts those pages separately:

```sh
eris index ./output --json   # documents.metadata, and "metadata refreshed: N" in text output
```

## How retrieval uses it

### The lexical query

`--q` is turned into an FTS5 expression: every whitespace-separated token becomes one
quoted term, and the terms are combined with `OR`.

- Punctuation is removed, so `release-train` becomes the phrase `"release train"`,
  `c++` becomes `"c"`, and `apple:` or `apple-banana` are ordinary searches instead of
  SQLite errors.
- A quoted phrase stays a phrase: `"rollback procedure"` matches the words next to each
  other.
- A trailing `*` makes a prefix search: `deploy*`.
- Words that FTS5 reserves (`AND`, `OR`, `NOT`, `NEAR`) are ordinary terms, so
  `apple OR` searches for *apple* or *or* rather than failing.
- At most 32 terms are used.

Ranking uses weighted BM25: body text counts once, the heading breadcrumb twice, and
the page title four times. Length, term frequency and field weights all affect the order.

### Filters

All of these narrow both the lexical and the vector channel, and a filter that is not
passed changes nothing:

| flag | JSON key | meaning |
| --- | --- | --- |
| `--container <key>` (repeatable) | `Containers` | any of these `container_key` values: a Confluence space key, a Jira project key, a future container. The multi-value list wins over a single `--container` |
| `--source <id>` (repeatable) | `Sources` | any of these source ids, the ones the index was built with (`--source id=folder` or `sources:`) |
| `--external-id <id>` | `ExternalID` | the source's own document id, such as a page id, matched exactly: a relative file path keeps any leading or trailing spaces |
| `--attributes <json>` | `Attributes` | exact attribute matches, see below |
| `--parent <id>` | `ParentID` | the direct children of one page; a page with no parent id never matches. A recursive subtree filter is not part of this flag |
| `--host <host>` | `Host` | one crawled site; matters when a corpus spans hosts, where container keys can repeat |
| `--author <name>` | `Author` | creator *or* last modifier, case-insensitive |
| `--created-by <name>` | `CreatedBy` | creator only |
| `--modified-by <name>` | `ModifiedBy` | last modifier only |
| `--depth-min N` | `DepthMin` | crawl depth at least N; `1` excludes seed pages. Crawl sources only, see below |
| `--depth-max N` | `DepthMax` | crawl depth at most N. Crawl sources only |
| `--seed-only` | `SeedOnly` | only the pages the crawl started from. Crawl sources only |
| `--has-attachments` | `HasAttachments` | pages that carry at least one attachment |
| `--from` / `--to` | `FromDate` / `ToDate` | `last_modified_at` bounds (`YYYY-MM-DD`) |
| `--updated-since 30d` | `UpdatedSince` | `last_modified_at` within an age: `30d`, `2w`, `12h`, `90m`; resolved to a timestamp before the query runs |

Filters are applied in SQL, so they narrow the candidate set before ranking, and they
appear in the echoed `request.Filters` block of JSON output.

**The crawl filters read the crawl attributes.** `--depth-min`, `--depth-max` and
`--seed-only` match a document of a crawl source (`confluence`, `confluence2md`) that
reports the attribute: a missing depth matches no bound, a reported depth `0` is a valid
depth for its own bounds, and `--seed-only` needs a reported `isSeed: true`. A local,
GitHub or depth-less export document therefore never matches a depth bound, where it used
to count as depth 0. This is a change from earlier versions and is listed in the
[compatibility reference](compatibility.md).

**Exact attribute filtering.** `--attributes '{"statusCategory":"done","priority":"High"}'`
keeps documents whose `metadata.attributes` match every supplied key. Keys are top-level,
literal and case-sensitive; values are strings, numbers or booleans, compared as the JSON
type they are: `true`, `1` and `"1"` never match each other, while `1` and `1.0` are the
same number. A missing or null attribute matches nothing, and arrays or objects cannot be
filtered (they can still be stored and returned). The MCP argument `attributes` is the
same JSON object. Unlike the crawl filters, attribute filtering is not restricted to one
source type: it reads any attribute any connector stored.

### Result ranking

Weighted fusion combines normalised channel scores using `--alpha`. Reciprocal rank fusion uses positions. Both discard nonpositive raw signals before fusion, so a positive match that normalises to zero can still be returned. See [scoring paths](../contributors/retrieval.md#compare-scoring-paths).

### Source weights

In an index built from several sources, `--source-weight id=weight` (repeatable) or
`query.source_weights` in the configuration file makes one source count for more or less:
a weight of 2 counts that source's relevance twice over, 0.5 counts it half. Weights must
be between 0.000001 and 1000000; to leave a source out, use `--source`. A weight of 1, or an id the
index does not hold, changes nothing.

In weighted fusion, the multiplier scales the raw channel score before normalisation. This can change the order across sources. With
`--fusion rrf` there are no raw scores, so the weight multiplies the fused rank score
instead. The request echoes `request.SourceWeights`. Affected results report `sourceWeight`. Changing the ranking can change which candidates survive the final top-K cutoff.

A flag for a source replaces that source's configured weight; the others stay.

### Result shaping

Text relevance and fusion decide *which* rows rank where; these options change the shape
of the result set afterwards, never the scores:

| flag | meaning |
| --- | --- |
| `--max-per-page N` | at most N chunks of the same document in the ranked list; `0` (default) means unlimited |
| `--group document` | one result per page instead of one per chunk |
| `--facets container,author,source` | per-bucket document counts for the matching set |

The cap is applied after fusion and priors and before `--top-k`, so the slots a long page
would have taken with near-duplicate passages go to other documents, and `total` counts
what is left. Both `total` and `count` describe the shaped set: `count` is the page you
received, `total` is the ranked list before `--offset`/`--limit`.

`--group document` keeps the chunk-level contract as the default and adds a page-level
view. Each result carries the page's highest-scoring chunk, that chunk's score as the
page score (ties keep the existing chunk-id order), and `chunkCount`, the number of the
page's chunks that matched. `total` counts documents in this mode, `--max-per-page` is a
no-op because a page is already represented once, and the result remains deterministic.

`--facets container,author` answers "what does this search actually touch". Counts are
documents, not chunks: a page with five matching chunks counts once. They describe the
whole matching set of the retrieval window, not the returned page, so a `--top-k 1`
request still reports the full shape of what matched; they never change ranking, scores or
`total`, and the block is omitted entirely when the flag is not passed. Author buckets
follow `--author`: a page counts for its creator and for its last modifier, so filtering
by a person and faceting on authors agree. An empty value (a page the crawler reported no
container or author for) adds no bucket. Author names are grouped case-insensitively under
the first spelling seen, because `--author` matches that way; container keys keep their
exact spelling, because `--container` is case-sensitive.

Each retrieval channel contributes up to `--candidate-k` chunks (default 50). Hybrid search can merge two different sets of hits. Facets count distinct documents across the resulting candidates. Raise the per-channel limit to widen the counted pool.

```sh
eris query --db ./eris.db --q "rotate secrets" \
  --facets container,author --candidate-k 500
```

Counting every row the filters admit would make vector and hybrid facets report the
corpus's space and author distribution, because the vector channel scores every embedded
chunk instead of matching a predicate. If you need corpus-wide counts, `stats` is the
right source, not a query.

### Ranking priors

Text relevance and fusion decide the ranking on their own. An optional set of metadata
priors can nudge that ordering:

```sh
eris query --db ./eris.db --q "rotate secrets" \
  --priors recency,authority --prior-strength 0.15 --recency-half-life 180d --explain
```

| prior | value | meaning |
| --- | --- | --- |
| `recency` | `1 / (1 + age / half-life)` over `last_modified_at` | a page touched recently ranks above an equally relevant stale one; `--recency-half-life` (default `180d`) is the age at which the value halves |
| `authority` | `log1p(linksIn) / log1p(10)`, capped at 1 | often-linked pages are hubs |
| `seed` | `1` for a page that reports `isSeed: true`, else `0` | the crawl's entry points |
| `depth` | `1 / (1 + depth)` for a reported depth | shallower pages sit closer to an entry point |
| `richness` | `min(1, (attachments + comments) / 5)` | pages with more material attached or discussed |

`authority`, `seed` and `depth` read the crawl attributes and only for the crawl sources
(`confluence`, `confluence2md`). A document that reports no depth carries no depth signal —
it used to read as depth zero and take the largest boost — and an attribute another
connector happens to store under the same name is not read as crawl metadata.

How they act:

- Off by default: ranking is unchanged until `--priors` names them.
- The same settings can live in the `query` section of `config.yaml` (`priors`,
  `prior_strength`, `recency_half_life`); a flag you pass still wins, and
  `--priors ""` clears a configured list for one query.
- Applied after fusion and before truncation, as a **multiplicative** adjustment,
  `score × (1 + strength × mean(prior values))`. The mean keeps adding a prior from
  inflating the boost, and the multiplication keeps the effect proportional, so a
  weighted score near 1.0 and an RRF score near 0.03 behave the same way.
- Bounded by `--prior-strength` (default 0.15, maximum 1), so a prior can reorder
  near-ties but cannot outrank a clearly better text match.
- A missing field carries no signal: a page without a timestamp, links or attachments
  contributes 0 for that prior. Recency decays asymptotically, so a very old page keeps
  a sliver rather than dropping to nothing.
- Deterministic: equal scores with equal prior values still fall back to the chunk id,
  and the same inputs always produce the same order.
- `--explain` reports the active priors, the resolved strength and half-life, and the
  factors behind the top result. JSON results carry `metadataBoost` and
  `metadataFactors` when priors are on, and omit both when they are off.

## Schema versioning and rebuilds

This build writes SQLite schema 5, which stores the normalized document fields (`external_id`, `container_key`, `revision`) and the connector attributes in `attributes_json` instead of the old per-field columns. Eris checks `PRAGMA user_version` on reads and writes and refuses an older schema: **an existing index has to be rebuilt once from its original sources** (`eris index <folder> --rebuild`, or the rebuild action in Sludge). No migration is performed, and an older index cannot supply retained items to the new one. If a rebuild is required, the writer prepares a replacement alongside the live database and publishes it after the build succeeds. See [upgrade actions](compatibility.md#choose-an-upgrade-action).

## Troubleshooting

- **A metadata filter returns nothing.** Check that the crawler actually wrote the
  field: the crawl attributes come only from `metadata.json` or the direct crawl, and an
  older crawler may not write them. Compare with the same query without filters.
- **`--depth-min 1` hides my main pages.** Depth 0 is the seed level, so those pages are
  excluded on purpose.
- **`--depth-max` hides my folder and GitHub documents.** A depth bound matches only a
  crawl document that reports a depth; no other source type does.
- **An attribute filter matches nothing although the page looks right.** Values are
  compared as their JSON type: a stored `1` does not match `"1"` or `true`, and keys are
  case-sensitive.
- **`--author` finds nothing although the page lists an author.** Matching is
  case-insensitive but exact otherwise, including punctuation, and it compares display
  names: a crawl that failed name resolution keeps account ids instead.
- **A query returns more results than it used to.** Multi-word queries are `OR`-joined
  now instead of requiring the words to be adjacent; use `"two words"` when adjacency is
  what you mean.
