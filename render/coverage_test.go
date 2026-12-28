// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package render_test

import (
	"reflect"
	"testing"

	"github.com/blairham/stack-spec/stack"
)

// disposition is what Render does with one field of the stack model.
type disposition string

const (
	mapped  disposition = "mapped"  // rendered exactly
	warned  disposition = "warned"  // rendered as the closest thing, with a warning
	refused disposition = "refused" // an error when compose cannot do it
	checked disposition = "checked" // read by the engine's check, not rendered
)

// modelFields is every field of stack-spec's model and what Render does
// with it. TestEveryModelFieldIsHandled walks the model's types, so a field
// stack-spec adds fails the test until it is listed here and handled.
var modelFields = map[string]disposition{
	"Stack.Services": mapped,
	"Stack.Blocks":   mapped,  // compose claimed and decoded; any other kind is the engine check's
	"Stack.Version":  checked, // stack.Validate
	"Stack.Name":     mapped,  // the stack label

	"Service.Readiness":   warned, // HTTP and TCP need a probe tool in the image
	"Service.Build":       refused,
	"Service.Environment": mapped,
	"Service.Secrets":     refused, // a missing value is an error
	"Service.DependsOn":   warned,  // "started" on a dependency with readiness waits for healthy
	"Service.Resources":   warned,  // requests are reservations
	"Service.Replicas":    refused, // with a pinned host port
	"Service.Blocks":      mapped,
	"Service.Image":       refused, // neither image nor build
	"Service.Entrypoint":  warned,  // an empty list
	"Service.Command":     warned,  // an empty list
	"Service.Ports":       refused, // a pinned host port with replicas
	"Service.Volumes":     warned,  // scratch volumes are not shared with init steps and sidecars
	"Service.FSGroup":     refused, // compose cannot give volumes to a group
	"Service.Files":       mapped,  // compose configs
	"Service.Init":        warned,  // scratch volumes are their own
	"Service.Sidecars":    refused, // with more than one replica, or a port the service takes

	"Command.Shell": mapped,
	"Command.Args":  warned, // an empty list

	"File.Mode":    mapped,
	"File.Path":    mapped,
	"File.Content": mapped,
	"File.Source":  refused, // unread: stack.Load reads it into Content

	"Container.Environment":    mapped,
	"Container.Readiness":      warned, // as the service's
	"Container.Resources":      warned, // as the service's
	"Container.Entrypoint":     warned,
	"Container.Command":        warned,
	"Container.Name":           refused, // a compose service name the stack uses
	"Container.Image":          mapped,
	"Container.Ports":          refused, // a port the service takes
	"Container.Files":          mapped,
	"Container.OwnEnvironment": mapped,

	"Build.Args":       mapped,
	"Build.Context":    refused, // needs the project directory
	"Build.Dockerfile": mapped,
	"Build.Target":     mapped,

	"Port.Name":      mapped, // in the file's metadata, for endpoints
	"Port.Protocol":  mapped,
	"Port.Container": mapped,
	"Port.Host":      mapped,

	"SecretRef.Ref":  mapped,
	"SecretRef.Key":  mapped,
	"SecretRef.File": mapped,
	"SecretRef.Mode": mapped,

	"Volume.Type":     mapped,
	"Volume.Source":   refused, // a bind needs the project directory
	"Volume.Target":   mapped,
	"Volume.Size":     mapped,
	"Volume.ReadOnly": mapped,

	"Dependency.Condition": warned,

	"Readiness.HTTP":        warned,
	"Readiness.TCP":         warned,
	"Readiness.Exec":        mapped,
	"Readiness.Interval":    mapped,
	"Readiness.Timeout":     mapped,
	"Readiness.Retries":     mapped,
	"Readiness.StartPeriod": mapped,

	"HTTPProbe.Port": mapped,
	"HTTPProbe.Path": mapped,
	"TCPProbe.Port":  mapped,

	"Resources.CPURequest":    warned,
	"Resources.CPULimit":      mapped,
	"Resources.MemoryRequest": warned,
	"Resources.MemoryLimit":   mapped,
}

func TestEveryModelFieldIsHandled(t *testing.T) {
	seen := map[string]bool{}
	var walk func(reflect.Type)
	visited := map[reflect.Type]bool{}
	walk = func(rt reflect.Type) {
		for rt.Kind() == reflect.Pointer || rt.Kind() == reflect.Slice || rt.Kind() == reflect.Map {
			rt = rt.Elem()
		}
		if rt.Kind() != reflect.Struct || rt.PkgPath() != reflect.TypeFor[stack.Stack]().PkgPath() || visited[rt] {
			return
		}
		visited[rt] = true
		for f := range rt.Fields() {
			if !f.IsExported() {
				continue
			}
			key := rt.Name() + "." + f.Name
			seen[key] = true
			if _, ok := modelFields[key]; !ok {
				t.Errorf("stack-spec's model has %s, which Render does not handle: map it, refuse it or warn about it", key)
			}
			walk(f.Type)
		}
	}
	walk(reflect.TypeFor[stack.Stack]())
	if len(seen) < 40 {
		t.Fatalf("the walk saw only %d fields: it is not reaching the model", len(seen))
	}
	for key := range modelFields {
		if !seen[key] {
			t.Errorf("%s is listed but is not a field of the model any more", key)
		}
	}
}
