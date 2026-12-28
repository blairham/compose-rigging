// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package render

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The compose file as this package writes it. Only what Render sets is
// modeled; field order is the order in the file.

type composeFile struct {
	Services map[string]*cService `yaml:"services"`
	Networks map[string]cLabeled  `yaml:"networks,omitempty"`
	Volumes  map[string]cLabeled  `yaml:"volumes,omitempty"`
	Configs  map[string]cConfig   `yaml:"configs,omitempty"`
	Secrets  map[string]cSecret   `yaml:"secrets,omitempty"`
	Meta     *Meta                `yaml:"x-compose-rigging"`
	Name     string               `yaml:"name"`
}

type cService struct {
	DependsOn   map[string]cDep    `yaml:"depends_on,omitempty"`
	Build       *cBuild            `yaml:"build,omitempty"`
	Labels      map[string]string  `yaml:"labels,omitempty"`
	Environment map[string]*string `yaml:"environment,omitempty"`
	Deploy      *cDeploy           `yaml:"deploy,omitempty"`
	Healthcheck *cHealth           `yaml:"healthcheck,omitempty"`
	Restart     string             `yaml:"restart,omitempty"`
	NetworkMode string             `yaml:"network_mode,omitempty"`
	Image       string             `yaml:"image,omitempty"`
	Volumes     []cMount           `yaml:"volumes,omitempty"`
	GroupAdd    []string           `yaml:"group_add,omitempty"`
	Secrets     []cFileRef         `yaml:"secrets,omitempty"`
	Configs     []cFileRef         `yaml:"configs,omitempty"`
	Ports       []string           `yaml:"ports,omitempty"`
	Command     []string           `yaml:"command,omitempty"`
	Entrypoint  []string           `yaml:"entrypoint,omitempty"`
}

type cBuild struct {
	Args       map[string]string `yaml:"args,omitempty"`
	Labels     map[string]string `yaml:"labels,omitempty"`
	Context    string            `yaml:"context"`
	Dockerfile string            `yaml:"dockerfile,omitempty"`
	Target     string            `yaml:"target,omitempty"`
}

type cMount struct {
	Tmpfs    *cTmpfs `yaml:"tmpfs,omitempty"`
	Type     string  `yaml:"type"`
	Source   string  `yaml:"source,omitempty"`
	Target   string  `yaml:"target"`
	ReadOnly bool    `yaml:"read_only,omitempty"`
}

type cTmpfs struct {
	Size int64 `yaml:"size"`
}

type cFileRef struct {
	Mode   *int   `yaml:"mode,omitempty"`
	Source string `yaml:"source"`
	Target string `yaml:"target"`
	GID    string `yaml:"gid,omitempty"`
}

type cDep struct {
	Condition string `yaml:"condition"`
}

type cHealth struct {
	Interval    string   `yaml:"interval"`
	Timeout     string   `yaml:"timeout"`
	StartPeriod string   `yaml:"start_period,omitempty"`
	Test        []string `yaml:"test"`
	Retries     int      `yaml:"retries"`
}

type cDeploy struct {
	Replicas  *int        `yaml:"replicas,omitempty"`
	Resources *cResources `yaml:"resources,omitempty"`
}

type cResources struct {
	Limits       *cAmount `yaml:"limits,omitempty"`
	Reservations *cAmount `yaml:"reservations,omitempty"`
}

type cAmount struct {
	CPUs   string `yaml:"cpus,omitempty"`
	Memory int64  `yaml:"memory,omitempty"`
}

type cLabeled struct {
	Labels map[string]string `yaml:"labels,omitempty"`
}

type cConfig struct {
	Content string `yaml:"content"`
}

type cSecret struct {
	Environment string `yaml:"environment"`
}

// Meta is what the engine needs to know about a rendered environment after
// the fact. It travels in the file as the x-compose-rigging extension, which
// compose ignores.
type Meta struct {
	// Services are the stack's services, keyed by name.
	Services map[string]MetaService `yaml:"services"`
	// SecretEnv maps each variable the compose process needs to the
	// variable of the render's environment its value comes from.
	SecretEnv map[string]string `yaml:"secretEnv,omitempty"`
	Env       string            `yaml:"env"`
	Owner     string            `yaml:"owner,omitempty"`
	Stack     string            `yaml:"stack,omitempty"`
	Cluster   string            `yaml:"cluster,omitempty"`
	Version   int               `yaml:"version"`
}

