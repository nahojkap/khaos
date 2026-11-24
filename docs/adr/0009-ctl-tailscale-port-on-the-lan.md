# ADR 0009: Offer the host's LAN address as a direct path to ctl's tailscaled

- **Status:** Accepted; implemented 2026-11-24
- **Date:** 2026-11-24
- **Related:** ADR 0007 (the tunnel between hosts runs over the tailnet, between the
  gateways), ADR 0008 (WireGuard stays)

## Context

Since ADR 0007 the hosts' WireGuard tunnel travels between their gateways (`ctl`) over
Tailscale. On two real hosts behind the same home router (a Netgear R7800), the gateways
talked through a Tailscale relay (DERP, Helsinki, ~57 ms), never directly:

- Each `ctl` sits behind its host's NAT (khaos's own MASQUERADE for
  `CONTROLLER_INTERNET=1`). The only local address its tailscaled sees, and offers, is
  `10.21.<ID>.3`, which the other host reaches only through the khaos tunnel. That path
  is dropped on purpose (ADR 0007: Tailscale inside the tunnel is a loop).
- Both hosts then have the same public address (`tailscale netcheck`: UDP fine, an easy
  NAT, no port mapping), so a direct path means sending to the router's public address
  and back in: hairpinning. Consumer routers, the R7800 included as far as we could find,
  reflect only static port forwards, not the dynamic UDP mappings Tailscale needs.
- UPnP / NAT-PMP wouldn't help either: tailscaled asks its default gateway, which is the
  host's Docker bridge, not the router.

The relay works, but every packet between two machines a few metres apart goes abroad,
over TCP, at higher latency and CPU cost.

Options considered:

- **Publish tailscaled's UDP port on the host's LAN address and have tailscaled offer
  that address** (chosen).
- Turn on NAT loopback in the router: not available (see above), and outside khaos.
- Route the LAN between the `ctl`s some other way (the host's LAN address in ctl, a
  macvlan): `ctl` would sit on the LAN, against "nothing else on the controller network"
  and the firewall being the host's.
- Run the WireGuard tunnel directly over the LAN when hosts share it: a second transport
  with its own endpoints and firewall rules, against ADR 0007's single path.
- Static endpoints from tailscaled's config file (`StaticEndpoints`): tailscaled would be
  configured from a file instead of `tailscale up`, which the entrypoint relies on.

## Decision

`CONTROLLER_TS_PORT` (empty: off), with `CONTROLLER_TS_ADDR` (empty: the source address
of the host's default route, looked up on the host at `controller start`):

- **ctl:** tailscaled listens on `--port=CONTROLLER_TS_PORT`, and gets
  `TS_DEBUG_PRETENDPOINT=<ADDR>:<PORT>`, which it adds to the endpoints it offers the
  tailnet, as an explicitly configured endpoint (`ts-entrypoint.sh`, gateway mode only).
- **The host:** Docker publishes `ADDR:PORT/udp` to ctl's `PORT` (that address only, not
  `0.0.0.0`). `khaos-setup.sh` lets in UDP to ctl's `PORT` only when it was DNAT'ed from
  outside the host's Docker networks (`! -i br-+`, `--ctstate DNAT`), as for
  `CONTROLLER_PUBLISH`. The firewall stamp (`$STATE_DIR/controller.rules`) includes the
  port, so `controller start` re-applies the firewall when it changes.
- **Checks:** needs `CONTROLLER_TAILSCALE=1` and `CONTROLLER_INTERNET=1` (through the
  proxy there's no UDP); not `WG_PORT` (both are UDP ports on the host); the address must
  be an IPv4 address of this host, and not 0/8, 127/8, multicast, the tailnet
  (`100.64.0.0/10`) or a khaos/controller/edge address.
- **`controller status`** shows `ok lan …` when the port is published and let in, `xx`
  when not; ctl's settings include the address, so a changed LAN address shows as stale
  settings (`controller start` recreates ctl).

The other host's `ctl` reaches `ADDR:PORT` over the LAN (it goes out through its own
host's masquerade, as for the internet), never through the tunnel.

## Consequences

- Hosts on the same LAN connect directly; `controller status` shows
  `direct to <LAN address>:<PORT>`.
- A router may forward `PORT` from the internet to the host; then hosts elsewhere can
  connect directly even from behind a hard NAT. Several hosts behind one router each need
  their own port for that.
- `ctl`'s tailscaled is reachable on the LAN at that port. It only speaks WireGuard and
  Tailscale's disco protocol, both authenticated; the khaos tunnel's port (`WG_PORT`)
  stays closed, and nothing else on ctl is published.
- `TS_DEBUG_PRETENDPOINT` is a debug knob: the Tailscale source calls it temporary
  ("probably promote this to the config file", tailscale/tailscale#12578). If it goes,
  the direct path goes and the relay is back (nothing breaks); move to the config file's
  `StaticEndpoints` then.
- A DHCP-assigned LAN address can change; `controller status` then reports stale
  settings, and `controller start` picks up the new one. A reserved address (or
  `CONTROLLER_TS_ADDR`) avoids it.

## Tests

`tests/ts-lan.sh`: the checks (controller_check, the host, khaos-setup.sh, the image's
entrypoint); a gateway with the setting: published on the address only, tailscaled on the
port with the endpoint in its environment, listening; the firewall rule and stamp; UDP
from another Docker network reaches ctl on that port and on no other; `controller
status`'s lines, a missing firewall rule, a changed address; back to no port, no rule.

## Not tested in the sandbox

Real Tailscale: that peers pick the offered endpoint and switch from DERP to direct.
