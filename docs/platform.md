# The Eris platform

[Documentation](README.md) · [Architecture](contributors/architecture.md) · [Integration options](integrators/overview.md)

## Overview

Eris indexes local files, GitHub branches and Confluence content into a SQLite database. The optional [confluence2md](https://github.com/gkoos/confluence2md) crawler produces a portable Markdown export. You can also crawl Confluence directly from Eris.

## Architecture

The [system diagram](../README.md#how-it-works) shows where the CLI, Go API and MCP server share the index. See [package boundaries](contributors/architecture.md#package-boundaries) for the implementation.

## Data Flow

<a id="1-collect--confluence2md-folders-and-documents"></a>
<a id="2-index--eris"></a>
<a id="3-serve--eris-mcp"></a>

| Stage | What runs | Output |
| --- | --- | --- |
| Select sources | Choose a [source type](users/sources.md) and stable ID. For an export, complete the crawl before indexing. | A collection of files, a manifest, a pinned repository commit or a live crawl |
| Build and refresh | `eris index` extracts text, splits documents into chunks and computes optional vectors. | A local database with stored text, metadata, full-text rows and embeddings |
| Search | `eris query` or the [Go API](integrators/go-api.md) retrieves passages from the database. | Ranked passages and IDs for complete documents and sections |
| Serve an assistant | `eris-mcp` exposes the [read tools](integrators/mcp-reference.md) over stdio. | Search, facets, inventory, statistics and paged text |

A reader sees published content. Run the writer again to pick up changes at the origin. A remote embedding provider receives input text. An AI client can send retrieved text to its model. See [credential and data boundaries](integrators/credentials.md).

## Quick Start

[Install Eris](users/installation.md), [create the sample collection](users/quickstart.md) and [connect an assistant](users/mcp.md). To keep the index current, [schedule refreshes](users/operations.md).

## Repository Links

- [Eris CLI](../cmd/eris/)
- [Eris MCP server](../cmd/eris-mcp/)
- [Source connectors](../connectors/)
- [Optional Confluence exporter](https://github.com/gkoos/confluence2md)
