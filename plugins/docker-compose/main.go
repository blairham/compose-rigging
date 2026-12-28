// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Command docker-compose is the docker-compose engine as a plugin,
// published at stack/engine/docker-compose: package composerigging's
// driver, served with stack-spec's plugin/serve. A host launches it; run by
// hand, it says so and exits.
//
// The library never reads the process; this binary is where the process
// comes in. The plugin runs on the host's machine with the host's
// environment, so it fills what a backends file cannot sensibly say:
//   - the docker CLI's environment (PATH, HOME, DOCKER_CONFIG, and the proxy
//     and certificate variables) when the options name none, so the docker
//     CLI and its compose plugin are found as in the user's shell;
//   - the stack's secret values, read from this process's environment by the
//     variable name composerigging.SecretVariable gives.
//
// Options set in the backend win over both.
package main

import (
	"fmt"
	"maps"
	"os"

	"github.com/blairham/stack-spec/engine"
	"github.com/blairham/stack-spec/plugin/serve"

	composerigging "github.com/blairham/compose-rigging"
)

func main() {
	if !serve.Launched() {
		fmt.Fprintln(os.Stderr, "docker-compose is a stack/engine plugin: a host such as kind-compose launches it")
		os.Exit(1)
	}
	serve.Engine(driver{inner: composerigging.Driver(), env: os.LookupEnv})
}

// passEnv are the variables of this process the docker CLI gets when the
// options give it no environment of their own.
var passEnv = []string{
	"PATH", "HOME", "DOCKER_CONFIG", "TMPDIR",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
	"SSL_CERT_FILE", "SSL_CERT_DIR",
}

// driver is composerigging's driver with the process filled in.
type driver struct {
	inner engine.Driver
	env   func(string) (string, bool)
}

func (d driver) Name() string { return d.inner.Name() }
func (d driver) Options() any { return d.inner.Options() }

// Sessions passes on the session kinds of the inner driver, which the
// plugin protocol sends to the host before an engine is opened.
func (d driver) Sessions() []engine.SessionKind {
	if k, ok := d.inner.(interface{ Sessions() []engine.SessionKind }); ok {
		return k.Sessions()
	}
	return nil
}

func (d driver) Open(options any) (engine.Engine, error) {
	o, _ := options.(*composerigging.Options) //nolint:errcheck // nil means defaults
	var opts composerigging.Options
	if o != nil {
		opts = *o
	}
	if len(opts.Env) == 0 {
		opts.Env = map[string]string{}
		for _, k := range passEnv {
			if v, ok := d.env(k); ok {
				opts.Env[k] = v
			}
		}
	} else {
		opts.Env = maps.Clone(opts.Env)
	}
	if opts.Secrets == nil {
		opts.Secrets = d.env
	}
	return d.inner.Open(&opts)
}
