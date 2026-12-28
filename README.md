# compose-rigging

[![CI](https://github.com/blairham/compose-rigging/actions/workflows/ci.yml/badge.svg)](https://github.com/blairham/compose-rigging/actions/workflows/ci.yml)
[![CodeQL](https://github.com/blairham/compose-rigging/actions/workflows/codeql.yml/badge.svg)](https://github.com/blairham/compose-rigging/actions/workflows/codeql.yml)
[![OpenSSF Scorecard](https://api.securityscorecards.dev/projects/github.com/blairham/compose-rigging/badge)](https://scorecard.dev/viewer/?uri=github.com/blairham/compose-rigging)
[![Go Reference](https://pkg.go.dev/badge/github.com/blairham/compose-rigging.svg)](https://pkg.go.dev/github.com/blairham/compose-rigging)
[![Go version](https://img.shields.io/github/go-mod/go-version/blairham/compose-rigging)](go.mod)
[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

The docker-compose engine for [stack-spec](https://github.com/blairham/stack-spec) stacks. It
renders a `stack.Stack` to a compose file and runs it with `docker compose` on the Docker endpoint
of a docker session, so a stack that runs on Kubernetes through one engine runs on a single Docker
host through this one.

> **Status: pre-release.** Until `v1`, breaking changes are allowed.

- **Engine name:** `docker-compose`, the name a backend's `engine:` uses.
- **Plugin address:** `blairham/stack/engine/docker-compose` (`ghcr.io`), stack-spec's engine plugin
  protocol (family `stack-engine`, protocol 1), signed keyless at `plugins/docker-compose/vX.Y.Z`.
  A host such as kind-compose downloads it when a backend says `engine: docker-compose`. As a plugin
  it runs with the host's environment: with no `env` option the docker CLI gets the host's `PATH`,
  `HOME`, `DOCKER_CONFIG`, `TMPDIR`, proxy and certificate variables, and a secret's value is read
  from the variable `render.SecretVariable` names.
- **Sessions:** docker only (`engine.SessionDocker`). The session's endpoint and TLS material are
  the engine's only way to the daemon; it never reads `DOCKER_HOST` or a Docker context.

## Why

A stack-spec stack describes services once, neutrally, and an engine runs it. A Kubernetes engine
needs a cluster; this one needs only a Docker host. The same `stack.yaml` runs on either, and where
compose cannot do exactly what a Kubernetes engine does, this engine says so in a warning or
refuses with a typed error rather than dropping what the stack asked for.

## What works

| | Entry point |
| --- | --- |
| Render a stack to a compose file, as a pure function, with a warning for everything compose cannot express exactly | `render.Render` |
| The engine contract on docker sessions: check, up, down, status, describe, endpoints, scale, restart, kill, logs, exec, ready | `composerigging.Engine` |
| Registration in a stack-spec engine registry, and in `backends` as a docker-session engine | `composerigging.Driver`, `composerigging.Entry` |
| Secrets as compose pass-through variables and compose secrets, never written to the file | `render.SecretVariable` |
| The model's files, init steps, sidecars (in the service's network namespace) and shell-string commands | `render.Render` |
| The `compose:` block: per-secret variable names; its `fsGroup`, files, init steps and sidecars are deprecated (one release, with a warning) in favor of the model's | `render.StackBlock`, `render.ServiceBlock` |
| Ownership labels on everything compose creates, and a refusal to touch a project another owner, environment or tool made | `render.Label*`, `*OwnerError`, `*ProjectError` |

The engine passes stack-spec's engine conformance suite against a real docker daemon in CI.

## Quick start

Render a stack without docker:

```go
s, err := stack.Decode("stack.yaml", []byte(src))
// ...
if err := stack.Validate(s); err != nil { /* ... */ }
out, err := render.Render(render.Input{
	Stack:   s,
	Ref:     engine.Ref{Name: "dev", Owner: "alice"},
	Cluster: "docker-1",
	HostIP:  "127.0.0.1",
	Secrets: lookup, // func(name string) (string, bool)
})
fmt.Println("project:", out.Project)
for _, w := range out.Warnings {
	fmt.Println("warning:", w)
}
os.Stdout.Write(out.File)
```

```text
project: dev
warning: services.web.readiness.http: compose has no HTTP probe: the healthcheck runs inside the container through /bin/sh with the first of wget, curl, nc and bash the image has, and fails naming them when it has none
compose needs: POSTGRES_PASSWORD
services:
  db:
    ...
    environment:
      POSTGRES_PASSWORD: null
```

[Getting started](docs/getting-started.md) has the whole program and its whole output.

## How it runs

```go
reg := engine.NewRegistry()
_ = reg.Register(composerigging.Driver())
eng, err := reg.Open(composerigging.Name, &composerigging.Options{
	Env:     map[string]string{"PATH": "/usr/bin:/bin"},
	Secrets: lookup, // func(name string) (string, bool): where secret values come from
})
```

The docker CLI gets exactly `env` plus `DOCKER_HOST` and, for a TLS endpoint, `DOCKER_TLS_VERIFY=1`
and `DOCKER_CERT_PATH`; compose commands also get the stack's secret values. An environment is a
compose project named after the ref's name, labeled with its owner and the session's cluster, and
the engine refuses to touch a project another owner, environment or tool made. `Down` removes only
that project.

The rendered file travels with the containers as a label, so the operations after `Up` need only
the session. Every service carries the whole file, so `Up` after a change to the stack recreates
every service.

Every option is in the [options reference](docs/reference/options.md), and how a stack maps to
compose, with every departure from Kubernetes, is in [the mapping](docs/architecture/mapping.md).

## Documentation

| | |
| --- | --- |
| [Getting started](docs/getting-started.md) | render a stack, step by step, and what it takes to run one |
| [Options and the compose block](docs/reference/options.md) | every engine option, the `compose:` block, and the labels |
| [The mapping](docs/architecture/mapping.md) | how a stack becomes a compose file, and every departure from Kubernetes |
| [Go reference](https://pkg.go.dev/github.com/blairham/compose-rigging) | the package documentation |

### Known gaps

- `Up` after any change to the stack recreates every service, not only the ones that changed.
- HTTP and TCP readiness need `/bin/sh` and one of `wget`, `curl`, `nc` or `bash` in the image,
  and an unhealthy replica still receives traffic.
- Init steps run once for the service, not once per replica, and do not run again on restart.
- Sidecars share the service's network (`network_mode: service:<name>`) but not its scratch
  volumes, and a service with sidecars runs one replica: a network namespace belongs to one
  container.
- The model's `fsGroup` is refused (the engine does not offer `fs-group`): docker cannot give a
  group ownership of a volume. The deprecated `compose.fsGroup` keeps its old behavior, adding the
  group without changing who owns a volume, until it is removed.
- Resource requests are reservations docker neither enforces nor places containers by.
- A replica that keeps failing makes `Up` fail after `timeout`, not right away.

## Tests

```sh
make test   # go test -race ./...
```

The unit tests need no docker: they run the engine against a fake docker CLI, compare
`render.Render` with golden files under `render/testdata/`, and walk the stack model so a new
field cannot go unrendered. stack-spec's conformance suite runs against a real docker daemon in
CI only (`TestRealConformance`, with `COMPOSE_RIGGING_REAL_DOCKER=1`).

## Contributing

Contributions are welcome; read [CONTRIBUTING.md](CONTRIBUTING.md) first. Contributions require a
signed [CLA](CLA.md). This project follows a [Code of Conduct](CODE_OF_CONDUCT.md).

## Security

Report vulnerabilities privately, never in a public issue; see [SECURITY.md](SECURITY.md). A
secret value that reaches a compose file, or an operation on a project the engine did not make, is
a vulnerability.

Releases are signed with cosign; see [Verifying a release](SECURITY.md#verifying-a-release).

## License

[Apache License 2.0](LICENSE). See [NOTICE](NOTICE).
