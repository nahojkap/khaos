# khaos

Bash + Docker tooling for a three-tier Docker network that can span several hosts.

## Invariants — don't break these
- Each host has exactly one controller: `ctl` at `<CTRL_PREFIX>.<ID>.3`, created only by
  `khaos controller start`. Nothing else on the controller
  network but the node manager (.4) and CoreDNS (.2); `ctl` is a reserved name.
- Khaos never reaches the internet, never initiates to controllers, never is advertised
  on Tailscale. Only a host's `ctl` (or an off-host remote client) runs Tailscale; a
  gateway refuses to start on khaos. A host with WireGuard peers must have `ctl` as its
  Tailscale gateway (peer add/up/apply and controller start refuse).
- The WireGuard tunnel between hosts runs over the tailnet: a peer's
  endpoint is its `ctl`'s 100.x address, routed via the local `ctl`, which relays only
  the host's WireGuard UDP port (`khaos-ts-nat`: masquerade out, DNAT in, the peer's
  address kept) and does the remote clients' SNAT itself (`--snat-subnet-routes=false`).
  The host's WireGuard port accepts only its peers' gateways, from the controller bridge.
  The only port published to `ctl` from outside besides SSH is tailscaled's own UDP port
  (`CONTROLLER_TS_PORT`, on the host's LAN address) — never the tunnel's.
- Controller → khaos is governed by `CTRL_TO_KHAOS` only, and only from `ctl`'s address;
  remote access hops through a host's `ctl`.
- Nothing remote may manage the controller or the node manager — only khaos nodes
  (enforced in `khaos gate` and by the client).
- CoreDNS never resolves outside names (answers SERVFAIL); only `ctl` as a Tailscale
  gateway with direct internet has public resolvers after it. Khaos reaches the
  internet only through the proxy.
- The proxy never connects to private/link-local/CGNAT addresses, whatever the mode.
- Proxy domains: global list = state file (domain, add|del, 20-digit ns time, host id);
  merge = newest per domain (ties: higher host id); tombstones are kept. Sync is
  pull-only from the node manager with the host's sync key; a sync key may ONLY run
  `proxy state` (enforced in `khaos gate`). Local list is never synced.
- All node and proxy changes go through the node manager, the host's own too (via
  `docker exec` into `khaos gate`, caller `KHAOS_CALLER=host:<user>`); only
  `manager start/stop/logs/status` act directly. An SSH caller can never pass as the host.
- A client reaches a node manager over SSH only with the host key recorded for it
  (`khaos host add|import`, `~/.config/khaos/known_hosts`, `HostKeyAlias=khaos-h<ID>`,
  strict checking): never trusted on first use.
- A caller states its khaos version first (`--khaos-version V`, `version.Stated`); the gate
  refuses another X.Y, or none, before anything else (`version.Compatible`).
- Arguments to the node manager are never parsed by a shell (no eval, no
  SSH_ORIGINAL_COMMAND).
- Bind-mount paths for node data must be identical on host and in the manager
  (`$STATE_DIR` mounted at the same path).
- Mounts: host folders only from the host (`KHAOS_TRUST=host`, set only
  by `khaos gate`), only under `MOUNT_ROOTS`, and mount options are always built by
  khaos (`internal/node`; never passed through). Targets only `/mounts/<name>` and the workspace
  volume's `/workspace/data`. Volume data lives only in `$STATE_DIR/volumes`; `--purge`
  never deletes volumes. Never mounts on `ctl` or the node manager (except the manager's
  read-only `MOUNT_ROOTS`). Labels on the node are the only record of its mounts.
