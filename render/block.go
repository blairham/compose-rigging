// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package render

import (
	"errors"

	"github.com/blairham/stack-spec/stack"
	"go.yaml.in/yaml/v3"
)

// StackBlock is the stack-level compose block:
//
//	compose:
//	  secrets:
//	    db: { env: DATABASE_PASSWORD }
type StackBlock struct {
	// Secrets names, by secret reference, the variable of the render's
	// environment its value comes from. A reference with no entry reads
	// [SecretVariable]'s default.
	Secrets map[string]SecretSource `yaml:"secrets"`
}

// SecretSource is where one secret reference's value comes from.
type SecretSource struct {
	// Env is the environment variable that holds the value.
	Env string `yaml:"env"`
}

// ServiceBlock is a service's compose block: what the neutral model has no
// field for and compose can still honor.
//
//	compose:
//	  fsGroup: 1000
//	  files:
//	    - { path: /etc/web/app.conf, content: "listen 8080\n" }
//	  init:
//	    - { name: migrate, command: "migrate up && seed" }
//	  sidecars:
//	    - { name: proxy, image: example.dev/proxy:1, ports: [{ container: 9090 }] }
type ServiceBlock struct {
	// FSGroup is a group every process of the service joins and that owns
	// its secret and file mounts. Nil means none.
	FSGroup *int `yaml:"fsGroup"`
	// Files are written into the service and its init steps and sidecars.
	Files []File `yaml:"files"`
	// Init are steps run to completion, in order, before the service starts.
	Init []Container `yaml:"init"`
	// Sidecars run beside the service and share its mounts.
	Sidecars []Container `yaml:"sidecars"`
}

// File is a file written into a container.
type File struct {
	// Mode is the file's permission bits. Nil means compose's default, 0444.
	Mode *int `yaml:"mode"`
	// Path is where the file appears, an absolute path.
	Path string `yaml:"path"`
	// Content is the file's content.
	Content string `yaml:"content"`
}

// Container is an init step or a sidecar of a service. Each runs as a
// compose service of its own.
type Container struct {
	// Environment holds values set over the service's environment.
	Environment map[string]string `yaml:"environment"`
	// Command replaces the image's command: a string runs through
	// /bin/sh -c, a list runs as is.
	Command *Command `yaml:"command"`
	// Name names it among the service's init steps or sidecars.
	Name string `yaml:"name"`
	// Image is the image it runs. Empty means the service's image, built
	// the same way when the service has a build.
	Image string `yaml:"image"`
	// Entrypoint replaces the image's entrypoint when set.
	Entrypoint []string `yaml:"entrypoint"`
	// Ports are a sidecar's own ports. An init step has none.
	Ports []stack.Port `yaml:"ports"`
	// Files are written into this container only, beside the service's.
	Files []File `yaml:"files"`
	// OwnEnvironment gives the container only its own Environment, not the
	// service's environment and secrets.
	OwnEnvironment bool `yaml:"ownEnvironment"`
}

// Command is a command written as a shell string or as an argument list.
type Command struct {
	// Shell is a command line for /bin/sh -c. Empty when Args is set.
	Shell string
	// Args is an argument list run without a shell.
	Args []string
}

// ShellCommand is the argument list that runs line through a shell.
func ShellCommand(line string) []string { return []string{"/bin/sh", "-c", line} }

// Argv returns the argument list the container runs: a shell string goes
// through /bin/sh -c, so "a && b" is the shell's operator and never an
// argument.
func (c *Command) Argv() []string {
	if c == nil {
		return nil
	}
	if c.Shell != "" {
		return ShellCommand(c.Shell)
	}
	return c.Args
}

// UnmarshalYAML reads a string as a shell command and a list as an
// argument list.
func (c *Command) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Tag != tagStr || n.Value == "" {
			return errors.New("a command is a non-empty string or a list of strings")
		}
		c.Shell = n.Value
		return nil
	case yaml.SequenceNode:
		return n.Decode(&c.Args)
	default:
		return errors.New("a command is a non-empty string or a list of strings")
	}
}
