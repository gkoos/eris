# Scope credentials to each process

[Documentation](../README.md#integrators) · [Integration overview](overview.md)

Separate acquisition from retrieval. A writer may need both a remote source token and an embedding key. A reader using the same hosted model may need the embedding key. Reading indexed text does not require the original GitHub, Confluence or Jira credentials.

| Operation | Supply to this process | Where data goes |
| --- | --- | --- |
| Local file, folder or export | Filesystem access to inputs, database and working directory | Local extraction. The selected provider determines whether text leaves the machine. |
| GitHub branch | `GITHUB_TOKEN` for private access or authenticated rate limits. Optional `ERIS_GITHUB_API_URL` for Enterprise. | The configured GitHub API receives repository and revision requests. |
| Direct Confluence Cloud | `CONFLUENCE_USERNAME`, `CONFLUENCE_TOKEN`. Optional `CONFLUENCE_AUTH_MODE` (`auto`, `classic`, `scoped`) and `CONFLUENCE_CLOUD_ID`. | The crawler contacts Confluence from the configured seeds. |
| Jira Cloud | `JIRA_USERNAME` (the account email), `JIRA_TOKEN`. Optional `JIRA_AUTH_MODE` (`auto`, `classic`, `scoped`) and `JIRA_CLOUD_ID` (refused when the run reads more than one Jira site in `auto` or `scoped` mode). | The connector probes `/rest/api/3/myself` to validate the credentials, then reads the JQL search and the comments of each selected issue from the site, or through the Atlassian gateway in scoped mode. |
| Offline retrieval | `bow-local` needs no provider key. Lexical mode needs no embedding provider. | Search runs against the local index. |
| Hosted embeddings | Set `embedding.api_key_env` or `--embedding-api-key-env` to the **name** of the secret variable. | Indexing sends document inputs and any configured context. Vector and hybrid searches send query inputs. |
| MCP tools | Set `ERIS_DB` or `ERIS_CONFIG` and the required provider environment. | Returned passages and metadata are available to the client and may be passed to its model. |

## Two jobs with separate source credentials

Save the following as `remote.yaml`, replacing the example repository and seed. Configure the job runner to inject secrets only for the named job. Use a shared working directory or absolute paths.

```yaml
db:
  path: ./remote.db
sources:
  - id: handbook
    type: github
    repository: acme/handbook
    branch: main
  - id: wiki
    type: confluence
    seeds:
      - https://acme.atlassian.net/wiki/spaces/DOCS/pages/123/Page
embedding:
  provider: bow-local
```

Run the first process with GitHub credentials only.

```sh
eris index --config remote.yaml --only handbook --attempt-id handbook-41 --json
```

Run the second process with Confluence credentials only.

```sh
eris index --config remote.yaml --only wiki --attempt-id wiki-42 --json
```

Each scoped refresh publishes independently. Readers can see the handbook update before the wiki update. For an all-at-once switch, use [staged publication](source-lifecycle.md#stage-a-replacement-across-processes). Pass the same provider configuration to both fills and inject any required provider secret separately.

## Protect the reader and the index

- `--only` selects sources. It does not strip inherited environment variables. Start each worker with an explicit environment and a trusted executable, configuration and endpoint.
- Keep secret values out of arguments, committed YAML, logs and examples. The settings parser accepts a literal `embedding.api_key`, but combining it with `api_key_env` is invalid. See [provider options](../reference/embedding-providers.md).
- Restrict access to database files, sidecars, backups, staged replacements and captured responses. Stored documents can remain readable after upstream permissions change. Refresh or remove affected content and control access to old copies.
- A search filter is not an access control. Separate indexes and OS permissions for different audiences. MCP permits per-call database paths and embedding overrides. Restrict untrusted arguments in the hosting application and limit the server process's filesystem, network and secret access.
- Avoid logging complete requests and results. A query echo can contain user text and filters. Diagnostics can include paths and source identifiers.
