# ADR 0008: Keep WireGuard between hosts, even though it runs over the tailnet

- **Status:** Accepted
- **Date:** 2026-11-24
- **Related:** ADR 0006 (every peered host is a gateway), ADR 0007 (the tunnel runs over
  the tailnet)

## Context

Since ADR 0007, khaos's WireGuard tunnel between hosts travels over Tailscale, between
the hosts' gateways (`ctl`). Tailscale is itself WireGuard, so the question came up
whether khaos's own tunnel is still needed: the gateways could route the khaos and
controller subnets between hosts directly over the tailnet.

Dropping it would give: no `wg-keys` / `peer add` exchange, no double encryption, an
MTU of 1280 instead of 1220, and no relay NAT in `ctl` (`khaos-ts-nat`).

## Decision

Keep khaos's WireGuard tunnel. Tailscale only carries its encrypted packets between the
gateways; it never carries khaos traffic itself.

Why the tunnel stays:

1. **`ctl` never sees khaos traffic.** The WireGuard keys are on the hosts; `ctl` relays
   only encrypted UDP and can't read, change or inject khaos ↔ khaos traffic. `ctl` is the
   most exposed container (admins log in with sudo, it has internet, it runs tailscaled).
   Without the tunnel it would route khaos traffic itself, and a compromised `ctl` would
   sit in the middle of every cross-host khaos flow.
2. **Khaos stays off the tailnet.** Routing khaos between gateways over Tailscale means
   advertising `10.20.<ID>.0/24`, against the invariant "khaos is never advertised on
   Tailscale". Reach into khaos would then hang on the tailnet's ACLs: one loose ACL, or
   one device accepting routes, and it reaches khaos nodes. Today the tailnet only ever
   sees controller subnets.
3. **The host's firewall stays the one policy.** `KHAOS-FWD` decides cross-host traffic
   (e.g. `CTRL_TO_KHAOS` only from a remote host's `ctl` at `.3`) because packets come out
   of `khaos-wg` with their real source addresses. Through Tailscale subnet routers that
   would need `--snat-subnet-routes=false` and `--accept-routes` on the gateways, and
   ACLs to keep sources honest: the policy would be split between iptables and the
   Tailscale admin console.
4. **The hosts decide who is in the mesh.** A host joins only when the others `peer add`
   its WireGuard key. Without the tunnel, anything that can join the tailnet with the
   right tag gets reach.

The gains from dropping it (above) are convenience and throughput, not security, and
don't outweigh these.

## Consequences

- Two layers of encryption between hosts, and a tunnel MTU of 1220 (ADR 0007).
- Peer lines are still exchanged by hand. If that becomes a burden, reduce the friction
  rather than the layer: e.g. find peers' gateways on the tailnet by their machine name
  (`ctl-h<ID>`), so a peer line needs only the WireGuard and sync keys.
- Revisit only if khaos's isolation stops depending on the points above (for example,
  if khaos traffic is no longer trusted to the host firewall), not for throughput alone.
