# ADR 0002: Port khaos-nodes (and the node manager's gate) to Go

- **Status:** Proposed — all decisions taken (2026-11-28), for review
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
   manager host keys (see Remote access). Running without root is ADR 0003, after the port.
5. **`khaos-setup.sh` later:** a separate decision after the rest is ported.
6. **Messages and options may be cleaned up and simplified** during the port. Each change
   updates the tests, docs and help in the same PR, and is listed in its description.
7. **Registry:** `ghcr.io/nahojkap/…` for now. The infrastructure images (`khaos-base`,
   controller, node manager, proxy, wg) are pinned by digest in each `khaos` release.
   `khaos-node` is released on its own and chosen by tag (see Versions, releases, images).
8. **Signing:** checksums and signatures — cosign (keyless, from the release workflow)
   for the images and the binaries, and minisign for `SHA256SUMS`, which the install
   script checks.
9. **Recording a host's key:** both `khaos host add ID` (fingerprint shown to confirm)
   and an import from that host's `khaos status --machine`.
10. **Install:** one `curl … | sh` line to copy and paste; the script verifies the
    binary before it installs it.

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
- **Layout** (see Code structure below for the rules):

  ```
  cmd/khaos/          main only: build the command table, run it, map errors to exit codes
  internal/
    cli/              the command table, argument parsing, help rendering
    errs/             the error type (what failed, why, how to fix it), exit codes
    ui/               all output: log, warn, tables, prompts (hidden input), --json
    model/            shared types, validated when parsed: HostID, NodeName, Tag,
                      Provider, Scope, NodeGlob, Labels, …
    conf/             khaos.conf (read-only, the same keys)
    store/            state files: atomic writes, flock, permission checks
    docker/           a small interface over the Engine client; dockertest/ fakes it
    ssh/              runs the system ssh, classifies its failures (Error messages)
    gate/             the node manager's gate: caller, trust, allow/deny, secrets, audit
    node/ volume/ cred/ trust/ proxy/ controller/ manager/ status/ remote/ sshconfig/
                      one package per command group
    grant/            which credentials a node gets: the store, scopes, the trust
                      check (shared by cred, trust and node)
    version/          the build's version, set at link time
    util/             truly generic helpers, domain-free (see Code structure)
  ```

- **Dependencies:** the Docker client and `golang.org/x/sys` (for `flock`). All pinned in
  `go.sum`, updated on purpose, nothing else without a reason in the PR.
- **Node-side snippets** (`CRED_WRITE`, `CODEX_LOGIN`, …) stay as constant `sh -c`
  strings run inside nodes. Values only on stdin, never interpolated, as today.

## Standards

### Error messages

