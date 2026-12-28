// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package composerigging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/blairham/stack-spec/engine"
	"github.com/blairham/stack-spec/stack"

	"github.com/blairham/compose-rigging/internal/docker"
	"github.com/blairham/compose-rigging/render"
)

// Down removes the environment's compose project: its containers and
// networks, and its volumes unless opts.KeepVolumes. It removes nothing of
// a project this engine did not make for ref, and nothing at all when the
// project does not exist.
func (e *Engine) Down(ctx context.Context, sess engine.Session, ref engine.Ref, opts engine.DownOptions) (err error) {
	ev := events{sink: opts.Events}
	c, err := e.connect(ctx, sess, ref)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	p, err := c.load(ctx)
	if err != nil {
		return err
	}
	if !p.exists {
		ev.send(engine.PhaseDone, "", "environment %q does not exist", ref.Name)
		return nil
	}
	args := []string{"down", "--remove-orphans"}
	if !opts.KeepVolumes {
		args = append(args, "--volumes")
	}
	ev.send(engine.PhaseRemove, "", "removing compose project %q", c.project)
	l := &lines{ev: ev, phase: engine.PhaseRemove}
	err = c.compose(ctx, e, nil, nil, docker.Streams{Stdout: l, Stderr: l}, args...)
	l.flush()
	if err != nil {
		return err
	}
	ev.send(engine.PhaseDone, "", "environment %q is down", ref.Name)
	return nil
}

// Status reports each stack service's state.
func (e *Engine) Status(ctx context.Context, sess engine.Session, ref engine.Ref) (_ *engine.Status, err error) {
	c, err := e.connect(ctx, sess, ref)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	p, err := c.running(ctx)
	if err != nil {
		return nil, err
	}
	st := status(p)
	st.Ref = ref
	return st, nil
}

// Describe lists each stack service's containers: its own, its init
// steps' and its sidecars'.
func (e *Engine) Describe(ctx context.Context, sess engine.Session, ref engine.Ref) (_ *engine.Description, err error) {
	c, err := e.connect(ctx, sess, ref)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	p, err := c.running(ctx)
	if err != nil {
		return nil, err
	}
	d := &engine.Description{Ref: ref}
	for _, name := range p.names() {
		sd := engine.ServiceDescription{Name: name}
		for _, role := range []string{render.RoleMain, render.RoleInit, render.RoleSidecar} {
			for _, ct := range p.of(name, role) {
				sd.Objects = append(sd.Objects, fmt.Sprintf("container %s (%s, %s)", ct.Name, role, ct.State))
			}
		}
		if len(sd.Objects) == 0 {
			sd.Objects = []string{"compose service " + name + " (no containers)"}
		}
		d.Services = append(d.Services, sd)
	}
	return d, nil
}

// Endpoints reports every published port of every container of the
// environment's services and their sidecars.
func (e *Engine) Endpoints(ctx context.Context, sess engine.Session, ref engine.Ref) (_ []engine.Endpoint, err error) {
	c, err := e.connect(ctx, sess, ref)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	return endpoints(ctx, c)
}

func endpoints(ctx context.Context, c *conn) ([]engine.Endpoint, error) {
	p, err := c.running(ctx)
	if err != nil {
		return nil, err
	}
	host := endpointHost(c.host)
	var out []engine.Endpoint
	seen := map[string]bool{}
	for _, name := range p.names() {
		names := map[string]string{}
		for _, mp := range p.meta.Services[name].Ports {
			names[fmt.Sprintf("%d/%s", mp.Container, mp.Protocol)] = mp.Name
		}
		for _, ct := range slices.Concat(p.of(name, render.RoleMain), p.of(name, render.RoleSidecar)) {
			for _, ep := range containerEndpoints(name, host, ct, names) {
				if !seen[name+" "+ep.URL] {
					seen[name+" "+ep.URL] = true
					out = append(out, ep)
				}
			}
		}
	}
	return out, nil
}

