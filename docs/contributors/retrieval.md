# Trace a search from request to result

[Contributor guides](../README.md#contributors) · [Development](development.md) · [Testing](testing.md)

Follow [indexerapi.Query](../../pkg/indexerapi/query.go) into [RunWithFacets and searchSnapshot](../../internal/query/query.go). The CLI and MCP server use the same ranking logic. Check [defaults.go](../../internal/query/defaults.go) and [settings.go](../../pkg/indexerapi/settings.go) when changing defaults.

```mermaid
flowchart TD
    Q[Resolve request and validate filters] --> V{Uses vectors?}
    V -->|Yes| E[Check identity and embed query]
    E --> S[Open read snapshot]
    V -->|No| S
    S --> I[Recheck vector identity if required]
    I --> L[Lexical candidates when enabled]
    I --> C[Vector candidates when enabled]
    L --> F[Keep positive signals and merge by chunk]
    C --> F
    F --> R[Score, adjust and sort]
    R --> G[Group documents and apply per-page cap]
    G --> A[Count requested facets]
    A --> T[Truncate to top K and set total]
    T --> P[Apply offset and limit]
    P --> X[Expand neighbouring chunks]
```

## Collect candidates

Lexical search uses the [FTS expression builder](../../internal/db/fts.go) and weighted SQLite FTS5 BM25. The database converts the smaller-is-better BM25 values into positive scores. Vector search compares embeddings by cosine similarity. It scans eligible IDs and vectors, ranks them, then loads the retained candidates' document fields in a follow-up query. Both paths apply [database filters](../../internal/db/db.go).

Vector and hybrid queries check the stored identity before calling the provider. They repeat the check inside the snapshot because a writer could publish while the query embedding is computed. Lexical queries need no vector provider.

`candidateK` bounds candidates per channel before fusion. Increasing `topK` cannot recover an item neither channel retained. A zero or negative raw similarity is removed before normalisation. A positive match that normalises to zero can still appear.

## Compare scoring paths

- **Weighted hybrid.** Apply [source weights](../../internal/query/weights.go) to each channel's raw scores, then normalise per channel. Combine as `alpha × lexical + (1 − alpha) × vector`. At alpha 0.70, scores of 0.8 and 0.4 produce 0.68. Single-channel queries use the corresponding normalised score.
- **Reciprocal rank fusion.** For each contributing channel, add `1 / (rrfK + rank)` using one-based ranks. With ranks 1 and 3 and `rrfK = 60`, the score is `1/61 + 1/63`, approximately 0.0323. Apply source weights after priors in this path.
- **Metadata priors.** [Priors](../../internal/query/priors.go) apply a bounded multiplicative adjustment to candidates after fusion. Recency, authority, seed, depth and richness can change order within the candidate set. No prior creates a new candidate.

Final ordering is descending fused score with ascending chunk ID breaking ties. Test ordering with identical scores, missing metadata and source weights. A weight of two need not double the final normalised score.

## Shape the response

Document grouping retains the best chunk and reports the matching chunk count. A per-document cap runs after grouping and before truncation. Facets count distinct documents in the matching candidate set before `topK`. The total counts shaped results after `topK` and before pagination. Expansion adds context to returned hits.

For example, if three matching chunks belong to two documents, grouping yields two rows. With `topK = 1`, the total is one, while a shared source bucket can still count two documents. Keep this distinction in CLI and MCP tests.

## Verify a ranking change

```sh
go test ./internal/query -run 'TestRunHybrid|TestRunGroupDocument|TestRunFacets' -count=1
go test ./internal/db -run '^$' -bench '^BenchmarkSearchVector$' -benchmem
```

Compare the same query, corpus, provider identity and candidate budget. Record latency and allocations with the platform and Go version. See [vector benchmarks](../reference/performance.md) for methodology and [query examples](../users/query-examples.md) for diagnostics.
