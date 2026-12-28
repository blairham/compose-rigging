# Getting started

Two small Go programs: the first renders a stack to a compose file and needs no docker; the second
brings a stack up on a local Docker daemon, reads it back and tears it down.

## Prerequisites

- Go 1.27
- For part 2 only: a Docker daemon and the `docker` CLI with the `compose` plugin

## 1. A module

```sh
mkdir quickstart && cd quickstart
go mod init example.dev/quickstart
go get github.com/blairham/compose-rigging@latest
```

## 2. Render a stack

`render.Render` is a pure function: it reads its input and nothing else. Save this as
`render/main.go`:

```go
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/blairham/compose-rigging/render"
	"github.com/blairham/stack-spec/engine"
	"github.com/blairham/stack-spec/stack"
)

const src = `
name: shop
services:
  db:
    image: postgres:17
    secrets:
      POSTGRES_PASSWORD: {ref: db-password}
    ports: [5432]
    readiness:
      exec: [pg_isready]
  web:
    image: example.dev/web:1
    ports:
      - {name: http, container: 8080, host: 8080}
    readiness:
      http: {port: http, path: /healthz}
    dependsOn:
      db: {condition: ready}
`

func main() {
	s, err := stack.Decode("stack.yaml", []byte(src))
	if err != nil {
		log.Fatal(err)
	}
	if err := stack.Validate(s); err != nil {
		log.Fatal(err)
	}
	out, err := render.Render(render.Input{
		Stack:   s,
		Ref:     engine.Ref{Name: "dev", Owner: "alice"},
		Cluster: "docker-1",
		HostIP:  "127.0.0.1",
		Secrets: func(name string) (string, bool) {
			if name == "DB_PASSWORD" {
				return "s3cr3t", true
			}
			return "", false
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("project:", out.Project)
	for _, w := range out.Warnings {
		fmt.Println("warning:", w)
	}
	for k := range out.Env {
		fmt.Println("compose needs:", k)
	}
	os.Stdout.Write(out.File)
}
```

```sh
go mod tidy
go run ./render
```

```text
project: dev
warning: services.web.readiness.http: compose has no HTTP probe: the healthcheck runs inside the container through /bin/sh with the first of wget, curl, nc and bash the image has, and fails naming them when it has none
compose needs: POSTGRES_PASSWORD
services:
  db:
    labels:
      io.github.blairham.compose-rigging.cluster: docker-1
      io.github.blairham.compose-rigging.env: dev
      io.github.blairham.compose-rigging.owner: alice
      io.github.blairham.compose-rigging.role: main
      io.github.blairham.compose-rigging.service: db
      io.github.blairham.compose-rigging.stack: shop
    environment:
      POSTGRES_PASSWORD: null
    healthcheck:
      interval: 2s
      timeout: 2s
      test:
        - CMD
        - pg_isready
      retries: 3
    restart: unless-stopped
    image: postgres:17
    ports:
      - 127.0.0.1::5432/tcp
  web:
    depends_on:
      db:
        condition: service_healthy
    labels:
      io.github.blairham.compose-rigging.cluster: docker-1
      io.github.blairham.compose-rigging.env: dev
      io.github.blairham.compose-rigging.owner: alice
      io.github.blairham.compose-rigging.role: main
      io.github.blairham.compose-rigging.service: web
      io.github.blairham.compose-rigging.stack: shop
    healthcheck:
      interval: 2s
      timeout: 2s
      test:
        - CMD-SHELL
        - |-
          u='http://127.0.0.1:8080/healthz'
          r='GET /healthz HTTP/1.0\r\nHost: 127.0.0.1\r\n\r\n'
          if command -v wget >/dev/null 2>&1; then exec wget -q -T 2 -O /dev/null "$$u"; fi
          if command -v curl >/dev/null 2>&1; then exec curl -fsS -m 2 -o /dev/null "$$u"; fi
          if command -v nc >/dev/null 2>&1; then printf "$$r" | nc -w 2 127.0.0.1 8080 | head -n 1 | grep -Eq '^HTTP/[0-9.]+ [23][0-9][0-9]'; exit $$?; fi
          if command -v bash >/dev/null 2>&1; then bash -c 'exec 3<>/dev/tcp/127.0.0.1/8080 && printf "$$1" >&3 && head -n 1 <&3' _ "$$r" | grep -Eq '^HTTP/[0-9.]+ [23][0-9][0-9]'; exit $$?; fi
          echo 'readiness: cannot probe http://127.0.0.1:8080/healthz: the image has none of wget, curl, nc and bash' >&2
          exit 1
      retries: 3
    restart: unless-stopped
    image: example.dev/web:1
    ports:
      - 127.0.0.1:8080:8080/tcp
networks:
  default:
    labels:
      io.github.blairham.compose-rigging.cluster: docker-1
      io.github.blairham.compose-rigging.env: dev
      io.github.blairham.compose-rigging.owner: alice
      io.github.blairham.compose-rigging.stack: shop
x-compose-rigging:
  services:
    db:
      ports:
        - protocol: tcp
          container: 5432
      replicas: 1
      readiness: true
    web:
      ports:
        - name: http
          protocol: tcp
          container: 8080
          host: 8080
      replicas: 1
      readiness: true
  secretEnv:
    POSTGRES_PASSWORD: DB_PASSWORD
  env: dev
  owner: alice
  stack: shop
  cluster: docker-1
  version: 1
name: dev
```

