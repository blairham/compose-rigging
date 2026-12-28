// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package composerigging_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/blairham/stack-spec/backends"
	"github.com/blairham/stack-spec/conformance"
	"github.com/blairham/stack-spec/engine"
	"github.com/blairham/stack-spec/stack"
	"go.yaml.in/yaml/v3"

	composerigging "github.com/blairham/compose-rigging"
	"github.com/blairham/compose-rigging/internal/fakedocker"
	"github.com/blairham/compose-rigging/render"
)

// TestMain runs the test binary as the fake docker CLI when the engine
// executes it, so no script is installed and no real docker is reached.
func TestMain(m *testing.M) {
	if fakedocker.Active() {
		os.Exit(fakedocker.Main())
	}
	os.Exit(m.Run())
}

// dockerSession is a docker session to a fixed endpoint.
type dockerSession struct {
	tls   *engine.DockerTLS
	calls *int
	host  string
}

func (s dockerSession) Cluster() engine.Cluster {
	return engine.Cluster{Provider: "test", Name: "docker", ID: "docker-1"}
}

func (dockerSession) Kubeconfig(context.Context) ([]byte, error) { return nil, engine.ErrNotKubernetes }
func (dockerSession) Kind() engine.SessionKind                   { return engine.SessionDocker }

func (s dockerSession) Docker(context.Context) (engine.DockerEndpoint, error) {
	if s.calls != nil {
		*s.calls++
	}
	return engine.DockerEndpoint{Host: s.host, TLS: s.tls}, nil
}

type kubeSession struct{}

func (kubeSession) Cluster() engine.Cluster                    { return engine.Cluster{Provider: "kube"} }
func (kubeSession) Kubeconfig(context.Context) ([]byte, error) { return []byte("kubeconfig"), nil }

var ref = engine.Ref{Name: "dev", Owner: "alice"}

const webStack = `
name: shop
services:
  web:
    image: example.dev/web:1
    ports: [{name: http, container: 8080}]
    readiness: {tcp: {port: 8080}}
    secrets: {TOKEN: {ref: token}}
`

