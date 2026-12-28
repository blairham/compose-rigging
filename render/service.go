// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package render

import (
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/blairham/stack-spec/stack"
)

// hostPath joins a stack path, relative and slash-separated, to the root.
func hostPath(root, rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }

// environment renders a service's plain environment and its pass-through
// secrets: KEY: null, which compose fills from its own environment.
func (r *renderer) environment(name string, svc stack.Service) map[string]*string {
	out := map[string]*string{}
	for k, v := range svc.Environment {
		out[k] = &v
	}
	for _, k := range slices.Sorted(maps.Keys(svc.Secrets)) {
		ref := svc.Secrets[k]
		if ref.File != "" {
			continue
		}
		if r.secretValue(name, k, ref, k) {
			out[k] = nil
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// source is the variable a secret reference's value comes from.
func (r *renderer) source(ref stack.SecretRef) string {
	if s, ok := r.sb.Secrets[ref.Ref]; ok && s.Env != "" {
		if ref.Key != "" {
			return s.Env + "_" + envName(ref.Key)
		}
		return s.Env
	}
	return SecretVariable(ref.Ref, ref.Key)
}

// secretValue puts a secret's value in the compose process's environment as
// variable, reporting whether it could.
func (r *renderer) secretValue(service, name string, ref stack.SecretRef, variable string) bool {
	src := r.source(ref)
	p := "services." + service + ".secrets." + name
	if reservedVariable(variable) {
		r.errorf(p, "%s is a variable the compose CLI reads itself: a secret cannot set it", variable)
		return false
	}
	var value string
	ok := false
	if r.in.Secrets != nil {
		value, ok = r.in.Secrets(src)
	}
	if !ok {
		r.errs = append(r.errs, &SecretError{Service: service, Name: name, Ref: ref.Ref, Variable: src})
		return false
	}
	if prev, taken := r.envSrc[variable]; taken && prev != src {
		r.errs = append(r.errs, &SecretConflictError{Variable: variable, Sources: [2]string{prev, src}})
		return false
	}
	r.env[variable], r.envSrc[variable] = value, src
	if r.f.Meta.SecretEnv == nil {
		r.f.Meta.SecretEnv = map[string]string{}
	}
	r.f.Meta.SecretEnv[variable] = src
	return true
}

// mounts renders a service's volumes, files and secret files, and returns
// the container paths they take, each with the stack path that took it.
func (r *renderer) mounts(name string, svc stack.Service, blk ServiceBlock, main *cService) map[string]string {
	p := "services." + name
	targets := map[string]string{}
	var gid string
	if g := blk.FSGroup; g != nil {
		if *g < 0 {
			r.errorf(p+".compose.fsGroup", "must be a group ID, 0 or more")
		}
		gid = strconv.Itoa(*g)
		main.GroupAdd = []string{gid}
	}
	for i, v := range svc.Volumes {
		vp := fmt.Sprintf("%s.volumes[%d]", p, i)
		r.claim(targets, v.Target, vp)
		if m, ok := r.volume(vp, v); ok {
			main.Volumes = append(main.Volumes, m)
		}
	}
	if gid != "" && slices.ContainsFunc(svc.Volumes, func(v stack.Volume) bool { return v.Type != stack.VolumeTemp }) {
		r.warnf(p+".compose.fsGroup", "does not change who owns the service's volumes: on Docker the service's "+
			"processes join the group, and its secret and file mounts are given to it")
	}
	main.Configs = r.files(name, p+".compose.files", blk.Files, gid, targets)
	for _, k := range slices.Sorted(maps.Keys(svc.Secrets)) {
		ref := svc.Secrets[k]
		if ref.File == "" {
			continue
		}
		r.claim(targets, ref.File, p+".secrets."+k)
		src := r.source(ref)
		if !r.secretValue(name, k, ref, src) {
			continue
		}
		if r.f.Secrets == nil {
			r.f.Secrets = map[string]cSecret{}
		}
		r.f.Secrets[src] = cSecret{Environment: src}
		main.Secrets = append(main.Secrets, cFileRef{Source: src, Target: ref.File, Mode: ref.Mode, GID: gid})
	}
	return targets
}

// claim records that the stack path p mounts something at target.
func (r *renderer) claim(targets map[string]string, target, p string) {
	if target == "" || !path.IsAbs(target) {
		r.errorf(p, "must mount at an absolute path inside the container")
		return
	}
	t := path.Clean(target)
	if prev, ok := targets[t]; ok {
		r.errorf(p, "%s is already mounted by %s", t, prev)
		return
	}
	targets[t] = p
}

// volume renders one volume.
func (r *renderer) volume(p string, v stack.Volume) (cMount, bool) {
	m := cMount{Target: v.Target, ReadOnly: v.ReadOnly}
	switch v.Type {
	case stack.VolumeNamed:
		m.Type, m.Source = "volume", v.Source
		if v.Source != "" {
			if r.f.Volumes == nil {
				r.f.Volumes = map[string]cLabeled{}
			}
			r.f.Volumes[v.Source] = cLabeled{Labels: r.labels("", "")}
		}
	case stack.VolumeBind:
		if r.in.Root == "" {
			r.errs = append(r.errs, &RootError{Path: p + ".source"})
			return m, false
		}
		m.Type, m.Source = "bind", hostPath(r.in.Root, v.Source)
	case stack.VolumeTemp:
		m.Type = "tmpfs"
		if v.Size != "" {
			m.Tmpfs = &cTmpfs{Size: r.memory(p+".tmpfs.size", v.Size)}
		}
	default:
		r.errorf(p+".type", "unknown volume type %q", v.Type)
		return m, false
	}
	return m, true
}

// files renders files written into one container as compose configs, named
// after the compose service that first writes them.
func (r *renderer) files(owner, p string, files []File, gid string, targets map[string]string) []cFileRef {
	out := make([]cFileRef, 0, len(files))
	for i, f := range files {
		fp := fmt.Sprintf("%s[%d]", p, i)
		r.claim(targets, f.Path, fp+".path")
		if f.Mode != nil && (*f.Mode < 0 || *f.Mode > 0o777) {
			r.errorf(fp+".mode", "must be permission bits between 0 and 0777")
		}
		id := fmt.Sprintf("%s-file-%d", owner, i)
		if r.f.Configs == nil {
			r.f.Configs = map[string]cConfig{}
		}
		r.f.Configs[id] = cConfig{Content: f.Content}
		out = append(out, cFileRef{Source: id, Target: f.Path, Mode: f.Mode, GID: gid})
	}
	return out
}

// scratchWarnings warns that a container of a service gets its own copy of
// the service's scratch volumes: compose shares only named and bind ones.
func (r *renderer) scratchWarnings(p string, svc stack.Service) {
	for i, v := range svc.Volumes {
		if v.Type == stack.VolumeTemp || (v.Type == stack.VolumeNamed && v.Source == "") {
			r.warnf(p, "volumes[%d] (%s) is scratch storage, which compose cannot share between containers: "+
				"this one mounts its own", i, v.Target)
		}
	}
}

// container checks an init step or sidecar, reporting whether it can be
// rendered as compose service cname.
func (r *renderer) container(p string, c Container, seen map[string]bool, cname string) bool {
	ok := true
	if !isDNSLabel(c.Name) {
		r.errorf(p+".name", "%q is not a valid name: lowercase letters, digits and '-', at most 63", c.Name)
		ok = false
	} else if seen[c.Name] {
		r.errorf(p+".name", "%q is used twice", c.Name)
		ok = false
	}
	seen[c.Name] = true
	if _, clash := r.in.Stack.Services[cname]; ok && clash {
		r.errorf(p+".name", "it runs as compose service %q, which is also a service of the stack", cname)
		ok = false
	}
	for _, k := range slices.Sorted(maps.Keys(c.Environment)) {
		if !isEnvName(k) {
			r.errorf(p+".environment."+k, "%q is not a valid environment variable name", k)
			ok = false
		}
	}
	return ok
}

// extra renders an init step or sidecar of a service: the service's image,
// environment and mounts unless it says otherwise.
func (r *renderer) extra(
	name, role, cname, p string,
	c Container,
	main *cService,
	targets map[string]string,
) *cService {
	x := &cService{Labels: r.labels(name, role), Image: c.Image}
	if c.Image == "" {
		x.Image, x.Build = main.Image, main.Build
	}
	x.Entrypoint, x.Command = c.Entrypoint, c.Command.Argv()
	env := map[string]*string{}
	if !c.OwnEnvironment {
		env = maps.Clone(main.Environment)
	}
	for k, v := range c.Environment {
		if env == nil {
			env = map[string]*string{}
		}
		env[k] = &v
	}
	if len(env) > 0 {
		x.Environment = env
	}
	x.Volumes, x.Secrets, x.GroupAdd = main.Volumes, main.Secrets, main.GroupAdd
	gid := ""
	if len(main.GroupAdd) > 0 {
		gid = main.GroupAdd[0]
	}
	x.Configs = append(slices.Clone(main.Configs), r.files(cname, p+".files", c.Files, gid, maps.Clone(targets))...)
	return x
}

// inits renders a service's init steps as one-shot services, each waiting
// for the one before to complete, and returns their names in order.
func (r *renderer) inits(
	name string,
	svc stack.Service,
	blk ServiceBlock,
	main *cService,
	targets map[string]string,
) []string {
	var out []string
	seen := map[string]bool{}
	for i, c := range blk.Init {
		p := fmt.Sprintf("services.%s.compose.init[%d]", name, i)
		cname := name + "-init-" + c.Name
		if !r.container(p, c, seen, cname) {
			continue
		}
		if len(c.Ports) > 0 {
			r.errorf(p+".ports", "an init step runs to completion first: it has no ports")
		}
		x := r.extra(name, RoleInit, cname, p, c, main, targets)
		x.Restart = restartNever
		if len(out) == 0 {
			x.DependsOn = maps.Clone(main.DependsOn)
		} else {
			x.DependsOn = setDep(nil, out[len(out)-1], condCompleted)
		}
		r.scratchWarnings(p, svc)
		r.f.Services[cname] = x
		out = append(out, cname)
	}
	return out
}

// sidecars renders a service's sidecars as services of their own that share
// its mounts, and returns their names.
func (r *renderer) sidecars(
	name string, svc stack.Service, blk ServiceBlock, main *cService, inits []string, targets map[string]string,
) []string {
	var out []string
	seen := map[string]bool{}
	replicas := 1
	if svc.Replicas != nil {
		replicas = *svc.Replicas
	}
	for i, c := range blk.Sidecars {
		p := fmt.Sprintf("services.%s.compose.sidecars[%d]", name, i)
		cname := name + "-sidecar-" + c.Name
		if !r.container(p, c, seen, cname) {
			continue
		}
		x := r.extra(name, RoleSidecar, cname, p, c, main, targets)
		x.Restart = main.Restart
		x.Ports = r.ports(cname, p+".ports", c.Ports, replicas)
		for j, port := range c.Ports {
			if port.Protocol != "" && port.Protocol != stack.TCP && port.Protocol != stack.UDP {
				r.errorf(fmt.Sprintf("%s.ports[%d].protocol", p, j), "unknown protocol %q", port.Protocol)
			}
		}
		if svc.Replicas != nil {
			x.Deploy = &cDeploy{Replicas: svc.Replicas}
		}
		if len(inits) > 0 {
			x.DependsOn = setDep(nil, inits[len(inits)-1], condCompleted)
		}
		r.warnf(p, "a compose sidecar is a container of its own: it does not share the service's network, "+
			"so it reaches the service as %q, not localhost", name)
		if replicas > 1 {
			r.warnf(p, "runs %d replicas, as many as the service, but compose does not pair each with one "+
				"of the service's replicas", replicas)
		}
		r.scratchWarnings(p, svc)
		r.f.Services[cname] = x
		out = append(out, cname)
	}
	return out
}
