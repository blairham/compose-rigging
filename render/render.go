// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package render

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/blairham/stack-spec/engine"
	"github.com/blairham/stack-spec/stack"
)

// Input is everything [Render] reads. It reads nothing else: not the
// process environment, the working directory or any file.
type Input struct {
	// Stack is the stack to render. It must already pass stack.Validate.
	Stack *stack.Stack
	// Secrets looks up the value of an environment variable, the
	// environment secrets come from. Nil holds no variables, so any secret
	// is an error.
	Secrets func(name string) (string, bool)
	// Ref is the environment the file is for: it names the project and
	// labels everything.
	Ref engine.Ref
	// Cluster is the session's cluster ID, for the [LabelCluster] label.
	Cluster string
	// Root is the project directory, an absolute host path that builds and
	// bind volumes are relative to. Empty refuses a stack that needs one.
	Root string
	// HostIP is the host address published ports bind to. Empty means
	// every address.
	HostIP string
}

// Output is a rendered stack.
type Output struct {
	// Meta is what the file records in its x-compose-rigging extension.
	Meta *Meta
	// Env holds the variables the compose process needs in its environment:
	// the values of the stack's secrets, keyed by variable. They are never
	// in File.
	Env map[string]string
	// Project is the compose project name.
	Project string
	// File is the compose file.
	File []byte
	// Warnings are what compose cannot express exactly, in a fixed order.
	Warnings []Warning
}

// Warning is something of the stack that compose cannot express exactly,
// and what the file does instead.
type Warning struct {
	// Path is where in the stack, as stack-spec writes paths:
	// "services.web.resources.cpuRequest".
	Path    string
	Message string
}

func (w Warning) String() string { return w.Path + ": " + w.Message }

// The restart policies the file uses.
const (
	restartAlways = "unless-stopped"
	restartNever  = "no"
)

// The depends_on conditions compose offers.
const (
	condStarted   = "service_started"
	condHealthy   = "service_healthy"
	condCompleted = "service_completed_successfully"
)

// Render renders a stack as a compose file. It is a pure function of in:
// everything it cannot do is an error (an [*Error] listing every problem),
// and everything compose cannot express exactly is a [Warning].
func Render(in Input) (*Output, error) {
	if in.Stack == nil {
		return nil, errors.New("render: no stack")
	}
	project, err := ProjectName(in.Ref)
	if err != nil {
		return nil, err
	}
	r := &renderer{
		in:      in,
		project: project,
		env:     map[string]string{},
		envSrc:  map[string]string{},
		blocks:  map[string]ServiceBlock{},
	}
	r.f = &composeFile{
		Name:     project,
		Services: map[string]*cService{},
		Networks: map[string]cLabeled{"default": {Labels: r.labels("", "")}},
		Meta: &Meta{
			Version: metaVersion, Env: in.Ref.Name, Owner: in.Ref.Owner, Stack: in.Stack.Name,
			Cluster: in.Cluster, Services: map[string]MetaService{},
		},
	}
	r.decodeBlocks()
	r.jobs = jobs(in.Stack)
	for _, name := range slices.Sorted(maps.Keys(in.Stack.Services)) {
		r.service(name, in.Stack.Services[name])
	}
	if len(r.errs) > 0 {
		return nil, &Error{Problems: r.errs}
	}
	if len(r.f.Meta.SecretEnv) == 0 {
		r.f.Meta.SecretEnv = nil
	}
	file, err := marshal(r.f)
	if err != nil {
		return nil, fmt.Errorf("render: writing the compose file: %w", err)
	}
	return &Output{File: file, Env: r.env, Warnings: r.warns, Meta: r.f.Meta, Project: project}, nil
}

type renderer struct {
	f       *composeFile
	env     map[string]string
	envSrc  map[string]string
	blocks  map[string]ServiceBlock
	jobs    map[string]bool
	sb      StackBlock
	project string
	in      Input
	errs    []error
	warns   []Warning
}

func (r *renderer) errorf(path, format string, args ...any) {
	r.errs = append(r.errs, &ProblemError{Path: path, Message: fmt.Sprintf(format, args...)})
}

func (r *renderer) warnf(path, format string, args ...any) {
	r.warns = append(r.warns, Warning{Path: path, Message: fmt.Sprintf(format, args...)})
}

// labels are the ownership labels, plus the service and role when given.
func (r *renderer) labels(service, role string) map[string]string {
	l := map[string]string{
		LabelEnv:     r.in.Ref.Name,
		LabelOwner:   r.in.Ref.Owner,
		LabelStack:   r.in.Stack.Name,
		LabelCluster: r.in.Cluster,
	}
	if service != "" {
		l[LabelService], l[LabelRole] = service, role
	}
	return l
}