// MetaService is what the engine needs to know about one stack service.
type MetaService struct {
	// Init are the compose services of its init steps, in order.
	Init []string `yaml:"init,omitempty"`
	// Sidecars are the compose services of its sidecars.
	Sidecars []string `yaml:"sidecars,omitempty"`
	// Ports are its ports, as the stack wrote them.
	Ports []MetaPort `yaml:"ports,omitempty"`
	// Replicas is how many copies the stack asked for.
	Replicas int `yaml:"replicas"`
	// Readiness is whether it has a healthcheck.
	Readiness bool `yaml:"readiness,omitempty"`
	// Job is whether it runs to completion: another service waits for it
	// to complete, so it is not restarted.
	Job bool `yaml:"job,omitempty"`
}

// MetaPort is one port of a service.
type MetaPort struct {
	Name      string `yaml:"name,omitempty"`
	Protocol  string `yaml:"protocol"`
	Container int    `yaml:"container"`
	Host      int    `yaml:"host,omitempty"`
}

// metaVersion is the version of Meta this package writes and reads.
const metaVersion = 1

// marshal writes f as YAML with every string value escaped, so compose
// interpolates nothing: a "$" in a value is a "$".
func marshal(f *composeFile) ([]byte, error) {
	var n yaml.Node
	if err := n.Encode(f); err != nil {
		return nil, err
	}
	walkValues(&n, func(s *yaml.Node) { s.Value = strings.ReplaceAll(s.Value, "$", "$$") })
	return encode(&n)
}

func encode(n *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// walkValues calls fn on every string scalar of n that is not a mapping key.
func walkValues(n *yaml.Node, fn func(*yaml.Node)) {
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			walkValues(c, fn)
		}
	case yaml.MappingNode:
		for i := 1; i < len(n.Content); i += 2 {
			walkValues(n.Content[i], fn)
		}
	case yaml.ScalarNode:
		if n.Tag == tagStr {
			fn(n)
		}
	default:
	}
}

// parse reads a file this package wrote, undoing the escaping.
func parse(file []byte) (*composeFile, error) {
	var n yaml.Node
	if err := yaml.Unmarshal(file, &n); err != nil {
		return nil, err
	}
	walkValues(&n, func(s *yaml.Node) { s.Value = strings.ReplaceAll(s.Value, "$$", "$") })
	var f composeFile
	if err := n.Decode(&f); err != nil {
		return nil, err
	}
	if f.Meta == nil || f.Meta.Version != metaVersion {
		return nil, errors.New("render: not a file this version of the engine rendered")
	}
	return &f, nil
}

// ReadMeta returns the [Meta] of a file [Render] produced.
func ReadMeta(file []byte) (*Meta, error) {
	f, err := parse(file)
	if err != nil {
		return nil, err
	}
	return f.Meta, nil
}

// WithState returns file with a copy of itself, compressed, as the
// [LabelState] label of every service, so the engine can recover the file
// from any of the environment's containers. It is a function of file alone:
// the same file always gives the same result, so a file recovered with
// [FromState] and given state again matches what is running and compose
// recreates nothing.
func WithState(file []byte) ([]byte, error) {
	var n yaml.Node
	if err := yaml.Unmarshal(file, &n); err != nil {
		return nil, err
	}
	state, err := pack(file)
	if err != nil {
		return nil, err
	}
	services := mapValue(n.Content[0], "services")
	if services == nil {
		return nil, errors.New("render: the file has no services")
	}
	for i := 1; i < len(services.Content); i += 2 {
		svc := services.Content[i]
		labels := mapValue(svc, "labels")
		if labels == nil {
			labels = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			svc.Content = append(svc.Content, scalar("labels"), labels)
		}
		labels.Content = append(labels.Content, scalar(LabelState), scalar(state))
	}
	return encode(&n)
}

// FromState returns the file a [LabelState] label holds: the file [Render]
// produced, before [WithState].
func FromState(label string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(label)
	if err != nil {
		return nil, fmt.Errorf("render: the state label: %w", err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("render: the state label: %w", err)
	}
	const most = 16 << 20
	out, err := io.ReadAll(io.LimitReader(zr, most))
	if err != nil {
		return nil, fmt.Errorf("render: the state label: %w", err)
	}
	return out, nil
}

func pack(file []byte) (string, error) {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return "", err
	}
	if _, err := zw.Write(file); err != nil {
		return "", err
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

func mapValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// tagStr is YAML's string tag.
const tagStr = "!!str"

func scalar(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: tagStr, Value: s} }
