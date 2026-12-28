// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package docker runs the docker CLI against one Docker endpoint: with an
// explicit environment, never the process's own, and from a private
// directory that holds the endpoint's TLS material and the compose file,
// removed when the client is closed.
package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/blairham/stack-spec/engine"
)

// Config says how to run the docker CLI.
type Config struct {
	// Env is the environment the CLI gets besides the endpoint's variables.
	Env map[string]string
	// Binary is the docker CLI, an absolute path.
	Binary string
	// TempDir is where the private directory is made.
	TempDir string
}

// Client runs the docker CLI against one endpoint. Close it.
type Client struct {
	binary string
	dir    string
	env    []string
}

// TLS file names in the directory DOCKER_CERT_PATH names, as the CLI expects.
const (
	caFile   = "ca.pem"
	certFile = "cert.pem"
	keyFile  = "key.pem"
)

// Open makes a client for ep: a private 0700 directory under cfg.TempDir,
// with ep's TLS material written into it.
func Open(cfg Config, ep engine.DockerEndpoint) (*Client, error) {
	if ep.Host == "" {
		return nil, errors.New("docker: the session's endpoint has no host")
	}
	dir, err := os.MkdirTemp(cfg.TempDir, "compose-rigging-")
	if err != nil {
		return nil, fmt.Errorf("docker: making a private directory: %w", err)
	}
	c := &Client{binary: cfg.Binary, dir: dir}
	vars := maps.Clone(cfg.Env)
	if vars == nil {
		vars = map[string]string{}
	}
	vars["DOCKER_HOST"] = ep.Host
	if ep.TLS != nil {
		certs, werr := c.writeTLS(ep.TLS)
		if werr != nil {
			return nil, errors.Join(werr, c.Close())
		}
		vars["DOCKER_TLS_VERIFY"], vars["DOCKER_CERT_PATH"] = "1", certs
	}
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		c.env = append(c.env, k+"="+vars[k])
	}
	return c, nil
}

func (c *Client) writeTLS(t *engine.DockerTLS) (string, error) {
	if (len(t.Cert) == 0) != (len(t.Key) == 0) {
		return "", errors.New("docker: the session's TLS material has a certificate without a key, or a key without one")
	}
	certs := filepath.Join(c.dir, "tls")
	if err := os.Mkdir(certs, 0o700); err != nil {
		return "", fmt.Errorf("docker: %w", err)
	}
	for name, data := range map[string][]byte{caFile: t.CA, certFile: t.Cert, keyFile: t.Key} {
		if len(data) == 0 {
			continue
		}
		if err := os.WriteFile(filepath.Join(certs, name), data, 0o600); err != nil {
			return "", fmt.Errorf("docker: writing TLS material: %w", err)
		}
	}
	return certs, nil
}

// Close removes the private directory and everything in it.
func (c *Client) Close() error { return os.RemoveAll(c.dir) }

// Dir is the private directory.
func (c *Client) Dir() string { return c.dir }

// Env is the environment every command gets, sorted.
func (c *Client) Env() []string { return slices.Clone(c.env) }

// WriteFile writes a file into the private directory and returns its path.
func (c *Client) WriteFile(name string, data []byte) (string, error) {
	p := filepath.Join(c.dir, name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		return "", fmt.Errorf("docker: %w", err)
	}
	return p, nil
}

// Streams are a command's standard streams. Nil discards, or reads nothing.
type Streams struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// CommandError is a docker command that failed. Stderr is the end of what
// it wrote there.
type CommandError struct {
	Err    error
	Stderr string
	Args   []string
}

func (e *CommandError) Error() string {
	msg := fmt.Sprintf("docker %s: %v", strings.Join(e.Args, " "), e.Err)
	if e.Stderr != "" {
		msg += ": " + e.Stderr
	}
	return msg
}

func (e *CommandError) Unwrap() error { return e.Err }

