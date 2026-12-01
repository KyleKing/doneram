# Agent guidelines

## Check ladder

Run in order, all must pass before pushing (CI runs the same):

1. `go build ./...`
2. `go test ./...` (needs `pkl` and `mise` on PATH)
3. `golangci-lint run` (version pinned in `mise.toml`)
4. `go test -coverprofile=coverage.out -covermode=atomic ./... && go tool cover -func=coverage.out | tail -1` (CI fails under 80% total)

`mise run pre-push` runs 1 to 3.

## Known false negatives

- Tests answer from stubs and `httptest`, so GitHub rate limits, ETag revalidation, cooldown timing, and copier template ownership are only exercised by running `GITHUB_TOKEN=$(gh auth token) doneram check` against a real repo
- CI runs on Linux, so macOS-only path behavior (symlinked temp directories) passes there and can fail locally
- `doneram check` is read-only and writes to the GitHub cache in `os.UserCacheDir()/doneram/http`. Set `DONERAM_GITHUB_RESERVE` to the number of REST calls to leave for other users of the token

## Skills

[.agents/skills](./.agents/skills) holds the skills for finishing a doneram bump branch.
