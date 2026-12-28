// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package render_test

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/blairham/stack-spec/engine"
	"github.com/blairham/stack-spec/stack"
	"go.yaml.in/yaml/v3"

	"github.com/blairham/compose-rigging/render"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// secrets is an environment holding the given variables.
func secrets(kv ...string) func(string) (string, bool) {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return func(name string) (string, bool) { v, ok := m[name]; return v, ok }
}

func decode(t *testing.T, src string) *stack.Stack {
	t.Helper()
	s, err := stack.Decode("stack.yaml", []byte(src))
	if err != nil {
		t.Fatalf("decoding the stack: %v", err)
	}
	if err := stack.Validate(s); err != nil {
		t.Fatalf("the stack is not valid: %v", err)
	}
	return s
}

func input(s *stack.Stack) render.Input {
	return render.Input{
		Stack:   s,
		Ref:     engine.Ref{Name: "Dev.Shop", Owner: "alice"},
		Cluster: "docker-1",
		Root:    "/src/shop",
		HostIP:  "127.0.0.1",
		Secrets: secrets("DATABASE_PASSWORD", "s3cr3t-db", "TLS_CERT", "s3cr3t-cert"),
	}
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to write it)", err)
	}
	if string(got) != string(want) {
		t.Errorf("%s differs from the golden file; got:\n%s", name, got)
	}
}

