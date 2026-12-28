# compose-rigging

The docker-compose engine for [stack-spec](https://github.com/blairham/stack-spec) stacks. It
renders a `stack.Stack` to a compose file and runs it with `docker compose` on the Docker endpoint
of a docker session, so a stack that runs on Kubernetes through one engine runs on a single Docker
host through this one.

> **Status: pre-release.** The repository is being set up; the engine lands in the next pull
> requests. Until `v1`, breaking changes are allowed.

- **Engine name:** `docker-compose`, the name a backend's `engine:` uses.
- **Plugin address:** `stack/engine/docker-compose`, once the engine plugin protocol exists.
- **Sessions:** docker only (`engine.SessionDocker`). The session's endpoint and TLS material are
  the engine's only way to the daemon; it never reads `DOCKER_HOST` or a Docker context.

## License

[Apache License 2.0](LICENSE).