Every error the user sees says **what failed**, **why** (in their terms, not the
library's), and **what to do**. The raw cause is kept for `--debug`, not shown first.

```
khaos: can't reach the node manager of host 2 (nodemgr@10.21.2.4)
  why: it refused your SSH key (Permission denied, publickey)
  fix: you're running under sudo, which drops your SSH agent — keep it with
       sudo --preserve-env=SSH_AUTH_SOCK …, or give the key: khaos -H 2 -i KEY …
```

- **One error type** (`errs.Error`: `What`, `Why`, `Fix []string`, `Cause error`,
  `Exit int`). Lower-level code returns wrapped causes. The command layer turns them into
  an `errs.Error` where it knows the context: which host, node or file. Nothing calls
  `os.Exit` but `main`.
- **Exit codes:** 0 ok, 1 failed, 2 usage error (bad option or argument), 3 partly
  done (e.g. `cred push` with a stopped node: the store changed, a node didn't).
- **Style:** lower case, no trailing period, names the object (`node 'web'`, `host 2`,
  `$STATE_DIR/creds`). A fix is a command to run whenever there is one. No stack traces,
  no Go type names, no "error: error: …" chains.
- **Secrets are never in an error** (or its cause): values are redacted before wrapping,
  and a unit test feeds each secret-carrying path a marker value and checks no message
  contains it.
- **`--debug` (or `KHAOS_DEBUG=1`)** adds the cause chain and the external command's own
  output (ssh, docker), still redacted.

**ssh failures are classified, not passed through.** `internal/ssh` runs `ssh` with its
stderr captured, tells ssh's own failures (exit 255) from the remote command's exit
status, and maps them:

| ssh says | why, for the user | fix suggested |
|---|---|---|
| `Permission denied (publickey…)` | the node manager doesn't accept the key offered (none offered, wrong `-i`, or sudo dropped the agent) | which keys were tried (`ssh -v` summary); keep the agent under sudo (`--preserve-env=SSH_AUTH_SOCK`), `-i KEY`, or add the key on that host: `khaos manager start --key-file …` |
| `Host key verification failed`, `REMOTE HOST IDENTIFICATION HAS CHANGED` | the node manager's host key isn't the pinned one: a new manager, a new host, or someone in between | compare fingerprints (shown); if the host was set up again: `khaos host add ID --replace` |
| no pinned key for that host | khaos doesn't know this node manager yet | `khaos host add ID` |
| `Could not resolve hostname` | the name doesn't resolve here (not through a controller, not on the tailnet) | run from a host or its `ctl`, or `--via ADDR` |
| `Connection timed out`, `No route to host` | the host is unreachable: the tunnel, the tailnet or the host is down | `khaos status` on this host (WireGuard, Tailscale) |
| `Connection refused` | nothing listens there: the node manager isn't running | on that host: `khaos manager start` |
| `channel 0: open failed`, `stdio forwarding failed` (`-J`) | the jump host can't reach the node manager | the jump host and its route (`-J` / `KHAOS_JUMP`) |
| anything else | the last ssh line, as is | `--debug` for the whole output |

The same goes for Docker (socket permission → root or the docker group; daemon down;
image missing → the version to pull or `make images`). It also goes for refusals from a
remote gate: the client shows the gate's reason and fix, not a bare "denied".

### Command-line help

- **One source:** each command is declared once in the command table (`internal/cli`):
  name, arguments, a one-line summary, options with a one-line description each, and at
  most three examples. Usage lines, `khaos CMD --help`, the README's command reference
  (generated, checked in CI) and shell completion all come from it, so they can't drift.
- **The same layout for every command:**

  ```
  Usage: khaos cred set PROVIDER [--value-file FILE|-] [--tag T] [--nodes LIST]

  Store a credential on this host and give it to the nodes in its scope.

  Options:
    --value-file FILE|-   read the value from FILE or stdin (default: asked, hidden)
    --tag T               only nodes with tag T
    --nodes LIST          only these nodes: names or globs, comma-separated (web,dev-*)

  Examples:
    khaos cred set github --nodes 'web*'
    khaos -H 2,3 cred set claude

  More: khaos help creds
  ```

- **Less text:** a command's help says what it does and how to call it. Concepts (scopes,
  trust groups, mounts, the proxy) go into short topics, `khaos help TOPIC`, and the
  README, not into every command. Lines ≤ 80 columns. The same option means the same
  thing and has the same description everywhere (`--tag`, `--nodes`, `-H`).
- **Usage errors** show the one usage line and the problem, not the whole help:
  `khaos: cred set: unknown option '--applies-to'` plus `usage: khaos cred set PROVIDER …`.
- **Tests:** every command has a summary, every option a description; no line over 80;
  option descriptions are identical across commands; the README reference is current.

### User documentation

The README is 1,126 lines: architecture, guides and reference in one page. It becomes a
short entry point, and the rest moves to pages, one topic each.

- **The README** (aim: under ~200 lines):
  - what khaos is, in one paragraph;
  - the high-level diagram (one host, and how hosts connect);
  - installation: the one `curl … | sh` line, requirements, and a link to the manual,
    verified way;
  - a quick start for one host;
  - links to everything else.
- **`docs/architecture/`** — how it works:
  - overview (the three tiers, networks, addresses);
  - traffic policy and firewall;
  - DNS;
  - the edge proxy;
  - the node manager and its gate;
  - the controller;
  - state on the host: what lives in `$STATE_DIR` (nodes, volumes, credentials, trust,
    proxy) and who writes it;
  - the security model (the invariants, for users).
- **`docs/guides/`** — advanced setups, task first:
  - several hosts (WireGuard, adding a host, pinning host keys);
  - Tailscale and remote clients;
  - coding agents and credentials;
  - GitHub CLI and AWS CLI;
  - trust groups;
  - volumes: managed volumes (create, owner and mode, list, remove), a workspace
    several nodes share, and what `--purge` and `--replace` do to them;
    - **no concurrency control:** khaos doesn't lock or merge anything in a shared
      volume. Nodes that work on the same repository there must each use their own
      git worktree (or branch); two agents in one checkout will overwrite each other.
    - **sharing data, best practices:** volumes are per host. To share data across
      hosts, or with machines outside khaos, mount a network drive (NFS, SMB) on each
      host under `MOUNT_ROOTS` and give it to nodes as a host folder; nodes can't reach
      the drive themselves, since khaos never reaches the LAN. The same rules apply:
      a worktree per node, and no two hosts writing the same files. For code, a git
      remote is often simpler than a shared drive.
  - other mounts: tmpfs and host folders (`MOUNT_ROOTS`);
  - allowing domains, and how the list is synced;
  - custom node images (ADR 0001).
- **`docs/reference/`:**
  - configuration (every `khaos.conf` key);
  - commands (generated from the command table, like `khaos --help`);
  - errors and exit codes.
- **`docs/development.md`:** the dev container, tests, CI, releases. `docs/specs` and
  `docs/adr` stay as they are.
- **Style:**
  - Clean, and no rambling. Each page starts with one line on what it covers and for
    whom.
  - Short sentences, and examples that run as written.
  - No history ("previously…"), no repetition across pages: link instead.
  - A page stays under ~300 lines; longer means it's two topics.
  - Diagrams in Mermaid, as now.
- **Checked in `make lint`:**
  - links between pages resolve;
  - the generated command reference is current;
  - every page is reachable from the README.

### Code documentation

- **Every package has a `doc.go`:** what it's for, what it must never do (its
  invariants), and how it relates to the others.
