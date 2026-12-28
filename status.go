// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package composerigging

import (
	"fmt"
	"strings"

	"github.com/blairham/stack-spec/engine"

	"github.com/blairham/compose-rigging/internal/docker"
	"github.com/blairham/compose-rigging/render"
)

// The container states docker reports that the engine tells apart.
const (
	stateRunning    = "running"
	stateExited     = "exited"
	stateRestarting = "restarting"
	stateDead       = "dead"
	healthHealthy   = "healthy"
	healthUnhealthy = "unhealthy"
)

// status reports every stack service of a project.
func status(p *project) *engine.Status {
	st := &engine.Status{}
	for _, name := range p.names() {
		st.Services = append(st.Services, serviceStatus(p, name, p.meta.Services[name]))
	}
	return st
}

// serviceStatus reports one stack service: its init steps, then its own
// containers. A service counts as ready when every container of it is
// running and, when it has readiness, healthy.
func serviceStatus(p *project, name string, ms render.MetaService) engine.ServiceStatus {
	st := engine.ServiceStatus{Name: name}
	for _, ic := range p.of(name, render.RoleInit) {
		step := ic.Labels["com.docker.compose.service"]
		switch {
		case ic.State == stateExited && ic.ExitCode != 0:
			st.State, st.Message = engine.StateFailed, fmt.Sprintf("init step %s exited with status %d", step, ic.ExitCode)
			return st
		case ic.State != stateExited:
			st.State, st.Message = engine.StatePending, fmt.Sprintf("init step %s is %s", step, ic.State)
			return st
		}
	}
	mains := p.of(name, render.RoleMain)
	st.Replicas = len(mains)
	var failed, waiting []string
	running := 0
	for _, ct := range mains {
		if ms.Job {
			continue
		}
		if ct.State == stateRunning {
			running++
		}
		switch {
		case ct.State == stateRunning && (!ms.Readiness || ct.Health == healthHealthy):
			st.Ready++
		case ct.State == stateExited || ct.State == stateRestarting || ct.State == stateDead:
			failed = append(
				failed,
				fmt.Sprintf("container %s is %s after exiting with status %d", ct.Name, ct.State, ct.ExitCode),
			)
		case ct.Health == healthUnhealthy:
			waiting = append(waiting, fmt.Sprintf("container %s is unhealthy: %s", ct.Name, oneLine(ct.HealthLog)))
		default:
			waiting = append(waiting, fmt.Sprintf("container %s is %s", ct.Name, describeState(ct)))
		}
	}
	// A service with sidecars is ready once they run and, those with a
	// healthcheck, are healthy.
	sidecarsReady := true
	for _, ct := range p.of(name, render.RoleSidecar) {
		switch {
		case ct.State == stateExited || ct.State == stateRestarting || ct.State == stateDead:
			sidecarsReady = false
			failed = append(failed, fmt.Sprintf("sidecar %s is %s after exiting with status %d", ct.Name, ct.State, ct.ExitCode))
		case ct.State != stateRunning || (ct.Health != "" && ct.Health != healthHealthy):
			sidecarsReady = false
			waiting = append(waiting, fmt.Sprintf("sidecar %s is %s", ct.Name, describeState(ct)))
		}
	}
	if !sidecarsReady && st.Ready == st.Replicas && st.Ready > 0 {
		st.Ready--
	}
	switch {
	case ms.Job:
		jobStatus(&st, mains)
	case len(failed) > 0:
		st.State, st.Message = engine.StateFailed, strings.Join(failed, "; ")
	case st.Replicas == 0 && ms.Replicas > 0:
		st.State, st.Message = engine.StatePending, "no containers"
	case st.Ready == st.Replicas:
		st.State = engine.StateReady
	case running > 0:
		st.State, st.Message = engine.StateRunning, strings.Join(waiting, "; ")
	default:
		st.State, st.Message = engine.StatePending, strings.Join(waiting, "; ")
	}
	return st
}

// jobStatus reports a service that runs to completion.
func jobStatus(st *engine.ServiceStatus, cs []docker.Container) {
	done := 0
	for _, ct := range cs {
		switch {
		case ct.State == stateExited && ct.ExitCode == 0:
			done++
		case ct.State == stateExited || ct.State == stateDead:
			st.State, st.Message = engine.StateFailed, fmt.Sprintf("container %s exited with status %d", ct.Name, ct.ExitCode)
			return
		}
	}
	switch {
	case len(cs) > 0 && done == len(cs):
		st.State, st.Ready = engine.StateComplete, done
	case len(cs) == 0:
		st.State, st.Message = engine.StatePending, "no containers"
	default:
		st.State, st.Message = engine.StateRunning, "running to completion"
	}
}

func describeState(ct docker.Container) string {
	if ct.State == stateRunning && ct.Health != "" {
		return "running, " + ct.Health
	}
	return ct.State
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	if s == "" {
		s = "the healthcheck printed nothing"
	}
	return s
}

// settled reports whether a service has met its readiness condition with
// the replicas the stack asked for.
func settled(st engine.ServiceStatus, ms render.MetaService) bool {
	if ms.Job {
		return st.State == engine.StateComplete
	}
	return st.State == engine.StateReady && st.Replicas == ms.Replicas
}
