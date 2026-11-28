# ADR 0002: Port khaos-nodes (and the node manager's gate) to Go

- **Status:** Proposed — decisions 1–6 taken (2026-11-28); the questions at the end are open
- **Date:** 2026-11-28

## Context

The tooling is about 4,600 lines of core bash: `khaos-nodes.sh` (3,475, 175 functions)
and `khaos-setup.sh` (1,130). There are also about 800 lines of container entrypoints and
about 2,000 lines of black-box tests (`tests/*.sh`, the `make demo` targets).

`khaos-nodes.sh` is no longer glue. It:

- parses and validates argument lists (`--nodes`, `--creds`, tags, mounts, `-H` lists);
- keeps state files (`creds/P.meta`, `creds/nodes/*`, the proxy domain state with its
  merge rules, trust records) under `flock`;
- compares sets (trust groups: "a lead ⊇ members");
- and, with `nodemgr-run`, is the security boundary: what a remote caller may run,
  secrets kept out of argv, logs and output, and arguments never parsed by a shell.

Bash makes those guarantees depend on discipline at every line. Two examples from the
last change:

- `die` inside `$(…)` only ends the subshell. A scope check written that way would have
  widened a credential to every node instead of refusing.
- Output is parsed with `sed`/`awk` from `docker inspect -f` and `key=value` files.

Unit tests are impractical, so every check is an end-to-end sandbox run, which takes
minutes.

## Decisions

1. **One binary, `khaos`.**
2. **Docker through the Engine client library** (`github.com/moby/moby/client`), not the
   `docker` CLI.
3. **Releases:** versioned release downloads, and images with the same version.
4. **Remote access through the system `ssh`** (no in-process SSH), but with pinned node
   manager host keys and no root needed for `-H` (see Remote access).
5. **`khaos-setup.sh` later:** a separate decision after the rest is ported.
6. **Messages and options may be cleaned up and simplified** during the port. Each change
   updates the tests, docs and help in the same PR, and is listed in its description.

## Design

### Why Go (not Rust)

- **Docker:** the Engine client is Go, with typed labels, inspect results and `exec` with
  stdin streaming. No `docker` CLI and no text parsing.
- **Networking, if `khaos-setup.sh` is ported later:** mature libraries for netlink,
  WireGuard (`wgctrl`) and nftables.
- **Builds:** static binaries (`CGO_ENABLED=0`) for linux and darwin, amd64 and arm64,
  built in a pinned `golang` image, so no toolchain is needed on a host.
- **Pace:** faster to write and review than Rust, with the same practical safety here:
  errors are explicit, and there is no shell between us and `exec`.

### Shape

- **`khaos` has the same command groups:** `khaos node add …`, `khaos cred set …`, `-H`,
  `--via`, `-i`, `-J`. During the port, `khaos-nodes.sh` stays the fallback for
  groups not yet ported. It and its name go at the end.