- **Every exported identifier has a doc comment** (lint-enforced), and so does any
  unexported function whose purpose isn't obvious from its name and signature.
- **Comments say why** (constraints, invariants, the attack they prevent), not what the
  next line does. Where code enforces a CLAUDE.md invariant, a comment names it (e.g.
  `// Invariant: secrets never in an argv.`), so a reviewer can find every enforcement
  point with grep.
- **`go doc ./internal/…`** reads as the developer reference. `docs/specs` stays the
  user-facing behaviour.

### Code structure

- **A package per command group** (`cred`, `trust`, `node`, …), and inside it **a file
  per concern**. For example, `cred/`: `providers.go` (the provider table, value rules),
  `scope.go`, `store.go`, `push.go`, `list.go`, `login.go`, `share.go`, each with its
  `_test.go`. Aim for files under ~400 lines and functions that fit on a screen.
- **Shared code has a home by what it is:**
  - types → `model`
  - files and locks → `store`
  - output → `ui`
  - errors → `errs`
  - external processes → `docker`, `ssh`
  - truly generic helpers → `util`: small, domain-free functions used by several
    packages, such as a sorted set of strings, comma-list parsing or atomic file
    replacement primitives. `util` imports nothing from `internal/`, and has its own
    tests and doc comments. If a helper knows about nodes, hosts or credentials, it
    belongs to that domain's package instead.
- **Parse, don't re-validate:** input becomes a `model` type at the edge (`cli`, `gate`),
  and a `model.NodeName` is valid by construction. Validation rules live with their type,
  once.
- **Dependencies point one way:** `cmd` → `cli` → command groups → (`model`, `store`,
  `docker`, `ssh`, `ui`, `errs`, `conf`, `util`). A command group doesn't import another; what
  they share (e.g. "which credentials a node gets", needed by `cred` and `trust`) goes
  into a small package both use, or behind an interface. Checked by `depguard` in lint.
- **Side effects behind interfaces** (Docker, ssh, the clock, the filesystem root), so a
  command's logic is unit-tested with fakes and no sandbox.
- **Lint:** a pinned `golangci-lint` with `gofumpt`, `govet`, `staticcheck`, `errcheck`,
  `revive` (`exported`: doc comments), `gosec` and `depguard`, all in `make lint`.

### Versions, releases, images

