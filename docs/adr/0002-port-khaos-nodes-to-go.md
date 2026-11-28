# ADR 0002: Port khaos-nodes (and the node manager's gate) to Go

- **Status:** Proposed — for discussion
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

## Decision (proposed)

Port `khaos-nodes.sh` and `nodemgr-run` (and `nodemgr-sync`) to **Go**, step by step,
behind an **unchanged command line**. Keep `khaos-setup.sh` and the container
entrypoints in shell for now.

### Why Go (not Rust)

- **Docker:** the Docker Engine client is Go (`github.com/moby/moby/client`), with typed
  labels, inspect results and `exec` with stdin streaming. No `docker` CLI and no text
  parsing.
- **Networking, if `khaos-setup.sh` is ever ported:** mature libraries for netlink,
  WireGuard (`wgctrl`) and nftables.
- **Builds:** static binaries (`CGO_ENABLED=0`) for amd64 and arm64, built in a pinned
  `golang` image, so no toolchain is needed on a host.
- **Pace:** faster to write and review than Rust, with the same practical safety here:
  errors are explicit, and there is no shell between us and `exec`.

### Shape

- **One binary, `khaos`,** with the same commands: `khaos node add …`, `khaos cred set …`,
  `-H`, `--via`, `-i`, `-J`. `khaos-nodes.sh` becomes a thin wrapper (`exec khaos "$@"`)
  until the docs and habits move over, so `sudo ./khaos-nodes.sh …` and the tests keep
  working.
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
  ```

- **Dependencies:** the Docker client, `golang.org/x/sys` (for `flock`) and
  `golang.org/x/crypto/ssh` (only if the remote client stops calling `ssh`). All pinned
  in `go.sum`, updated on purpose, nothing else.
- **Node-side snippets** (`CRED_WRITE`, `CODEX_LOGIN`, …) stay as constant `sh -c`
  strings run inside nodes. Values only on stdin, never interpolated, as today.

### Coexistence during the port

- **Same files, same formats, same locks.** The Go code reads and writes `$STATE_DIR`
  exactly as the script does, and takes the same `flock`s on the same lock files, so
  either implementation can run any command at any time. Formats change only after the
  port, if ever.
- **Fallback:** a command group not yet ported is run by `khaos` exec'ing
  `/opt/khaos/khaos-nodes.sh` with the same arguments and environment (`NODEMGR`,
  `KHAOS_TRUST`, `KHAOS_CALLER`, secrets still in env). That's the only exec of the old
  script. The gate is the one place that decides, from a table of ported groups.
- **Identical output.** The test suites match messages exactly, so the port keeps them
  word for word. A changed message is a separate, deliberate commit.
- **Help** moves from "awk over the script's header comment" to embedded text files
  (`go:embed`). `cmd_help`'s per-command sections stay the same, and `tests/help.sh`
  still checks them.

### Order

Each step is its own PR and passes `make lint`, `make test` and `make demo` unchanged:

0. **Skeleton.**
   - Go module, `make bin` (a docker build, pinned `golang` image), `go vet` and a
     pinned `staticcheck` in `make lint`, `go test ./...` in CI.
   - The binary goes into the node manager and controller images, with `khaos` falling
     back to the script for everything.
   - `mgr_script_current` also compares the binary's build ID.
1. **The gate:** `nodemgr-run` (216 lines) → `khaos gate`, with table-driven unit tests
   for every allow/deny rule and the secret handling. It's the smallest piece and the
   most security-critical, so it proves the approach.
2. **`volume`** (small, self-contained).
3. **`cred`** (store, scopes, push, list; `login`/`share` on the host side).
4. **`trust-group`** (records, rendering `/etc/ssh/trust`, link/unlink across hosts).
5. **`proxy`** (domains, state merge and sync, `nodemgr-sync`).
6. **`node add|remove|keys|info|list|status`** (the biggest piece: mounts, labels, keys,
   the `--replace` rules).
7. **`controller`, `manager`, `status`** (host side).
8. **The client:** `-H`, `--via`, `-J`, `--ssh-config` and the host-side add-ons. The
   fallback and the script itself are then deleted.
9. **Optional, separate decision:** `khaos-setup.sh` (`up`, `apply`, `peer`, `down`,
   `dns-watch`, …).

Rough size: 6,000–8,000 lines of Go including unit tests, at roughly one step per PR.

### What stays shell

- Container entrypoints: `images/*/entrypoint.sh`, `ts-entrypoint.sh`, `ts-nat.sh`, and
  the `profile.d` snippets.
- `tests/*.sh` and the Makefile.
- `khaos-setup.sh`, until step 9 is decided.

## Consequences

- **CLAUDE.md:** the invariants that mention scripts are restated for Go. "Never parsed
  by a shell" becomes: `exec` with an argv only, no `sh -c` except the constant node-side
  snippets. "Scripts are `set -euo pipefail`" becomes: no ignored errors (lint-enforced).
  The rest are unchanged.
- **Images:**
  - Node manager and controller images get a static binary.
  - The manager can drop the `docker` CLI once nothing execs it. That's a smaller image
    and less attack surface on the component that holds the Docker socket.
  - `make images`, `docker-bake.hcl` and CI build the binary once, in its own stage.
- **Hosts** need the binary. The wrapper takes it from the node manager image (so host
  and manager always match) unless a `khaos` is installed.
- **Fast tests:** most logic gets unit tests; the sandbox suites stay as the parity and
  integration check.
- **Risk:** behaviour drift in untested corners, especially multi-host WireGuard and
  `-H` through several hops. Mitigation: port behind unchanged suites, one group at a
  time, and say per PR what the sandbox can't test.

## Open questions

1. **Name:** a single `khaos` binary, or keep `khaos-nodes` as the command name?
2. **Docker access:** Docker Engine client library (proposed), or exec the `docker` CLI
   as today (smaller first steps, no API-version handling)?
3. **Getting the binary onto a host:** extract it from the node manager image (proposed),
   build it with `make bin`, or release artifacts?
4. **Remote access:** keep calling `ssh` (proposed: same keys, agent, `-J`, ssh config),
   or `x/crypto/ssh` in-process?
5. **`khaos-setup.sh`:** in scope later (step 9), or explicitly out of scope?
6. **Messages:** strictly word-for-word during the port (proposed), or allow cleanups
   along the way?
