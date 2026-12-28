// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/blairham/plugin-registry/launch"
	"github.com/blairham/stack-spec/conformance"
	"github.com/blairham/stack-spec/engine"
	"github.com/blairham/stack-spec/plugin/dial"
)

type socketSession struct{}

func (socketSession) Cluster() engine.Cluster {
	return engine.Cluster{Provider: "test", Name: "runner", ID: "runner-docker"}
}

func (socketSession) Kubeconfig(context.Context) ([]byte, error) { return nil, engine.ErrNotKubernetes }
func (socketSession) Kind() engine.SessionKind                   { return engine.SessionDocker }
func (socketSession) Docker(context.Context) (engine.DockerEndpoint, error) {
	return engine.DockerEndpoint{Host: "unix:///var/run/docker.sock"}, nil
}

// TestRealConformanceOverTheWire runs stack-spec's engine suite against the
// runner's docker through this binary served as a plugin: the engine a host
// downloads, dialed as the host dials it, with the process's PATH filled in
// by the plugin.
func TestRealConformanceOverTheWire(t *testing.T) {
	if os.Getenv("COMPOSE_RIGGING_REAL_DOCKER") != "1" {
		t.Skip("set COMPOSE_RIGGING_REAL_DOCKER=1 to run against the runner's docker")
	}
	m := launch.New(launch.Options{Host: "plugin-test", Stderr: os.Stderr})
	t.Cleanup(m.Close)
	d, err := dial.Engine(t.Context(), m, launch.Spec{Path: os.Args[0], Name: "stack/engine/docker-compose"})
	if err != nil {
		t.Fatal(err)
	}
	ref := engine.Ref{Name: "conformance-wire", Owner: "ci"}
	t.Cleanup(func() {
		e, err := d.Open(d.Options())
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		// The suite's own environment and its model checks' environment.
		for _, r := range []engine.Ref{ref, {Name: ref.Name + "-model", Owner: ref.Owner}} {
			if err := e.Down(ctx, socketSession{}, r, engine.DownOptions{}); err != nil {
				t.Errorf("cleaning up %s: %v", r.Name, err)
			}
		}
	})
	conformance.Engine(t, conformance.EngineHarness{
		Driver:  d,
		Session: func(context.Context) (engine.Session, error) { return socketSession{}, nil },
		Service: conformance.Service{
			Image:   "busybox:1.37",
			Command: []string{"httpd", "-f", "-p", "8080", "-h", "/etc"},
			Exec:    []string{"true"},
			Port:    8080,
			Shell:   true,
			Probe:   []string{"wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8080/hostname"},
		},
		Env:     ref,
		Timeout: 3 * time.Minute,
	})
}
