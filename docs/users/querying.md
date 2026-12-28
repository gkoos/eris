# Find and read documents

[Documentation](../README.md#users) · [First search](quickstart.md) · [Troubleshooting](troubleshooting.md)

Start with the [quickstart database](quickstart.md). A hit identifies a chunk, its parent document and a section within that document.

## Choose a retrieval mode

```sh
eris query --db ./demo.db --q deployment --mode lexical
eris query --db ./demo.db --q deployment --mode vector
eris query --db ./demo.db --q deployment --mode hybrid --explain
```

Lexical search ranks matching terms. Vector search compares embeddings. Hybrid combines the two rankings. The offline provider uses word overlap, so try a [semantic provider](embedding-providers.md) if the relevant passages use different words. Lexical search also works when vectors are missing or incompatible.

Read more of the match with `--expand 1` for neighbouring chunks. For the whole section, copy `documentId` and `sectionIndex` from a JSON result.

```sh
eris query --db ./demo.db --q deployment --expand 1 --json
eris document --db ./demo.db --id default/deploy.txt --section 0
eris document --db ./demo.db --id default/deploy.txt
```

## Narrow a shared search

Use [team.yaml](configuration.md) for these examples.

```sh
eris query --config team.yaml --q deployment --group document --facets source
eris query --config team.yaml --q deployment --source team --limit 1
eris query --config team.yaml --q deployment --source-weight team=2 --explain
```

The first query shows one hit per document and counts documents by source. The second excludes the policy file. The third boosts team matches while keeping policy results eligible. For a Confluence collection, check `eris stats` for [metadata coverage](../reference/metadata.md) before filtering by space, author, parent or update date.

## Tune one thing at a time

| Symptom | Try |
| --- | --- |
| One long document dominates | `--group document` or `--max-per-page 2` |
| Relevant results never reach the shortlist | Increase `--candidate-k` per channel, then compare with `--explain` |
| Literal matches deserve more weight | `--fusion weighted --alpha 0.85` gives lexical search more influence |
| Scores from the two channels have very different scales | `--fusion rrf --rrf-k 60` combines rank positions |
| Fresh pages should win close matches | `--priors recency --prior-strength 0.1 --recency-half-life 90d` |
| You need the next page | Keep the query and index fixed. Try `--top-k 20 --offset 5 --limit 5` after the first five results. |

See [worked query examples](query-examples.md) for filter combinations and [output fields](../reference/output.md) for scores and pagination.
