// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package render

import (
	"github.com/blairham/stack-spec/stack"
)

// extras is a service's files, init steps, sidecars and fsGroup, from the
// model or, deprecated, from its compose block, with the stack path of the
// list each came from for messages.
type extras struct {
	fsGroup      *int
	filesPath    string
	initPath     string
	sidecarsPath string
	fsGroupPath  string
	files        []stack.File
	init         []stack.Container
	sidecars     []stack.Container
	// fsGroupBlock is true when fsGroup came from the compose block, which
	// keeps its old behavior for its one deprecated release: the group is
	// added, and ownership of volumes is not changed.
	fsGroupBlock bool
}

// extrasOf reads a service's extras. A field set in both places is an
// error; one set only in the compose block is taken from there, with a
// deprecation warning naming where it moves.
func (r *renderer) extrasOf(name string, svc stack.Service, blk ServiceBlock) extras {
	p := "services." + name
	e := extras{
		files: svc.Files, init: svc.Init, sidecars: svc.Sidecars, fsGroup: svc.FSGroup,
		filesPath: p + ".files", initPath: p + ".init", sidecarsPath: p + ".sidecars", fsGroupPath: p + ".fsGroup",
	}
	deprecated := func(field string, inModel, inBlock bool) bool {
		bp := p + ".compose." + field
		switch {
		case inBlock && inModel:
			r.errorf(bp, "is set both here and as %s.%s: keep only %s.%s", p, field, p, field)
			return false
		case inBlock:
			r.warnf(bp, "is deprecated and will be removed in the next release: move it to %s.%s", p, field)
			return true
		}
		return false
	}
	if deprecated("files", len(svc.Files) > 0, len(blk.Files) > 0) {
		e.files, e.filesPath = blockFiles(blk.Files), p+".compose.files"
	}
	if deprecated(keyInit, len(svc.Init) > 0, len(blk.Init) > 0) {
		e.init, e.initPath = blockContainers(blk.Init), p+".compose.init"
	}
	if deprecated(keySidecars, len(svc.Sidecars) > 0, len(blk.Sidecars) > 0) {
		e.sidecars, e.sidecarsPath = blockContainers(blk.Sidecars), p+".compose.sidecars"
	}
	if deprecated("fsGroup", svc.FSGroup != nil, blk.FSGroup != nil) {
		e.fsGroup, e.fsGroupPath, e.fsGroupBlock = blk.FSGroup, p+".compose.fsGroup", true
	}
	return e
}

// The keys of a service's init steps and sidecars.
const (
	keyInit     = "init"
	keySidecars = "sidecars"
)

func blockFiles(fs []File) []stack.File {
	if fs == nil {
		return nil
	}
	out := make([]stack.File, 0, len(fs))
	for _, f := range fs {
		out = append(out, stack.File{Path: f.Path, Content: f.Content, Mode: f.Mode})
	}
	return out
}

func blockContainers(cs []Container) []stack.Container {
	out := make([]stack.Container, 0, len(cs))
	for _, c := range cs {
		sc := stack.Container{
			Name: c.Name, Image: c.Image, Environment: c.Environment, OwnEnvironment: c.OwnEnvironment,
			Ports: c.Ports, Files: blockFiles(c.Files),
		}
		if c.Entrypoint != nil {
			sc.Entrypoint = stack.ArgsCommand(c.Entrypoint...)
		}
		switch {
		case c.Command == nil:
		case c.Command.Shell != "":
			sc.Command = stack.ShellCommand(c.Command.Shell)
		default:
			sc.Command = stack.ArgsCommand(c.Command.Args...)
		}
		out = append(out, sc)
	}
	return out
}
