# Connect Eris to an MCP client

[Documentation](../README.md#users) · [First search](quickstart.md) · [Troubleshooting](troubleshooting.md)

The client starts `eris-mcp` as a local stdio process. It reads an existing index. Use `eris index` separately to refresh the content. An assistant may send returned passages to its model, so choose a database appropriate for that client.

## Prepare the server

1. [Install both executables](installation.md) from the same release.
2. Complete the [offline tutorial](quickstart.md) and run `eris stats --db ./demo.db`. Expect two documents.
3. Get the absolute database path with `Resolve-Path ./demo.db` in PowerShell or `printf '%s\n' "$PWD/demo.db"` in a Unix shell.
4. Replace `/absolute/path/to/demo.db` below. A Windows path such as `C:/work/eris/demo.db` works in JSON without escaping backslashes.

## Register one client

### VS Code

Merge the server into `.vscode/mcp.json` in your workspace. Keep existing servers. Start Eris from the editor's MCP controls. See [VS Code MCP settings](https://code.visualstudio.com/docs/agent-customization/mcp-servers).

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

### Codex CLI

```sh
codex mcp add eris --env ERIS_DB=/absolute/path/to/demo.db -- eris-mcp
```

See [Codex MCP configuration](https://developers.openai.com/codex/mcp/) for persistent TOML settings.

### Claude Code

```sh
claude mcp add --env ERIS_DB=/absolute/path/to/demo.db --transport stdio eris -- eris-mcp
```

See [Claude Code MCP configuration](https://code.claude.com/docs/en/mcp) for scope and environment options.

## Verify a complete lookup

Ask the assistant to use Eris for each step. The example assumes the updated deployment note.

| Ask | Expected tool and result |
| --- | --- |
| “How many documents are in this Eris index?” | `eris.stats` should report two documents |
| “List the sources and container keys.” | `eris.list_sources` includes `default`. `eris.list_containers` can be empty for local notes. |
| “Search for deployment and show the document ID.” | `eris.search` returns `default/deploy.txt` |
| “Count matching documents by source.” | `eris.facets` groups matches by source |
| “Read the matching section, then the whole note.” | `eris.get_section` and `eris.get_document` return the smoke test and dashboard instructions |

The server also accepts bare names such as `search`. See the [tool arguments](../reference/mcp.md#tools) and [response examples](../reference/mcp.md#sample-payloads).

## Share settings

Set `ERIS_CONFIG` to the absolute path of the CLI configuration file. MCP does not automatically load a working-directory `config.yaml`. An explicit `ERIS_DB` overrides `db.path`. Use absolute paths in shared files and supply any embedding key in the server's environment. Source credentials are only needed by the indexing process.

If the server fails to start, try an absolute executable path. If the CLI and client disagree, compare their database paths and embedding identities using statistics. See [troubleshooting](troubleshooting.md).