- Credentials: long-lived tokens/API keys only, stored per host in
  `$STATE_DIR/creds` (root-only, written only by the node manager); copied into khaos
  nodes with `docker exec -u <user>` from stdin (never mounted, never written into a
  node's home from the host). The login container and `--to`/`share` are host-only.
- Trust groups: off by default; a node is in at most one (label
  `khaos.trust-group=G[:lead]`, the only record). Trust keys are made in the node as its
  user; only public keys leave it (`$NODES_DIR/<n>/trust-key.pub`). Other nodes' keys go
  only into the root-owned, read-only `/etc/ssh/trust/<user>` (rendered by the node
  manager, never the user's `~/.ssh`), each with `from=` the other node's host's khaos
  /24, `restrict` and `command="herdr-core connect"`; host keys pinned, no TOFU. Members
  reach members; a lead reaches members and nobody reaches it. No node may gain
  credentials through trust (members equal, a lead ⊇ members): refused on node add,
  cred set and import. Cross-host links only by a client through both node managers
  (`trust-group link`), as snapshots — never by a node manager or a sync key.
- hc: its server starts with the node (login user, /workspace, login
  environment); the pinned binary is never replaced in a node.
- Secrets (credentials, Tailscale auth keys) are never in an argv (`/proc/*/cmdline`
  is world-readable on the host), a log or output: they travel in the NUL arguments,
  `khaos gate` redacts them and moves them into env (`KHAOS_CRED_VALUE`,
  `KHAOS_TS_AUTHKEY`); `tailscale up` gets `--auth-key=file:PATH`.
- Scripts are `set -euo pipefail`; keep them idempotent (`up`/`apply` re-runnable).

## Working here
- This dev container uses Docker-in-Docker: `make up/test/demo/down` change networking
  inside the container only. Never run `khaos-setup.sh` against a real host from here.
- `CONF` points at `.devcontainer/khaos.dev.conf` (STATE_DIR=/etc/khaos-dev).
- `khaos` is Go (docs/adr/0002, its Standards apply): `cmd/`, `internal/`, every command
  declared once in the table in `internal/cli`; on a host `bin/khaos` (the tests run it
  as `./bin/khaos`), in a controller `khaos`. The node manager's gate is
  `khaos gate` (`internal/gate`: a rule changes with its row in `rules_test.go`); it
  reads khaos.conf with `internal/conf`, never a shell. A node manager's command
  (`Command.Manager`: `volume`, `trust-group`, `proxy`, `node`, `controller`, `cred`)
  runs in the gate's process. From a command line, the client (`internal/cli/client.go`)
  sends it there: this host's node manager with `docker exec` into its gate, refused
  if its `khaos version` isn't this `bin/khaos`'s (`make images` builds both; `make
  hostbin`: only `bin/khaos`), other hosts' over ssh (`internal/ssh`), only with their
  recorded host keys (`internal/cli/hosts.go`). The client reads
  what the node manager can't (key and value files, `--github`, the terminal), and on
  the host does what it can't: `proxy start`'s khaos.conf lines and `khaos-setup.sh
  apply`, `controller start` from `CONTROLLER_*` (and the firewall), `cred login|share`,
  `--ssh-config` (`internal/sshconfig`); `trust-group link|unlink` are the client's.
  `manager` and `controller status` run on the host (`Command.Run`, `internal/manager`,
  `internal/controller`). The node manager's main process is `khaos sync` (the proxy
  domains). Which credentials a node gets is `internal/grant` (cred, trust and node
  share it; a command group imports no other: `internal/cli` composes them, e.g. node
  add and remove with trust, volume and cred; the login container with node and proxy;
  the controller and the node manager with node). Go runs in Docker only: `make unit`,
  `make bin`; versions are pinned in `images/khaos-bin/Dockerfile` (Go) and the
  Makefile (golangci-lint).
- The command reference, `docs/reference/commands.md`, is generated from the command table:
  after changing a command, `make docs` (`make lint` checks it's current, that the docs'
  links resolve, and that every user page is reachable from the README).
- Before finishing a change: `make lint` (and `make unit` for Go), for networking changes `make test`
  (and `make demo` for khaos / node manager changes).
  One suite alone: `make suite SUITE=<name>`; each suite in `tests/` sets up what it
  needs, so it runs on its own.
- Releases (docs/adr/0002, step 9): khaos on `vX.Y.Z` tags on main (`release.yml`:
  infrastructure images to ghcr.io by digest into the binaries, SHA256SUMS signed with
  minisign — `release/minisign.pub`, also in `install.sh` — cosign keyless; a dry run on
  pull requests that touch it). `install.sh` never installs unverified (`tests/install.sh`).
  `khaos-node` on its own line, `node-YYYY.MM.DD[.N]`
  tags, made by the workflow after a khaos release and a merge changing `images/khaos-node/`
  (`.github/workflows/node-release.yml`: amd64+arm64 to ghcr.io, cosign keyless,
  a GitHub release never marked latest). `khaos.node-interface` (on khaos-base, cleared on
  the controller and node manager) changes only on an incompatible change to what khaos
  relies on in a node; `khaos.tool.*` are the pinned versions, bumped by a weekly pull
  request (`node-pins.yml`, `images/khaos-node/pins.sh`; `tests/pins.sh` tests it).
- Images: a release build of khaos knows its infrastructure images (`internal/version`:
  registry and digests, set at link time by the khaos-bin build's REGISTRY and DIGESTS)
  and runs them by digest, pulling what's missing (`docker.Ensure`); a development build
  runs `make images`'s `khaos-*:latest`. khaos.conf's `*_IMAGE` overrides are for
  development. `khaos version --images` lists them (khaos-setup.sh takes WG_IMAGE from it).
- CI (`.github/workflows/ci.yml`): `make lint` on every push; `make test`, `make demo-core`
  and each suite as its own job on pull requests to main and on main, straight on
  GitHub-hosted runners (throwaway VMs, the one place besides this container where the
  sandbox may run). A new suite goes into `SUITES` (Makefile) and the CI matrix; a new
  image into `make images` and `docker-bake.hcl` — `make lint` checks both.
- WireGuard/multi-host paths can't be fully tested in one container; reason about
  them carefully and say what wasn't tested.
- Write tests for everything new or changed
- Be meticulous
