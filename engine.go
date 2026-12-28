// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package composerigging

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/blairham/stack-spec/backends"
	"github.com/blairham/stack-spec/engine"
	"github.com/blairham/stack-spec/stack"

	"github.com/blairham/compose-rigging/internal/docker"
	"github.com/blairham/compose-rigging/render"
)

// Name is the engine's name in a registry and in backends.yaml.
const Name = "docker-compose"

// The defaults of [Options].
const (
	DefaultTempDir = "/tmp"
	DefaultTimeout = 5 * time.Minute
	DefaultPoll    = time.Second
)

// Options configure the engine. Nothing else from the process reaches the
// docker CLI: it gets exactly Env, plus the variables that point it at the
// session's endpoint.
type Options struct {
	// Env is the environment of the docker CLI, such as PATH and
	// DOCKER_CONFIG (where the compose CLI plugin is found). The variables
	// that choose an endpoint (DOCKER_HOST, DOCKER_CONTEXT, DOCKER_TLS,
	// DOCKER_TLS_VERIFY, DOCKER_CERT_PATH) and every COMPOSE_ variable are
	// refused: the session and the engine decide those.
	Env map[string]string `yaml:"env" no-flag:"t"`
	// Secrets looks up the values of the stack's secrets by variable name;
	// see render.SecretVariable. Nil holds none. It is never decoded from a
	// file.
	Secrets func(name string) (string, bool) `yaml:"-" no-flag:"t"`
	// Docker is the docker CLI, an absolute path. Empty means the first
	// "docker" on Env's PATH.
	Docker string `yaml:"docker" long:"compose-docker" value-name:"PATH" description:"the docker CLI"`
	// ProjectDir is the directory builds and bind volumes are relative to,
	// an absolute path. Empty refuses a stack that has either.
	ProjectDir string `yaml:"projectDir" long:"compose-project-dir" value-name:"DIR" description:"the directory builds and bind volumes are relative to"`
	// TempDir is where the engine makes the private directory that holds
	// the compose file and TLS material for one operation, removed after
	// it. Empty means [DefaultTempDir].
	TempDir string `yaml:"tempDir" long:"compose-temp-dir" value-name:"DIR" description:"where to keep the compose file and TLS material while they are used"`
	// Timeout bounds Up's wait for readiness. Zero means [DefaultTimeout].
	Timeout time.Duration `yaml:"timeout" long:"compose-timeout" value-name:"DURATION" description:"how long Up waits for readiness"`
	// Poll is how often Up looks at readiness. Zero means [DefaultPoll].
	Poll time.Duration `yaml:"poll" no-flag:"t"`
}

// Engine is the docker-compose engine. It is safe for concurrent use.
type Engine struct {
	opts Options
}

// New makes an Engine.
func New(opts Options) (*Engine, error) {
	for k := range opts.Env {
		if reservedEnv(k) {
			return nil, fmt.Errorf("%s: option env sets %s, which the session decides", Name, k)
		}
	}
	if opts.ProjectDir != "" && !filepath.IsAbs(opts.ProjectDir) {
		return nil, fmt.Errorf("%s: projectDir %q is not an absolute path", Name, opts.ProjectDir)
	}
	if opts.Docker == "" {
		opts.Docker = lookPath("docker", opts.Env["PATH"])
		if opts.Docker == "" {
			return nil, fmt.Errorf("%s: no docker option, and no docker on the env option's PATH", Name)
		}
	} else if !filepath.IsAbs(opts.Docker) {
		return nil, fmt.Errorf("%s: docker %q is not an absolute path", Name, opts.Docker)
	}
	if opts.TempDir == "" {
		opts.TempDir = DefaultTempDir
	}
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultTimeout
	}
	if opts.Poll <= 0 {
		opts.Poll = DefaultPoll
	}
	return &Engine{opts: opts}, nil
}

func reservedEnv(k string) bool {
	switch k {
	case "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_TLS", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH":
		return true
	}
	return strings.HasPrefix(k, "COMPOSE_")
}