func decode(t *testing.T, src string) *stack.Stack {
	t.Helper()
	s, err := stack.Decode("stack.yaml", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func secretValues(name string) (string, bool) {
	if name == "TOKEN" {
		return "tok-value", true
	}
	return "", false
}

// fake is an engine whose docker CLI is the fake, answering rules.
type fake struct {
	eng *composerigging.Engine
	dir string
}

func newFake(t *testing.T, rules ...fakedocker.Rule) *fake {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	if err := fakedocker.Install(dir, rules); err != nil {
		t.Fatal(err)
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	eng, err := composerigging.New(composerigging.Options{
		Docker:  bin,
		Env:     map[string]string{fakedocker.EnvDir: dir, "PATH": "/usr/bin:/bin"},
		TempDir: t.TempDir(),
		Secrets: secretValues,
		Timeout: 5 * time.Second,
		Poll:    10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &fake{eng: eng, dir: dir}
}

func (f *fake) calls(t *testing.T) []fakedocker.Call {
	t.Helper()
	calls, err := fakedocker.Calls(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	return calls
}

// called returns the first call whose arguments contain want, in order.
func (f *fake) called(t *testing.T, want ...string) (fakedocker.Call, bool) {
	t.Helper()
	for _, c := range f.calls(t) {
		i := 0
		for _, a := range c.Args {
			if i < len(want) && a == want[i] {
				i++
			}
		}
		if i == len(want) {
			return c, true
		}
	}
	return fakedocker.Call{}, false
}

// ctr describes a container for the fake's inspect output.
type ctr struct {
	labels  map[string]string
	service string
	role    string
	state   string
	health  string
	port    string
	number  int
	exit    int
}

// stateLabels renders s as the engine would and returns the labels its
// containers carry.
func stateLabels(t *testing.T, s *stack.Stack) map[string]string {
	t.Helper()
	out, err := render.Render(render.Input{Stack: s, Ref: ref, Cluster: "docker-1", Secrets: secretValues})
	if err != nil {
		t.Fatal(err)
	}
	f1, err := render.WithState(out.File)
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Services map[string]struct {
			Labels map[string]string `yaml:"labels"`
		} `yaml:"services"`
	}
	if err := yamlUnmarshal(f1, &file); err != nil {
		t.Fatal(err)
	}
	return file.Services["web"].Labels
}

func inspectJSON(base map[string]string, cs ...ctr) string {
	out := make([]map[string]any, 0, len(cs))
	for i, c := range cs {
		labels := map[string]string{}
		for k, v := range base {
			labels[k] = v
		}
		for k, v := range c.labels {
			labels[k] = v
		}
		if c.service != "" {
			labels[render.LabelService], labels[render.LabelRole] = c.service, c.role
		}
		labels["com.docker.compose.project"] = "dev"
		labels["com.docker.compose.container-number"] = strconv.Itoa(c.number)
		st := map[string]any{"Status": c.state, "ExitCode": c.exit}
		if c.health != "" {
			st["Health"] = map[string]any{"Status": c.health, "Log": []map[string]string{{"Output": "probe said " + c.health}}}
		}
		ports := map[string]any{}
		if c.port != "" {
			ports["8080/tcp"] = []map[string]string{{"HostIp": "0.0.0.0", "HostPort": c.port}}
		}
		out = append(out, map[string]any{
			"Id": "id" + strconv.Itoa(i), "Name": "/dev-" + c.service + "-" + strconv.Itoa(c.number),
			"Config": map[string]any{"Labels": labels}, "State": st,
			"NetworkSettings": map[string]any{"Ports": ports},
		})
	}
	data, _ := json.Marshal(out)
	return string(data)
}

// running are rules for a project with the given containers.
func running(inspect string, n int) []fakedocker.Rule {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = "id" + strconv.Itoa(i)
	}
	return []fakedocker.Rule{
		{Match: []string{"ps", "-a"}, Stdout: strings.Join(ids, "\n") + "\n"},
		{Match: []string{"container", "inspect"}, Stdout: inspect},
		{Match: []string{"network", "ls"}},
		{Match: []string{"volume", "ls"}},
	}
}

var tcpSession = dockerSession{
	host: "tcp://docker.example.dev:2376",
	tls:  &engine.DockerTLS{CA: []byte("ca-bytes"), Cert: []byte("cert-bytes"), Key: []byte("key-bytes")},
}

func TestDriver(t *testing.T) {
	reg := engine.NewRegistry()
	if err := reg.Register(composerigging.Driver()); err != nil {
		t.Fatal(err)
	}
	if got := reg.Names(); !slices.Equal(got, []string{"docker-compose"}) {
		t.Errorf("registered as %v", got)
	}
	kinded, ok := composerigging.Driver().(interface{ Sessions() []engine.SessionKind })
	if !ok || !slices.Equal(kinded.Sessions(), []engine.SessionKind{engine.SessionDocker}) {
		t.Errorf("the driver does not say, before opening, that it runs on docker sessions only")
	}
	if _, err := reg.Open(composerigging.Name, "nope"); err == nil {
		t.Errorf("Open with a string as options succeeded")
	}
	bin, _ := os.Executable()
	eng, err := reg.Open(composerigging.Name, &composerigging.Options{Docker: bin})
	if err != nil {
		t.Fatal(err)
	}
	caps := eng.Capabilities()
	if !slices.IsSorted(caps.Features) || !slices.Equal(caps.SessionKinds(), []engine.SessionKind{engine.SessionDocker}) ||
		!caps.Claims(stack.Compose) || caps.Claims(stack.Kubernetes) {
		t.Errorf("Capabilities = %+v", caps)
	}
}

func TestEntryConformance(t *testing.T) {
	conformance.Entry(t, backends.KindEngine, composerigging.Entry())
}

func TestNewRefuses(t *testing.T) {
	for name, opts := range map[string]composerigging.Options{
		"DOCKER_HOST in env":  {Docker: "/bin/docker", Env: map[string]string{"DOCKER_HOST": "tcp://x"}},
		"DOCKER_CONTEXT":      {Docker: "/bin/docker", Env: map[string]string{"DOCKER_CONTEXT": "x"}},
		"a COMPOSE_ variable": {Docker: "/bin/docker", Env: map[string]string{"COMPOSE_FILE": "x"}},
		"a relative docker":   {Docker: "docker"},
		"no docker on PATH":   {Env: map[string]string{"PATH": t.TempDir()}},
		"a relative project":  {Docker: "/bin/docker", ProjectDir: "src"},
	} {
		if _, err := composerigging.New(opts); err == nil {
			t.Errorf("New with %s succeeded", name)
		}
	}
}

func TestCheck(t *testing.T) {
	f := newFake(t)
	calls := 0
	sess := dockerSession{host: "unix:///run/docker.sock", calls: &calls}
	var se *engine.SessionKindError
	if err := f.eng.Check(t.Context(), decode(t, webStack), kubeSession{}); !errors.As(err, &se) {
		t.Errorf("Check on a Kubernetes session = %v, want a *engine.SessionKindError", err)
	}
	if err := f.eng.Check(t.Context(), decode(t, webStack), sess); err != nil {
		t.Errorf("Check = %v", err)
	}
	var be *engine.BlockError
	if err := f.eng.Check(t.Context(), decode(t, webStack+"    kubernetes: {}\n"), sess); !errors.As(err, &be) {
		t.Errorf("Check with a kubernetes block = %v, want a *engine.BlockError", err)
	}
	var secret *render.SecretError
	missing := strings.ReplaceAll(webStack, "ref: token", "ref: other")
	if err := f.eng.Check(t.Context(), decode(t, missing), sess); !errors.As(err, &secret) {
		t.Errorf("Check with a secret that has no value = %v, want a *render.SecretError", err)
	}
	if calls != 0 || len(f.calls(t)) != 0 {
		t.Errorf("Check reached the session %d times and ran docker %d times; it reaches nothing", calls, len(f.calls(t)))
	}
}

// TestUp checks that Up runs docker compose with nothing of the process's
// environment: only the engine's Env option, the session's endpoint and
// TLS material, and the stack's secret values, which never reach the file.
func TestUp(t *testing.T) {
	s := decode(t, webStack)
	inspect := inspectJSON(
		stateLabels(t, s),
		ctr{service: "web", role: "main", state: "running", health: "healthy", port: "32768", number: 1},
	)
	rules := slices.Concat([]fakedocker.Rule{
		{Match: []string{"ps", "-a"}, Times: 1},
		{Match: []string{"network", "ls"}, Times: 1},
		{Match: []string{"volume", "ls"}, Times: 1},
		{Match: []string{"compose", "up"}, Stderr: " Container dev-web-1  Started\n"},
	}, running(inspect, 1))
	f := newFake(t, rules...)
	var events []engine.Event
	env, err := f.eng.Up(t.Context(), s, tcpSession, ref, engine.UpOptions{
		Events: engine.EventFunc(func(e engine.Event) { events = append(events, e) }),
	})
	if err != nil {
		t.Fatalf("Up: %v", err)
	}
	if len(env.Endpoints) != 1 || env.Endpoints[0].URL != "tcp://docker.example.dev:32768" ||
		env.Endpoints[0].Port.Name != "http" {
		t.Errorf("endpoints = %+v", env.Endpoints)
	}
	if !slices.ContainsFunc(events, func(e engine.Event) bool {
		return e.Phase == engine.PhaseApply && strings.Contains(e.Message, "Started")
	}) {
		t.Errorf("no apply event carries compose's progress: %+v", events)
	}
	up, ok := f.called(t, "compose", "--project-name", "dev", "--file", "up", "--detach")
	if !ok {
		t.Fatalf("no docker compose up; calls: %+v", f.calls(t))
	}
	checkEnv(t, f, up, "TOKEN=tok-value")
	checkFile(t, up)
	if up.CertDir != "-rwx------" || up.Certs["ca.pem"] != "-rw-------" || up.Certs["key.pem"] != "-rw-------" {
		t.Errorf("TLS material: dir %s, files %v; want a 0700 directory of 0600 files", up.CertDir, up.Certs)
	}
	if _, err := os.Stat(certPath(up)); !os.IsNotExist(err) {
		t.Errorf("the TLS material is still on disk after Up: %v", err)
	}
}

func certPath(c fakedocker.Call) string {
	for _, kv := range c.Env {
		if v, ok := strings.CutPrefix(kv, "DOCKER_CERT_PATH="); ok {
			return v
		}
	}
	return ""
}

// checkEnv checks a call got exactly the engine's environment.
func checkEnv(t *testing.T, f *fake, c fakedocker.Call, extra ...string) {
	t.Helper()
	want := slices.Concat([]string{
		"DOCKER_CERT_PATH=" + certPath(c), "DOCKER_HOST=tcp://docker.example.dev:2376", "DOCKER_TLS_VERIFY=1",
		fakedocker.EnvDir + "=" + f.dir, "PATH=/usr/bin:/bin",
	}, extra)
	slices.Sort(want)
	if !slices.Equal(c.Env, want) {
		t.Errorf("docker got environment\n%q\nwant exactly\n%q", c.Env, want)
	}
	if certPath(c) == "" {
		t.Errorf("no DOCKER_CERT_PATH for a TLS endpoint")
	}
}

func checkFile(t *testing.T, c fakedocker.Call) {
	t.Helper()
	if len(c.Files) != 1 {
		t.Fatalf("compose got files %v, want one", c.Files)
	}
	for _, file := range c.Files {
		if strings.Contains(file, "tok-value") {
			t.Errorf("the compose file holds a secret value")
		}
		if !strings.Contains(file, "TOKEN: null") || !strings.Contains(file, render.LabelState) {
			t.Errorf("the compose file lacks the pass-through secret or the state label:\n%s", file)
		}
	}
}

func TestStatus(t *testing.T) {
	s := decode(t, webStack)
	base := stateLabels(t, s)
	t.Run("missing", func(t *testing.T) {
		f := newFake(t, running("[]", 0)...)
		if _, err := f.eng.Status(t.Context(), tcpSession, ref); !errors.Is(err, engine.ErrNotFound) {
			t.Errorf("Status = %v, want ErrNotFound", err)
		}
	})
	t.Run("one ready of two", func(t *testing.T) {
		f := newFake(t, running(inspectJSON(base,
			ctr{service: "web", role: "main", state: "running", health: "healthy", number: 1},
			ctr{service: "web", role: "main", state: "running", health: "unhealthy", number: 2},
		), 2)...)
		st, err := f.eng.Status(t.Context(), tcpSession, ref)
		if err != nil {
			t.Fatal(err)
		}
		got := st.Services[0]
		if got.State != engine.StateRunning || got.Replicas != 2 || got.Ready != 1 ||
			!strings.Contains(got.Message, "probe said unhealthy") {
			t.Errorf("status = %+v", got)
		}
	})
	t.Run("another owner", func(t *testing.T) {
		f := newFake(t, running(inspectJSON(base, ctr{
			service: "web", role: "main", state: "running", number: 1, labels: map[string]string{render.LabelOwner: "bob"},
		}), 1)...)
		var oe *composerigging.OwnerError
		if _, err := f.eng.Status(t.Context(), tcpSession, ref); !errors.As(err, &oe) || oe.Owner != "bob" {
			t.Errorf("Status = %v, want an *OwnerError", err)
		}
	})
	t.Run("another cluster", func(t *testing.T) {
		f := newFake(t, running(inspectJSON(base, ctr{
			service: "web", role: "main", state: "running", number: 1, labels: map[string]string{render.LabelCluster: "other"},
		}), 1)...)
		if _, err := f.eng.Status(t.Context(), tcpSession, ref); !errors.Is(err, engine.ErrWrongCluster) {
			t.Errorf("Status = %v, want ErrWrongCluster", err)
		}
	})
}

func TestDown(t *testing.T) {
	t.Run("nothing to remove", func(t *testing.T) {
		f := newFake(t, running("[]", 0)...)
		if err := f.eng.Down(t.Context(), tcpSession, ref, engine.DownOptions{}); err != nil {
			t.Errorf("Down = %v", err)
		}
		if _, ok := f.called(t, "compose", "down"); ok {
			t.Errorf("Down ran compose down on a project that does not exist")
		}
	})
	t.Run("not made by the engine", func(t *testing.T) {
		foreign := `[{"Id":"x","Name":"/dev-db-1","Config":{"Labels":{"com.docker.compose.project":"dev"}},"State":{"Status":"running"}}]`
		f := newFake(t, running(foreign, 1)...)
		var pe *composerigging.ProjectError
		if err := f.eng.Down(t.Context(), tcpSession, ref, engine.DownOptions{}); !errors.As(err, &pe) {
			t.Errorf("Down of a foreign project = %v, want a *ProjectError", err)
		}
		if _, ok := f.called(t, "compose", "down"); ok {
			t.Errorf("Down removed a project it did not make")
		}
	})
	t.Run("removes the project", func(t *testing.T) {
		inspect := inspectJSON(
			stateLabels(t, decode(t, webStack)),
			ctr{service: "web", role: "main", state: "running", number: 1},
		)
		f := newFake(t, append(running(inspect, 1), fakedocker.Rule{Match: []string{"compose", "down"}})...)
		if err := f.eng.Down(t.Context(), tcpSession, ref, engine.DownOptions{}); err != nil {
			t.Fatal(err)
		}
		if _, ok := f.called(t, "compose", "--project-name", "dev", "down", "--remove-orphans", "--volumes"); !ok {
			t.Errorf("no compose down of project dev with its volumes: %+v", f.calls(t))
		}
	})
}

func TestServices(t *testing.T) {
	s := decode(t, webStack)
	inspect := inspectJSON(
		stateLabels(t, s),
		ctr{service: "web", role: "main", state: "running", health: "healthy", number: 1},
	)
	svc := engine.ServiceRef{Env: ref, Service: "web"}
	rules := append(running(inspect, 1),
		fakedocker.Rule{Match: []string{"kill", "--signal", "KILL", "id0"}},
		fakedocker.Rule{Match: []string{"start", "id0"}},
		fakedocker.Rule{Match: []string{"exec", "id0", "false"}, Exit: 3},
		fakedocker.Rule{Match: []string{"exec", "id0", "echo"}, Stdout: "hi\n"},
		fakedocker.Rule{Match: []string{"compose", "up", "--scale", "web=2"}},
		fakedocker.Rule{Match: []string{"compose", "restart", "web"}},
		fakedocker.Rule{Match: []string{"compose", "logs", "--tail", "5", "web"}, Stdout: "web-1 | hello\n"},
	)
	f := newFake(t, rules...)
	ctx := t.Context()
	if err := f.eng.Kill(ctx, tcpSession, svc, engine.KillOptions{}); err != nil {
		t.Errorf("Kill: %v", err)
	}
	if _, ok := f.called(t, "start", "id0"); !ok {
		t.Errorf("Kill did not start the killed replica again")
	}
	if res, err := f.eng.Exec(
		ctx,
		tcpSession,
		svc,
		engine.ExecRequest{Command: []string{"false"}},
	); err != nil ||
		res.ExitCode != 3 {
		t.Errorf("Exec(false) = %+v, %v; want exit 3", res, err)
	}
	var out bytes.Buffer
	if res, err := f.eng.Exec(
		ctx,
		tcpSession,
		svc,
		engine.ExecRequest{Command: []string{"echo"}, Stdout: &out},
	); err != nil ||
		res.ExitCode != 0 ||
		out.String() != "hi\n" {
		t.Errorf("Exec(echo) = %+v, %v, %q", res, err, out.String())
	}
	if err := f.eng.Scale(ctx, tcpSession, svc, 2); err != nil {
		t.Errorf("Scale: %v", err)
	}
	scale, _ := f.called(t, "compose", "up", "--scale", "web=2")
	checkEnv(t, f, scale, "TOKEN=tok-value")
	checkFile(t, scale)
	if err := f.eng.Restart(ctx, tcpSession, svc); err != nil {
		t.Errorf("Restart: %v", err)
	}
	out.Reset()
	if err := f.eng.Logs(
		ctx,
		tcpSession,
		svc,
		engine.LogOptions{Tail: 5},
		&out,
	); err != nil ||
		!strings.Contains(out.String(), "hello") {
		t.Errorf("Logs = %v, %q", err, out.String())
	}
	if ok, err := f.eng.Ready(ctx, tcpSession, svc); err != nil || !ok {
		t.Errorf("Ready = %v, %v", ok, err)
	}
	if _, err := f.eng.Ready(
		ctx,
		tcpSession,
		engine.ServiceRef{Env: ref, Service: "absent"},
	); !errors.Is(
		err,
		engine.ErrNotFound,
	) {
		t.Errorf("Ready of an absent service = %v, want ErrNotFound", err)
	}
	d, err := f.eng.Describe(ctx, tcpSession, ref)
	if err != nil || len(d.Services) != 1 || !strings.HasPrefix(d.Services[0].Objects[0], "container dev-web-1") {
		t.Errorf("Describe = %+v, %v", d, err)
	}
}

func TestScaleRefusesPinnedHostPort(t *testing.T) {
	s := decode(t, strings.Replace(webStack, "container: 8080}", "container: 8080, host: 18080}", 1))
	inspect := inspectJSON(stateLabels(t, s), ctr{service: "web", role: "main", state: "running", number: 1})
	f := newFake(t, running(inspect, 1)...)
	var he *render.HostPortError
	err := f.eng.Scale(t.Context(), tcpSession, engine.ServiceRef{Env: ref, Service: "web"}, 2)
	if !errors.As(err, &he) {
		t.Errorf("Scale with a pinned host port = %v, want a *render.HostPortError", err)
	}
}

// TestSidecarOperations: a service with a sidecar counts as ready only with
// its sidecar healthy, refuses a second replica, and restarts its sidecar
// after a restart or a kill, since the sidecar lives in its network
// namespace.
func TestSidecarOperations(t *testing.T) {
	s := decode(t, webStack+"    sidecars: [{ name: proxy, readiness: { exec: [check] } }]\n")
	base := stateLabels(t, s)
	svc := engine.ServiceRef{Env: ref, Service: "web"}
	inspect := func(sidecarHealth string) string {
		return inspectJSON(base,
			ctr{service: "web", role: "main", state: "running", health: "healthy", number: 1},
			ctr{service: "web", role: "sidecar", state: "running", health: sidecarHealth, number: 1},
		)
	}

	f := newFake(t, running(inspect("starting"), 2)...)
	st, err := f.eng.Status(t.Context(), tcpSession, ref)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Services[0]; got.State != engine.StateRunning || got.Ready != 0 ||
		!strings.Contains(got.Message, "sidecar") {
		t.Errorf("status with an unhealthy sidecar = %+v, want running, not ready, naming the sidecar", got)
	}
	var se *render.SidecarReplicasError
	if err := f.eng.Scale(t.Context(), tcpSession, svc, 2); !errors.As(err, &se) {
		t.Errorf("Scale to 2 with a sidecar = %v, want a *render.SidecarReplicasError", err)
	}

	f = newFake(t, append(running(inspect("healthy"), 2),
		fakedocker.Rule{Match: []string{"compose", "restart", "web-sidecar-proxy"}},
		fakedocker.Rule{Match: []string{"compose", "restart", "web"}},
		fakedocker.Rule{Match: []string{"kill", "--signal", "KILL", "id0"}},
		fakedocker.Rule{Match: []string{"start", "id0"}},
	)...)
	if st, err := f.eng.Status(t.Context(), tcpSession, ref); err != nil || st.Services[0].State != engine.StateReady {
		t.Errorf("status with a healthy sidecar = %+v, %v; want ready", st, err)
	}
	if err := f.eng.Restart(t.Context(), tcpSession, svc); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if _, ok := f.called(t, "compose", "restart", "web-sidecar-proxy"); !ok {
		t.Errorf("Restart did not restart the sidecar")
	}
	if err := f.eng.Kill(t.Context(), tcpSession, svc, engine.KillOptions{}); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	n := 0
	for _, c := range f.calls(t) {
		if slices.Contains(c.Args, "web-sidecar-proxy") && slices.Contains(c.Args, "restart") {
			n++
		}
	}
	if n != 2 {
		t.Errorf("the sidecar was restarted %d times after a restart and a kill, want 2", n)
	}
}

func yamlUnmarshal(data []byte, out any) error { return yaml.Unmarshal(data, out) }