func TestRenderGolden(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("testdata", "full.stack.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := render.Render(input(decode(t, string(src))))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	golden(t, "full.compose.yaml", out.File)
	warnings := make([]string, 0, len(out.Warnings))
	for _, w := range out.Warnings {
		warnings = append(warnings, w.String())
	}
	golden(t, "full.warnings.txt", []byte(strings.Join(warnings, "\n")+"\n"))
	if out.Project != "dev-shop" {
		t.Errorf("Project = %q, want dev-shop", out.Project)
	}
	wantEnv := map[string]string{"DB_PASSWORD": "s3cr3t-db", "TLS_CERT": "s3cr3t-cert"}
	if len(out.Env) != len(wantEnv) || out.Env["DB_PASSWORD"] != "s3cr3t-db" || out.Env["TLS_CERT"] != "s3cr3t-cert" {
		t.Errorf("Env = %v, want %v", out.Env, wantEnv)
	}
	for _, v := range wantEnv {
		if strings.Contains(string(out.File), v) {
			t.Errorf("the compose file holds the secret value %q", v)
		}
	}
}

// service decodes one compose service out of a rendered file.
func service(t *testing.T, file []byte, name string) map[string]any {
	t.Helper()
	var f struct {
		Services map[string]map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(file, &f); err != nil {
		t.Fatal(err)
	}
	svc, ok := f.Services[name]
	if !ok {
		t.Fatalf("no compose service %q in:\n%s", name, file)
	}
	return svc
}

func renderOK(t *testing.T, src string) *render.Output {
	t.Helper()
	out, err := render.Render(input(decode(t, src)))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	return out
}

func strs(v any) []string {
	l, _ := v.([]any)
	out := make([]string, 0, len(l))
	for _, x := range l {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

// TestCommandShellOrArgv checks that a command written as a string runs
// through a shell, and a list runs without one: "a && b" is never handed to
// a program as arguments.
func TestCommandShellOrArgv(t *testing.T) {
	out := renderOK(t, `
services:
  web:
    image: example.dev/web:1
    command: [echo, "a && b"]
    compose:
      init:
        - { name: shell, command: "migrate && seed" }
        - { name: argv, command: [migrate, "&&", seed] }
`)
	if got := strs(service(t, out.File, "web")["command"]); !slices.Equal(got, []string{"echo", "a && b"}) {
		t.Errorf("the service's argv command = %q, want it as written, with no shell", got)
	}
	if got := strs(service(t, out.File, "web-init-shell")["command"]); !slices.Equal(got,
		[]string{"/bin/sh", "-c", "migrate && seed"}) {
		t.Errorf("a shell-string command = %q, want it run through /bin/sh -c", got)
	}
	if got := strs(service(t, out.File, "web-init-argv")["command"]); !slices.Equal(got,
		[]string{"migrate", "&&", "seed"}) {
		t.Errorf("an argv command = %q, want it as written, with no shell", got)
	}
}

func TestEscapesDollar(t *testing.T) {
	out := renderOK(t, `
services:
  web:
    image: example.dev/web:1
    environment: { PRICE: "$5 ${HOME}" }
`)
	if !strings.Contains(string(out.File), `PRICE: $$5 $${HOME}`) {
		t.Errorf("a $ in a value is not escaped from compose's interpolation:\n%s", out.File)
	}
	meta, err := render.ReadMeta(out.File)
	if err != nil || meta.Env != "Dev.Shop" {
		t.Errorf("ReadMeta = %+v, %v", meta, err)
	}
}

func TestRenderErrors(t *testing.T) {
	cases := []struct {
		check func(error) bool
		name  string
		src   string
	}{
		{
			name: "no image or build",
			// Built in code below: the model's own validation refuses it in a file.
			check: func(err error) bool { var e *render.ImageError; return errors.As(err, &e) && e.Service == "web" },
		},
		{
			name: "pinned host port with replicas",
			src:  "services:\n  web:\n    image: example.dev/web:1\n    replicas: 2\n    ports: [{ container: 80, host: 8080 }]\n",
			check: func(err error) bool {
				var e *render.HostPortError
				return errors.As(err, &e) && e.Service == "web" && e.Host == 8080 && e.Replicas == 2
			},
		},
		{
			name: "missing secret",
			src:  "services:\n  web:\n    image: example.dev/web:1\n    secrets: { API_KEY: { ref: api-key } }\n",
			check: func(err error) bool {
				var e *render.SecretError
				return errors.As(err, &e) && e.Name == "API_KEY" && e.Variable == "API_KEY"
			},
		},
		{
			name: "missing secret file",
			src:  "services:\n  web:\n    image: example.dev/web:1\n    secrets: { key: { ref: tls, key: key, file: /run/key } }\n",
			check: func(err error) bool {
				var e *render.SecretError
				return errors.As(err, &e) && e.Variable == "TLS_KEY"
			},
		},
		{
			name: "two sources for one pass-through name",
			src: "services:\n  web:\n    image: example.dev/web:1\n    secrets: { DATABASE_PASSWORD: { ref: tls, key: cert } }\n" +
				"  api:\n    image: example.dev/api:1\n    secrets: { DATABASE_PASSWORD: { ref: database-password } }\n",
			check: func(err error) bool {
				var e *render.SecretConflictError
				return errors.As(err, &e) && e.Variable == "DATABASE_PASSWORD"
			},
		},
		{
			name: "a secret the compose CLI would read",
			src:  "services:\n  web:\n    image: example.dev/web:1\n    secrets: { DOCKER_HOST: { ref: tls, key: cert } }\n",
			check: func(err error) bool {
				var e *render.ProblemError
				return errors.As(err, &e) && strings.Contains(e.Message, "compose CLI")
			},
		},
		{
			name:  "unknown compose block key",
			src:   "services:\n  web:\n    image: example.dev/web:1\n    compose: { nope: 1 }\n",
			check: func(err error) bool { var e *stack.ValidationError; return errors.As(err, &e) },
		},
		{
			name: "init step with ports",
			src:  "services:\n  web:\n    image: example.dev/web:1\n    compose: { init: [{ name: a, ports: [{ container: 80 }] }] }\n",
			check: func(err error) bool {
				var e *render.ProblemError
				return errors.As(err, &e) && e.Path == "services.web.compose.init[0].ports"
			},
		},
		{
			name: "file mounted over a secret",
			src: "services:\n  web:\n    image: example.dev/web:1\n    secrets: { c: { ref: tls, key: cert, file: /run/x } }\n" +
				"    compose: { files: [{ path: /run/x, content: a }] }\n",
			check: func(err error) bool {
				var e *render.ProblemError
				return errors.As(err, &e) && strings.Contains(e.Message, "already mounted")
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var s *stack.Stack
			if c.src == "" {
				s = &stack.Stack{Services: map[string]stack.Service{"web": {}}}
			} else {
				s = decode(t, c.src)
			}
			out, err := render.Render(input(s))
			if err == nil {
				t.Fatalf("Render = %s, want an error", out.File)
			}
			var re *render.Error
			if !errors.As(err, &re) {
				t.Errorf("Render error is %T, want a *render.Error", err)
			}
			if !c.check(err) {
				t.Errorf("Render error = %v", err)
			}
		})
	}
}

func TestBuildAndBindNeedRoot(t *testing.T) {
	s := decode(t, "services:\n  web:\n    build: { context: . }\n    volumes: [{ type: bind, source: x, target: /x }]\n")
	in := input(s)
	in.Root = ""
	_, err := render.Render(in)
	var e *render.RootError
	if !errors.As(err, &e) || e.Path != "services.web.build.context" {
		t.Errorf("Render without a root = %v, want a *render.RootError", err)
	}
}

func TestProjectName(t *testing.T) {
	for in, want := range map[string]string{
		"dev": "dev", "Dev.Shop": "dev-shop", "--a b": "a-b", "x_y-1": "x_y-1",
	} {
		got, err := render.ProjectName(engine.Ref{Name: in})
		if err != nil || got != want {
			t.Errorf("ProjectName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := render.ProjectName(engine.Ref{Name: "..."}); !errors.Is(err, render.ErrProjectName) {
		t.Errorf("ProjectName(...) = %v, want ErrProjectName", err)
	}
}

func TestSecretVariable(t *testing.T) {
	if got := render.SecretVariable("db-password", ""); got != "DB_PASSWORD" {
		t.Errorf("got %q", got)
	}
	if got := render.SecretVariable("tls", "cert.pem"); got != "TLS_CERT_PEM" {
		t.Errorf("got %q", got)
	}
}

// TestStateRoundTrip checks that a file recovered from the state label and
// given state again is byte-for-byte what the engine ran, so compose sees
// no change and recreates nothing.
func TestStateRoundTrip(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("testdata", "full.stack.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	out := renderOK(t, string(src))
	f1, err := render.WithState(out.File)
	if err != nil {
		t.Fatal(err)
	}
	label, ok := service(t, f1, "web")["labels"].(map[string]any)[render.LabelState].(string)
	if !ok {
		t.Fatalf("no state label on web")
	}
	f0, err := render.FromState(label)
	if err != nil || string(f0) != string(out.File) {
		t.Fatalf("FromState = %v; the recovered file differs from the rendered one", err)
	}
	again, err := render.WithState(f0)
	if err != nil || string(again) != string(f1) {
		t.Errorf("WithState of the recovered file differs from the one that ran (%v)", err)
	}
}

func TestWarningsNotInTheGolden(t *testing.T) {
	out := renderOK(t, `
services:
  web:
    image: example.dev/web:1
    command: []
    compose:
      sidecars:
        - { name: log, image: example.dev/log:1 }
`)
	paths := make([]string, 0, len(out.Warnings))
	for _, w := range out.Warnings {
		paths = append(paths, w.Path)
	}
	for _, want := range []string{"services.web.command", "services.web.compose.sidecars"} {
		if !slices.Contains(paths, want) {
			t.Errorf("no warning at %s; got %v", want, out.Warnings)
		}
	}
}

// TestDeprecatedBlockForms: the compose block's files, init, sidecars and
// fsGroup still render, each with a warning naming where it moves, and
// setting one in both places is an error.
func TestDeprecatedBlockForms(t *testing.T) {
	out := renderOK(t, `
services:
  web:
    image: example.dev/web:1
    compose:
      fsGroup: 1000
      files: [{ path: /etc/a, content: x }]
      init: [{ name: migrate, command: "migrate up" }]
      sidecars: [{ name: proxy, image: example.dev/proxy:1 }]
`)
	var got []string
	for _, w := range out.Warnings {
		if strings.Contains(w.Message, "deprecated") {
			got = append(got, w.String())
		}
	}
	want := []string{
		"services.web.compose.files: is deprecated and will be removed in the next release: move it to services.web.files",
		"services.web.compose.init: is deprecated and will be removed in the next release: move it to services.web.init",
		"services.web.compose.sidecars: is deprecated and will be removed in the next release: move it to services.web.sidecars",
		"services.web.compose.fsGroup: is deprecated and will be removed in the next release: move it to services.web.fsGroup",
	}
	if !slices.Equal(got, want) {
		t.Errorf("deprecation warnings =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	web := service(t, out.File, "web")
	if web["group_add"] == nil {
		t.Errorf("the deprecated fsGroup no longer adds the group: %v", web)
	}
	if service(t, out.File, "web-sidecar-proxy")["network_mode"] != "service:web" {
		t.Errorf("a deprecated-form sidecar is not on the service's network")
	}

	_, err := render.Render(input(decode(t, `
services:
  web:
    image: example.dev/web:1
    init: [{ name: a, command: "true" }]
    compose:
      init: [{ name: b, command: "true" }]
`)))
	if err == nil ||
		!strings.Contains(err.Error(), "services.web.compose.init: is set both here and as services.web.init") {
		t.Errorf("both forms = %v, want an error naming both", err)
	}
}

// TestSidecarsShareTheNetwork: a sidecar joins its service's network
// namespace, so its ports are published on the service, a port the service
// also uses is an error, and a service with sidecars runs one replica.
func TestSidecarsShareTheNetwork(t *testing.T) {
	out := renderOK(t, `
services:
  web:
    image: example.dev/web:1
    ports: [8080]
    sidecars:
      - { name: proxy, image: example.dev/proxy:1, ports: [9090] }
`)
	side := service(t, out.File, "web-sidecar-proxy")
	if side["network_mode"] != "service:web" || side["ports"] != nil {
		t.Errorf("sidecar = %v, want network_mode service:web and no ports of its own", side)
	}
	if got := strs(
		service(t, out.File, "web")["ports"],
	); !slices.Equal(
		got,
		[]string{"127.0.0.1::8080/tcp", "127.0.0.1::9090/tcp"},
	) {
		t.Errorf("service ports = %q, want its own and the sidecar's", got)
	}

	for name, tc := range map[string]struct{ src, want string }{
		"replicas": {
			src:  "services:\n  web:\n    image: x\n    replicas: 2\n    sidecars: [{ name: s }]\n",
			want: `service "web" has sidecars and asks for 2 replicas`,
		},
		"model fsGroup": {
			src:  "services:\n  web:\n    image: x\n    fsGroup: 1000\n",
			want: "services.web.fsGroup: compose cannot give a group ownership of a service's volumes",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := render.Render(input(decode(t, tc.src)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Render = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestShellStringCommand: the model's shell-string command and entrypoint
// run through /bin/sh -c.
func TestShellStringCommand(t *testing.T) {
	out := renderOK(t, "services:\n  web:\n    image: x\n    entrypoint: \"exec web\"\n    command: \"a && b\"\n")
	web := service(t, out.File, "web")
	if got := strs(web["command"]); !slices.Equal(got, []string{"/bin/sh", "-c", "a && b"}) {
		t.Errorf("command = %q", got)
	}
	if got := strs(web["entrypoint"]); !slices.Equal(got, []string{"/bin/sh", "-c", "exec web"}) {
		t.Errorf("entrypoint = %q", got)
	}
}
