// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package render

import (
	"fmt"
	"strings"
)

// Error is every reason [Render] refused a stack, in a fixed order: the
// stack-level compose block first, then each service by name. Each problem
// is one of this package's error types or a [*stack.ValidationError] from
// decoding a compose block.
type Error struct {
	Problems []error
}

func (e *Error) Error() string {
	lines := make([]string, 0, len(e.Problems)+1)
	lines = append(lines, "render: the stack cannot be rendered to a compose file:")
	for _, p := range e.Problems {
		lines = append(lines, "  "+p.Error())
	}
	return strings.Join(lines, "\n")
}

// Unwrap returns the problems, for errors.As.
func (e *Error) Unwrap() []error { return e.Problems }

// ImageError is a service with neither an image nor a build.
type ImageError struct {
	Service string
}

func (e *ImageError) Error() string {
	return fmt.Sprintf("service %q needs an image or a build", e.Service)
}

// HostPortError is a service that pins a host port and runs more than one
// replica: the replicas cannot all bind the same host port.
type HostPortError struct {
	// Service is the compose service: a stack service or one of its sidecars.
	Service  string
	Host     int
	Replicas int
}

func (e *HostPortError) Error() string {
	return fmt.Sprintf("service %q pins host port %d and runs %d replicas: replicas cannot share a host port",
		e.Service, e.Host, e.Replicas)
}

// SidecarReplicasError is a service with sidecars asked to run more than
// one replica. A sidecar joins one container's network namespace, so
// compose cannot give each replica its own sidecars.
type SidecarReplicasError struct {
	Service  string
	Replicas int
}

func (e *SidecarReplicasError) Error() string {
	return fmt.Sprintf("service %q has sidecars and asks for %d replicas: a compose sidecar joins one "+
		"container's network, so a service with sidecars runs one replica", e.Service, e.Replicas)
}

// SecretError is a secret whose value the render's environment does not
// hold. Rendering refuses it rather than start a container without its
// credentials.
type SecretError struct {
	Service string
	// Name is the environment variable or file the service gets the secret as.
	Name string
	Ref  string
	// Variable is the environment variable the value is read from.
	Variable string
}

func (e *SecretError) Error() string {
	return fmt.Sprintf("secret %q of service %q (ref %q) has no value: %s is not set",
		e.Name, e.Service, e.Ref, e.Variable)
}

// SecretConflictError is one variable of the compose process's environment
// that two secrets need to hold different values in. A pass-through secret
// takes its value from the variable of its own name, so two services that
// read different secrets into the same name cannot both be satisfied.
type SecretConflictError struct {
	Variable string
	// Sources are the two variables the values come from.
	Sources [2]string
}

func (e *SecretConflictError) Error() string {
	return fmt.Sprintf("the compose process's %s would need the values of both %s and %s: "+
		"pass-through secrets of one name must come from one source", e.Variable, e.Sources[0], e.Sources[1])
}

// RootError is a stack that refers to files on the host, through a build or
// a bind volume, rendered without a project directory to find them in.
type RootError struct {
	Path string
}

func (e *RootError) Error() string {
	return fmt.Sprintf("%s refers to the project directory, and none was given", e.Path)
}

// ProblemError is any other problem, at a path in the stack.
type ProblemError struct {
	Path    string
	Message string
}

func (e *ProblemError) Error() string { return e.Path + ": " + e.Message }
