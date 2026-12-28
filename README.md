# compose-rigging

The docker-compose engine for [stack-spec](https://github.com/blairham/stack-spec) stacks. It
renders a `stack.Stack` to a compose file and runs it with `docker compose` on the Docker endpoint
of a docker session, so a stack that runs on Kubernetes through one engine runs on a single Docker
host through this one.

> **Status: pre-release.** Until `v1`, breaking changes are allowed.

- **Engine name:** `docker-compose`, the name a backend's `engine:` uses.
- **Plugin address:** `stack/engine/docker-compose`, once the engine plugin protocol exists.
- **Sessions:** docker only (`engine.SessionDocker`). The session's endpoint and TLS material are
  the engine's only way to the daemon; it never reads `DOCKER_HOST` or a Docker context.

## Using the engine

```go
reg := engine.NewRegistry()
_ = reg.Register(composerigging.Driver())
eng, err := reg.Open(composerigging.Name, &composerigging.Options{
	Env:     map[string]string{"PATH": "/usr/bin:/bin"},
	Secrets: lookup, // func(name string) (string, bool): where secret values come from
})
```

| Option | |
| --- | --- |
| `docker` | The docker CLI, an absolute path. Empty means the first `docker` on `env`'s `PATH`. |
| `env` | The whole environment of the docker CLI besides the endpoint, such as `PATH` and `DOCKER_CONFIG`. Variables that pick an endpoint, and every `COMPOSE_` variable, are refused. |
| `projectDir` | The absolute directory builds and bind volumes are relative to. |
| `tempDir` | Where each operation keeps its compose file and TLS material, in a private 0700 directory removed afterwards. Default `/tmp`. |
| `timeout` | How long `Up` waits for readiness. Default 5m. |
| `Secrets` | Go only, never decoded from a file: looks up secret values by variable name. |

The docker CLI gets exactly `env` plus `DOCKER_HOST` and, for a TLS endpoint, `DOCKER_TLS_VERIFY=1`
and `DOCKER_CERT_PATH`; compose commands also get the stack's secret values. An environment is a
compose project named after the ref's name, labeled with its owner and the session's cluster, and
the engine refuses to touch a project another owner, environment or tool made. `Down` removes only
that project.

The rendered file travels with the containers as a label, so the operations after `Up` need only
the session. Every service carries the whole file, so `Up` after a change to the stack recreates
every service.

## Rendering

`render.Render` is a pure function from a stack to a compose file, the variables the compose
process needs for the stack's secrets, and a warning for everything compose cannot express
exactly. Nothing a stack says is dropped silently: each field of the model is rendered, refused
with a typed error, or warned about, and a test walks the model so a new field cannot slip past.

A secret's value never lands in the file. An environment-backed secret renders as `KEY: null`,
compose's pass-through form, and a secret file as a compose secret sourced from the environment.
Values are read from the environment the caller gives `Render`, under the name
`render.SecretVariable` derives from the reference (`db-password` reads `DB_PASSWORD`), or the name
the stack-level `compose` block gives it. A missing value is an error, never a container that
starts without its credentials.

### The compose block

A service's `compose` block holds what the neutral model has no field for:

```yaml
services:
  api:
    image: example.dev/api:1
    compose:
      fsGroup: 1000               # processes join it; secrets and files are given to it
      files:
        - { path: /etc/api/app.conf, content: "listen 8080\n" }
      init:                       # run to completion, in order, before the service
        - { name: migrate, command: "api migrate && api seed" }
      sidecars:                   # run beside the service, sharing its mounts
        - { name: proxy, image: example.dev/proxy:1, ports: [{ container: 9090 }] }
```

A command written as a string runs through `/bin/sh -c`; a list runs as is, without a shell.

### Departures from Kubernetes

- **Init steps** are one-shot compose services the service waits on with
  `service_completed_successfully`. They default to the service's image and environment. They
  run once for the service, not once per replica, and restarting the service does not run them
  again.
- **Sidecars** are compose services of their own. They share the service's named and bind volumes,
  files and secrets, but not its network (they reach it by name, not `localhost`) or its scratch
  volumes, and their replicas are not paired with the service's.
- **Readiness** is a healthcheck. An HTTP or TCP probe runs inside the container through
  `/bin/sh` with whichever of `wget`, `curl`, `nc` and `bash` the image has, and fails with a
  message naming them when it has none. An unhealthy replica still receives traffic.
- A `started` dependency on a service that has readiness waits for it to be **healthy**.
- **Resource requests** are reservations, which docker neither enforces nor places containers by.
- An **fsGroup** does not change who owns a volume.
- **Kill** sends `SIGKILL`, then starts the replicas again: docker treats a killed container as
  stopped on purpose and would not restart it.
- **Restart** restarts the service's containers; its init steps do not run again.

## License

[Apache License 2.0](LICENSE).
