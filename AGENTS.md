# AGENTS.md: compose-rigging

Guidance for AI coding agents working in this repo. `CLAUDE.md` imports it. The workspace-wide
`AGENTS.md` one level up applies too; this file wins on conflict.

## Project overview

The docker-compose engine for `github.com/blairham/stack-spec` stacks. It implements stack-spec's
`engine.Engine` for docker sessions only (`engine.SessionDocker`): it renders a `stack.Stack` to a
compose file and runs it with the `docker compose` CLI on the session's Docker endpoint, and
reads status and acts on services through the same endpoint. Its driver registers as
`docker-compose`. Module `github.com/blairham/compose-rigging`, Go 1.27.

The plugin binary is its own module, `plugins/docker-compose` (stack-spec's `plugin/serve`,
published at `stack/engine/docker-compose` by `publish-plugin.yml` on its `plugins/docker-compose/vX.Y.Z`
release, and built to a local layout by the `Plugin artifacts` CI job on every change). It is where the
process comes in: with no `env` option it fills the docker CLI's environment from its own, and reads
secrets from it; the library still never reads the process. Its `go.mod` replaces the library with
`../..`. `make build`/`make test` run in both modules; the `Real docker conformance` job runs the
suite both in process and over the plugin protocol.

**Pre-release.** The module is `v0`: breaking changes are allowed until `v1`.

## Quick reference

| | |
| --- | --- |
| `make build` | `go build ./...` |
| `make test` | `go test -race ./...` (no docker) |
| `make fmt` / `make vet` / `make tidy` | gofumpt, `go vet`, `go mod tidy` |

## Design decisions

- **The library never touches the process.** No environment reads, standard streams, `os.Exit`,
  signals, working directory or `$HOME`. The Docker endpoint and its TLS material come from the
  session; the `docker` binary and the environment its child process gets come from the engine's
  options. A child process always gets an explicit `Cmd.Env`. `context.Context` is the only way to
  cancel.
- **Render is pure.** Rendering a stack to a compose file reads nothing and runs nothing, and
  returns warnings for anything compose cannot express exactly rather than dropping it.
- **A secret's value never lands in a compose file.** Environment-backed secrets render as
  compose's pass-through form, and secret files as compose secrets.
- **TLS is always verified.** Skip-verify is never a fallback.

## Conventions

- Go, gofumpt, golangci-lint v2 via the pre-commit hook (never by hand); SPDX header on every
  `.go` file. American English, no em dashes in prose.
- No names of other tools, organizations or their services in code, comments, tests or history:
  examples use neutral names (`example.dev`, `web`, `api`).
- The baseline's synced files (`.golangci.yml`, `.pre-commit-config.yaml`, `.gitleaks.toml`,
  `.yamllint.yml`, `.editorconfig`, `.github/renovate.json5`, `.github/CODEOWNERS`, the Scorecard and
  CodeQL workflows) are rendered by `blairham/.github`'s `make sync REPO=compose-rigging`; never
  hand-edit them. It is listed in `repos.yml` there, so the weekly drift check covers it.

## CI/CD

- `ci.yml` calls `blairham/.github`'s `go-ci.yml` (Pre-commit, Build and test, Fuzz); its checks
  report as `CI / <job>`.
- `pr-title.yml` requires a Conventional Commit title: it is the changelog entry and the bump.
- Releases are release-please's (`release-please.yml`): merging its `chore(main): release X.Y.Z`
  pull request tags and calls `release.yml`, which runs `go-release.yml`. It is a library, so
  nothing is built: the release is the tagged source archive, a signed `checksums.txt` and
  provenance. The first release is `v0.0.0`.
- The repository needs the same settings as the other release-please repos: the
  `RELEASE_APP_CLIENT_ID` variable, the `RELEASE_APP_PRIVATE_KEY` secret, private vulnerability
  reporting, and a `main` ruleset requiring the CI, CodeQL and PR title checks.

## Testing

- `go test -race ./...` needs no docker. Files a test reads or writes live under `t.TempDir()`;
  tests never read the real home directory or environment.
- Real-docker tests run in CI only, against the runner's docker.
- New functionality comes with tests in the same pull request; a bug fix with the test that would
  have caught it.
