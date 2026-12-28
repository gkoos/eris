# Contributing

## Workflow

- Branch from a current `main`: `feat/…`, `fix/…`, `docs/…`, `chore/…`.
- One pull request per branch. Squash merge.
- The PR title is a conventional commit (`feat|fix|docs|chore|ci|refactor|test|perf|build|revert`,
  optional scope, optional `!`). CI rejects other titles. The squash subject becomes the commit
  on `main`, and release-please reads it to choose the next version.
- Do not edit release-please PRs, the manifest or the changelog by hand.

## Before review

```sh
gofmt -l .        # must print nothing
go vet ./...
go test -race ./...
golangci-lint run # CI pins v2.12.2
```

## Rules for the module

- Packages must not import Eris. Eris defines the interface it consumes.
- Keep connectors independent of each other and of any indexing code.
- A scan reports whether it was complete. Never let a missing result stand in for deletion.
- A `replace` directive in a consumer's `go.mod` is for local work only and must never reach a PR.
