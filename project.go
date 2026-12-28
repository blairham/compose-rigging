// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package composerigging

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/blairham/stack-spec/engine"

	"github.com/blairham/compose-rigging/internal/docker"
	"github.com/blairham/compose-rigging/render"
)

// OwnerError is a compose project that belongs to another owner of the
// same environment name. The engine never changes it.
type OwnerError struct {
	Project string
	// Owner is the project's owner; Want is the ref's.
	Owner, Want string
}

func (e *OwnerError) Error() string {
	return fmt.Sprintf("%s: compose project %q belongs to owner %q, not %q", Name, e.Project, e.Owner, e.Want)
}

// ProjectError is a compose project the engine will not act on, because it
// did not make it for this environment.
type ProjectError struct {
	Project string
	Reason  string
}

func (e *ProjectError) Error() string {
	return fmt.Sprintf("%s: compose project %q %s", Name, e.Project, e.Reason)
}

// project is what exists of an environment.
type project struct {
	meta       *render.Meta
	file       []byte
	containers []docker.Container
	// exists is whether anything of the project exists: a container, a
	// network or a volume.
	exists bool
}

// load reads what exists of the environment and checks that this engine
// made it, for this ref, on this cluster. Without a container the project
// has no state: meta and file are nil.
func (c *conn) load(ctx context.Context) (*project, error) {
	cs, err := c.Containers(ctx, c.project)
	if err != nil {
		return nil, err
	}
	all := make([]map[string]string, 0, len(cs))
	for _, ct := range cs {
		all = append(all, ct.Labels)
	}
	for _, kind := range []string{"network", "volume"} {
		labels, lerr := c.ObjectLabels(ctx, kind, c.project)
		if lerr != nil {
			return nil, lerr
		}
		all = append(all, labels...)
	}
	for _, l := range all {
		if oerr := c.owned(l); oerr != nil {
			return nil, oerr
		}
	}
	p := &project{containers: cs, exists: len(all) > 0}
	for _, ct := range cs {
		state, ok := ct.Labels[render.LabelState]
		if !ok {
			continue
		}
		if p.file, err = render.FromState(state); err != nil {
			return nil, err
		}
		if p.meta, err = render.ReadMeta(p.file); err != nil {
			return nil, err
		}
		break
	}
	return p, nil
}

// owned checks one object's labels against the ref and the session.
func (c *conn) owned(l map[string]string) error {
	env, ok := l[render.LabelEnv]
	switch {
	case !ok:
		return &ProjectError{Project: c.project, Reason: "was not made by this engine"}
	case env != c.ref.Name:
		return &ProjectError{Project: c.project, Reason: fmt.Sprintf("belongs to environment %q", env)}
	case l[render.LabelOwner] != c.ref.Owner:
		return &OwnerError{Project: c.project, Owner: l[render.LabelOwner], Want: c.ref.Owner}
	case l[render.LabelCluster] != c.sess.Cluster().ID:
		return fmt.Errorf("%w: compose project %q was made on cluster %q", engine.ErrWrongCluster,
			c.project, l[render.LabelCluster])
	}
	return nil
}

// running returns the project when it has state, or [engine.ErrNotFound].
func (c *conn) running(ctx context.Context) (*project, error) {
	p, err := c.load(ctx)
	if err != nil {
		return nil, err
	}
	if p.meta == nil {
		return nil, fmt.Errorf("%w: environment %q", engine.ErrNotFound, c.ref.Name)
	}
	return p, nil
}

// service returns a stack service's metadata, or [engine.ErrNotFound].
func (p *project) service(name string) (render.MetaService, error) {
	ms, ok := p.meta.Services[name]
	if !ok {
		return ms, fmt.Errorf("%w: service %q", engine.ErrNotFound, name)
	}
	return ms, nil
}

// of returns the containers of a stack service in one role, by replica.
func (p *project) of(service, role string) []docker.Container {
	var out []docker.Container
	for _, ct := range p.containers {
		if ct.Labels[render.LabelService] == service && ct.Labels[render.LabelRole] == role {
			out = append(out, ct)
		}
	}
	slices.SortFunc(out, func(a, b docker.Container) int { return a.Number - b.Number })
	return out
}

// names returns the stack's service names, sorted.
func (p *project) names() []string { return slices.Sorted(maps.Keys(p.meta.Services)) }

// secretEnv returns the variables the compose process needs for the
// project's secrets. With required, a missing one is an error.
func (e *Engine) secretEnv(meta *render.Meta, required bool) (map[string]string, error) {
	out := map[string]string{}
	for _, v := range slices.Sorted(maps.Keys(meta.SecretEnv)) {
		src := meta.SecretEnv[v]
		var value string
		ok := false
		if e.opts.Secrets != nil {
			value, ok = e.opts.Secrets(src)
		}
		if !ok {
			if required {
				return nil, fmt.Errorf("%s: secret variable %s is not set", Name, src)
			}
			continue
		}
		out[v] = value
	}
	return out, nil
}

// compose runs docker compose on the project. A non-nil file is the file
// as rendered: it is given its state and passed with -f.
func (c *conn) compose(
	ctx context.Context,
	e *Engine,
	file []byte,
	env map[string]string,
	s docker.Streams,
	args ...string,
) error {
	global := []string{"compose", "--project-name", c.project, "--ansi", "never", "--env-file", "/dev/null"}
	if file != nil {
		withState, err := render.WithState(file)
		if err != nil {
			return err
		}
		path, err := c.WriteFile("compose.yaml", withState)
		if err != nil {
			return err
		}
		dir := e.opts.ProjectDir
		if dir == "" {
			dir = c.Dir()
		}
		global = append(global, "--file", path, "--project-directory", dir)
	}
	return c.Run(ctx, env, s, append(global, args...)...)
}
