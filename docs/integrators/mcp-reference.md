# Integrate an MCP client

[Documentation](../README.md#integrators) · [Integration overview](overview.md)

Use the [setup guide](../users/mcp.md) to start `eris-mcp` over stdio. The server exposes seven read tools, each with a prefixed name and a bare alias. Discover them with `tools/list`. A call to `search` echoes `search`, while a call to `eris.search` echoes `eris.search`.

## Decode a tool result

1. Handle protocol and transport failures first. For a returned tool result, check `isError` before decoding any success fields.
2. Read the text content block. A successful call carries a JSON **string** there. Parse it once to obtain the Eris payload.
3. Check `schemaVersion` (currently `"2"`), `tool` and `dbPath`. These identify the response. CLI `command` and `pagination` are not required MCP fields.
4. Treat error text as diagnostics. Do not assume a failed tool call contains JSON. Bound retries for a transient lock. Correct invalid input or settings before retrying.

## Tool matrix

Every tool accepts an optional `dbPath`. Resolution order is per-call path, `ERIS_DB`, `db.path` from `ERIS_CONFIG`, then `eris.db` in the server working directory. The server rereads the named file on each call. No implicit working-directory YAML file is loaded.

| Tool | Required arguments | Success fields beyond the envelope |
| --- | --- | --- |
| `eris.stats` | None | `stats` with counts, metadata coverage, vector state and freshness |
| `eris.list_sources` | None | `count`, `sources` with indexed IDs, types and document and chunk counts |
| `eris.list_containers` | None | `count`, `containers` with nonempty container keys |
| `eris.search` | `query` | `request`, `count`, `total`, `results` and optional `facets` |
| `eris.facets` | `query` | `request`, `total`, `facets`. No result rows. |
| `eris.get_document` | `documentId` | `document`, `sections`, paged text |
| `eris.get_section` | `documentId`, `sectionIndex` | `document`, `sectionIndex`, optional `breadcrumb`, paged text |

Source inventory comes from the index. It cannot tell you whether a specific writer attempt committed. Use [source state](source-lifecycle.md#reconcile-a-lost-response) for that.

## Search, then expand a result

These are the `params` objects of two `tools/call` requests against the [example collection](overview.md#build-a-small-integration). Take the ID and section index from the first result in your own application.

```json
{
  "name": "eris.search",
  "arguments": {
    "query": "deployment",
    "sources": ["team"],
    "group": "document",
    "facets": ["source"],
    "limit": 1
  }
}
```

```json
{
  "name": "eris.get_section",
  "arguments": {
    "documentId": "team/deploy.txt",
    "sectionIndex": 0,
    "offset": 0,
    "maxChars": 1000
  }
}
```

Search returns excerpts. Read a complete section before relying on a statement that may be qualified elsewhere. An empty search has `results: []`.

## Search and facet arguments

| Purpose | Fields |
| --- | --- |
| Ranking | `mode`, `fusion`, `alpha`, `rrfK`, `candidateK`, `topK` |
| Presentation | `offset`, `limit`, `expand`, `group` (`document`), `maxPerPage`, `facets` |
| Scope | `sources`, `containers`, `containerKey`, `host`, `externalId`, `parentId`, `attributes` |
| Metadata | `author`, `createdBy`, `modifiedBy`, `depthMin`, `depthMax`, `seedOnly`, `hasAttachments` |
| Dates | `fromDate`, `toDate`, `updatedSince` |
| Provider | `embeddingProvider`, `embeddingModel`, `embeddingDim`, `embeddingBaseURL`, `embeddingApiKeyEnv`, `embeddingAuthHeader`, `embeddingAuthScheme`, `embeddingSkip` |
| Input | `embeddingDocumentPrefix`, `embeddingQueryPrefix`, `embeddingContext` |

Use arrays for `sources`, `containers`, `facets` and `embeddingContext`. `containers` takes precedence over `containerKey`. Use native numbers and booleans. Some malformed search values silently fall back to defaults. Validate inputs in the client. Ranking priors and source weights come from configuration.

Without overrides, search uses hybrid weighted fusion, alpha 0.70, RRF constant 60, 50 candidates per channel and a top 10. The search offset counts ranked rows. `limit: 0` inherits `topK`. `total` reflects the ranked set after the top-K cutoff. Facets count documents before that cutoff. The facets tool forces document grouping and defaults to container, author and source. Its empty facet map is `{}`.

## Page through text safely

Both read tools return `content`, `offset`, `totalChars` and optional `nextOffset` at the top level. Positions count Unicode code points. The default `maxChars` is 20,000 and the maximum is 100,000. Use nonnegative integers. An offset beyond the end fails.

- Request `maxChars: 0` for metadata and, for a document, the section list. Stop after this call. The returned `nextOffset` can equal the current offset.
- For text, request a positive page size. Append `content` and pass `nextOffset` unchanged until absent. Reject a non-advancing offset.
- Compare `document.revision` across pages when available. If it changes, restart the read. When a section disappears, refresh the document's section list.

See [full tool descriptions](../reference/mcp.md#tools), [response examples](../reference/mcp.md#sample-payloads) and [credential boundaries](credentials.md).
