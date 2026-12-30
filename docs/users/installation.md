# Install Eris

[Documentation](../README.md#users) · [First search](quickstart.md) · [Troubleshooting](troubleshooting.md)

Install `eris` for indexing and searching. Add `eris-mcp` from the same release if an AI client will read the index. The binaries run without a Go installation or a separate database server.

## Choose an archive

Download [a release](https://github.com/gkoos/eris/releases) and its `checksums.txt`. The filenames start with `eris_` or `eris-mcp_`, followed by the version without the leading `v` and one of these suffixes.

| System | Intel or AMD 64-bit | ARM 64-bit |
| --- | --- | --- |
| Linux | `linux_amd64.tar.gz` | `linux_arm64.tar.gz` |
| macOS | `darwin_amd64.tar.gz` | `darwin_arm64.tar.gz` |
| Windows | `windows_amd64.zip` | `windows_arm64.zip` |

On Linux or macOS, `uname -m` reports `x86_64` for amd64 and `arm64` or `aarch64` for arm64. On Windows, check **Settings → System → About → System type**.

## Linux and macOS

In the download directory, set `archive` to the exact filename. Compare the printed SHA-256 hash with the line for that file in `checksums.txt`. Stop if they differ.

```sh
archive=eris_VERSION_linux_amd64.tar.gz
grep -F "  $archive" checksums.txt
# Linux
sha256sum "$archive"
# macOS instead
# shasum -a 256 "$archive"
```

Extract just the executable. The following commands add the install directory to the current shell. Add the export line to your shell profile to keep it across sessions.

```sh
mkdir -p "$HOME/.local/bin"
tar -xzf "$archive" -C "$HOME/.local/bin" eris
export PATH="$HOME/.local/bin:$PATH"
eris --version
```

For MCP, repeat the checksum check for its archive and use `eris-mcp` as the final argument to `tar`.

## Windows PowerShell

Replace the filename and run in the download directory. The script stops before extraction if the checksum is missing or different. Use a fresh destination for a new version.

```powershell
$archive = 'eris_VERSION_windows_amd64.zip'
$hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $archive).Hash
if ((Get-Content checksums.txt) -notcontains "$hash  $archive") {
  throw 'Missing or mismatched checksum'
}
$bin = Join-Path $HOME 'bin\eris'
Expand-Archive -LiteralPath $archive -DestinationPath $bin
$env:Path = "$bin;$env:Path"
eris --version
```

Add that directory to your user `Path` in Environment Variables for future terminals. For MCP, verify the second archive the same way and extract it to its own directory. Use the full path to `eris-mcp.exe` in the client if it cannot find the executable.

## Build from source

From a checkout with the Go version specified by [go.mod](../../go.mod), run `task build` with [Task](https://taskfile.dev/) or run Go directly.

```sh
go build -o bin/eris ./cmd/eris
go build -o bin/eris-mcp ./cmd/eris-mcp
```

On Windows append `.exe` to each output filename. Put the checkout's `bin` directory on your PATH. A local build reports `dev`.

## Upgrade

Read the [changelog](../../CHANGELOG.md), [back up the index](operations.md#back-up-and-restore) and stop MCP clients before replacing binaries. Check `eris --version` and run `eris stats --db ./demo.db` against your actual database. If Eris requests a rebuild, use the [original source configuration](indexing.md#rebuild-an-index). Restart the client and verify a known result.

[Next: build your first index](quickstart.md)
