# The mapping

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

Compose interpolates `$` in every value of a file, so `Render` escapes every value: a `$` in the
stack is a `$` in the container.

The [options reference](../reference/options.md#the-compose-block) has the `compose:` block.

## Departures from Kubernetes

- **Init steps** are one-shot compose services the service waits on with
  `service_completed_successfully`. They default to the service's image and environment. They
  run once for the service, not once per replica, and restarting the service does not run them
  again.
- **Sidecars** are compose services of their own in the service's network namespace
  (`network_mode: service:<name>`), so the service and its sidecars reach each other on
  `localhost`. A sidecar's ports are published on the service, and one the service also uses is
  an error. They share the service's named and bind volumes, files and secrets, but not its
  scratch volumes. A network namespace belongs to one container, so a service with sidecars runs
  one replica (`*render.SidecarReplicasError` at render and from `Scale`), and restarting or
  killing the service restarts its sidecars, which would otherwise keep the old container's
  namespace. A sidecar with readiness holds the service's readiness back until it is healthy.
- **Files** are compose configs, and **shell-string commands** run through `/bin/sh -c`.
- **Readiness** is a healthcheck. An HTTP or TCP probe runs inside the container through
  `/bin/sh` with whichever of `wget`, `curl`, `nc` and `bash` the image has, and fails with a
  message naming them when it has none. An unhealthy replica still receives traffic.
- A `started` dependency on a service that has readiness waits for it to be **healthy**.
- **Resource requests** are reservations, which docker neither enforces nor places containers by.
- **fsGroup** is refused: docker cannot give a group ownership of a volume, so the engine does not
  offer `fs-group`. The deprecated `compose.fsGroup` adds the group without changing ownership.
- **Kill** sends `SIGKILL`, then starts the replicas again: docker treats a killed container as
  stopped on purpose and would not restart it.
- **Restart** restarts the service's containers; its init steps do not run again.
