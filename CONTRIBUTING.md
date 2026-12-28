# Contributing to Eris

Start with the [development guide](docs/contributors/development.md) for the Go toolchain, local builds and a scratch index. Work on a branch and keep the change focused.

## Development workflow

From the repository root with [Task](https://taskfile.dev/) installed, run the following checks.

```sh
task build
task lint
task test
```

Use the [testing guide](docs/contributors/testing.md) to choose focused tests, fuzz targets and offline checks. For query parser changes run `task test:fuzz`. For embedding changes run `task smoke:vector`.

## Code style

Format Go changes with `gofmt` and add regression tests for behaviour changes. Use synthetic fixtures and keep credentials and local indexes out of commits. See the [architecture](docs/contributors/architecture.md), [connector](docs/contributors/connectors.md) and [extraction](docs/contributors/extraction.md) guides for extension points.

## Pull requests

Choose a [conventional title](docs/contributors/releases.md#write-a-useful-squash-title) such as `fix(query): preserve tied candidates`. Explain what changed and why, include test evidence, and identify any follow-up work, compatibility changes or rebuild requirements.

[All contributor guides](docs/README.md#contributors)
