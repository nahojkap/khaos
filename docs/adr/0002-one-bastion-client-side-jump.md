# ADR 0002: One bastion for outside access; the jump host is set on the client

- **Status:** Accepted; amended by [ADR 0006](0006-every-peered-host-is-a-gateway.md)
  (every host with peers is a Tailscale gateway: the bastion may be any host's `ctl`,
  and other hosts no longer depend on its tunnels)
- **Date:** 2026-11-20

## Context

From outside khaos (a laptop on the tailnet, or a machine reaching a published bastion
port), every SSH connection to a node or a node manager has to jump through a
controller. Until now the jump host came from the **target host's** `khaos.conf`
(`SSH_JUMP`):

- `node info` printed it in the ssh config snippet.
- `--ssh-config` asked the target host's node manager for it (`jump=` in
  `node info --machine`).

That went wrong in practice:

- In the usual set-up there's one Tailscale gateway or published bastion. Through the
  WireGuard tunnel, its controllers already reach every host's nodes and node managers
  (`CTRL_TO_KHAOS` allows any host's controllers; CoreDNS forwards every peer's names).
  So the right jump depends on **where you connect from**, not on which host the node
  is on.
- `SSH_JUMP` had to be set identically on every host, and nothing checked it. A host
  without it produced entries with only a commented example
  (`# ProxyJump admin@host1.example.com:2222`), which got copied and mistyped.
- The node manager reads `khaos.conf` through a single-file bind mount. Editing the file
  by hand (most editors replace it) isn't seen until the manager restarts, so a newly
  set `SSH_JUMP` didn't show up either.
- `-H` from outside needed `-J` on every call, separately from the ssh config.

## Decision

1. **The jump host is a client setting.** On the machine you connect from, set
   `KHAOS_JUMP=user@bastion[:port]` (e.g. in your shell profile), or pass `-J`, which
   overrides it. `khaos-nodes.sh` uses it for:
   - reaching node managers (`-H`), as `-J` did before;
   - the `ProxyJump` of every `--ssh-config` entry, whatever host the node is on.
     Exception: a bastion that publishes SSH on its host's port (`--publish`) is
     connected to directly, with no jump, as before.
2. **No jump inside khaos.** In a controller (`KHAOS_HOST` set) and on a khaos host,
   `KHAOS_JUMP` is ignored: controllers reach nodes directly, and a host reaches the node
   managers through the tunnel ([`-H` on a host](#-h-on-a-host)). An explicit `-J` still
   applies everywhere.
3. **No jump set:** the entry gets no `ProxyJump`. Its comment says how to add one: set
   `KHAOS_JUMP` and re-run, or add `ProxyJump` by hand. It no longer contains an example
   address.
4. **`SSH_JUMP` is retired.** Hosts no longer hand out a jump; `node info --machine`
   drops `jump=` and `jumpkey=`. A leftover `SSH_JUMP` in `khaos.conf` is silently
   ignored (amended 2026-11-20: the warning was dropped, as there's no backwards
   compatibility to keep).
5. **Requirement (documented):** outside access goes through one bastion controller,
   reachable from outside via a Tailscale gateway or a published port. Its host must
   have a working WireGuard tunnel to every other host.

**Amended 2026-11-20:** on a host, `KHAOS_JUMP` is still ignored for `-H`, but it is
used for the `ProxyJump` of `--ssh-config` entries. The entries are for the invoking
user's own `ssh` on the host, which doesn't use CoreDNS: without the bastion the
`HostName` doesn't even resolve. sudo resets the environment, so `KHAOS_JUMP` needs
`sudo --preserve-env=KHAOS_JUMP` (or `-J`).

**Amended 2026-11-20 (2):** on a host, with neither `-J` nor `KHAOS_JUMP`,
`--ssh-config` jumps through that host's controller — since ADR 0003 the one controller,
`ctl` at `<CTRL_PREFIX>.<ID>.3` (`ProxyJump admin@10.21.<ID>.3`). The host reaches it
directly, and it reaches every host's nodes. Its host key comes from the host's own node
state, so it's pinned in `known_hosts` as well. If `ctl` is stopped the entry still gets
the jump, with a warning; only a host without a controller gets no `ProxyJump` (and a
warning). The controller's own entry uses its fixed address and needs no jump. Outside
khaos (a laptop) nothing changes: set `KHAOS_JUMP`, e.g. `admin@ctl.h1.khaos.internal`.

### -H on a host

Unchanged: a host goes to `<CTRL_PREFIX>.<id>.4` through the tunnel, with no jump.

## Consequences

- **One setting, in one place:** the machine you connect from. Hosts need nothing for
  outside access beyond the bastion itself.
- **Single point of entry:** if the bastion's host or its gateway is down, nothing is
  reachable from outside, even hosts that are up. A second bastion is a client-side
  change (another `KHAOS_JUMP`), so it can be added later.
- **The bastion's host key is no longer pinned automatically.** Before,
  `--ssh-config` wrote the key of a bastion published on the target host. Now the
  bastion is usually on another host, so its key can't come from the target host's
  manager. `ssh` asks for it on first use (or use `--ssh-config` on the bastion
  controller itself, which writes its key). A recreated bastion shows "Host key
  verification failed": `ssh-keygen -R <bastion>`, as the README already says.
- Existing `~/.ssh/config` blocks keep working. Re-running `--ssh-config` replaces them
  with the new form.

## Tests

- From the dev container as a non-root "outside" client, with
  `KHAOS_JUMP=admin@<controller IP>`:
  - `-H 1 node list` reaches the manager through the jump;
  - `node add … --ssh-config` writes `ProxyJump` with that jump, and ssh to the node
    works;
  - without `KHAOS_JUMP`, the entry has no `ProxyJump` and no example address;
  - `-J` overrides `KHAOS_JUMP`.
- In a controller, `KHAOS_JUMP` is ignored.
- As root on the host, `-H` ignores `KHAOS_JUMP`; `--ssh-config` with
  `sudo --preserve-env=KHAOS_JUMP` writes its `ProxyJump`, and `-J` too. Without either
  it uses the host's controller and pins its key; with that controller stopped, the
  same `ProxyJump` and a warning.
- Not testable here: a real second host behind the bastion. The jump path to another
  host's node is the same as `-H` from a host (verified on the real hosts) plus
  `CTRL_TO_KHAOS` across the tunnel.