// jobs are the services another waits on to complete: they run once.
func jobs(s *stack.Stack) map[string]bool {
	out := map[string]bool{}
	for _, svc := range s.Services {
		for dep, d := range svc.DependsOn {
			if d.Condition == stack.Completed {
				out[dep] = true
			}
		}
	}
	return out
}

// decodeBlocks decodes and checks the compose blocks.
func (r *renderer) decodeBlocks() {
	if b, ok := r.in.Stack.Blocks[stack.Compose]; ok {
		if err := b.Decode(&r.sb); err != nil {
			r.errs = append(r.errs, err)
		}
		for _, ref := range slices.Sorted(maps.Keys(r.sb.Secrets)) {
			if v := r.sb.Secrets[ref].Env; !isEnvName(v) {
				r.errorf("compose.secrets."+ref+".env", "%q is not an environment variable name", v)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(r.in.Stack.Services)) {
		b, ok := r.in.Stack.Services[name].Blocks[stack.Compose]
		if !ok {
			continue
		}
		var sb ServiceBlock
		if err := b.Decode(&sb); err != nil {
			r.errs = append(r.errs, err)
			continue
		}
		r.blocks[name] = sb
	}
}

// service renders one stack service and its init steps and sidecars.
func (r *renderer) service(name string, svc stack.Service) {
	p := "services." + name
	blk := r.blocks[name]
	main := &cService{Labels: r.labels(name, RoleMain), Restart: restartAlways}
	if r.jobs[name] {
		main.Restart = restartNever
	}
	if !r.image(name, svc, main) {
		return
	}
	main.Entrypoint = r.argv(p+".entrypoint", svc.Entrypoint)
	main.Command = r.argv(p+".command", svc.Command)
	main.Environment = r.environment(name, svc)
	ex := r.extrasOf(name, svc, blk)
	targets := r.mounts(name, svc, ex, main)
	replicas := 1
	if svc.Replicas != nil {
		replicas = *svc.Replicas
	}
	main.Ports = r.ports(name, p+".ports", svc.Ports, replicas)
	if rd := svc.Readiness; rd != nil {
		main.Healthcheck = healthcheck(rd, svc.Ports)
		r.probeWarning(p, rd)
	}
	main.Deploy = r.deploy(p, svc)
	main.DependsOn = r.dependsOn(p, svc)
	meta := MetaService{Replicas: replicas, Readiness: svc.Readiness != nil, Job: r.jobs[name]}
	for _, port := range svc.Ports {
		meta.Ports = append(meta.Ports, metaPort(port))
	}
	seen := map[string]bool{}
	meta.Init = r.inits(name, svc, ex, main, targets, seen)
	if n := len(meta.Init); n > 0 {
		main.DependsOn = setDep(main.DependsOn, meta.Init[n-1], condCompleted)
	}
	meta.Sidecars = r.sidecars(name, svc, ex, main, targets, seen)
	r.f.Services[name] = main
	r.f.Meta.Services[name] = meta
}

func metaPort(p stack.Port) MetaPort {
	proto := string(p.Protocol)
	if proto == "" {
		proto = string(stack.TCP)
	}
	return MetaPort{Name: p.Name, Protocol: proto, Container: p.Container, Host: p.Host}
}

func setDep(m map[string]cDep, name, cond string) map[string]cDep {
	if m == nil {
		m = map[string]cDep{}
	}
	m[name] = cDep{Condition: cond}
	return m
}

// image sets the image and build of a stack service, or reports that it
// has neither.
func (r *renderer) image(name string, svc stack.Service, out *cService) bool {
	if svc.Image == "" && svc.Build == nil {
		r.errs = append(r.errs, &ImageError{Service: name})
		return false
	}
	out.Image = svc.Image
	if svc.Build == nil {
		return true
	}
	p := "services." + name + ".build"
	if r.in.Root == "" {
		r.errs = append(r.errs, &RootError{Path: p + ".context"})
		return false
	}
	out.Build = &cBuild{
		Context:    hostPath(r.in.Root, svc.Build.Context),
		Dockerfile: svc.Build.Dockerfile,
		Target:     svc.Build.Target,
		Args:       svc.Build.Args,
		Labels:     r.labels("", ""),
	}
	if out.Image == "" {
		// Named, so the service's init steps and sidecars can run it.
		out.Image = r.project + "-" + name
	}
	return true
}

// argv renders an entrypoint or command: a shell string runs through
// /bin/sh -c. An empty list cannot clear the image's own in compose, so it
// keeps it.
func (r *renderer) argv(path string, c *stack.Command) []string {
	args := c.Argv()
	if args != nil && len(args) == 0 {
		r.warnf(path, "an empty list keeps the image's own: compose cannot clear it")
		return nil
	}
	return args
}

func (r *renderer) probeWarning(p string, rd *stack.Readiness) {
	switch {
	case rd.HTTP != nil:
		r.warnf(p+".readiness.http", "compose has no HTTP probe: the healthcheck runs inside the container through "+
			"/bin/sh with the first of wget, curl, nc and bash the image has, and fails naming them when it has none")
	case rd.TCP != nil:
		r.warnf(p+".readiness.tcp", "compose has no TCP probe: the healthcheck runs inside the container through "+
			"/bin/sh with nc, bash, wget or curl, and fails naming them when the image has none")
	default:
	}
}

// deploy renders replicas and resources.
func (r *renderer) deploy(p string, svc stack.Service) *cDeploy {
	if svc.Replicas == nil && svc.Resources == nil {
		return nil
	}
	d := &cDeploy{Replicas: svc.Replicas}
	res := svc.Resources
	if res == nil {
		return d
	}
	p += ".resources"
	limits, reserve := &cAmount{}, &cAmount{}
	limits.CPUs = r.cpu(p+".cpuLimit", res.CPULimit)
	limits.Memory = r.memory(p+".memoryLimit", res.MemoryLimit)
	reserve.CPUs = r.cpu(p+".cpuRequest", res.CPURequest)
	reserve.Memory = r.memory(p+".memoryRequest", res.MemoryRequest)
	if res.CPURequest != "" {
		r.warnf(p+".cpuRequest", "a single Docker host has no CPU request: it is rendered as "+
			"deploy.resources.reservations.cpus, which docker neither enforces nor places containers by")
	}
	if res.MemoryRequest != "" {
		r.warnf(p+".memoryRequest", "rendered as a memory reservation: a soft limit docker applies under "+
			"memory pressure, not a request it places containers by")
	}
	d.Resources = &cResources{}
	if *limits != (cAmount{}) {
		d.Resources.Limits = limits
	}
	if *reserve != (cAmount{}) {
		d.Resources.Reservations = reserve
	}
	return d
}

func (r *renderer) cpu(path, q string) string {
	if q == "" {
		return ""
	}
	out, err := cpus(q)
	if err != nil {
		r.errorf(path, "%q is not a quantity", q)
	}
	return out
}

func (r *renderer) memory(path, q string) int64 {
	if q == "" {
		return 0
	}
	out, err := bytesOf(q)
	if err != nil {
		r.errorf(path, "%q is not a quantity of bytes compose can hold", q)
	}
	return out
}

// dependsOn renders a service's dependencies.
func (r *renderer) dependsOn(p string, svc stack.Service) map[string]cDep {
	if len(svc.DependsOn) == 0 {
		return nil
	}
	out := map[string]cDep{}
	for _, dep := range slices.Sorted(maps.Keys(svc.DependsOn)) {
		target := r.in.Stack.Services[dep]
		switch svc.DependsOn[dep].Condition {
		case stack.Ready:
			out[dep] = cDep{Condition: condHealthy}
		case stack.Completed:
			out[dep] = cDep{Condition: condCompleted}
		default:
			if target.Readiness != nil {
				out[dep] = cDep{Condition: condHealthy}
				r.warnf(p+".dependsOn."+dep, "condition %q waits for %q to be healthy, not only started: "+
					"compose orders by a dependency's healthcheck when it has one", stack.Started, dep)
			} else {
				out[dep] = cDep{Condition: condStarted}
			}
		}
	}
	return out
}

// ports renders published ports as [host-ip:]published:target/protocol.
// A port with no host port is published on a port docker picks.
func (r *renderer) ports(service, p string, ports []stack.Port, replicas int) []string {
	out := make([]string, 0, len(ports))
	for i, port := range ports {
		proto := port.Protocol
		if proto == "" {
			proto = stack.TCP
		}
		if port.Host != 0 && replicas > 1 {
			r.errs = append(r.errs, &HostPortError{Service: service, Host: port.Host, Replicas: replicas})
		}
		if port.Container < 1 || port.Container > 65535 || port.Host < 0 || port.Host > 65535 {
			r.errorf(fmt.Sprintf("%s[%d]", p, i), "ports must be in 1-65535")
			continue
		}
		var spec string
		switch {
		case port.Host != 0 && r.in.HostIP != "":
			spec = fmt.Sprintf("%s:%d:%d", r.in.HostIP, port.Host, port.Container)
		case port.Host != 0:
			spec = fmt.Sprintf("%d:%d", port.Host, port.Container)
		case r.in.HostIP != "":
			spec = fmt.Sprintf("%s::%d", r.in.HostIP, port.Container)
		default:
			spec = fmt.Sprint(port.Container)
		}
		out = append(out, spec+"/"+string(proto))
	}
	return out
}

// reservedVariable reports whether the compose CLI reads name itself, so a
// secret must not set it.
func reservedVariable(name string) bool {
	return strings.HasPrefix(name, "DOCKER_") || strings.HasPrefix(name, "COMPOSE_")
}
