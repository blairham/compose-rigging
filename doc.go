// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package composerigging is the docker-compose engine for
// github.com/blairham/stack-spec stacks: it renders a stack.Stack to a
// compose file and runs it on the Docker endpoint of a docker session
// (engine.DockerSession). Its driver registers as "docker-compose"; as a
// plugin it is published at stack/engine/docker-compose.
package composerigging
