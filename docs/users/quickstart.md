# Search two notes offline

[Documentation](../README.md#users) · [Troubleshooting](troubleshooting.md)

Allow a few minutes. Start in an empty directory with [Eris on your PATH](installation.md), no `ERIS_CONFIG` or `ERIS_EMBEDDING_*` overrides and no configuration file. The default provider runs locally.

## 1. Create a small collection

Choose one shell. The rest of the tutorial uses the same Eris commands on both platforms.

**Bash or zsh**

```sh
mkdir notes
printf '%s\n' 'After deployment, run the smoke tests.' > notes/deploy.txt
printf '%s\n' 'Keep a weekly backup of the database.' > notes/backup.txt
```

**PowerShell**

```powershell
New-Item -ItemType Directory notes
Set-Content -Encoding ascii notes/deploy.txt 'After deployment, run the smoke tests.'
Set-Content -Encoding ascii notes/backup.txt 'Keep a weekly backup of the database.'
```

## 2. Build and inspect the index

```sh
eris index ./notes --db ./demo.db
eris stats --db ./demo.db
```

Look for `documents: 2` and `chunks: 2`. Each short note fits into one searchable passage. The database sits outside the source directory so you can replace the notes independently.

## 3. Find a passage and read its section

```sh
eris query --db ./demo.db --q deployment --mode lexical --json
eris document --db ./demo.db --id default/deploy.txt --section 0
```

The first command searches for a word. In `results[0]`, look for `documentId` equal to `default/deploy.txt` and `sectionIndex` equal to `0`. Pass those two values to the second command to read the section containing the match. Omit `--section` for the full document.

## 4. Refresh one changed note

In a text editor, replace the contents of `notes/deploy.txt` with the following sentence and save it.

> After deployment, run the smoke tests and check the dashboard.

```sh
eris index ./notes --db ./demo.db
eris query --db ./demo.db --q dashboard --mode lexical
```

The refresh should update one document and skip the unchanged backup note. The new query should return the updated sentence. If it doesn't, check the [database path and file timestamps](troubleshooting.md).

## Where to go next

- [Add a policy file and search two sources](configuration.md).
- [Index your own files, GitHub repository, Confluence pages or Jira issues](sources.md).
- [Tune a search](querying.md) or [connect an MCP client](mcp.md).
