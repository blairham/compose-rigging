// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package render

import (
	"errors"
	"math/big"
	"strings"

	"github.com/blairham/stack-spec/engine"
)

// The labels Render puts on everything compose creates: every container,
// network, volume and built image.
const (
	// LabelPrefix starts every label of this engine.
	LabelPrefix = "io.github.blairham.compose-rigging."
	// LabelEnv is the environment's name, from the [engine.Ref].
	LabelEnv = LabelPrefix + "env"
	// LabelOwner is the environment's owner, from the [engine.Ref]. Empty
	// for an environment with no owner.
	LabelOwner = LabelPrefix + "owner"
	// LabelStack is the stack's name.
	LabelStack = LabelPrefix + "stack"
	// LabelCluster is the ID of the session's cluster.
	LabelCluster = LabelPrefix + "cluster"
	// LabelService is the stack service a container belongs to.
	LabelService = LabelPrefix + "service"
	// LabelRole is what a container is to its stack service: [RoleMain],
	// [RoleInit] or [RoleSidecar].
	LabelRole = LabelPrefix + "role"
	// LabelState holds the rendered file; see [WithState]. Only containers
	// carry it.
	LabelState = LabelPrefix + "state"
)

// The roles a container plays for its stack service.
const (
	RoleMain    = "main"
	RoleInit    = "init"
	RoleSidecar = "sidecar"
)

// ErrProjectName means an environment name has nothing compose can use as a
// project name.
var ErrProjectName = errors.New("render: the environment name has no letter or digit to name a compose project with")

// ProjectName returns the compose project name for ref: its name lowercased,
// every character compose does not allow replaced by "-", and anything
// before the first letter or digit dropped. The owner is not part of it; it
// is the [LabelOwner] label, and the engine refuses to act on a project
// another owner made.
func ProjectName(ref engine.Ref) (string, error) {
	var b strings.Builder
	for _, c := range strings.ToLower(ref.Name) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_', c == '-':
			b.WriteRune(c)
		default:
			b.WriteByte('-')
		}
	}
	name := strings.TrimLeft(b.String(), "-_")
	if name == "" {
		return "", ErrProjectName
	}
	return name, nil
}

// SecretVariable returns the environment variable the value of secret
// reference ref (and key, when set) is read from by default: the reference
// uppercased with every character that is not a letter, digit or "_" made
// "_", then "_" and the key the same way. "db-password" reads
// DB_PASSWORD; ref "tls" with key "cert" reads TLS_CERT.
func SecretVariable(ref, key string) string {
	v := envName(ref)
	if key != "" {
		v += "_" + envName(key)
	}
	return v
}

func envName(s string) string {
	var b strings.Builder
	for _, c := range strings.ToUpper(s) {
		if (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			b.WriteRune(c)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out != "" && out[0] >= '0' && out[0] <= '9' {
		out = "_" + out
	}
	return out
}

func isEnvName(s string) bool { return s != "" && envName(s) == s }

func isDNSLabel(s string) bool {
	if s == "" || len(s) > 63 || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for _, c := range s {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// quantity parses an amount in Kubernetes notation ("250m", "1.5", "512Mi").
// The stack's validation has already checked it.
func quantity(s string) (*big.Rat, error) {
	end := strings.IndexFunc(s, func(c rune) bool { return (c < '0' || c > '9') && c != '.' })
	if end < 0 {
		end = len(s)
	}
	num, suffix := s[:end], s[end:]
	mult, ok := suffixes[suffix]
	r, okNum := new(big.Rat).SetString(num)
	if !ok || !okNum || num == "" {
		return nil, errors.New("not a quantity")
	}
	return r.Mul(r, mult), nil
}

var suffixes = func() map[string]*big.Rat {
	pow := func(base, exp int64) *big.Rat {
		return new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(base), big.NewInt(exp), nil))
	}
	return map[string]*big.Rat{
		"": big.NewRat(1, 1), "m": big.NewRat(1, 1000),
		"k": pow(10, 3), "M": pow(10, 6), "G": pow(10, 9), "T": pow(10, 12), "P": pow(10, 15), "E": pow(10, 18),
		"Ki": pow(2, 10), "Mi": pow(2, 20), "Gi": pow(2, 30), "Ti": pow(2, 40), "Pi": pow(2, 50), "Ei": pow(2, 60),
	}
}()

// cpus writes a CPU quantity as compose's decimal number of CPUs.
func cpus(s string) (string, error) {
	q, err := quantity(s)
	if err != nil {
		return "", err
	}
	out := strings.TrimRight(strings.TrimRight(q.FloatString(3), "0"), ".")
	if out == "" {
		out = "0"
	}
	return out, nil
}

// bytesOf writes a memory quantity as a whole number of bytes, rounded up.
func bytesOf(s string) (int64, error) {
	q, err := quantity(s)
	if err != nil {
		return 0, err
	}
	n := new(big.Int).Quo(q.Num(), q.Denom())
	if new(big.Rat).SetInt(n).Cmp(q) < 0 {
		n.Add(n, big.NewInt(1))
	}
	if !n.IsInt64() {
		return 0, errors.New("too large")
	}
	return n.Int64(), nil
}