// containerEndpoints lists one container's published ports, reached on
// host when they are bound to every address.
func containerEndpoints(service, host string, ct docker.Container, names map[string]string) []engine.Endpoint {
	var out []engine.Endpoint
	for _, key := range slices.Sorted(maps.Keys(ct.Ports)) {
		num, proto, _ := strings.Cut(key, "/")
		port, err := strconv.Atoi(num)
		if err != nil {
			continue
		}
		for _, b := range ct.Ports[key] {
			published, err := strconv.Atoi(b.HostPort)
			if err != nil {
				continue
			}
			h := b.HostIP
			if h == "" || h == "0.0.0.0" || h == "::" {
				h = host
			}
			out = append(out, engine.Endpoint{
				Service: service,
				URL:     proto + "://" + net.JoinHostPort(h, b.HostPort),
				Port:    stack.Port{Name: names[key], Protocol: stack.Protocol(proto), Container: port, Host: published},
			})
		}
	}
	return out
}

// Scale sets the number of replicas of a service with docker compose up
// --scale, recreating nothing that runs.
func (e *Engine) Scale(ctx context.Context, sess engine.Session, svc engine.ServiceRef, replicas int) (err error) {
	if replicas < 0 {
		return fmt.Errorf("%s: cannot scale to %d replicas", Name, replicas)
	}
	c, p, ms, err := e.open(ctx, sess, svc)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	for _, port := range ms.Ports {
		if port.Host != 0 && replicas > 1 {
			return &render.HostPortError{Service: svc.Service, Host: port.Host, Replicas: replicas}
		}
	}
	if len(ms.Sidecars) > 0 && replicas > 1 {
		return &render.SidecarReplicasError{Service: svc.Service, Replicas: replicas}
	}
	env, err := e.secretEnv(p.meta, true)
	if err != nil {
		return err
	}
	return c.compose(ctx, e, p.file, env, docker.Streams{}, "up", "--detach", "--no-deps", "--no-recreate",
		"--scale", svc.Service+"="+strconv.Itoa(replicas), svc.Service)
}

// open connects for an operation on one service, which must exist.
func (e *Engine) open(
	ctx context.Context,
	sess engine.Session,
	svc engine.ServiceRef,
) (*conn, *project, render.MetaService, error) {
	var ms render.MetaService
	c, err := e.connect(ctx, sess, svc.Env)
	if err != nil {
		return nil, nil, ms, err
	}
	p, err := c.running(ctx)
	if err == nil {
		ms, err = p.service(svc.Service)
	}
	if err != nil {
		return nil, nil, ms, errors.Join(err, c.Close())
	}
	return c, p, ms, nil
}

// Restart restarts every replica of a service, then its sidecars, which
// live in its network namespace and lose it when it restarts. Its init
// steps do not run again.
func (e *Engine) Restart(ctx context.Context, sess engine.Session, svc engine.ServiceRef) (err error) {
	c, p, ms, err := e.open(ctx, sess, svc)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	env, err := e.secretEnv(p.meta, false)
	if err != nil {
		return err
	}
	if rerr := c.compose(ctx, e, p.file, env, docker.Streams{}, "restart", svc.Service); rerr != nil {
		return rerr
	}
	return e.restartSidecars(ctx, c, p, ms, env)
}

// restartSidecars restarts a service's sidecars, so they join the network
// namespace of its new container.
func (e *Engine) restartSidecars(
	ctx context.Context, c *conn, p *project, ms render.MetaService, env map[string]string,
) error {
	if len(ms.Sidecars) == 0 {
		return nil
	}
	return c.compose(ctx, e, p.file, env, docker.Streams{}, append([]string{"restart"}, ms.Sidecars...)...)
}

// replicasOf returns a service's own containers, or the one at index
// replica when it is set.
func replicasOf(p *project, svc engine.ServiceRef, replica *int) ([]docker.Container, error) {
	cs := p.of(svc.Service, render.RoleMain)
	if replica == nil {
		return cs, nil
	}
	for _, ct := range cs {
		if ct.Number == *replica+1 {
			return []docker.Container{ct}, nil
		}
	}
	return nil, fmt.Errorf("%w: replica %d of service %q", engine.ErrNotFound, *replica, svc.Service)
}

