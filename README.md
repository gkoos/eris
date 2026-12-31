# Eris

Search local files, GitHub repositories, Confluence pages and Jira Cloud issues from your terminal, a Go application or an AI assistant. Eris builds a SQLite index on your machine. You can index and search local documents offline without an API key or a model download.

[![CI](https://github.com/gkoos/eris/actions/workflows/ci.yml/badge.svg)](https://github.com/gkoos/eris/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/gkoos/eris)](https://github.com/gkoos/eris/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://github.com/gkoos/eris/blob/main/LICENSE)
[![Go Version](https://img.shields.io/github/go-mod/go-version/gkoos/eris)](https://github.com/gkoos/eris/blob/main/go.mod)

[Documentation](docs/README.md) · [CLI reference](docs/reference/cli.md) · [Download](https://github.com/gkoos/eris/releases) · [Installation](docs/users/installation.md) · [Tutorial](docs/users/quickstart.md) · [Querying](docs/users/querying.md) · [MCP setup](docs/users/mcp.md)

## Try it with one document

Download the `eris` archive for your operating system and CPU from [Releases](https://github.com/gkoos/eris/releases). Extract `eris` (`eris.exe` on Windows) to a directory on your `PATH`. The separate `eris-mcp` archive is only needed for MCP clients.

Check the installation with `eris --version`. In an empty working directory with the default settings, create a note.

**Bash or zsh**

```sh
mkdir notes
printf '%s\n' 'After deployment, run the smoke tests.' > notes/deploy.txt
```

**PowerShell**

```powershell
New-Item -ItemType Directory -Path notes
Set-Content -Encoding ascii notes/deploy.txt "After deployment, run the smoke tests."
```

Run these commands in either shell.

```sh
eris index ./notes --db ./demo.db
eris query --db ./demo.db --q deployment --mode lexical
eris stats --db ./demo.db
```

The search should find the smoke test instruction. The statistics should show one document. Edit the note and run the same index command again to refresh it. Eris updates changed content incrementally.

## How it works

```mermaid
flowchart LR
    files[Files and folders] --> index[eris index]
    archive[confluence2md exports] --> index
    github[GitHub branches and commits] --> index
    jira[Jira Cloud JQL] --> index
    wiki[Confluence Cloud] --> index
    index --> db[(Local SQLite index)]
    db --> search[Retrieval]
    search --> cli[eris query]
    search --> api[Go API]
    api --> mcp[eris-mcp]
    mcp --> client[AI assistant]
```

A **source** is a file, folder, export, GitHub branch or commit, set of Confluence seed pages or Jira query. Eris extracts text from each **document** and splits it into searchable passages called **chunks**. A search returns matching chunks by default. Use `--group document` to see one match per document.

## Choose your sources

Give each source a stable ID. These examples use separate databases so you can try them independently. Substitute your own paths, repository, site, page URL or project key.

| Source type | Example |
| --- | --- |
| Single file | `eris index --source guide:file=./notes/deploy.txt --db ./guide.db` |
| Folder | `eris index --source team:folder=./notes --db ./team.db` |
| [confluence2md](https://github.com/gkoos/confluence2md) export with `metadata.json` | `eris index --source archive:confluence2md=./output --db ./archive.db` |
| GitHub branch | `eris index --source docs:github=acme/handbook@main --db ./repo.db` (or `@<commit sha>` to pin one commit) |
| Confluence Cloud | `eris index --source wiki:confluence=https://acme.atlassian.net/wiki/spaces/DOCS/pages/123/Page --db ./wiki.db` |
| Jira Cloud | `eris index --source 'eng:jira=https://acme.atlassian.net\|project = ENG' --db ./jira.db` |

For remote sources, see [Jira authentication and JQL](docs/users/sources.md#jira-cloud), [GitHub authentication](docs/users/sources.md#github) and [Confluence authentication](docs/users/sources.md#direct-confluence-cloud-crawl). For local documents, check the [supported formats and extraction limits](docs/reference/supported-formats.md).

To search across sources, include them in the same index command. For example, if you also have a Confluence export in `./output`, run the following.

```sh
eris index --source team=./notes --source archive=./output --db ./shared.db
eris query --db ./shared.db --source team --q deployment
```

**When refreshing a shared index**, a normal run removes sources omitted from the command. Use `--scoped` to refresh only the named sources, or `--only team` with [configured sources](docs/users/configuration.md). See [multi-source indexing](docs/users/indexing.md).

## Choose a search mode

| Mode | How it ranks passages |
| --- | --- |
| `lexical` | Matches query terms with SQLite full-text search. Useful for names and specific terms. |
| `vector` | Compares the query embedding with stored chunk embeddings. |
| `hybrid` | Combines lexical and vector rankings. |

The offline default, `bow-local`, hashes words into vectors. It relies on shared terms and cannot recognise synonyms. For semantic search, [configure an embedding provider](docs/users/embedding-providers.md). Use matching embedding settings for indexing and querying.

```sh
eris query --db ./demo.db --q deployment --mode hybrid --group document --json
```

See [query examples](docs/users/query-examples.md) for filters, pagination, ranking and context. To read the full text of a match, pass its `documentId` to `eris document --db ./demo.db --id default/deploy.txt`.

## Connect an AI assistant

Install `eris-mcp` from the same release and put it on your `PATH`. It reads the index over a local database connection and communicates with the client over stdio.

For VS Code, add the following server to `.vscode/mcp.json`. Replace the example path with the absolute path to the database you just built.

```json
{
  "servers": {
    "eris": {
      "type": "stdio",
      "command": "eris-mcp",
      "env": { "ERIS_DB": "/absolute/path/to/demo.db" }
    }
  }
}
```

Start the server and ask your assistant to search Eris for “deployment”. The [MCP guide](docs/users/mcp.md) covers other clients, shared settings and verification.

## Documentation

| I want to… | Start here |
| --- | --- |
| Search my documents | [User guides](docs/README.md#users) · [Configuration](docs/users/configuration.md) · [Troubleshooting](docs/users/troubleshooting.md) |
| Integrate Eris | [Integration guides](docs/README.md#integrators) · [Go API](docs/integrators/go-api.md) · [CLI JSON contracts](docs/integrators/json-contracts.md) |
| Work on Eris | [Contributor guides](docs/README.md#contributors) · [Architecture](docs/contributors/architecture.md) · [Connectors](docs/contributors/connectors.md) |

## Contributing and licence

See the [development workflow](docs/contributors/development.md) and [contribution guidelines](CONTRIBUTING.md). Eris is available under the [MIT licence](LICENSE). See [third-party notices](THIRD_PARTY_NOTICES.md) for bundled dependencies.

Eris was formerly called `confluence2md-indexer`. Since v1.6.0 the CLI is named `eris`.
