# Choose an embedding provider

[Documentation](../README.md#users) · [First search](quickstart.md) · [Troubleshooting](troubleshooting.md)

Embeddings let Eris compare a query with stored passages as vectors. Decide first whether the text may leave the machine.

| Goal | Choice | What to expect |
| --- | --- | --- |
| Exact terms only | `--skip-embeddings` at index time, `--mode lexical` at query time | No vector storage needed |
| Offline hybrid search | `bow-local` | Built in, no key or download. Similarity depends on word overlap. |
| Semantic similarity on your own machine | [Local compatible server](../reference/embedding-providers.md#keyless-local-servers) | You run a model and configure its endpoint |
| Hosted semantic search | [OpenAI](../reference/embedding-providers.md#openai) or [compatible endpoint](../reference/embedding-providers.md#openai-compatible-endpoints) | The provider receives document inputs at index time and query inputs at search time. Charges may apply. |

## Compare settings without replacing your index

Try a different local dimension in a separate database using the [sample notes](quickstart.md).

```sh
eris index ./notes --db ./trial.db --embedding bow-local --embedding-dim 512
eris stats --db ./trial.db
eris query --db ./trial.db --q deployment --embedding bow-local --embedding-dim 512
```

Check for `bow-local:fnv1a@512` in the statistics. Changing dimensions tests the configuration path. It does not turn word overlap into semantic similarity.

## Switch to a hosted model

Only send content the provider is allowed to process. Set `OPENAI_API_KEY` outside the file. Save the following as `hosted.yaml`.

```yaml
db:
  path: ./hosted.db
embedding:
  provider: openai
  model: text-embedding-3-small
  api_key_env: OPENAI_API_KEY
```

```sh
eris index ./notes --config hosted.yaml
eris query --config hosted.yaml --q "what should I verify after a release?"
```

Compare results on several questions before changing a shared index. To use the same settings in MCP, pass an absolute `ERIS_CONFIG` path and make the key available to the server process.

## Keep vector spaces consistent

Provider, model, dimensions and input settings such as `embedding.context` can change vector identity. Refresh all sources together after a change. A vector or hybrid query using a different identity fails. Use `--mode lexical` to read the index while resolving the mismatch.

See the [flag and environment reference](../reference/embedding-providers.md#flag-and-environment-reference) for request limits, headers, prefixes, context and retry settings.