// Kill stops replicas abruptly with SIGKILL, then starts them again: docker
// counts a killed container as stopped on purpose and would not restart
// it, so the engine does what compose's restart policy does for a crash.
func (e *Engine) Kill(
	ctx context.Context,
	sess engine.Session,
	svc engine.ServiceRef,
	opts engine.KillOptions,
) (err error) {
	c, p, ms, err := e.open(ctx, sess, svc)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	cs, err := replicasOf(p, svc, opts.Replica)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(cs))
	for _, ct := range cs {
		if ct.State == stateRunning {
			ids = append(ids, ct.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if kerr := c.Run(ctx, nil, docker.Streams{}, append([]string{"kill", "--signal", "KILL"}, ids...)...); kerr != nil {
		return kerr
	}
	if serr := c.Run(ctx, nil, docker.Streams{}, append([]string{"start"}, ids...)...); serr != nil {
		return serr
	}
	if len(ms.Sidecars) == 0 {
		return nil
	}
	env, err := e.secretEnv(p.meta, false)
	if err != nil {
		return err
	}
	return e.restartSidecars(ctx, c, p, ms, env)
}

// Logs writes a service's logs to w: every replica's, each line prefixed
// with its container, or one replica's as it wrote them.
func (e *Engine) Logs(
	ctx context.Context,
	sess engine.Session,
	svc engine.ServiceRef,
	opts engine.LogOptions,
	w io.Writer,
) (err error) {
	c, p, _, err := e.open(ctx, sess, svc)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	var args []string
	if opts.Tail > 0 {
		args = append(args, "--tail", strconv.Itoa(opts.Tail))
	}
	if opts.Follow {
		args = append(args, "--follow")
	}
	s := docker.Streams{Stdout: w, Stderr: w}
	if opts.Replica != nil {
		cs, rerr := replicasOf(p, svc, opts.Replica)
		if rerr != nil {
			return rerr
		}
		err = c.Run(ctx, nil, s, append(append([]string{"logs"}, args...), cs[0].ID)...)
	} else {
		err = c.compose(ctx, e, nil, nil, s, append(append([]string{"logs", "--no-color"}, args...), svc.Service)...)
	}
	if opts.Follow && ctx.Err() != nil {
		// Following ends when ctx does; that is not a failure.
		return nil
	}
	return err
}

// Exec runs a command in one replica of a service: the one req.Replica
// selects, or the first ready one. The command's exit status is the
// result; an error means it could not be run.
func (e *Engine) Exec(
	ctx context.Context,
	sess engine.Session,
	svc engine.ServiceRef,
	req engine.ExecRequest,
) (_ *engine.ExecResult, err error) {
	if len(req.Command) == 0 {
		return nil, fmt.Errorf("%s: exec needs a command", Name)
	}
	c, p, ms, err := e.open(ctx, sess, svc)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	cs, err := replicasOf(p, svc, req.Replica)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(cs, func(ct docker.Container) bool {
		return ct.State == stateRunning && (!ms.Readiness || req.Replica != nil || ct.Health == healthHealthy)
	})
	if i < 0 {
		return nil, fmt.Errorf("%s: service %q has no running replica to exec in", Name, svc.Service)
	}
	args := []string{"exec"}
	if req.Stdin != nil {
		args = append(args, "--interactive")
	}
	args = append(append(args, cs[i].ID), req.Command...)
	err = c.Run(ctx, nil, docker.Streams{Stdin: req.Stdin, Stdout: req.Stdout, Stderr: req.Stderr}, args...)
	var ce *docker.CommandError
	if errors.As(err, &ce) && ce.ExitCode() > 0 {
		return &engine.ExecResult{ExitCode: ce.ExitCode()}, nil
	}
	if err != nil {
		return nil, err
	}
	return &engine.ExecResult{}, nil
}

// Ready reports whether every replica of a service is running and, when it
// has readiness, healthy; for a service that runs to completion, whether it
// has completed.
func (e *Engine) Ready(ctx context.Context, sess engine.Session, svc engine.ServiceRef) (_ bool, err error) {
	c, p, ms, err := e.open(ctx, sess, svc)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	st := serviceStatus(p, svc.Service, ms)
	return st.State == engine.StateReady || st.State == engine.StateComplete, nil
}