- **Two kinds of images, two release lines:**
  - **Infrastructure** (`khaos-base`, `khaos-controller`, `khaos-nodemgr`, `khaos-proxy`,
    `khaos-wg`) is part of khaos itself: the same version as the binary, and pinned by it.
  - **`khaos-node`** is the workload. It's mostly third-party tools (claude, copilot,
    codex, gemini, gh, aws) that update every week or two, it's about 2.3 GB, and
    people build `FROM` it or pass their own `--image` (ADR 0001). Tying it to the
    khaos version would force a khaos release for every CLI update and a 2.3 GB pull per
    host per release, and would fight custom images. So it has its own release line and
    is chosen by tag.
- **khaos versions:** semver tags `vX.Y.Z` on `main`. The binary knows its version
  (link-time), and each infrastructure image is labelled
  `org.opencontainers.image.version` with the same one.
- **A khaos release** (GitHub Actions, on a `v*` tag, from one commit, in one workflow):
  - the infrastructure images for amd64 and arm64, pushed to `ghcr.io/nahojkap/` as
    `:X.Y.Z`, and signed with cosign (keyless: the workflow's GitHub identity);
  - then static `khaos` for linux and darwin, amd64 and arm64, with **the images'
    digests built in**;
  - `SHA256SUMS` for the binaries and `install.sh`, signed with minisign
    (`SHA256SUMS.minisig`). The binaries are also signed with cosign
    (`*.sigstore.json`).
- **`khaos` runs the infrastructure images of its own version, by digest**
  (`ghcr.io/nahojkap/khaos-nodemgr@sha256:…`), and pulls them if missing. A verified
  binary therefore only ever runs the infrastructure it was released with: no tag can be
  moved under it, and no image signature check is needed at run time. The overrides in
  `khaos.conf` (`NODE_MGR_IMAGE`, `CONTROLLER_IMAGE`, …) still work, for development, and
  `status` then says so.
- **A `khaos-node` release** (a `node-YYYY.MM.DD` tag, also on a schedule when a pinned
  CLI has a new version):
  - It's built `FROM` a released `khaos-base:X.Y.Z` (the entrypoint, sshd and hc live
    there), for amd64 and arm64, pushed as `khaos-node:YYYY.MM.DD` and `:latest`, and
    signed with cosign.
  - Its labels say which `khaos-base` it was built from and the version of each tool in
    it.
