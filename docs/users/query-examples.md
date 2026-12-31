# Query Examples

[Documentation](../README.md#reference) · [CLI reference](../reference/cli.md)

This guide shows practical `eris query` command patterns for local retrieval workflows.

For field-by-field output details, see [CLI output](../reference/output.md).

## Search across sources

For this example, substitute your own folder, repository, seed URL and Jira site. Set the [remote credentials](sources.md#compare-sources). Use a fresh database because a full refresh removes omitted sources.

```sh
eris index --db ./mixed.db --source team:folder=./notes --source repo:github=acme/handbook@main --source wiki:confluence=https://acme.atlassian.net/wiki/spaces/ENG/pages/123/Page --source 'issues:jira=https://acme.atlassian.net|project = ENG'
eris query --db ./mixed.db --q deployment --group document --facets source,container --json
eris query --db ./mixed.db --q deployment --container ENG --source issues --attributes '{"priority":"High"}'
```

The first query searches all four collections. A Confluence space and a Jira project can both use `ENG`. Filtering by `--container ENG` alone includes both. The second query restricts the matches to high-priority Jira issues. To include just the local and repository documents, use `--source team --source repo` without a container or attribute filter.

## Prerequisites

- You already ran indexing at least once.
- You know the DB path (default when indexing folder `./output` is `./output/eris.db`).

## Embedding Providers (Index and Query Must Match)

Indexing records which embedding provider produced each vector, and querying checks the configured provider against that record. Use matching settings for vector and hybrid searches. Lexical mode needs no embedding provider. See [embedding-providers.md](../reference/embedding-providers.md).

Offline default, requiring no configuration:

```sh
eris index ./output
eris query --db ./output/eris.db --q "rotate secrets"
```

A larger offline vector, which queries must then match:

```sh
eris index ./output --embedding-dim 512
eris query --db ./output/eris.db --q "rotate secrets" --embedding-dim 512
```

OpenAI:

```sh
eris index ./output --embedding openai
eris query --db ./output/eris.db --q "rotate secrets" --embedding openai
```

A local OpenAI-compatible server:

```sh
eris index ./output \
  --embedding openai-compatible \
  --embedding-base-url http://127.0.0.1:11434/v1 \
  --embedding-model bge-m3 \
  --embedding-dim 1024
```

Term matching only, needing no provider at all:

```sh
eris query --db ./output/eris.db --q "rotate secrets" --lexical-only
```

A mismatch is reported instead of silently returning nothing:

```text
query: embedding mismatch: index vectors are "bow-local:fnv1a@256" but the configured provider
is "bow-local:fnv1a@512"; re-index with --rebuild, select the stored provider, or query with --mode lexical
```

## Basic Query

Run hybrid retrieval with defaults:

```sh
eris query --db ./output/eris.db --q "api key rotation"
```

## Choose Retrieval Mode

Lexical only:

```sh
eris query --db ./output/eris.db --q "incident runbook" --mode lexical
```

Vector only:

```sh
eris query --db ./output/eris.db --q "service outage playbook" --mode vector
```

Hybrid (default):

```sh
eris query --db ./output/eris.db --q "service outage playbook" --mode hybrid
```

## Control Fusion Strategy

Weighted fusion with custom alpha:

```sh
eris query --db ./output/eris.db --q "rotation policy" --fusion weighted --alpha 0.80
```

RRF fusion:

```sh
eris query --db ./output/eris.db --q "rotation policy" --fusion rrf --rrf-k 60
```

## Fusion Strategies (When to Use Which)

### Weighted (`--fusion weighted`)

Use weighted fusion when you want direct control over lexical vs vector influence.

- `--alpha` controls lexical weight.
- Vector weight is `1 - alpha`.

Practical defaults:

- Start with `--alpha 0.70`.
- Increase toward `0.85-0.95` for keyword-heavy queries.
- Decrease toward `0.50-0.65` for intent/semantic-heavy queries.

### RRF (`--fusion rrf`)

Use RRF when you want robust blending by rank position instead of score magnitude.

- Useful when lexical and vector score scales behave very differently.
- Often produces stable mixed top-k lists across varied query types.

Practical defaults:

- Start with `--rrf-k 60`.
- Lower `rrf-k` increases the impact of top-ranked channel hits.
- Higher `rrf-k` smooths rank contribution differences.

### Quick Comparison Commands

```sh
eris query --db ./output/eris.db --q "repository_dispatch" --mode hybrid --fusion weighted --alpha 0.70 --explain
eris query --db ./output/eris.db --q "repository_dispatch" --mode hybrid --fusion rrf --rrf-k 60 --explain
```

Compare `fusion=...`, top result order, and top-gap in explain output.

## Filter Results

By container key:

```sh
eris query --db ./output/eris.db --q "secrets" --container SRE
```

By external ID, copied from the result (including the host when present):

```sh
eris query --db ./output/eris.db --q "token" --external-id acme.atlassian.net/123456
```

By date range:

```sh
eris query --db ./output/eris.db --q "deployment" --from 2026-01-01 --to 2026-06-30
```

## Pagination

Return the first 10 ranked items:

```sh
eris query --db ./output/eris.db --q "incident" --top-k 10
```

Return 10 items starting from rank offset 20:

```sh
eris query --db ./output/eris.db --q "incident" --top-k 30 --offset 20 --limit 10
```

Notes:

- `--offset` is zero-based. Ranking stops at `--top-k` before pagination. To see ranks 21–30, request at least 30 ranked items.
- `--limit 0` means use `--top-k`.

Keep at most one passage per page, so the top of a small `--top-k` covers several pages
instead of repeating one:

```sh
eris query --db ./output/eris.db --q "incident" --max-per-page 1
```

`--max-per-page 0` (the default) is unlimited. The cap runs after ranking and before
`--top-k`, so `total` and `count` both describe the capped list.

## One Result Per Page

Ask which page answers a question rather than which passage:

```sh
eris query --db ./output/eris.db --q "certificate renewal" \
  --group document --top-k 5
```

Each result keeps the page's highest-scoring chunk and adds `chunkCount`, the number of
the page's chunks that matched. The score stays chunk-level and is the maximum over the
page, ties keep the chunk-id order, and `total` counts documents in this mode.
`--max-per-page` has no effect here, because a page is already represented once.

## Summarise a Result Set

See which containers and people a search actually touches before paging through it:

```sh
eris query --db ./output/eris.db --q "rotate secrets" \
  --facets container,author --top-k 5 --json
```

The following excerpt shows the `facets` field in a JSON object.

```json
{
  "facets": {
    "container": {"SRE": 4, "OPS": 1},
    "author": {"Ada Lovelace": 3, "Grace Hopper": 2}
  }
}
```

Counts are documents over the whole matching set of the retrieval window, not the page you
received, so `--top-k 1` reports the same facets as `--top-k 50`. Text output prints a
short block instead:

```text
facets:
- container: SRE=4, OPS=1
- author: Ada Lovelace=3, Grace Hopper=2
```

Facets never affect ranking, scores or `total`. The window they count is `--candidate-k`
per channel (default 50), so raise it when you need a wider pool; counting beyond the
retrieval window would make vector and hybrid facets a corpus distribution.

## Context Expansion

Include one adjacent chunk on each side of ranked hits:

```sh
eris query --db ./output/eris.db --q "certificate renewal" --expand 1
```

This preserves ranking while broadening chunk text context.

## Explain Diagnostics

Show explain diagnostics in text mode:

```sh
eris query --db ./output/eris.db --q "certificate renewal" --explain
```

Include explain details in JSON mode:

```sh
eris query --db ./output/eris.db --q "certificate renewal" --json --explain
```

## JSON Output for Automation

Emit stable machine-readable output:

```sh
eris query --db ./output/eris.db --q "on-call handover" --json
```

The payload includes:

- `schemaVersion`
- `request`
- `count`
- `total`
- `pagination`
- `results`

Each result carries `canonicalUrl` when the crawler recorded a canonical link for the
page, and omits the field when it did not. Use it as the link to open; `sourceUrl` keeps
the URL the page was crawled from.

## Common Validation Errors

- Missing query: `query requires --q`
- Invalid mode: `query --mode must be one of: hybrid, lexical, vector`
- Invalid fusion: `query --fusion must be one of: weighted, rrf`
- Invalid date format: `query --from must be YYYY-MM-DD` (same for `--to`)
- Invalid date range: `query date range invalid: --from must be <= --to`
- Conflicting mode: `query --lexical-only conflicts with --mode vector`
- Unknown provider: `unknown embedding provider "..." (available: bow-local, openai, openai-compatible)`
- Index and query disagree: `embedding mismatch: index vectors are "..." but the configured provider is "..."`
- Nothing to search: `the index holds no embeddings to search with "..."`
## Metadata filter examples

## Search only what a person wrote

```sh
eris query --db ./eris.db --q "retention policy" --author "Ada Lovelace"
eris query --db ./eris.db --q "retention policy" --created-by "Ada Lovelace"
eris query --db ./eris.db --q "retention policy" --modified-by "Grace Hopper"
```

`--author` matches either role, case-insensitively; `--created-by` and `--modified-by`
match one role each.

## Walk the crawl structure

```sh
# seeds only
eris query --db ./eris.db --q "onboarding" --seed-only

# one level below the seeds
eris query --db ./eris.db --q "onboarding" --depth-min 1 --depth-max 1

# the direct children of one page
eris query --db ./eris.db --q "onboarding" --parent 123456
```

`--parent` matches the page id stored in `documents.parent_id`, which comes from
`confluence_parent_id` in `metadata.json` or the page front matter. It returns direct
children only: a page without a stored parent id never matches, and a recursive subtree
filter is not available.

## Narrow by content shape and freshness

```sh
eris query --db ./eris.db --q "design" --has-attachments
eris query --db ./eris.db --q "design" --updated-since 90d
eris query --db ./eris.db --q "design" --updated-since 2w --json
```

## Corpora that span sites

```sh
eris query --db ./eris.db --q "release notes" --host docs.example.com
eris query --db ./eris.db --q "release notes" --container OPS --container ENG
```

## Combine filters with retrieval modes

```sh
eris query --db ./eris.db --q "rotate secrets" --mode hybrid --fusion rrf \
  --author "Ada Lovelace" --depth-max 2 --top-k 5 --json --explain
```

The JSON payload echoes the active filters under `request.Filters`, which makes a
scripted search self-describing.


## Nudge the ranking with metadata

```sh
# prefer recently touched pages when scores are close
eris query --db ./eris.db --q "retention policy" --priors recency

# prefer the crawl's entry points and hubs, and show what moved
eris query --db ./eris.db --q "retention policy" \
  --priors seed,authority --explain

# a stronger nudge, with a shorter recency memory
eris query --db ./eris.db --q "retention policy" \
  --priors recency --prior-strength 0.3 --recency-half-life 30d
```

Priors never replace text relevance: they scale the fused score by at most
`--prior-strength` (default 0.15), so two clearly different text matches keep their
order. `--explain` lists the active priors and the factors behind the top result, and
JSON output carries `metadataBoost` and `metadataFactors` per result when priors are on.
