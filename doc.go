// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package composerigging is the docker-compose engine for
// github.com/blairham/stack-spec stacks: it renders a stack.Stack to a
// compose file (package render) and runs it on the Docker endpoint of a
// docker session (engine.DockerSession). Its driver registers as
// "docker-compose"; as a plugin it is published at
// stack/engine/docker-compose.
//
//	reg := engine.NewRegistry()
//	_ = reg.Register(composerigging.Driver())
//	eng, err := reg.Open(composerigging.Name, &composerigging.Options{
//		Env:     map[string]string{"PATH": "/usr/bin:/bin"},
//		Secrets: lookup, // where the stack's secret values come from
//	})
//
// # The process
//
// The engine reaches the daemon only through the session's
// DockerSession.Docker: the endpoint's host and TLS material. It never
// reads DOCKER_HOST, a Docker context, the process environment, the working
// directory or $HOME. Each operation makes a private 0700 directory under
// Options.TempDir holding the compose file and the TLS material, and
// removes it afterwards. The docker CLI gets exactly Options.Env plus
// DOCKER_HOST, and with TLS DOCKER_TLS_VERIFY=1 and DOCKER_CERT_PATH; the
// compose commands also get the stack's secret values, which never reach
// the file. TLS is always verified.
//
// # Environments
//
// An environment is a compose project named after the ref's name
// (render.ProjectName). Everything in it carries the ref's name and owner
// and the session's cluster ID as labels, and the engine refuses to change,
// report on or remove a project whose labels say it belongs to another
// owner (an [*OwnerError]), another environment or nothing this engine
// made (a [*ProjectError]), or another cluster (engine.ErrWrongCluster).
// Down removes only that project.
//
// The rendered file travels with the containers as a label, so the
// operations after Up need nothing but the session. Because every service
// carries the whole file, Up after any change to the stack recreates every
// service, not only the ones that changed.
//
// # Departures from Kubernetes
//
// Besides those of the mapping (see package render):
//
//   - Kill sends SIGKILL and then starts the replicas again: docker treats
//     a killed container as stopped on purpose and would not restart it.
//   - Restart restarts the service's containers; its init steps do not run
//     again.
//   - Up waits on containers being running and healthy; a replica that
//     keeps failing makes Up fail after Options.Timeout, not right away.
package composerigging
