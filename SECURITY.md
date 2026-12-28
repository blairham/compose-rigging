# Security Policy

## What compose-rigging can do

compose-rigging is a library: it runs **as the program that embeds it**. What it does:

- **It reaches only the Docker endpoint it is given.** The endpoint and its TLS material come from
  the session (`engine.DockerSession`); it never reads `DOCKER_HOST`, a Docker context, the
  environment, the working directory or the home directory.
- **It runs `docker compose` with an explicit environment.** The child process gets only what the
  engine passes: the endpoint, TLS material written to a private temporary directory, and the
  values the stack's environment-backed secrets name. The engine's own environment is never
  inherited.
- **It never writes a secret's value into a compose file.** A secret taken from the environment
  renders as compose's pass-through form (`KEY: null`), and secret files become compose secrets.
- **TLS is always verified.** Skip-verify is never a fallback.

## Supported versions

compose-rigging is pre-stable (`v0.x`). Only the latest release receives fixes.

## Verifying a release

Releases are signed with [cosign](https://github.com/sigstore/cosign) keyless signing: the signature is tied to the
GitHub Actions workflow that built the release, not to a key someone could leak. `.github/workflows/release.yml`
runs the shared workflow in [blairham/.github](https://github.com/blairham/.github)
(`.github/workflows/go-release.yml`), so the signing identity is that shared workflow; the certificate also names this
repository. A release is built by a workflow running on `main` (release-please merges and tags, then calls it), so
the certificate names `main` as its ref and the release's commit as its SHA: pin the SHA, which ties the signature to
exactly that tag.

`checksums.txt` is signed; it lists the digest of the source archive. Verify the signature, then the archive against
it:

```sh
VERSION=v0.0.0
SHA=$(gh api "repos/blairham/compose-rigging/commits/$VERSION" --jq .sha)
cosign verify-blob \
  --certificate-identity-regexp '^https://github\.com/blairham/\.github/\.github/workflows/go-release\.yml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-github-workflow-repository blairham/compose-rigging \
  --certificate-github-workflow-sha "$SHA" \
  --bundle checksums.txt.sigstore.json checksums.txt
sha256sum --check --ignore-missing checksums.txt
```

Go modules are also pinned by the [Go checksum database](https://sum.golang.org): `go get` refuses a tag whose
content changed.

## Reporting a vulnerability

Report it privately through
[Security → Report a vulnerability](https://github.com/blairham/compose-rigging/security/advisories/new),
not in a public issue.