// lookPath finds an executable on a PATH given as a value, not read from
// the process.
func lookPath(name, path string) string {
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// Driver registers the engine in a stack-spec engine registry.
func Driver() engine.Driver { return driver{} }

type driver struct{}

func (driver) Name() string { return Name }
func (driver) Options() any { return &Options{} }

// Sessions reports, before an engine is opened, that the engine runs on
// docker sessions only (stack-spec's engine.KindedDriver), so a host
// registering it learns that a backend choosing it needs no cluster.
func (driver) Sessions() []engine.SessionKind { return []engine.SessionKind{engine.SessionDocker} }

func (driver) Open(options any) (engine.Engine, error) {
	switch o := options.(type) {
	case *Options:
		if o == nil {
			return New(Options{})
		}
		return New(*o)
	case nil:
		return New(Options{})
	default:
		return nil, fmt.Errorf("%s: options are a %T, want *composerigging.Options", Name, options)
	}
}

// Entry describes the engine to the backends package: it runs on docker
// sessions, so a backend that chooses it needs no Kubernetes cluster.
func Entry() backends.Entry {
	return backends.Entry{
		Name:     Name,
		Options:  func() any { return &Options{} },
		Sessions: []backends.SessionKind{backends.SessionDocker},
	}
}

// Name returns [Name].
func (*Engine) Name() string { return Name }

// Capabilities reports what the engine does: everything a stack can need
// but fs-group (docker cannot give a group a volume), and every operation,
// on docker sessions, honoring the compose block.
func (*Engine) Capabilities() engine.Capabilities {
	return engine.Capabilities{
		Features: []engine.Feature{
			engine.FeatureBuild, engine.FeatureExec, engine.FeatureFiles, engine.FeatureHostPorts,
			engine.FeatureInit, engine.FeatureKill, engine.FeatureLogs, engine.FeatureReadiness,
			engine.FeatureRestart, engine.FeatureScale, engine.FeatureSecrets, engine.FeatureSidecars,
			engine.FeatureVolumes,
		},
		Blocks:   []stack.BlockKind{stack.Compose},
		Sessions: []engine.SessionKind{engine.SessionDocker},
	}
}

// Check refuses, changing nothing and without reaching the session, a
// session of another kind (an [*engine.SessionKindError]) and a stack the
// engine cannot run: what stack-spec's shared check and validation find,
// and every problem rendering it would hit, such as a secret with no value.
func (e *Engine) Check(_ context.Context, s *stack.Stack, sess engine.Session) error {
	if err := engine.CheckSession(Name, e.Capabilities(), sess); err != nil {
		return err
	}
	var problems []error
	var ce *engine.CheckError
	if err := engine.CheckStack(Name, e.Capabilities(), s); errors.As(err, &ce) {
		problems = append(problems, ce.Problems...)
	}
	if err := stack.Validate(s); err != nil {
		problems = append(problems, err)
	} else if _, err := e.render(s, engine.Ref{Name: "check"}, "", ""); err != nil {
		var re *render.Error
		if errors.As(err, &re) {
			problems = append(problems, re.Problems...)
		} else {
			problems = append(problems, err)
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return &engine.CheckError{Engine: Name, Problems: problems}
}

func (e *Engine) render(s *stack.Stack, ref engine.Ref, cluster, hostIP string) (*render.Output, error) {
	return render.Render(render.Input{
		Stack: s, Ref: ref, Cluster: cluster, Root: e.opts.ProjectDir, HostIP: hostIP, Secrets: e.opts.Secrets,
	})
}

// conn is one operation's connection to the session's endpoint.
type conn struct {
	*docker.Client
	sess    engine.Session
	host    string
	project string
	ref     engine.Ref
}

// connect opens the session's endpoint for an operation on ref. Close it.
func (e *Engine) connect(ctx context.Context, sess engine.Session, ref engine.Ref) (*conn, error) {
	if err := engine.CheckSession(Name, e.Capabilities(), sess); err != nil {
		return nil, err
	}
	ds, ok := sess.(engine.DockerSession)
	if !ok {
		return nil, fmt.Errorf("%s: the session says it is a docker session but has no Docker method", Name)
	}
	project, err := render.ProjectName(ref)
	if err != nil {
		return nil, err
	}
	ep, err := ds.Docker(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s: reaching the session's Docker endpoint: %w", Name, err)
	}
	c, err := docker.Open(docker.Config{Binary: e.opts.Docker, Env: e.opts.Env, TempDir: e.opts.TempDir}, ep)
	if err != nil {
		return nil, err
	}
	return &conn{Client: c, sess: sess, host: ep.Host, project: project, ref: ref}, nil
}

// loopback is where a local daemon's published ports are reached.
const loopback = "127.0.0.1"

// hostIP is the address published ports bind to: loopback for a local
// daemon, so nothing is published to the network; every address for a
// remote one, so its ports can be reached at all.
func hostIP(dockerHost string) string {
	if strings.HasPrefix(dockerHost, "unix://") || strings.HasPrefix(dockerHost, "npipe://") {
		return loopback
	}
	return ""
}

// endpointHost is the host published ports are reached on.
func endpointHost(dockerHost string) string {
	scheme, rest, ok := strings.Cut(dockerHost, "://")
	if !ok || scheme == "unix" || scheme == "npipe" {
		return loopback
	}
	if _, after, found := strings.Cut(rest, "@"); found {
		rest = after
	}
	rest, _, _ = strings.Cut(rest, "/")
	if strings.HasPrefix(rest, "[") {
		if end := strings.Index(rest, "]"); end > 0 {
			return rest[1:end]
		}
	}
	host, _, _ := strings.Cut(rest, ":")
	if host == "" {
		return loopback
	}
	return host
}
