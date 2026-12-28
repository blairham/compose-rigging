// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package composerigging_test

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/blairham/stack-spec/conformance"
	"github.com/blairham/stack-spec/engine"

	composerigging "github.com/blairham/compose-rigging"
)

// socketSession is the runner's docker, through its unix socket.
type socketSession struct{}

func (socketSession) Cluster() engine.Cluster {
	return engine.Cluster{Provider: "test", Name: "runner", ID: "runner-docker"}
}

func (socketSession) Kubeconfig(context.Context) ([]byte, error) { return nil, engine.ErrNotKubernetes }
func (socketSession) Kind() engine.SessionKind                   { return engine.SessionDocker }
func (socketSession) Docker(context.Context) (engine.DockerEndpoint, error) {
	return engine.DockerEndpoint{Host: "unix:///var/run/docker.sock"}, nil
}

// TestRealConformance runs stack-spec's engine suite against real docker.
// It runs in CI only, where COMPOSE_RIGGING_REAL_DOCKER=1; never locally.
func TestRealConformance(t *testing.T) {
	if os.Getenv("COMPOSE_RIGGING_REAL_DOCKER") != "1" {
		t.Skip("set COMPOSE_RIGGING_REAL_DOCKER=1 to run against the runner's docker")
	}
	bin, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	config := os.Getenv("DOCKER_CONFIG")
	if config == "" {
		config = t.TempDir()
	}
	opts := &composerigging.Options{
		Docker: bin,
		Env:    map[string]string{"PATH": os.Getenv("PATH"), "HOME": t.TempDir(), "DOCKER_CONFIG": config},
	}
	ref := engine.Ref{Name: "conformance", Owner: "ci"}
	t.Cleanup(func() {
		eng, err := composerigging.New(*opts)
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		// The suite's own environment and its model checks' environment.
		for _, r := range []engine.Ref{ref, {Name: ref.Name + "-model", Owner: ref.Owner}} {
			if err := eng.Down(ctx, socketSession{}, r, engine.DownOptions{}); err != nil {
				t.Errorf("cleaning up %s: %v", r.Name, err)
			}
		}
	})
	conformance.Engine(t, conformance.EngineHarness{
		Driver:  composerigging.Driver(),
		Options: opts,
		Session: func(context.Context) (engine.Session, error) { return socketSession{}, nil },
		Service: realService(),
		Env:     ref,
		Timeout: 3 * time.Minute,
	})
}

// realService is busybox serving /etc over HTTP: it has the shell and tools
// the model checks need, and /hostname to probe on localhost.
func realService() conformance.Service {
	return conformance.Service{
		Image:   "busybox:1.37",
		Command: []string{"httpd", "-f", "-p", "8080", "-h", "/etc"},
		Exec:    []string{"true"},
		Port:    8080,
		Shell:   true,
		Probe:   []string{"wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8080/hostname"},
	}
}