// ExitCode is the command's exit status, or -1 when it did not exit.
func (e *CommandError) ExitCode() int {
	var ee *exec.ExitError
	if errors.As(e.Err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// Run runs docker with args, extra variables over the client's
// environment, and the given streams.
func (c *Client) Run(ctx context.Context, extra map[string]string, s Streams, args ...string) error {
	cmd := exec.CommandContext(ctx, c.binary, args...)
	cmd.Dir = c.dir
	cmd.Env = c.Env()
	for _, k := range slices.Sorted(maps.Keys(extra)) {
		cmd.Env = append(cmd.Env, k+"="+extra[k])
	}
	cmd.Stdin, cmd.Stdout = s.Stdin, s.Stdout
	tail := &tailBuffer{max: 4096}
	cmd.Stderr = tail
	if s.Stderr != nil {
		cmd.Stderr = io.MultiWriter(s.Stderr, tail)
	}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &CommandError{Args: args, Err: err, Stderr: strings.TrimSpace(tail.String())}
	}
	return nil
}

// Output runs docker and returns what it wrote to stdout.
func (c *Client) Output(ctx context.Context, args ...string) ([]byte, error) {
	var out bytes.Buffer
	err := c.Run(ctx, nil, Streams{Stdout: &out}, args...)
	return out.Bytes(), err
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	buf []byte
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.buf) }

// Container is what the engine reads about one container.
type Container struct {
	Labels    map[string]string
	Ports     map[string][]Binding
	ID        string
	Name      string
	State     string
	Health    string
	HealthLog string
	ExitCode  int
	// Number is compose's replica number, from 1.
	Number int
}

// Binding is a published port.
type Binding struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}

// ProjectLabel is compose's label naming a container's project.
const ProjectLabel = "com.docker.compose.project"

// Containers lists the containers of a compose project, running or not.
func (c *Client) Containers(ctx context.Context, project string) ([]Container, error) {
	ids, err := c.ids(ctx, "ps", "-a", "-q", "--no-trunc", "--filter", "label="+ProjectLabel+"="+project)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	out, err := c.Output(ctx, append([]string{"container", "inspect"}, ids...)...)
	var raw []inspected
	if jerr := json.Unmarshal(out, &raw); jerr != nil {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("docker: reading container inspect: %w", jerr)
	}
	// A container removed between the listing and the inspection fails the
	// inspection but not the others, so what parsed is the answer.
	cs := make([]Container, 0, len(raw))
	for _, r := range raw {
		cs = append(cs, r.container())
	}
	slices.SortFunc(cs, func(a, b Container) int { return strings.Compare(a.Name, b.Name) })
	return cs, nil
}

// ObjectLabels returns the labels of every network or volume (kind) of a
// compose project.
func (c *Client) ObjectLabels(ctx context.Context, kind, project string) ([]map[string]string, error) {
	ids, err := c.ids(ctx, kind, "ls", "-q", "--filter", "label="+ProjectLabel+"="+project)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	out, err := c.Output(ctx, append([]string{kind, "inspect"}, ids...)...)
	var raw []struct{ Labels map[string]string }
	if jerr := json.Unmarshal(out, &raw); jerr != nil {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("docker: reading %s inspect: %w", kind, jerr)
	}
	labels := make([]map[string]string, 0, len(raw))
	for _, r := range raw {
		labels = append(labels, r.Labels)
	}
	return labels, nil
}

func (c *Client) ids(ctx context.Context, args ...string) ([]string, error) {
	out, err := c.Output(ctx, args...)
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(out)), nil
}

type inspected struct {
	Config struct {
		Labels map[string]string
	}
	NetworkSettings struct {
		Ports map[string][]Binding
	}
	ID    string `json:"Id"`
	Name  string
	State struct {
		Health *struct {
			Status string
			Log    []struct{ Output string }
		}
		Status   string
		ExitCode int
	}
}

func (r inspected) container() Container {
	c := Container{
		ID: r.ID, Name: strings.TrimPrefix(r.Name, "/"), Labels: r.Config.Labels,
		Ports: r.NetworkSettings.Ports, State: r.State.Status, ExitCode: r.State.ExitCode,
	}
	if h := r.State.Health; h != nil {
		c.Health = h.Status
		if n := len(h.Log); n > 0 {
			c.HealthLog = strings.TrimSpace(h.Log[n-1].Output)
		}
	}
	if n, err := strconv.Atoi(c.Labels["com.docker.compose.container-number"]); err == nil {
		c.Number = n
	}
	return c
}
