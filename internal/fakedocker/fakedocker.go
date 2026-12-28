// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package fakedocker is a stand-in docker CLI for tests: the test binary
// runs it when it is executed with [EnvDir] in its environment, so no
// script is installed and no real docker is reached. It answers from rules
// a test writes with [Install] and records every call for [Calls].
//
// It reads and writes only the directory the test names and the files the
// engine hands the CLI, so its file access is the test's own.
//
//nolint:gosec // every path is the test's own directory or a file the engine handed the CLI
package fakedocker

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// EnvDir names the directory holding the rules and the calls. A test puts
// it in the engine's Env option, the only environment the child gets.
const EnvDir = "FAKEDOCKER_DIR"

// Rule answers the first call whose arguments contain Match, in order.
type Rule struct {
	Stdout string   `json:"stdout,omitempty"`
	Stderr string   `json:"stderr,omitempty"`
	Match  []string `json:"match"`
	Exit   int      `json:"exit,omitempty"`
	// Times is how many calls the rule answers; zero means any number.
	Times int `json:"times,omitempty"`
}

// Call is one recorded invocation.
type Call struct {
	// Files are the contents of each --file argument, by path.
	Files map[string]string `json:"files,omitempty"`
	// Certs are the files in DOCKER_CERT_PATH and their permissions.
	Certs map[string]string `json:"certs,omitempty"`
	// CertDir is DOCKER_CERT_PATH's permissions, when it is set.
	CertDir string   `json:"certDir,omitempty"`
	Dir     string   `json:"dir"`
	Args    []string `json:"args"`
	Env     []string `json:"env"`
}

// Install writes the rules into dir.
func Install(dir string, rules []Rule) error {
	data, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "rules.json"), data, 0o600)
}

// Active reports whether this process was run as the fake.
func Active() bool { return os.Getenv(EnvDir) != "" }

// Exit statuses of the fake itself, outside any rule.
const (
	exitBroken = 125
	exitNoRule = 126
)

// Main answers one call and returns the exit status.
func Main() int {
	if err := answer(os.Getenv(EnvDir), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		var ex exitError
		if errors.As(err, &ex) {
			return int(ex)
		}
		return exitBroken
	}
	return 0
}

// exitError is a rule's exit status.
type exitError int

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

func answer(dir string, args []string, stdout, stderr io.Writer) error {
	if err := record(dir, args); err != nil {
		return err
	}
	rules, used, err := load(dir)
	if err != nil {
		return err
	}
	for i, r := range rules {
		if !contains(args, r.Match) || (r.Times > 0 && used[i] >= r.Times) {
			continue
		}
		used[i]++
		state, merr := json.Marshal(used)
		if merr != nil {
			return merr
		}
		if werr := os.WriteFile(filepath.Join(dir, "used.json"), state, 0o600); werr != nil {
			return werr
		}
		if _, err := io.WriteString(stdout, r.Stdout); err != nil {
			return err
		}
		if _, err := io.WriteString(stderr, r.Stderr); err != nil {
			return err
		}
		if r.Exit != 0 {
			return exitError(r.Exit)
		}
		return nil
	}
	if _, err := fmt.Fprintf(stderr, "fakedocker: no rule for %q\n", args); err != nil {
		return err
	}
	return exitError(exitNoRule)
}

func load(dir string) ([]Rule, []int, error) {
	var rules []Rule
	data, err := os.ReadFile(filepath.Join(dir, "rules.json")) //nolint:gosec // the test's own directory
	if err != nil {
		return nil, nil, err
	}
	if uerr := json.Unmarshal(data, &rules); uerr != nil {
		return nil, nil, uerr
	}
	used := make([]int, len(rules))
	data, err = os.ReadFile(filepath.Join(dir, "used.json")) //nolint:gosec // the test's own directory
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, nil, err
	default:
		if uerr := json.Unmarshal(data, &used); uerr != nil {
			return nil, nil, uerr
		}
	}
	return rules, used, nil
}

// contains reports whether want appears in args in order, not necessarily
// adjacent.
func contains(args, want []string) bool {
	i := 0
	for _, a := range args {
		if i < len(want) && a == want[i] {
			i++
		}
	}
	return i == len(want)
}

func record(dir string, args []string) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	c := Call{Args: args, Env: slices.Sorted(slices.Values(os.Environ())), Dir: wd}
	for i, a := range args {
		if a == "--file" && i+1 < len(args) {
			data, rerr := os.ReadFile(args[i+1]) //nolint:gosec // the file the engine handed the CLI
			if rerr != nil {
				return rerr
			}
			if c.Files == nil {
				c.Files = map[string]string{}
			}
			c.Files[args[i+1]] = string(data)
		}
	}
	if cerr := certs(&c); cerr != nil {
		return cerr
	}
	line, err := json.Marshal(c)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(
		filepath.Join(dir, "calls.jsonl"),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY,
		0o600,
	) //nolint:gosec // the test's own directory
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return errors.Join(err, f.Close())
}

// certs records the permissions of DOCKER_CERT_PATH and its files.
func certs(c *Call) error {
	dir := os.Getenv("DOCKER_CERT_PATH")
	if dir == "" {
		return nil
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	c.CertDir = fi.Mode().Perm().String()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	c.Certs = map[string]string{}
	for _, e := range entries {
		info, ierr := e.Info()
		if ierr != nil {
			return ierr
		}
		c.Certs[e.Name()] = info.Mode().Perm().String()
	}
	return nil
}

// Calls returns the calls recorded in dir, in order.
func Calls(dir string) ([]Call, error) {
	data, err := os.ReadFile(filepath.Join(dir, "calls.jsonl")) //nolint:gosec // the test's own directory
	if errors.Is(err, os.ErrNotExist) {
		return []Call{}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Call
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var c Call
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}
