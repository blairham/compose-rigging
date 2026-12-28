# Options and the compose block

## Engine options

`composerigging.Options`, passed to `New` or to a registry's `Open`:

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

`New` refuses an `env` that sets `DOCKER_HOST`, `DOCKER_CONTEXT`, `DOCKER_TLS`,
`DOCKER_TLS_VERIFY`, `DOCKER_CERT_PATH` or any `COMPOSE_` variable, a relative `projectDir` or
`docker`, and no `docker` at all when none is on `env`'s `PATH`.

The docker CLI gets exactly `env` plus `DOCKER_HOST` and, for a TLS endpoint, `DOCKER_TLS_VERIFY=1`
and `DOCKER_CERT_PATH`; compose commands also get the stack's secret values. TLS is always
verified.

## The compose block

Files, init steps, sidecars, `fsGroup` and shell-string commands are fields of stack-spec's model
now, and the engine honors them there (see [the mapping](../architecture/mapping.md)):

```yaml
services:
  api:
    image: example.dev/api:1
    files:
      - { path: /etc/api/app.conf, content: "listen 8080\n" }
    init:                         # run to completion, in order, before the service
      - { name: migrate, command: "api migrate && api seed" }
    sidecars:                     # in the service's network namespace, sharing its mounts
      - { name: proxy, image: example.dev/proxy:1, ports: [9090] }
```

**Deprecated.** A service's `compose` block still accepts `fsGroup`, `files`, `init` and
`sidecars` for one release: each renders as before (a block `fsGroup` adds the group without
changing who owns a volume) and `Up` reports a warning naming the model field it moves to. Setting
one in both places is an error. They are removed in the next release. The model's `fsGroup` is
refused: this engine does not offer `fs-group`.

The stack-level `compose` block names the variable a secret's value is read from, where the default
`render.SecretVariable` derives (`db-password` reads `DB_PASSWORD`) is not the one you want:

```yaml
compose:
  secrets:
    db: { env: DATABASE_PASSWORD }
```

## Labels

Everything compose creates carries the ownership labels, all under the prefix
`io.github.blairham.compose-rigging.`:

| Label | |
| --- | --- |
| `env` | The environment's name, from the ref |
| `owner` | The environment's owner, from the ref; empty for none |
| `stack` | The stack's name |
| `cluster` | The ID of the session's cluster |
| `service` | Containers only: the stack service it belongs to |
| `role` | Containers only: `main`, `init` or `sidecar` |
| `state` | Containers only: the rendered file, so operations after `Up` need only the session |

The compose project is named after the ref's name (`render.ProjectName`): lowercased, every
character compose does not allow replaced by `-`. The owner is not part of the name; it is the
`owner` label, and the engine refuses to act on a project another owner made.
