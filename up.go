// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package composerigging

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/blairham/stack-spec/engine"
	"github.com/blairham/stack-spec/stack"

	"github.com/blairham/compose-rigging/internal/docker"
	"github.com/blairham/compose-rigging/render"
)

// events sends progress to a sink, which may be nil.
type events struct{ sink engine.EventSink }

func (ev events) send(phase engine.Phase, service, format string, args ...any) {
	if ev.sink == nil {
		return
	}
	ev.sink.Event(engine.Event{Time: time.Now(), Phase: phase, Service: service, Message: fmt.Sprintf(format, args...)})
}

// lines is a writer that sends each line written to it as an event.
type lines struct {
	ev    events
	phase engine.Phase
	buf   []byte
}

func (l *lines) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			break
		}
		l.line(string(l.buf[:i]))
		l.buf = l.buf[i+1:]
	}
	if len(l.buf) > 64<<10 {
		l.flush()
	}
	return len(p), nil
}

func (l *lines) line(s string) {
	if s = strings.TrimSpace(s); s != "" {
		l.ev.send(l.phase, "", "%s", s)
	}
}

func (l *lines) flush() {
	l.line(string(l.buf))
	l.buf = nil
}

// Up brings s up as the environment ref and returns once every service is
// ready and every service another waits on to complete has completed. It
// builds the stack's images, runs docker compose up, and polls the
// containers until they settle or Options.Timeout passes.
func (e *Engine) Up(
	ctx context.Context,
	s *stack.Stack,
	sess engine.Session,
	ref engine.Ref,
	opts engine.UpOptions,
) (*engine.Environment, error) {
	ev := events{sink: opts.Events}
	ev.send(engine.PhaseCheck, "", "checking the stack")
	if err := e.Check(ctx, s, sess); err != nil {
		ev.send(engine.PhaseFailure, "", "%v", err)
		return nil, err
	}
	env, err := e.up(ctx, s, sess, ref, ev)
	if err != nil {
		ev.send(engine.PhaseFailure, "", "%v", err)
		return nil, err
	}
	ev.send(engine.PhaseDone, "", "environment %q is up", ref.Name)
	return env, nil
}

func (e *Engine) up(
	ctx context.Context,
	s *stack.Stack,
	sess engine.Session,
	ref engine.Ref,
	ev events,
) (_ *engine.Environment, err error) {
	c, err := e.connect(ctx, sess, ref)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	p, err := c.load(ctx)
	if err != nil {
		return nil, err
	}
	if p.meta != nil && p.meta.Stack != s.Name {
		return nil, &ProjectError{Project: c.project, Reason: fmt.Sprintf("runs stack %q, not %q", p.meta.Stack, s.Name)}
	}
	out, err := e.render(s, ref, sess.Cluster().ID, hostIP(c.host))
	if err != nil {
		return nil, err
	}
	for _, w := range out.Warnings {
		ev.send(engine.PhaseCheck, "", "%s", w)
	}
	if hasBuild(s) {
		ev.send(engine.PhaseBuild, "", "building images")
		if berr := e.streamed(ctx, c, out, ev, engine.PhaseBuild, "build"); berr != nil {
			return nil, berr
		}
	}
	ev.send(engine.PhaseApply, "", "starting compose project %q", c.project)
	if uerr := e.streamed(ctx, c, out, ev, engine.PhaseApply, "up", "--detach", "--remove-orphans"); uerr != nil {
		return nil, uerr
	}
	if werr := e.wait(ctx, c, out.Meta, ev); werr != nil {
		return nil, werr
	}
	eps, err := endpoints(ctx, c)
	if err != nil {
		return nil, err
	}
	return &engine.Environment{Ref: ref, Engine: Name, Cluster: sess.Cluster(), Endpoints: eps}, nil
}

// streamed runs a compose command on the rendered file, sending what it
// prints as events of phase.
func (e *Engine) streamed(
	ctx context.Context, c *conn, out *render.Output, ev events, phase engine.Phase, args ...string,
) error {
	l := &lines{ev: ev, phase: phase}
	err := c.compose(ctx, e, out.File, out.Env, docker.Streams{Stdout: l, Stderr: l}, args...)
	l.flush()
	return err
}

func hasBuild(s *stack.Stack) bool {
	for _, svc := range s.Services {
		if svc.Build != nil {
			return true
		}
	}
	return false
}

// ErrNotReady means Up's wait for readiness ran out of time.
var ErrNotReady = errors.New(Name + ": the environment did not become ready in time")

// wait polls the project until every service has settled, a service fails
// in a way it does not recover from, or the timeout passes.
func (e *Engine) wait(ctx context.Context, c *conn, meta *render.Meta, ev events) error {
	ctx, cancel := context.WithTimeout(ctx, e.opts.Timeout)
	defer cancel()
	done := map[string]bool{}
	pending := []string{"no containers yet"}
	for {
		p, err := c.load(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			return err
		case err == nil && p.meta != nil:
			p.meta = meta
			if pending, err = settle(p, done, ev); err != nil || len(pending) == 0 {
				return err
			}
		}
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("%w (%s): waiting for %s", ErrNotReady, e.opts.Timeout, strings.Join(pending, ", "))
			}
			return ctx.Err()
		case <-time.After(e.opts.Poll):
		}
	}
}

// settle looks once at every service, sending an event for each newly
// settled one. It returns what has not settled, or an error for a failure
// nothing will retry: an init step or a run-to-completion service that
// failed.
func settle(p *project, done map[string]bool, ev events) ([]string, error) {
	var pending []string
	for _, name := range slices.Sorted(maps.Keys(p.meta.Services)) {
		ms := p.meta.Services[name]
		st := serviceStatus(p, name, ms)
		if settled(st, ms) {
			if !done[name] {
				done[name] = true
				ev.send(engine.PhaseWait, name, "%s is %s", name, st.State)
			}
			continue
		}
		if st.State == engine.StateFailed && (ms.Job || strings.HasPrefix(st.Message, "init step")) {
			return nil, fmt.Errorf("%s: service %q: %s", Name, name, st.Message)
		}
		pending = append(pending, fmt.Sprintf("%s (%s: %s)", name, st.State, st.Message))
	}
	return pending, nil
}
