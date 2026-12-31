# Choose a source

[Documentation](../README.md#users) · [First search](quickstart.md) · [Troubleshooting](troubleshooting.md)

A source ID identifies a collection across runs. Keep it stable so filters and document IDs continue to work. Use a different ID for an unrelated collection. The examples below use separate databases.

| Type | YAML fields besides `id` and `type` | What Eris reads |
| --- | --- | --- |
| `file` | `path` | One supported local file |
| `folder` | `path` | Local notes and documents below a directory |
| `confluence2md` | `path` | Export manifest and the pages it lists |
| `github` | `repository`, and `branch` or `commit` | One repository at a branch head or a pinned commit |
| `confluence` | `seeds` | Confluence Cloud pages discovered from seed URLs |
| `jira` | `url`, `jql` | Jira Cloud issues the JQL query selects |

## Files and folders

```sh
eris index --source guide:file=./notes/deploy.txt --db ./guide.db
eris index --source team:folder=./notes --db ./team.db
```

Use `file` to limit indexing to one document. A missing file fails the run and preserves the previous copy. A folder scan can remove documents when files disappear. Eris reads Markdown and plain text as well as PDF, Word, OpenDocument, PowerPoint, Excel and RTF. Check [extensions, limits and extraction warnings](../reference/supported-formats.md) before importing a large collection.

## Confluence exports

```sh
eris index --source archive:confluence2md=./output --db ./archive.db
```

Point to the directory containing `metadata.json` from [confluence2md](https://github.com/gkoos/confluence2md). Keep the relative page paths intact. An empty manifest or missing listed page can fail the source. Finish exporting before indexing.

When the type is omitted, a new local source is detected from the path. A directory with `metadata.json` is treated as an export. Specify `folder` to read ordinary notes beside an unrelated manifest. An export must contain a nonempty `metadata.json` page list with a regular file inside the export root for each `local_path`. A listed file that exists but cannot be read can retain its previous content. See [source failure rules](../integrators/failure-semantics.md).

## GitHub

```sh
eris index --source handbook:github=acme/handbook@main --db ./handbook.db
eris index --source handbook:github=acme/handbook@9f1c2e7a4b6d8e0f3a5c7e9b1d3f5a7c9e1b3d5f --db ./handbook.db
```

Replace `acme/handbook@main` with the owner, repository and branch, or with a full 40-character commit SHA to pin the source to that commit for repeatable builds. A pinned source never consults the branch head: its documents change only when the pin is edited. A github source takes a `branch` or a `commit`, not both. Public repositories can work anonymously. For private access or higher rate limits, provide `GITHUB_TOKEN` in the indexing process environment. Use `ERIS_GITHUB_API_URL` for a GitHub Enterprise API endpoint.

No local clone is needed. Each run reads one commit (the branch head when the run starts, or the pinned commit), so a moving branch cannot mix revisions. Use `eris stats --source handbook --db ./handbook.db` to inspect the committed result. An unchanged commit can skip the tree scan. After an isolated failure, the next refresh checks the same commit again. At a new commit Eris compares blob IDs and downloads changed files. A full rebuild reads all blobs. See [GitHub retry behaviour](../integrators/failure-semantics.md).

## Direct Confluence Cloud crawl

Supply `CONFLUENCE_USERNAME` and `CONFLUENCE_TOKEN` through the process environment. Optional settings are `CONFLUENCE_AUTH_MODE` (`auto`, `classic` or `scoped`) and `CONFLUENCE_CLOUD_ID`. Keep credentials out of the YAML file.

```yaml
db:
  path: ./wiki.db
sources:
  - id: wiki
    type: confluence
    seeds:
      - https://acme.atlassian.net/wiki/spaces/DOCS/pages/123/Page
      - https://acme.atlassian.net/wiki/spaces/DOCS/pages/456/Other
```

Replace both URLs with accessible pages. Save as `wiki.yaml` and run `eris index --config wiki.yaml --progress`. This crawls from the seeds on each run and renders in memory. No export directory is created. Repeat `--source wiki:confluence=URL` with the same ID to supply multiple seeds without YAML. Comments can contribute indexed text and links. Discovery also follows children and supported macros. Look for `incomplete`, `incompleteReasons` and `retainedPages` in [index output](../reference/output.md). See [failure behaviour](../integrators/failure-semantics.md) when pages are missing.

## Jira Cloud

Supply `JIRA_USERNAME` (the Atlassian account email) and `JIRA_TOKEN` through the process environment. Optional settings are `JIRA_AUTH_MODE` (`auto`, `classic` or `scoped`) and `JIRA_CLOUD_ID`. Keep credentials out of the YAML file.

```yaml
db:
  path: ./jira.db
sources:
  - id: engineering-jira
    type: jira
    url: https://company.atlassian.net
    jql: project = ENG
```

The `url` is the Jira Cloud site itself, not an API path. `jql` is sent to Jira as written: no status restriction, date limit or rewriting is added, so one query can cover several projects or any status or label selection. Without YAML, write `--source 'engineering-jira:jira=https://company.atlassian.net|project = ENG'`, quoting the whole value because the query contains spaces. The first `|` separates the site URL from the query. Save the YAML as `jira.yaml` and run `eris index --config jira.yaml --progress`.

One issue is one document, including its description and its visible comments; attachment contents are never downloaded. Each issue's key and summary become the title, its project key the container, and its update time the document revision. The issue type, status, resolution, priority, components and labels appear in the document text and as attributes; the assignee, reporter, status category and resolution date are attributes only. Filter on them exactly, for example `eris query --q 'authentication' --source engineering-jira --container ENG --attributes '{"issueType":"Bug","statusCategory":"done"}'`.

Every sync lists the whole JQL selection again and lets the existing content and metadata checks decide what to rewrite, so an empty query result removes the previously indexed issues of that source. An issue that fails on its own (its comments cannot be read, or its body is not a valid Atlassian Document Format document) is removed from the index and retried on the next sync, while a failed listing, rejected credentials or exhausted server errors fail the run and prune nothing. The Jira credentials decide which issues are visible on each sync; queries do not enforce Jira permissions. See [failure behaviour](../integrators/failure-semantics.md).

## Combine collections

Use the [shared configuration example](configuration.md) to put multiple sources in one index. Anyone able to read that database can read the indexed text. Keep separate databases for audiences with different access rights.

[Next: choose the scope of an update](indexing.md)