What to notice:

- **The secret's value is not in the file.** `POSTGRES_PASSWORD: null` is compose's pass-through
  form; the value, read from `DB_PASSWORD` (the name `render.SecretVariable` derives from
  `db-password`), is in `out.Env`, which the engine hands only to the compose process.
- **The warning** says the HTTP readiness probe is a shell healthcheck, not a probe compose
  understands. Nothing the stack asked for is dropped without one.
- **`ready` became `service_healthy`**, and a `$` in the healthcheck is escaped as `$$` so compose
  does not interpolate it.
- **Everything is labeled** with the environment, owner, stack and cluster, which is how the
  engine later refuses to touch a project it did not make.

## 3. Run a stack on Docker

The engine reaches a daemon only through a docker session: a value that says where the Docker API
is. A provider such as [cluster-providers](https://github.com/blairham/cluster-providers)' `docker`
gives you one; this program writes the smallest one itself. Save it as `up/main.go`:

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	composerigging "github.com/blairham/compose-rigging"
	"github.com/blairham/stack-spec/engine"
	"github.com/blairham/stack-spec/stack"
)

// session is a docker session for one local daemon.
type session struct{ host string }

func (session) Cluster() engine.Cluster {
	return engine.Cluster{Provider: "local", Name: "laptop", ID: "laptop-docker"}
}
func (session) Kubeconfig(context.Context) ([]byte, error) { return nil, engine.ErrNotKubernetes }
func (session) Kind() engine.SessionKind                   { return engine.SessionDocker }
func (s session) Docker(context.Context) (engine.DockerEndpoint, error) {
	return engine.DockerEndpoint{Host: s.host}, nil
}

const src = `
name: hello
services:
  web:
    image: busybox:1.37
    command: [httpd, -f, -p, "8080"]
    ports:
      - {name: http, container: 8080}
    readiness:
      tcp: {port: http}
`

func main() {
	ctx := context.Background()
	s, err := stack.Decode("stack.yaml", []byte(src))
	if err != nil {
		log.Fatal(err)
	}
	reg := engine.NewRegistry()
	if err := reg.Register(composerigging.Driver()); err != nil {
		log.Fatal(err)
	}
	eng, err := reg.Open(composerigging.Name, &composerigging.Options{
		Env: map[string]string{
			"PATH":          os.Getenv("PATH"),
			"DOCKER_CONFIG": os.Getenv("QUICKSTART_DOCKER_CONFIG"),
		},
		TempDir: os.TempDir(),
		Timeout: 2 * time.Minute,
	})
	if err != nil {
		log.Fatal(err)
	}
	sess := session{host: os.Getenv("QUICKSTART_DOCKER_HOST")}
	ref := engine.Ref{Name: "hello", Owner: "alice"}

	if err := eng.Check(ctx, s, sess); err != nil {
		log.Fatal(err)
	}
	if _, err := eng.Up(ctx, s, sess, ref, engine.UpOptions{}); err != nil {
		log.Fatal(err)
	}
	st, err := eng.Status(ctx, sess, ref)
	if err != nil {
		log.Fatal(err)
	}
	for _, svc := range st.Services {
		fmt.Printf("%s: %s, %d/%d ready\n", svc.Name, svc.State, svc.Ready, svc.Replicas)
	}
	eps, err := eng.Endpoints(ctx, sess, ref)
	if err != nil {
		log.Fatal(err)
	}
	for _, ep := range eps {
		fmt.Printf("%s: %s\n", ep.Service, ep.URL)
	}
	if err := eng.Down(ctx, sess, ref, engine.DownOptions{}); err != nil {
		log.Fatal(err)
	}
	fmt.Println("down")
}
```

The engine never reads the process environment, so the program passes in what the docker CLI
needs: `PATH`, and a `DOCKER_CONFIG` whose `cli-plugins/` holds `docker-compose`. Point
`QUICKSTART_DOCKER_HOST` at your daemon's socket (`docker context inspect --format
'{{.Endpoints.docker.Host}}'` prints it):

```sh
export QUICKSTART_DOCKER_HOST=unix:///var/run/docker.sock
export QUICKSTART_DOCKER_CONFIG=$HOME/.docker
go run ./up
```

```text
web: ready, 1/1 ready
web: tcp://127.0.0.1:32768
down
```

The port had no host port, so docker picked one, and `Endpoints` reports it. `Down` removed the
project; `docker ps -a --filter label=io.github.blairham.compose-rigging.env` lists nothing.

## Next

- [Options and the compose block](reference/options.md): every engine option, and the compose
  block's deprecated init steps, sidecars, files and `fsGroup`.
- [The mapping](architecture/mapping.md): how each field renders, and every departure from
  Kubernetes.