- **Which node image a node uses:**
  - `NODE_IMAGE` in `khaos.conf` (default `ghcr.io/nahojkap/khaos-node:latest`), or
    `node add --image`.
  - khaos never changes a running node's image. A new image takes effect on `node add`,
    or on `--replace` (which keeps the node's home and workspace, as today).
  - `khaos node list` shows each node's image and its date, and `status` says when a
    newer `khaos-node` is available. Upgrading is `node add NAME --replace`.
- **A compatibility contract instead of a pinned node image:**
  - What khaos relies on inside a node — the entrypoint's environment and labels, sshd
    and `/etc/ssh/trust/%u`, `~/.config/khaos/creds.env` and its `profile.d` hook, hc,
    and `/workspace` — is the **node interface**, versioned as a label on `khaos-base`:
    `khaos.node-interface=N`. Derived images inherit it.
  - Each khaos release states the interfaces it supports. `node add` refuses an image
    without the label or outside that range, saying why and what to rebuild or pull. N
    changes only on an incompatible change, which the changelog spells out.
  - The check compares image IDs, not names, so it also closes ADR 0001's gap: an image
    that is the controller's or the node manager's, by any name, is refused.
- **Signing keys:**
  - The minisign public key is in the repository (`release/minisign.pub`), in the
    install script, and in the README.
  - The secret key is a GitHub Actions secret, used only by the release job, which runs
    only on protected `v*` tags.
  - cosign needs no key: anyone can check an image or binary against the workflow's
    identity (`cosign verify --certificate-identity …`), as the README will show.
- **The install script** (`install.sh`, a release asset and in the repository):
  - **Installing is one line to copy and paste**, the documented way, in the README:

    ```sh
    curl -fsSL https://github.com/nahojkap/khaos/releases/latest/download/install.sh | sh
    ```

    Options go after `sh -s --`: `--version vX.Y.Z` (default: the latest release) and
    `--prefix DIR` (default `/usr/local`). The URL is GitHub's stable
    `releases/latest` link, so the README never needs a version bump.
  - The script itself isn't verified by that line; the binary it installs is. The
    README says so in one sentence and links to the manual way (download `install.sh`,
    check it against the signed `SHA256SUMS`, read it, run it).
  - It is POSIX sh, wrapped in a function called on its last line, so a download cut
    short runs nothing. It asks for `sudo` only for the copy into a root-owned
    prefix, and says so first.
  - It downloads the binary for this OS and architecture, `SHA256SUMS` and
    `SHA256SUMS.minisig`, and checks the signature with the public key it carries.
    Without `minisign` it refuses and says how to get it (`apt install minisign`,
    `brew install minisign`); there is no unverified install. It then checks the
    binary's sha256.
  - It installs `khaos` (0755, root-owned under `/usr/local`), runs `khaos version`, and
    prints the next step (`khaos manager start …`, or `khaos host add ID` on a client).
  - It never touches `$STATE_DIR` or a running node manager. Upgrading those is
    `khaos manager start`.
  - Its tests run in CI against a locally signed fake release: a good one, a bad
    signature, a bad checksum and a missing `minisign`.
  - It doesn't pull images: infrastructure images are pulled by `khaos` at their pinned
    digests, and `khaos-node` when a node first needs it.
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
  - A host's key is recorded by an explicit step, never on first use. This replaces
    `accept-new`. There are two ways:
    - `khaos host add ID [--via ADDR]` fetches the key over the same route ssh will
      use, shows its SHA256 fingerprint, and records it only after you confirm.
      `--fingerprint SHA256:…` records it without asking, if the fingerprint matches.
    - `khaos host import FILE|-` reads another host's `khaos status --machine` (its
      node manager's host key and address) — e.g. copied over a channel you already
      trust — and shows what it records.
  - `khaos host list` shows the pinned hosts and their fingerprints. `host add --replace`
    is for a host set up again; it shows the old and new fingerprints.
  - The node manager's host key is printed by `khaos manager start` and in `khaos
    status`, so you can compare it out of band.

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

0. **Skeleton and foundations.**
   - Go module, `make bin` (a docker build), the pinned `golangci-lint` in `make lint`,
     and `go test ./...` in CI.
   - The foundations every later step uses: `errs`, `ui`, `model`, the command table
     and help renderer in `cli`, `store`, `docker`, `ssh` (with the failure
     classification), and `version`.
   - The binary goes into the node manager and controller images, falling back to the
     script for everything.
   - `khaos version`, `khaos help`, and image labels.
1. **The gate:** `nodemgr-run` (216 lines) → `khaos gate`, with table-driven unit tests
   for every allow/deny rule and the secret handling. It's the smallest piece and the
   most security-critical, so it proves the approach.
2. **`volume`** (small, self-contained).
3. **`cred`** (store, scopes, push, list; `login`/`share` on the host side).
4. **`trust-group`** (records, rendering `/etc/ssh/trust`, link/unlink across hosts).
5. **`proxy`** (domains, state merge and sync; `nodemgr-sync` → `khaos sync`).
6. **`node add|remove|keys|info|list|status`** (the biggest piece: mounts, labels, keys,
   the `--replace` rules).
   - **DNS:** after a node change, the node manager runs `khaos-setup.sh hosts` to
     rewrite CoreDNS's records (`local.hosts`) from the running containers
     (`refresh_dns`). The Go code keeps calling it until step 11, rather than porting
     the generator: `up` and `dns-watch` in `khaos-setup.sh` also write that file, and
     two writers would have to stay byte-identical. So the node manager image keeps
     `khaos-setup.sh`.
7. **`controller`, `manager`, `status`** (host side). The version checks replace
   `mgr_script_current`.
   - Bigger than it looks: `controller start` covers Tailscale gateway mode, published
     SSH and the LAN port. Several suites exist only for it (`gateway`, `ts-authkey`,
     `ts-lan`, `wg-relay`).
   - Their multi-host parts (the WireGuard relay through `ctl`, a peer's gateway) can't
     be fully tested in one container, so each PR says what wasn't tested.
   - Possibly two PRs: `manager` and `status` first, then `controller`.
8. **The client:** `-H`, `--via`, `-J`, `--ssh-config`, the host-side add-ons, and
   `khaos host add|import|list` with the managed `known_hosts`. The fallback and
   `khaos-nodes.sh` are then deleted, and the docs say `khaos`.
   - `khaos-setup.sh` stays bash (step 11), so the handoffs between it and `khaos` must
     keep working:
     - **`khaos-setup.sh apply`, on the host** (`conf_apply`), only when the firewall
       rules need to change:
       - `proxy start`, when `khaos.conf` doesn't yet let khaos and the controllers
         reach the proxy: `khaos` appends `KHAOS_TO_EDGE` / `CTRL_TO_EDGE +=
         tcp:IP:3128`, sets `NODE_PROXY`, then applies;
       - `controller start`, when `CONTROLLER_INTERNET` or `CONTROLLER_TS_PORT` changed
         since the last apply (`$STATE_DIR/controller.rules`).

       `apply` writes the sync keys, brings WireGuard up or down, reloads iptables, and
       starts DNS. It runs on the host because the node manager can't: `khaos.conf` is
       read-only there, and iptables would only touch the container's own network
       namespace.
     - **`khaos-setup.sh hosts`, in the node manager,** after node changes (step 6).
     - **`khaos` edits `khaos.conf`, which `khaos-setup.sh` sources as root.** The rules
       are the same as today: only checked values; written in place, since the node
       manager has the file bind-mounted and a new file would leave it reading the old
       one; and a unit test that the result still parses in bash (`bash -n`, then
       sourcing it in a clean shell).
     - **Both read the same `khaos.conf`,** with the same keys and meanings. `internal/conf`
       has a test that runs bash to source a sample conf and compares the values with
       what Go parsed.

     These are listed in the step's PR and covered by `make test` and `make demo`.
9. **Releases,** in two parts with different prerequisites:
   - **9a. The `khaos-node` release line — any time, even before step 0:**
     - its workflow (`node-YYYY.MM.DD` tags, the schedule, the tool-version labels,
       cosign);
     - the `khaos.node-interface` label on `khaos-base`.
   - **9b. khaos releases — after step 0 at the earliest:** they need the binary.
     - the release workflow: infrastructure images to `ghcr.io/nahojkap/`, binaries
       with their digests built in, cosign and minisign signatures;
     - `install.sh` and its tests;
     - pulling infrastructure images by digest;
     - the `khaos.node-interface` check on `node add`, which needs step 6 (or is added
       to the bash script first).
10. **Documentation:** the README cut down to the entry point, and the pages above
    (`docs/architecture/`, `docs/guides/`, `docs/reference/`, `docs/development.md`).
    - **Every earlier step already updates the docs it affects.** This step is the
      restructure: moving sections out of the README, cutting repetition, and
      everything saying `khaos`.
    - It needs step 9b for the installation section. The move itself can start any
      time, as its own PR.
11. **Later, a separate decision:** `khaos-setup.sh`.

After the port, and not part of this plan:
[ADR 0003](0003-no-sudo-configurable-state.md) (no sudo, a user-chosen state directory
and config).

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
  "Working here" gains the Standards above in short form: errors with a fix, help from
  the command table, doc comments, a package per group and a file per concern.
- **Images:**
  - Node manager and controller images get the static binary.
  - The manager drops the `docker` CLI once nothing execs it. That's a smaller image and
    less attack surface on the component that holds the Docker socket.
  - `make images`, `docker-bake.hcl` and CI build the binary once, in its own stage.
- **Hosts and remote clients** install `khaos` with the install script. Infrastructure
  images come from `ghcr.io/nahojkap/`, pinned by digest in the binary. `khaos-node`
  comes from its own release line, by tag, checked against the node interface.
- **A new invariant:** a node's image declares a supported `khaos.node-interface`, and is
  never the controller's or the node manager's image (by image ID).
- **New commands:** `khaos host add|import|list` (pinned node manager keys) and
  `khaos version`.
- **Fast tests:** most logic gets unit tests; the sandbox suites stay as the integration
  check.
- **Risk:** behaviour drift in untested corners, especially multi-host WireGuard and
  `-H` through several hops. Mitigation: port one group at a time behind the suites, and
  say per PR what the sandbox can't test.
