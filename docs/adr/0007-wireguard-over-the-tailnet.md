# ADR 0007: The WireGuard tunnel between hosts runs over the tailnet

- **Status:** Accepted; implemented 2026-11-24
- **Date:** 2026-11-24
- **Amends:** ADR 0006 (it rejected running the mesh over the tailnet with tailscaled on
  every host OS; this does it through each host's `ctl` instead)

## Context

Hosts are linked by khaos's own WireGuard full mesh. Each peer's endpoint used to be its
public `host:port`, so every host needed UDP 51820 reachable from the others (or, behind
NAT, at least one side of each pair reachable). That means firewall changes, port
forwards and public addresses: exactly what Tailscale avoids. Since ADR 0006 every host
with peers already runs a Tailscale gateway, `ctl`, with the NAT traversal and DERP
relays that come with it.

Options considered:

- **Relay the tunnel through each host's gateway** (chosen). WireGuard stays the only path
  between khaos networks, and the tailnet only carries its encrypted UDP between `ctl`s.
- Advertise the khaos subnets from the gateways and drop WireGuard: against "khaos is
  never advertised on Tailscale", and the tailnet's ACLs would decide khaos ↔ khaos.
- tailscaled on every host OS, WireGuard endpoints its addresses: against "only `ctl`
  (or a remote client) runs Tailscale" (ADR 0006's reason to reject it).
- A userspace relay (socat and the like) in `ctl`: a process per peer to keep alive, and
  WireGuard would see the relay's address instead of the peer's.

## Decision

A peer's WireGuard endpoint is its `ctl`'s tailnet address (`100.64.0.0/10`, port
`WG_PORT`). The peer line from `wg-keys` carries it (`id|key|100.x:port|sync key`), so
`wg-keys` needs `ctl` logged in. Endpoints that aren't tailnet addresses are refused, as
are two peers with the same address. There is no direct (non-Tailscale) mode.

**The host** (`khaos-setup.sh up/apply`):

- routes each peer's gateway address (`100.x/32`) via its own `ctl` on the controller
  bridge (the source is then the host's controller gateway, `10.21.<ID>.1`); stale such
  routes are removed, and `down` removes them all;
- accepts its WireGuard port only from its peers' gateway addresses, arriving on the
  controller bridge, and drops it from everywhere else;
- clamps TCP over the tunnel to its MTU.

**The gateway** (`ctl`, `khaos-ts-nat`, run by `ts-entrypoint.sh` with kernel
networking, before tailscaled):

- out: `-o tailscale0 -s <host> -p udp --sport WG_PORT` → MASQUERADE (as `ctl`'s own
  `100.x`, keeping the port);
- in: `-i tailscale0 -p udp --dport WG_PORT` to its own address → DNAT to
  `<host>:WG_PORT`, **without** SNAT. WireGuard roams to the address it hears from, and
  replies to it, so the host must see the peer's `100.x`, the address it routes back
  through `ctl`. A masqueraded source (`ctl`'s `10.21.<ID>.3`) would make the host send
  to `ctl` itself once conntrack forgot the flow, and all peers would share it;
- remote clients (tailnet → controller subnet) are masqueraded by these rules, not by
  Tailscale: `tailscale up --snat-subnet-routes=false`, because Tailscale's own SNAT
  (inserted ahead of any rule of ours) would also rewrite the relayed tunnel.

Anything else the host sends towards the tailnet leaves with its own `10.21.<ID>.1`,
which no tailnet peer accepts: only the WireGuard socket gets out as the gateway, and
only its port gets in.

**MTU:** Tailscale's interface is 1280; WireGuard over IPv4 adds 60 bytes, so the tunnel
and the khaos network use `WG_MTU=1220`. The controller network keeps Docker's MTU,
because `ctl`'s own Tailscale packets (1280 plus their header) leave through it, and so
do the tunnel's packets on their way to `ctl`; TCP over the tunnel is clamped to its MTU
(`TCPMSS --clamp-mss-to-pmtu`, first in `KHAOS-FWD`).

## Consequences

- No host needs an inbound port, a port forward or a public address; hosts behind NAT
  just work (Tailscale traverses, or relays through DERP).
- The tunnel depends on both gateways: `ctl` down (or logged out) means that host's
  tunnels are down. WireGuard keeps retrying, so they come back on their own.
- Packets between hosts are encrypted twice, and the MTU is 1220: lower throughput than
  a direct WireGuard link.
- The tailnet's ACLs must let the gateways reach each other on UDP `WG_PORT`.
- **No Tailscale inside the tunnel.** Each gateway offers its controller address
  (`10.21.<ID>.3`) to the tailnet as a direct path, and the tunnel routes controller
  subnets between hosts: Tailscale would pick that path, and its packets would go into
  WireGuard, over Tailscale, into WireGuard… without end (seen on real hosts: `tailscaled`
  and `wg-crypt-khaos-wg` busy as soon as the tunnel was up). The host drops UDP between
  its `ctl` and the peers' `ctl`s across the tunnel, both ways, ahead of the conntrack
  accepts; `ctl` needs none (SSH, ping, DNS through its own CoreDNS). Tailscale then
  uses the internet path or DERP — for hosts behind the same router usually DERP, which
  ADR 0009 fixes.
- A gateway with userspace networking (no `/dev/net/tun`) can't relay; it warns.
- A host OS running Tailscale itself can take the tunnel's packets past `ctl` (its
  policy routes win); `wg_up` warns, and `peer list` shows `(now …)` when a peer was
  heard at another address.
- A gateway whose tailnet address changes (machine deleted, logged in again) needs a new
  `wg-keys` line on the other hosts.
- `khaos-setup.sh test` checks that `ctl` relays the tunnel and that each peer's gateway
  is routed through it.

## Tests

- `tests/wg-relay.sh`: two stand-in hosts, each behind a stand-in gateway running the
  real `khaos-ts-nat`, over a Docker network with Tailscale's MTU in place of the tailnet:
  the tunnel both ways, full-size packets with DF, each side's endpoint is the other's
  gateway address and port, remote clients masqueraded, other traffic not masqueraded,
  other ports not relayed, idempotent rules.
- `tests/gateway.sh`: endpoints that aren't tailnet addresses refused (peer add, apply);
  a duplicate address refused; `wg-keys` needs a logged-in gateway; `apply` with a peer
  routes its gateway via `ctl`, opens the port only to it, clamps TCP, sets the MTU;
  moving the peer drops the old route; `test` checks the route and the relay; `apply`
  without peers removes it all.
- `make demo`: a gateway `ctl` has the relay rules and runs `tailscale up` with
  `--snat-subnet-routes=false`.

## Not tested in the sandbox

Real Tailscale between real hosts: NAT traversal, DERP, the tailnet's ACLs, the actual
`tailscale0` (a stand-in is used), and `wg-keys` with a logged-in gateway.
