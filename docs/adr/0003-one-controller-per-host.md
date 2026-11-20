# ADR 0003: Exactly one controller per host

- **Status:** Accepted
- **Date:** 2026-11-20

## Context

Until now a host could run any number of controllers: `node add NAME --controller`, a
Tailscale gateway (`--tailscale`, its own container), a published bastion (`--publish`),
or any container someone attached to the controller network by hand (the example
`compose.yaml` did). Each of them got the controller rights (`CTRL_TO_KHAOS`,
`CTRL_TO_EDGE`, `CTRL_TO_HOST`), which were granted to the whole controller subnet.

That made several things vague or wrong:

- Which controller is "the" bastion or jump host had to be picked (`--ssh-config` took
  the first running one by name).
- Rights followed the subnet, not a container: the node manager (which holds the Docker
  socket) and any stray container on the controller network could reach khaos.
- The node manager told a controller from a khaos node by its running container's label.
  If a controller's container was gone, a remote caller could `node remove NAME --purge`
  its keys, or `node add NAME` a khaos node with that name and their own keys — keys a
  later re-creation of the controller kept.
- Internet access and published ports were per-IP lists (`CTRL_INTERNET_IPS`,
  `PUBLISHED_TO_CTRL`) that `node add` appended to `khaos.conf`.

## Decision

Every host has **exactly one controller: `ctl` at `<CTRL_PREFIX>.<HOST_ID>.3`**, named
`ctl.h<ID>.khaos.internal`. Never more, and never none while the host has khaos nodes.

1. **Fixed name and address.** `ctl` and `.3` aren't configurable (like the node manager
   at `.4`). Docker refuses a second container with the same name or address, so two
   can't exist even if two commands race. Other hosts and clients can rely on it.
2. **Created by the node manager, from `khaos.conf`.** `khaos-nodes.sh controller apply`
   (host only, through the node manager like every node change) creates or updates it
   from `CONTROLLER_*` settings in `khaos.conf`. It's idempotent: it recreates the
   container only when its settings or image changed (`--replace` forces it), keeps its
   host key and keys, and starts it if stopped. `khaos-setup.sh up` doesn't create it
   (networking only; it runs at boot before images or keys exist).
3. **Tailscale gateway and bastion are modes of `ctl`**, not separate containers:
   `CONTROLLER_TAILSCALE=1` (gateway), `CONTROLLER_PUBLISH=<host port>` (its SSH on the
   host), `CONTROLLER_INTERNET=1` (direct internet). `node add --controller`,
   `--tailscale`, `--ts-*` and `--publish` are gone, and so are `CTRL_INTERNET`,
   `CTRL_INTERNET_IPS` and `PUBLISHED_TO_CTRL`.
4. **The name is reserved.** `ctl` can't be a node name or alias. Remote callers can
   never touch it, whether or not its container exists; the host changes it only with
   `controller apply/remove` (its keys also with `node keys ctl`).
5. **Never none.** A khaos node can't be added while `ctl` doesn't exist, and
   `controller remove` is refused while khaos nodes exist (it's for tearing a host
   down). `ctl` runs with `--restart always`; `node list` warns when it's missing or
   stopped; `khaos-setup.sh test` checks that exactly one controller runs at `.3`.
   Root can still `docker rm -f ctl` — the rule is enforced by these gates and checks,
   and `controller apply` restores it exactly.
6. **Rights belong to `ctl`, not the subnet.** `CTRL_TO_KHAOS`, `CTRL_TO_EDGE` and
   `CTRL_TO_HOST` apply to the source `<CTRL_PREFIX>.<ID>.3` only, locally and from each
   peer over WireGuard. Controller network ↔ controller network (node managers, `-H`,
   proxy-domain sync) stays subnet-wide.
7. **Remote clients aren't controllers.** A laptop, or the controller image with
   `TS_MODE=remote`, is a *remote client*: it reaches node managers and `ctl` through a
   gateway, and khaos by hopping through `ctl`. In `remote` mode the image refuses to
   start on a khaos controller network.

`--ssh-config` on a host jumps through `ctl` (ADR 0002, amendment 2).

## Consequences

- One jump host per host, at a known name and address: `KHAOS_JUMP=admin@ctl.h1.khaos.internal`.
- The node manager and stray containers on the controller network can't reach khaos,
  the edge or the host.
- A gateway and the admin bastion are now the same container: the one holding SSH
  access to khaos is also on the tailnet (and on the internet, with
  `CONTROLLER_INTERNET=1`). Tailscale still never advertises khaos; in kernel mode the
  `KHAOS-TS` chain drops tailnet → khaos, in userspace mode khaos simply isn't routed.
- `controller apply` after a settings change recreates `ctl`, which ends SSH sessions
  (Tailscale state persists in `$STATE_DIR/nodes/ctl/tailscale`).
- No migration: existing controllers and gateways are removed by hand, then
  `controller apply` (see the README).

## Tests

`make demo` (one host): exactly one controller after `controller apply`; a second
`apply` changes nothing; `--replace` keeps the host key; `node add ctl`,
`--alias ctl` and the removed options are refused; a stray container on the controller
network blocks `apply` and can't reach khaos; remote callers can't touch `ctl` even
when its container is gone; a khaos node can't be added before `ctl` exists, and `ctl`
can't be removed while khaos nodes exist; published SSH works; a Tailscale-mode `ctl`
has the gateway settings (not logged in). `khaos-setup.sh test` checks the controller
section.

Not testable in one container: the per-peer WireGuard rules (another host's `ctl`
reaching local khaos while its node manager can't), a real Tailscale login and routes,
a published port from a real outside network, and `--restart always` across a Docker
daemon restart.
