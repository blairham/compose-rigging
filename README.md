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

## License

[Apache License 2.0](LICENSE).
