# Configure Eris

[Documentation](../README.md#users) · [First search](quickstart.md) · [Troubleshooting](troubleshooting.md)

Use a file when you want indexing and search to share a database, source list and embedding settings. A one-off local search needs no configuration.

## Try two sources

Start with the [two notes](quickstart.md). Beside the `notes` folder create `policy.txt` containing “Deployment requires approval.” Save this as `team.yaml` in the same directory.

```yaml
db:
  path: ./shared.db
sources:
  - id: team
    type: folder
    path: ./notes
  - id: policy
    type: file
    path: ./policy.txt
embedding:
  provider: bow-local
query:
  mode: hybrid
  top_k: 5
  candidate_k: 30
  source_weights:
    - id: policy
      weight: 1.25
```

```sh
eris index --config team.yaml
eris stats --config team.yaml
eris query --config team.yaml --q deployment --group document --facets source
```

Expect three documents in total. Both the policy and the deployment note match. Their document IDs start with `policy/` and `team/` respectively. The policy weight multiplies relevance by 1.25 without guaranteeing first place.

## How settings are selected

The CLI loads one file. An explicit `--config` takes priority over `ERIS_CONFIG`, followed by `config.yaml` in the working directory. An explicitly selected file must exist. Relative source and database paths resolve from the process working directory. Use absolute paths for schedules and clients that start elsewhere.

| Setting | Highest priority first |
| --- | --- |
| CLI database | `--db`, `db.path`, command default |
| Index inputs | Positional path or repeated `--source` replaces the configured list. Use `--only` to select configured IDs. |
| Query defaults | Explicit flags, `query` keys, built-in defaults |
| Embeddings | Explicit flags, nonempty `ERIS_EMBEDDING_*` variables, `embedding` keys, provider defaults |
| MCP database | Per-call `dbPath`, `ERIS_DB`, `db.path` from `ERIS_CONFIG`, then `eris.db` in the server working directory |

A single folder or export defaults to `eris.db` inside the folder. A single file, remote source or multiple sources require an explicit database path. Read commands otherwise look for `eris.db` in the working directory. MCP only loads a file when `ERIS_CONFIG` is set.

## YAML reference

See the [annotated example](../../config.example.yaml) for all sections. Unknown keys fail validation. Use a YAML list for `sources`, with a stable `id` and the fields for that [source type](sources.md). A folder argument and `--source` cannot be combined.

| Key under `query` | Default | Meaning |
| --- | --- | --- |
| `mode` | `hybrid` | `lexical`, `vector` or `hybrid` |
| `fusion`, `alpha` | `weighted`, 0.70 | Lexical weight from 0 to 1. With `rrf` use rank positions instead. |
| `top_k`, `candidate_k` | 10, 50 | Positive result count and candidate count per channel |
| `expand` | 0 | Number of neighbouring chunks on either side |
| `priors` | `[]` | Choose from `recency`, `authority`, `seed`, `depth`, `richness` |
| `prior_strength`, `recency_half_life` | 0, `0s` | Zero selects built-in values of 0.15 and 180 days when used |
| `source_weights` | unset | Unique ID and weight pairs, from 0.000001 to 1000000 |

Use flags for per-question filters, grouping, pagination and output. For example, `eris query --config team.yaml --q deployment --mode lexical --source team` overrides the mode and limits this search to team notes.

### Embedding keys

| Keys under `embedding` | Use |
| --- | --- |
| `provider`, `model`, `dimension`, `skip` | Choose a provider and vector size or omit embeddings. The default is `bow-local` at 256 dimensions. |
| `base_url`, `path`, `auth_header`, `auth_scheme` | HTTP endpoint and authentication format |
| `api_key_env`, `api_key` | Prefer the name of an environment variable. Never supply both. |
| `headers`, `query_params` | YAML lists of `key=value` strings |
| `document_prefix`, `query_prefix`, `context` | Model-specific input and document metadata |
| `batch_size`, `timeout`, `max_retries` | Request size, duration and retry budget. The example uses 64, `45s` and 3. |

An explicitly supplied empty string flag can clear a configured prefix. Keep tokens out of shared files. Check the [provider reference](embedding-providers.md) before changing vector settings.

[Next: refresh one source](indexing.md)