- **The gate (`nodemgr-run`) becomes `khaos gate`** (the sshd `ForceCommand` and the
  host's `docker exec` entry). It decides what a caller may run and hands the arguments
  to the same binary's command code in-process: no exec, no shell.
- **Layout:**

  ```
  cmd/khaos/        main: global options, dispatch
  internal/cli/     argument parsing per command group (no third-party flag library:
                    the grammar is ours and is tested)
  internal/gate/    caller, trust, allow/deny rules, secret extraction, audit line
  internal/conf/    khaos.conf (read-only, the same keys)
  internal/docker/  a small interface over the Docker client (faked in unit tests)
  internal/store/   state files and locks: creds, trust, proxy domains, node records
  internal/{node,volume,cred,trust,proxy,controller,manager,status,remote,sshconfig}/
  internal/version/ the build's version, set at link time
  ```

- **Dependencies:** the Docker client and `golang.org/x/sys` (for `flock`). All pinned in
  `go.sum`, updated on purpose, nothing else without a reason in the PR.
- **Node-side snippets** (`CRED_WRITE`, `CODEX_LOGIN`, …) stay as constant `sh -c`
  strings run inside nodes. Values only on stdin, never interpolated, as today.

### Versions, releases, images

- **One version for everything:** semver tags `vX.Y.Z` on `main`. The binary knows its
  version (link-time), and each image is labelled `org.opencontainers.image.version`
  with the same one.
- **A release** (GitHub Actions, on a tag):
  - static `khaos` for linux and darwin, amd64 and arm64, with `SHA256SUMS`;
  - the images (`khaos-base`, `khaos-node`, `khaos-controller`, `khaos-nodemgr`,
    `khaos-proxy`, `khaos-wg`) for amd64 and arm64, tagged `:X.Y.Z`;
  - both built by the same workflow from the same commit.
- **`khaos` uses the images of its own version** by default (`NODE_IMAGE` and the others
  in `khaos.conf` can still override). It pulls them if missing.
- **Matching is checked by version, not by file hashes.**
  - `manager start` and every `manager_run` compare the node manager's `khaos version`
    with their own and refuse a mismatch, with what to run.
  - `status` shows each component's version.
  - This replaces `mgr_script_current`.
- **Across hosts:** a client talks to node managers of the same `X.Y` (minor) only; any
  other is refused with both versions shown. That gives patch releases freedom without a
  protocol-compatibility layer, and needs no backwards-compatibility code.
- **Development builds** are `0.0.0-dev+<commit>` and use locally built images (`make
  images`), as today. The dev container and CI keep working offline from the registry.

### Remote access

- **The system `ssh` stays,** so the user's keys, agent, `~/.ssh/config`, `ProxyJump`
  (`-J`) and hardware keys keep working.
- **Pinned node manager host keys:**
  - `khaos` keeps its own `known_hosts` (`~/.config/khaos/known_hosts`) and runs
    `ssh -o UserKnownHostsFile=… -o StrictHostKeyChecking=yes`.
  - A host's key is recorded by an explicit step (`khaos host add ID`, shown with its
    fingerprint to confirm; or imported from that host's `khaos status --machine`), never
    on first use.
  - This replaces `accept-new`.
- **No root for `-H`:** remote commands only talk to a node manager over SSH, so `khaos`
  doesn't require sudo for them. The user's own `SSH_AUTH_SOCK` works, and the "sudo
  drops your agent" warning goes.

### During the port

- **The state files keep their formats and locks** (the same `flock`s on the same lock
  files), so either implementation can run any command while both exist. A cleanup of a
  format waits until no script code reads that file.
- **Fallback:** a command group not yet ported is run by `khaos` exec'ing
  `/opt/khaos/khaos-nodes.sh` with the same arguments and environment (`NODEMGR`,
  `KHAOS_TRUST`, `KHAOS_CALLER`, secrets still in env). The gate is the one place that
  decides, from a table of ported groups.
- **Help** moves from awk over the script's header comment to embedded text (`go:embed`),
  per command group; `tests/help.sh` checks it.

### Order

Each step is its own PR and passes `make lint`, `make test` and `make demo`:

0. **Skeleton.**
   - Go module, `make bin` (a docker build), `go vet` and a pinned `staticcheck` in
     `make lint`, and `go test ./...` in CI.
   - The binary goes into the node manager and controller images, falling back to the
     script for everything.
   - `khaos version`, and image labels.
1. **The gate:** `nodemgr-run` (216 lines) → `khaos gate`, with table-driven unit tests
   for every allow/deny rule and the secret handling. It's the smallest piece and the
   most security-critical, so it proves the approach.
2. **`volume`** (small, self-contained).
3. **`cred`** (store, scopes, push, list; `login`/`share` on the host side).
4. **`trust-group`** (records, rendering `/etc/ssh/trust`, link/unlink across hosts).
5. **`proxy`** (domains, state merge and sync; `nodemgr-sync` → `khaos sync`).
6. **`node add|remove|keys|info|list|status`** (the biggest piece: mounts, labels, keys,
   the `--replace` rules).
7. **`controller`, `manager`, `status`** (host side). The version checks replace
   `mgr_script_current`.
8. **The client:** `-H`, `--via`, `-J`, `--ssh-config`, the host-side add-ons, the managed
   `known_hosts`, and no root for `-H`. The fallback and `khaos-nodes.sh` are then
   deleted, and the docs say `khaos`.
9. **Releases:** the release workflow, registry images, and pulling images by version.
   This can move earlier, since it doesn't depend on the port.
10. **Later, a separate decision:** `khaos-setup.sh`.

Rough size: 6,000–8,000 lines of Go including unit tests, at roughly one step per PR.

### What stays shell

- Container entrypoints: `images/*/entrypoint.sh`, `ts-entrypoint.sh`, `ts-nat.sh`, and
  the `profile.d` snippets.
- `tests/*.sh` and the Makefile.
- `khaos-setup.sh`, for now.

## Consequences

- **CLAUDE.md:** the invariants that mention scripts are restated for Go. "Never parsed
  by a shell" becomes: `exec` with an argv only, no `sh -c` except the constant node-side
  snippets. "Scripts are `set -euo pipefail`" becomes: no ignored errors (lint-enforced).
  A new one: a client and a node manager match by version. The rest are unchanged.
- **Images:**
  - Node manager and controller images get the static binary.
  - The manager drops the `docker` CLI once nothing execs it. That's a smaller image and
    less attack surface on the component that holds the Docker socket.
  - `make images`, `docker-bake.hcl` and CI build the binary once, in its own stage.
- **Hosts and remote clients** install `khaos` from a release. The images come from the
  registry at the same version.
- **Fast tests:** most logic gets unit tests; the sandbox suites stay as the integration
  check.
- **Risk:** behaviour drift in untested corners, especially multi-host WireGuard and
  `-H` through several hops. Mitigation: port one group at a time behind the suites, and
  say per PR what the sandbox can't test.

## Open questions

1. **Registry for the images:** `ghcr.io/nahojkap/…` (public?), or another?
2. **Signing:** checksums only, or also signatures? Options: cosign for images and
   binaries, or minisign for the binaries.
3. **Recording a host's key** for the managed `known_hosts`: `khaos host add ID` showing
   the fingerprint to confirm, an import from that host's `status --machine`, or both?
4. **Install path on hosts:** `/usr/local/bin/khaos` by hand, or an install script that
   checks `SHA256SUMS` (and a signature, if 2 says so)?
