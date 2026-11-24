# ADR 0006: Every host with WireGuard peers is a Tailscale gateway

- **Status:** Accepted; implemented 2026-11-23; amended by ADR 0007 (the tunnel runs over the tailnet)
- **Date:** 2026-11-23
- **Amends:** ADR 0002 (one bastion), ADR 0003 (one controller per host)

## Context

Hosts are linked by khaos's own WireGuard full mesh (`khaos-setup.sh peer add`). Remote
clients reach khaos through Tailscale, but only via hosts whose `ctl` is a gateway
(`CONTROLLER_TAILSCALE=1`), which was optional. In practice that meant one gateway, the
bastion (ADR 0002): every other host was reachable from outside only through the
bastion host's WireGuard tunnel to it. Two overlays with different reach made it hard to
say what was reachable from where, and the bastion host's tunnels were a single point
of failure for outside access.

Options considered:

- **Every peered host is a gateway** (chosen). Keeps the mesh; no invariant changes.
- Run the mesh over the tailnet (WireGuard endpoints = Tailscale addresses): needs
  tailscaled on every host OS, against "only `ctl` (or a remote client) runs Tailscale".
- Replace the mesh with Tailscale: cross-host khaos traffic would need khaos subnets on
  the tailnet, against "khaos is never advertised on Tailscale".

## Decision

A host with any WireGuard peer (`WG_PEERS` in `khaos.conf` or the peers file) must have
`CONTROLLER_TAILSCALE=1`. A single host without peers may still run without Tailscale.

Enforced where it can go wrong:

- `khaos-setup.sh peer add` refuses before writing anything; `up` and `apply` refuse
  while the host has peers. `peer remove` always works (it only removes reach).
  `wg-keys` warns.
- `khaos-nodes.sh controller start` refuses (on the host, and again in the node manager,
  which sees the same peers file).
- `khaos-setup.sh test` fails if a host with peers has a `ctl` that isn't a gateway
  (`khaos.tailscale=1` label).

Each host checks only itself: every host runs the same scripts, so a mesh of hosts that
pass is a mesh of gateways. Order when adding a host: make it a gateway
(`CONTROLLER_TAILSCALE=1`, `controller start`), then exchange `peer add` lines.

## Consequences

- From the tailnet, every host's controller subnet is routed directly (once its route is
  approved in the admin console): node managers are reachable without a jump, and any
  host's `ctl` can be the jump host. `KHAOS_JUMP` (ADR 0002) stays a client setting; it
  may now be any `ctl`, and losing one host's tunnels no longer cuts off outside access
  to the others.
- Every host needs internet for Tailscale: `CONTROLLER_INTERNET=1`, or the edge proxy.
- Each host's route needs approving, and split DNS for `khaos.internal` can point at any
  host's CoreDNS (`10.21.<ID>.2`): it forwards the other hosts' zones over the mesh.
- WireGuard remains the only path between hosts; gateways don't accept each other's
  routes (`--accept-routes=false`).

## Not tested in the sandbox

The sandbox is one host without a tailnet: only the refusals and the `test` check are
tested (`tests/gateway.sh`), not a mesh of gateways.
