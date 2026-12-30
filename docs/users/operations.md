# Maintain an index

[Documentation](../README.md#users) · [First search](quickstart.md) · [Troubleshooting](troubleshooting.md)

## Schedule a refresh

Use a stable working directory or absolute paths for the executable, configuration, source paths and database. Give the job access to the required source credentials and any embedding key. Run the job once interactively before scheduling it in Task Scheduler or cron.

```sh
eris index --config team.yaml --progress --json --fail-if-stale
eris stats --config team.yaml --json --fail-if-stale
```

Check each exit code. Capture stdout as one JSON result per command. Keep stderr separately for diagnostics and [progress events](../reference/output.md#progress-events-index---progress). Confirm that all expected sources appear, inspect warnings and compare counts against the previous run.

For exported content, schedule indexing after the crawler finishes. `--fail-if-stale` compares recorded crawl completion with index start. A later crawl timestamp produces exit 2 even if indexing committed. Without a stored crawl timestamp the check passes. It cannot discover a new export created after the run. See [freshness and coverage](../reference/metadata.md#freshness-and-coverage).

## Coordinate access

Readers can use the live index during incremental indexing. Writes are serialised. A rebuild that replaces database files needs exclusive access. If a lock stays busy for five seconds the operation can fail. Use one consistent path, avoid symlink aliases and let an active writer finish before retrying. Direct SQLite tools do not participate in Eris file locks.

## Back up and restore

1. Pause scheduled jobs. Finish or deliberately discard any staged rebuild. Stop MCP clients and wait for all readers and writers to exit.
2. Copy the database and any matching `-wal` and `-shm` sidecars together into a new backup directory while the files are idle. A live database copy can miss committed data in the write-ahead log.
3. Preserve the configuration and the source material needed for a rebuild. Protect backups like the original documents.
4. To test recovery, restore the set under its original filenames in a separate writable directory. Use `eris stats --db ./restore/shared.db` and a known lexical query. Verify source counts before switching clients to the restored path.

Allow room for the existing index, replacement and temporary files during upgrades. Use [sizing guidance](../reference/performance.md#estimate-storage) and measure actual database growth after a small run.

## Rebuild with separate credentials

For a normal rebuild use [one command](indexing.md#rebuild-an-index). When each source must run with its own credentials, prepare one replacement and populate it in separate processes. These example IDs come from [team.yaml](configuration.md).

```sh
eris index --config team.yaml --rebuild-init
eris index --config team.yaml --only team --staged
eris index --config team.yaml --only policy --staged
eris index --config team.yaml --rebuild-publish
eris stats --config team.yaml
```

Run each fill step with only the credentials it needs. Keep the same database path and embedding settings throughout. Publish only after all fills succeed. Publication checks configured source IDs, types and vector compatibility.

If a fill fails, fix the cause and rerun that fill. Initialising again clears the earlier replacement. To abandon it, run `eris index --config team.yaml --rebuild-discard`. Ordinary refreshes are blocked while a staged replacement exists. See the [staged command results](../reference/output.md).

[Diagnose a failed run](troubleshooting.md)
