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

## Compare sources

All sources support text search and source filtering. The table describes a normal refresh with unchanged indexing settings. A source-wide failure prevents publication. See [failure handling](../integrators/failure-semantics.md) for exceptions and retries.

| Source | Access | Metadata and filters | Attachments | Refresh and item failures |
| --- | --- | --- | --- | --- |
| File | Local read | Filename, modification time | File itself | Checks the file. A missing file fails the run. |
| Folder | Local read | Relative path, modification time | Supported files in the tree | Scans for changes and deletions. Unreadable items can retain old text. |
| Export | Local read | Manifest, space, authors, reported crawl fields | Counts where supplied | Checks listed pages. A missing page fails validation. Unreadable text can be retained. |
| GitHub | Public or token | Path, blob revision | Supported repository files | Compares commits and blobs. An isolated blob failure removes the item and allows retry. |
| Confluence | Account and token | Space, page, authors, crawl fields | Counts where available | Recrawls seeds. Failed pages can drop out. Incomplete discovery protects unseen pages. |
| Jira | Account and token | Project, issue ID, [issue attributes](../reference/metadata.md#connector-attributes) | Counts only | Relists JQL results. Failed issues drop out and are retried on refresh. |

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

Save the file as `jira.yaml`. Use the site root for `url`. Eris sends the JQL as written, without adding a status or date restriction. Check the selection in Jira with the indexing account first.

```sh
eris index --config jira.yaml --progress
eris stats --config jira.yaml --source engineering-jira --json
eris query --config jira.yaml --q authentication --source engineering-jira --container ENG --json
```

Replace `authentication` with a term from a known issue. Each document includes the key, summary, description and visible comments. Eris records the attachment count without downloading attachment contents. The project key becomes `containerKey` and the update time becomes `revision`.

Use a returned `documentId` in place of `engineering-jira/10042`. The numeric ID differs from the visible issue key. The second command selects completed bugs using exact, case-sensitive values.

```sh
eris document --config jira.yaml --id engineering-jira/10042
eris query --config jira.yaml --q authentication --attributes '{"issueType":"Bug","statusCategory":"done"}' --json
```

Search issue type, status, resolution, priority, components and labels as text. Assignee, reporter, status category and resolution date are metadata only. [Exact filters](../reference/metadata.md#connector-attributes) accept scalar values. For label or component membership use JQL.

After an issue changes, run `eris index --config jira.yaml --only engineering-jira` and repeat the search. Inspect the stored revision and source statistics. For a one-off index without YAML, use a separate database. Quote the entire source because the first pipe separates the site from JQL.

```sh
eris index --source 'engineering-jira:jira=https://company.atlassian.net|project = ENG' --db ./jira-demo.db
```

**A successful empty selection removes all previous issues for that source.** Each sync lists the whole JQL selection and compares content and metadata. A failed listing, rejected credentials or exhausted server retries abort the run without pruning. If one issue has unreadable comments or an invalid Atlassian Document Format body, Eris removes that issue and retries it on the next sync.

The indexing account determines which issues are visible on each sync. Queries do not enforce Jira permissions. See [Jira troubleshooting](troubleshooting.md#jira-cloud-problems) and [failure behaviour](../integrators/failure-semantics.md).

## Combine collections

Use the [shared configuration example](configuration.md) or [search four sources together](query-examples.md#search-across-sources). Anyone able to read that database can read the indexed text. Keep separate databases for audiences with different access rights.

[Next: choose the scope of an update](indexing.md)
