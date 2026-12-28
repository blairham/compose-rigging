// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package render turns a stack-spec stack into a compose file. [Render] is
// a pure function: it reads its [Input] and nothing else, and returns the
// file, the variables the compose process needs for the stack's secrets,
// and a [Warning] for everything compose cannot express exactly. What it
// cannot render at all is an error.
//
// # The mapping
//
//   - A service is a compose service. It needs an image or a build
//     ([*ImageError]); a build-only service's image is named
//     "<project>-<service>". Builds and bind volumes are under [Input.Root].
//   - Ports are published as [host-ip:]published:target/protocol; a port
//     with no host port gets one docker picks. A pinned host port on a
//     service with more than one replica is a [*HostPortError].
//   - An environment-backed secret is KEY: null, which compose fills from
//     its own environment, never from the file. Its value is looked up in
//     [Input.Secrets] under [SecretVariable]'s name (or the stack-level
//     compose block's), and a missing one is a [*SecretError]: a container
//     never starts without its credentials.
//   - Secret files are compose secrets sourced from the environment, and
//     the compose block's files are compose configs. With an fsGroup, each
//     gets that group as its gid and the service's processes join it.
//   - Replicas and resources are deploy.replicas and deploy.resources limits
//     and reservations.
//   - Readiness is a healthcheck. HTTP and TCP probes run inside the
//     container through /bin/sh, with whichever of wget, curl, nc and bash
//     the image has; with none they fail with a message naming them. An
//     exec probe runs its command.
//   - depends_on follows the stack's dependencies: service_healthy where the
//     dependency has readiness, service_completed_successfully for a
//     "completed" one, and service_started otherwise. A service another
//     waits on to complete is not restarted; every other is
//     restart: unless-stopped.
//   - Everything carries the ownership labels ([LabelEnv], [LabelOwner],
//     [LabelStack], [LabelCluster]); containers also carry [LabelService]
//     and [LabelRole], and, once the engine adds it, [LabelState].
//
// # Departures from Kubernetes
//
// A stack means the same on every engine where it can; where compose cannot
// do what a Kubernetes engine does, the file does the closest thing and
// [Render] says so in a warning, or this list does when the difference is
// one of kind:
//
//   - Init steps (the service compose block's init) are one-shot compose
//     services the service waits on with service_completed_successfully,
//     each waiting on the one before. They default to the service's image
//     and environment. They run once for the service, not once per
//     replica, and a restart of the service does not run them again.
//   - Sidecars are compose services of their own: they share the service's
//     named and bind volumes, files and secrets, but not its network
//     (they reach it by name, not localhost) nor its scratch volumes, and
//     their replicas are not paired with the service's.
//   - Readiness is a healthcheck, so a probe needs a shell and a probe tool
//     in the image, and an unhealthy replica still receives traffic.
//   - A "started" dependency on a service that has readiness waits for it
//     to be healthy.
//   - Resource requests are reservations docker neither enforces nor places
//     containers by.
//   - An fsGroup does not change who owns a volume.
//
// # Commands
//
// The model's entrypoint and command are argument lists and run without a
// shell. An init step's or sidecar's command may also be a string, which
// runs as /bin/sh -c "<string>" ([ShellCommand]), so "a && b" is the
// shell's operator, never an argument.
//
// # Escaping
//
// Compose interpolates "$" in every value of a file. Render escapes every
// value, so a "$" in the stack is a "$" in the container.
package render
