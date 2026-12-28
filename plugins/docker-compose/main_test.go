// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blairham/plugin-registry/launch"
	"github.com/blairham/stack-spec/engine"
	"github.com/blairham/stack-spec/plugin"
	"github.com/blairham/stack-spec/plugin/dial"
	"github.com/blairham/stack-spec/plugin/serve"
	"github.com/blairham/stack-spec/stack"

	composerigging "github.com/blairham/compose-rigging"
)

// TestMain is the plugin when a test launches this binary as one.
func TestMain(m *testing.M) {
	if serve.Launched() {
		main()
		return
	}
	os.Exit(m.Run())
}

// fakeDocker puts an executable named docker on a fresh PATH, so opening
// the engine finds one without a real docker.
func fakeDocker(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(
		filepath.Join(dir, "docker"),
		[]byte("#!/bin/sh\nexit 1\n"),
		0o755,
	); err != nil { //nolint:gosec // a test executable
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("HOME", t.TempDir())
	return dir
}

type kubeSession struct{}

func (kubeSession) Cluster() engine.Cluster                    { return engine.Cluster{Provider: "kind", Name: "x"} }
func (kubeSession) Kubeconfig(context.Context) ([]byte, error) { return nil, nil }

// TestThePluginServesItsEngine launches this test binary as the plugin and
// dials it, as a host would: the engine opens with the process's PATH and
// refuses a kubernetes session, a typed error across the wire.
func TestThePluginServesItsEngine(t *testing.T) {
	fakeDocker(t)
	m := launch.New(launch.Options{Host: "plugin-test", Stderr: io.Discard})
	t.Cleanup(m.Close)
	d, err := dial.Engine(t.Context(), m, launch.Spec{Path: os.Args[0], Name: "stack/engine/docker-compose"})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if d.Name() != composerigging.Name {
		t.Errorf("Name() = %q, want %q", d.Name(), composerigging.Name)
	}
	// A host registers an engine before it opens one, from the session
	// kinds the plugin reports: without them it assumes kubernetes, and
	// refuses this engine on the docker provider.
	if got := engine.SessionsOf(d); len(got) != 1 || got[0] != engine.SessionDocker {
		t.Errorf("SessionsOf over the wire = %v, want [docker]", got)
	}
	opts, ok := d.Options().(*plugin.RawOptions)
	if !ok {
		t.Fatalf("options are %T", d.Options())
	}
	if err := opts.Set([]byte("colour: red")); err == nil || !strings.Contains(err.Error(), "colour") {
		t.Errorf("an unknown option: %v", err)
	}
	e, err := d.Open(d.Options())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	caps := e.Capabilities()
	if !caps.Accepts(engine.SessionDocker) || caps.Accepts(engine.SessionKubernetes) {
		t.Errorf("capabilities %+v", caps)
	}
	s, err := stack.Decode("stack.yaml", []byte("services:\n  web:\n    image: example.dev/web:1\n"))
	if err != nil {
		t.Fatal(err)
	}
	var sk *engine.SessionKindError
	if err := e.Check(t.Context(), s, kubeSession{}); !errors.As(err, &sk) {
		t.Errorf("check on a kubernetes session: %v, want a SessionKindError", err)
	}
}

// TestOpenFillsTheProcess: with no env option, the docker CLI gets the
// process's PATH and friends, and secrets come from the process; options
// given in the backend win.
func TestOpenFillsTheProcess(t *testing.T) {
	dir := fakeDocker(t)
	env := map[string]string{"PATH": dir, "HOME": "/home/x", "DB_PASSWORD": "s3cret", "UNRELATED": "no"}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	var got composerigging.Options
	d := driver{inner: capture{&got}, env: lookup}
	if _, err := d.Open(nil); err != nil {
		t.Fatal(err)
	}
	if got.Env["PATH"] != dir || got.Env["HOME"] != "/home/x" || got.Env["UNRELATED"] != "" {
		t.Errorf("env %v", got.Env)
	}
	if v, ok := got.Secrets("DB_PASSWORD"); !ok || v != "s3cret" {
		t.Errorf("secret %q %v", v, ok)
	}
	given := &composerigging.Options{Env: map[string]string{"PATH": "/only"}}
	if _, err := d.Open(given); err != nil {
		t.Fatal(err)
	}
	if len(got.Env) != 1 || got.Env["PATH"] != "/only" {
		t.Errorf("a given env was changed: %v", got.Env)
	}
}

// TestSessionsPassThrough: the plugin's driver reports the library's
// session kinds, which the protocol sends before an engine is opened.
func TestSessionsPassThrough(t *testing.T) {
	d := driver{inner: composerigging.Driver(), env: func(string) (string, bool) { return "", false }}
	if got := d.Sessions(); len(got) != 1 || got[0] != engine.SessionDocker {
		t.Errorf("Sessions() = %v, want [docker]", got)
	}
	if got := (driver{inner: capture{}}).Sessions(); got != nil {
		t.Errorf("a driver without Sessions: %v", got)
	}
}

// capture is a driver that records the options it was opened with.
type capture struct{ got *composerigging.Options }

func (capture) Name() string { return composerigging.Name }
func (capture) Options() any { return &composerigging.Options{} }
func (c capture) Open(o any) (engine.Engine, error) {
	*c.got = *o.(*composerigging.Options)
	return nil, nil //nolint:nilnil // the test reads only the options
}
