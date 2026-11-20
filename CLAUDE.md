# khaos

Bash + Docker tooling for a three-tier Docker network that can span several hosts.

## Invariants — don't break these
- Khaos never reaches the internet, never initiates to controllers, never is advertised
  on Tailscale. Only controllers run Tailscale; a gateway refuses to start on khaos.
- Controller → khaos is governed by `CTRL_TO_KHAOS` only; remote access hops through a
  controller.
- Nothing remote may manage controllers, gateways or the node manager — only khaos
  nodes (enforced in `nodemgr-run` and by `khaos-nodes.sh`).
- CoreDNS never resolves outside names (answers SERVFAIL); only the Tailscale gateway
  has public resolvers after it. Khaos reaches the internet only through the proxy.
- The proxy never connects to private/link-local/CGNAT addresses, whatever the mode.
- Proxy domains: global list = state file (domain, add|del, 20-digit ns time, host id);
  merge = newest per domain (ties: higher host id); tombstones are kept. Sync is
  pull-only from the node manager with the host's sync key; a sync key may ONLY run
  `proxy state` (enforced in `nodemgr-run`). Local list is never synced.
- All node and proxy changes go through the node manager, the host's own too (via
  `docker exec` into `nodemgr-run`, caller `KHAOS_CALLER=host:<user>`); only
  `manager start/stop/logs` act directly. An SSH caller can never pass as the host.
- Arguments to the node manager are never parsed by a shell (no eval, no
  SSH_ORIGINAL_COMMAND).
- Bind-mount paths for node data must be identical on host and in the manager
  (`$STATE_DIR` mounted at the same path).
- Scripts are `set -euo pipefail`; keep them idempotent (`up`/`apply` re-runnable).

## Working here
- This dev container uses Docker-in-Docker: `make up/test/demo/down` change networking
  inside the container only. Never run `khaos-setup.sh` against a real host from here.
- `CONF` points at `.devcontainer/khaos.dev.conf` (STATE_DIR=/etc/khaos-dev).
- Before finishing a change: `make lint`, and for networking changes `make test`
  (and `make demo` for khaos-nodes / node manager changes).
- WireGuard/multi-host paths can't be fully tested in one container; reason about
  them carefully and say what wasn't tested.
- Write tests for everything new or changed
- Be meticulous
