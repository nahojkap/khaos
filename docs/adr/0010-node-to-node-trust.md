# ADR 0010: Trust groups — khaos nodes that may drive each other's terminals

- **Status:** Proposed
- **Date:** 2026-11-25
- **Depends on:** ADR 0003 (one controller per host; `ctl` and the node manager are
  never khaos), ADR 0004 (labels as the record, mounts built by khaos-nodes.sh),
  ADR 0005 (agent credentials in the node's home). **Amends ADR 0005**'s "a khaos node
  is not trusted by other nodes": still true, except between members of one trust group.
- **Related, not part of this ADR:** the node entrypoint starting the hc server at node
  start (as the login user, in `/workspace`, login environment), so a peer always finds
  a running server instead of starting one tied to its SSH connection.

## Context

khaos-node ships herdr-core (`hc`). On one node, `hc machine add b` runs
`ssh b hc connect` and attaches to b's hc server; from then on `hc ls` lists b's
terminals next to the local ones (`b/t1`), and the node can read them, send input and
start new ones (`hc run --on b CMD`). The ask: when adding nodes, make them able to do
this to each other — "bi-directional trust/hc connectivity".

What's there and what's missing (verified in the dev container):

- **The network already allows it.** khaos ↔ khaos is open on one host (Docker's
  default, `khaos-setup.sh`: same bridge → `RETURN`) and across hosts over WireGuard
  (khaos /24 → khaos /24, both directions). Names resolve as `<name>` (local) and
  `<name>.h<ID>` (any host). Nothing in this ADR touches the firewall.
- **SSH auth is missing.** sshd reads `/etc/ssh/authorized_keys/%u` (root-owned,
  mounted read-only from `$NODES_DIR/<node>/authorized_keys`, managed by
  khaos-nodes.sh) and then `.ssh/authorized_keys` in the login user's own home.
  Nodes have no keys of their own and no `known_hosts` for each other.
- With a key put in by hand, `hc machine add b` works and does all of the above. A link
  is one-way (a controls b); both directions need two links.
- hc attaches to an already running server on the target (same user, same session);
  without one, `hc connect` starts one that ends with the SSH connection — hence the
  related entrypoint change.
- `docker exec` runs with umask 0000; sshd's `StrictModes` rejects a world-writable
  `authorized_keys` or `.ssh`.

The hard part is what an SSH login means. **SSH from a to b gives a everything b's login
user has:** b's `/workspace`, its home with the agent credentials
(`~/.config/khaos/agents.env`, ADR 0005), its browser logins, root if b has sudo
(the default), and whatever b itself can reach — including its own trust links, so
trust is **transitive**. Two-way trust between a and b makes them one trust domain:
whoever compromises one has both. A narrower SSH interface doesn't change that: the hc
protocol itself starts arbitrary commands in new terminals, so "may use hc on b" is
"may run anything on b as its user".

Constraints from the invariants:

- All node changes go through the node manager; labels on the node are the record.
- Nothing remote may manage the controller or the node manager; the sync key may only
  run `proxy state`; a remote node manager must not be able to grant itself (or its
  host's callers) access to another host's nodes.
- Controller → khaos is `CTRL_TO_KHAOS` from `ctl` only; khaos never initiates to
  controllers.
- Secrets never in an argv, a log or output.
- Scripts idempotent.

## Decision

### Model: trust groups, a full mesh, off by default

| Option | Shape | Verdict |
|---|---|---|
| **Hub** — one lead drives workers, one-way | `--trust-lead L` on workers | Least privilege for an orchestrator, but not what was asked: workers can't see each other or the lead. Possible later as a role inside a group (open question 1). |
| **Per-pair links** — `--trust NODE` | arbitrary graph | Misleading: a→b and b→c means a reaches c through b, which no record shows. Many links to keep consistent across `--replace`/remove. |
| **Group by tag** (as agent scopes) | `--tag ai` grants trust | Rejected: tags pick nodes for credentials; tagging a node for an API key must not silently make it part of a trust domain. |
| **Trust group** — own label, full mesh | `--trust-group G` | **Chosen.** Bi-directional by construction, and the record says exactly what the trust domain is: the group. |

- A node is in **at most one** trust group: a node in two groups would bridge them
  (transitive trust again), so the group would no longer be the trust domain.
- Every member may log in to every other member (hc only, below). There is no
  one-way or partial membership in this ADR.
- **Off by default.** A node without `--trust-group` gets nothing new: no key, no
  mount, no `known_hosts`, and no other node's key in its files.
- The name: `G` matches the tag syntax (lowercase letters, digits, `-`, 1–32). The
  feature is called "trust group" to keep it apart from `KHAOS_TRUST` (who called the
  node manager) and from WireGuard peers (`peer add`).

### CLI

```bash
khaos-nodes node add a --key-file id.pub --trust-group dev    # a joins dev on this host
khaos-nodes node add b --key-file id.pub --trust-group dev    # a and b now trust each other
khaos-nodes node add b --replace --no-trust-group             # b leaves (live for a)
khaos-nodes trust-group list [G]          # members (local and linked), key fingerprints, state
khaos-nodes trust-group apply [G]         # re-render the files from the records (idempotent)
khaos-nodes trust-group rekey NODE        # new key in NODE, then apply
khaos-nodes -H 1,2 trust-group link dev   # dev on host 1 and dev on host 2: one group
khaos-nodes -H 1,2 trust-group unlink dev
```

- `--trust-group G` on `node add`: kept on `--replace` unless given again or cleared
  with `--no-trust-group` (only with `--replace`), like tags. Docker labels can't change
  on a running container, so joining or leaving with an existing node is a
  `--replace` of **that** node only; the other members are updated live.
- `node info` shows `trust-group: dev (3 members: a, b, c.h2)`, `--machine` adds
  `trust_group=`; `node list` gets a short column.
- `trust-group export G` (read-only) and `trust-group import G --host ID …` are the two
  halves of `link`; they're node-manager commands, not meant to be typed.

### Keys: generated in the node; only the public key leaves it

When a node joins (and on `rekey`), the node manager runs a fixed script in it with
`docker exec -u <user> -w / <node> sh -c "$TRUST_KEYGEN"`:

```sh
umask 077; h=$(getent passwd "$(id -u)" | cut -d: -f6); k=$h/.ssh/khaos_trust_ed25519
mkdir -p "$h/.ssh"; [ -f "$k" ] || ssh-keygen -q -t ed25519 -N '' -C "khaos-trust" -f "$k"
cat "$k.pub"
```

The manager validates the output (one `ssh-ed25519` line, the key regex already used
for `--key`) and stores it as `$NODES_DIR/<node>/trust-key.pub` (root, 0644). That copy
is the record; the node's own `.pub` is never read again until a `rekey`.

Why not generate it in the manager and copy it in (as agent credentials are)?

- The private key is the only secret here, and **it never exists outside the node**:
  not in `$STATE_DIR`, not in a pipe through the manager, not in a backup of the host's
  state. There is nothing to redact, nothing that can end up in an argv or a log.
- Whoever can use it is whoever can be the node's login user — exactly who could use
  it anyway (the key has to be readable by that user for `ssh` to use it).
- The home is kept on the host, so the key survives `--replace` and image updates;
  `--purge` deletes it with the home.
- A compromised node could report a key of its own choosing. That gives it nothing it
  doesn't have: it is already a member.

Written as the login user with `umask 077` (`docker exec` starts with 0000), so
`StrictModes` and ssh's own permission checks are satisfied, and a symlink in the home
can only point the write somewhere inside the node (as for `agents.env`).

### What the other members accept: a root-owned file, never `~/.ssh/authorized_keys`

Each member gets a second read-only mount, built by khaos-nodes.sh like the existing
ones: `$NODES_DIR/<node>/trust/` → `/etc/ssh/trust/` (root, 0755; files 0644, replaced
with a temp file and `mv`, so they change live, like the authorized keys). The image's
`sshd_config` becomes:

```
AuthorizedKeysFile /etc/ssh/authorized_keys/%u /etc/ssh/trust/%u .ssh/authorized_keys
```

`/etc/ssh/trust/<user>` has one line per **other** member:

```
from="10.20.2.0/24",restrict,command="herdr-core connect" ssh-ed25519 AAAA… khaos-trust:c.h2
```

- **Not in the user's `~/.ssh/authorized_keys`:** a member can't widen trust (add
  another node) or hide it; `trust-group apply` is the whole truth and removal is
  definitive. (The user can still add their own keys there, as today; that grants
  access to themselves only, which they already have.)
- **Not in `/etc/ssh/authorized_keys/<user>`:** `node keys` (`--clear`, replace) stays
  about people's keys and never touches trust, and trust never touches them.
- **`from=` is the peer's host's khaos subnet** (`<KHAOS_PREFIX>.<ID>.0/24`), not its
  exact address. Auto-assigned addresses change on restart and reboot, which would
  silently break links (and, across hosts, need a re-link). The subnet still keeps the
  key useless from `ctl` (`CTRL_TO_KHAOS` reaches khaos SSH), the node manager, the
  tailnet, other hosts' khaos and anything outside; inside the subnet the key itself is
  the credential, and only the member holds it.
- **`restrict,command="herdr-core connect"`:** no port, agent or X11 forwarding, no pty, no
  `~/.ssh/rc`, no sftp/scp, no shell; the client's own command is ignored. **This is
  not a security boundary:** the hc protocol runs arbitrary commands, so it is
  equivalent to a shell as the login user. What it buys is a smaller interface: a
  member can't use another as a jump or forwarder (`AllowTcpForwarding local`
  otherwise allows `-J`/`-L` through it), there's one thing to audit in sshd's log,
  and a trust group stays "hc between nodes", not a general SSH mesh. Full SSH (git
  over SSH, scp between members) is open question 2.

### What each member uses: pinned host keys, Host entries, no TOFU

In the same `/etc/ssh/trust/`:

- `known_hosts`: `<peer>.h<ID>.khaos.internal <host key>` for every other member, from
  the node manager's records (`$NODES_DIR/<peer>/hostkeys/…pub` locally, the linked
  host's export otherwise). Names, not addresses (addresses change).
- `ssh_config`, included by a new `/etc/ssh/ssh_config.d/khaos-trust.conf` in the image
  (`Include /etc/ssh/trust/ssh_config`; missing → ignored, so non-members are
  unaffected):

  ```
  Host b b.h1
    HostName b.h1.khaos.internal
    User admin
    IdentityFile ~/.ssh/khaos_trust_ed25519
    IdentitiesOnly yes
    HostKeyAlias b.h1.khaos.internal
    GlobalKnownHostsFile /etc/ssh/trust/known_hosts
    UserKnownHostsFile /dev/null
    StrictHostKeyChecking yes
  ```

  Local members get `<name>` and `<name>.h<ID>`; members on other hosts only
  `<name>.h<ID>` (the short name is the local host's). `User` is the peer's
  `khaos.ssh-user`.
- `peers`: the member names as `hc machine add` takes them, one per line.

Strict pinning means a container that later gets a removed member's address or name
can't pose as it, and `hc machine add` never stops at a host-key prompt. The user's own
`~/.ssh/config` still comes first in ssh's order, so a member can override this for its
own outgoing connections — that only affects itself.

### `hc machine add` is left to the user

khaos sets up SSH, not hc. The hc machine list lives in the user's home, needs a running
hc server and is hc's own format; writing it from the manager would couple khaos to hc's
CLI and put every member into everyone's `hc ls` whether they want it or not. The README
gives the one-liner, and `node add --trust-group` prints it:

```bash
while read -r p; do hc machine add "$p"; done </etc/ssh/trust/peers
```

Doing it automatically (at node start, or on first login) is open question 3.

### Records

- **Membership:** the label `khaos.trust-group=G` on the node — the only record, as
  for mounts and tags. Stopped members stay members.
- **Keys:** `$NODES_DIR/<node>/trust-key.pub` (public, from the node) and the existing
  host key. Deleted when the node leaves the group, on `node remove` (with or without
  `--purge`) and on `--purge` with the rest.
- **Linked hosts:** `$STATE_DIR/trust/<G>/h<ID>` (0700 dir, root), one line per member
  of G on host ID: `name user trust-key host-key`. The one record that isn't a label:
  those nodes aren't containers here (like the proxy's state file).
- **Rendered files** (`$NODES_DIR/<node>/trust/*`) are derived: `trust-group apply` is a
  pure function of labels, keys and linked-host files, writes only what changed, and is
  run after every `node add`, `--replace`, `node remove`, `link`, `unlink` and `rekey`.
  A lock (`$STATE_DIR/trust/.lock`) serialises them. `trust-group list` marks a member
  `stale` when its files differ from what apply would write, and `no-key` /
  `no-hc` / `old-image` (below) when it can't work.

### Lifecycle

- **Join** (`node add` or `--replace` with `--trust-group G`): start the node with the
  `/etc/ssh/trust` mount, collect its key, apply G. Its files and every member's are
  rewritten; the others see it at once.
- **Leave** (`--replace --no-trust-group`, or a different G): the node is recreated
  without the mount, its record is deleted, apply drops it from every member. Its
  private key stays in its home, unused (a `rekey` on a later join replaces it).
- **`node remove`:** the container (and label) is gone, so apply drops it. Re-adding
  under the same name does **not** rejoin without `--trust-group` (no name-squatting,
  as with host mounts in ADR 0004).
- **`--replace`** keeps the group, the key (home) and the host key, so nothing changes
  for the others.
- **Images:** `node add --trust-group` refuses an image whose `sshd -T` doesn't list
  `/etc/ssh/trust/%u` (an old or custom image not built `FROM khaos-node`, ADR 0001),
  and warns when it has no `hc`.

### Across hosts: linked by a caller who may manage both

A group name is per host: `dev` on host 1 and `dev` on host 2 are unrelated until
linked. `-H 1,2 trust-group link dev` runs **on the client** (a host as root with
`--preserve-env=SSH_AUTH_SOCK`, `ctl`, or a remote client), through each host's node
manager with the caller's own access, like `agent share --to`:

1. `trust-group export dev` on each host: its local members (public keys, host keys,
   users).
2. `trust-group import dev --host <other> --member NAME:USER:KEY:HOSTKEY …` on each
   host: replaces that host's file for dev (a snapshot), then apply.

What it keeps:

- **Node managers never talk to each other for this.** The sync key stays
  `proxy state`-only; no node manager can pull or push trust. Only a caller who
  passes both managers' normal checks can link, so a host-2 key holder can't reach
  host 1's nodes this way.
- **Snapshots, not subscriptions.** A node that joins dev on host 2 later is not
  trusted on host 1 until someone with access to host 1 runs `link` again. Otherwise
  every node-manager key holder of host 2 could add a node to dev and reach host 1's.
  `trust-group list` shows each linked host's snapshot time and whether the other side
  has members it doesn't (from a fresh export, when reachable).
- **Import is checked in the manager,** never trusted from the caller: the host ID is
  not this host's and is one of its WireGuard peers; names are valid node names and
  never `ctl` or `nodemgr`; keys and host keys are single `ssh-ed25519` keys; at most 64
  members; `from=` is always built by khaos-nodes.sh as that host's khaos subnet, so
  no import can make a node accept a key from a controller network, the tailnet or
  this host's own khaos.
- Arguments travel NUL-separated as usual; there are no secrets in them (public keys
  only), so nothing to redact.
- `unlink` deletes the linked host's file on each side and applies.

### Who may do what

| | host (`host:<user>`) | remote node-manager key | sync key |
|---|---|---|---|
| `node add --trust-group`, `--no-trust-group` | ✅ | ✅ | ❌ |
| `trust-group list/apply/rekey/export` | ✅ | ✅ | ❌ |
| `trust-group import` (half of `link`) | ✅ | ✅ | ❌ |

Remote callers are allowed because it adds nothing they can't do today: a node-manager
key holder can already `node keys b --append` their own key, or `--replace` b with
their own command. `nodemgr-run` allows `trust-group` with the same name checks as
`node` (no `ctl`, no `nodemgr`, khaos nodes only) and logs it.

### Agent credentials and sudo

A group is one trust domain, so **every member can read every other member's
`agents.env`**: the group's effective credentials are the union of its members'.
`node add --trust-group` and `trust-group list` warn when members get different
credential sets (scopes, `--agents`), and `agent list` marks such groups. Sudo is
the same: a member with sudo hands root in it to the whole group; `--no-sudo` on all
members limits it to the login user. Not refused: a group that shares credentials on
purpose is a valid set-up; the warning is there so it isn't an accident.

## Consequences

- **Trust widens, on purpose and only on request:** a trust group is one trust domain.
  One compromised member exposes every member's workspace, home, credentials and (with
  sudo) root. The README's "a khaos node is not trusted by other nodes" becomes
  "…unless both are in the same trust group". Put only nodes that work on the same
  thing with the same credentials in one group.
- Hosts don't get more exposed: controllers, the node manager, Tailscale and the
  firewall are untouched, and keys work only from khaos.
- `restrict,command="herdr-core connect"` limits the interface, not the power; documented as
  such.
- Joining or leaving recreates that node (ends its SSH sessions and its hc server's
  terminals); the other members change live.
- Cross-host groups need re-linking when a member is added on either side or a key is
  rotated, and a caller with access to both node managers.
- One more mount and two more image files (`sshd_config`, `ssh_config.d`); images not
  built from khaos-node need them to join.

## Implementation (one commit per step, `make lint` + `make test` + `make demo`)

1. This ADR accepted; help text skeleton.
2. Image: `AuthorizedKeysFile` with `/etc/ssh/trust/%u`, `ssh_config.d/khaos-trust.conf`.
3. `--trust-group` / `--no-trust-group`, the label, the mount, key collection,
   `trust-key.pub`; refuse old images.
4. Rendering and `trust-group apply/list`, lock; apply on add/replace/remove.
5. `trust-group rekey`; credential/sudo warnings in `node add`, `trust-group list`,
   `agent list`.
6. `nodemgr-run`: `trust-group` for remote callers, name checks, audit.
7. `export`/`import`, client-side `link`/`unlink`, import validation.
8. README (new section next to "Coding agents"; the "Traffic policy" table is
   unchanged), khaos.conf.example (nothing new), ADR 0005's sentence, CLAUDE.md
   invariants: trust keys are generated in the node and only public keys leave it;
   peer keys only in the root-owned `/etc/ssh/trust/<user>` with `from=` the peer
   host's khaos subnet, `restrict` and `command="herdr-core connect"`; at most one group per
   node; cross-host links only by a caller through both node managers, never by a
   node manager or a sync key.

## Tests

- Two members on one host: `hc machine add` works both ways without a prompt; `hc ls`
  shows the other's terminals; `hc run --on` starts one.
- A non-member can't log in to a member, and vice versa; a member's key from `ctl` is
  refused (`from=`).
- `ssh b id` with the trust key runs `hc connect`, not `id`; `-L`, `-J`, `-A`, sftp
  refused.
- File modes: `/etc/ssh/trust/<user>` root 0644, the private key 0600 in a 0700
  `.ssh`; sshd accepts it (`StrictModes`).
- A changed host key in `$NODES_DIR/<peer>/hostkeys` (simulated) makes the connection
  fail instead of prompting.
- Leave and `node remove` drop access live; `--replace` keeps it with the same key;
  `--purge` deletes the key record and the private key; a re-add without
  `--trust-group` is not a member.
- `trust-group apply` twice changes nothing; a hand-edited rendered file is restored
  and reported `stale` before.
- Two groups: no cross access; `--trust-group a --trust-group b` refused.
- From `ctl` with `-H 1`: join, leave, list work; `ctl` and `nodemgr` refused in
  `trust-group`; the sync key can't run it (`DENIED`).
- Import validation (driven directly on one host): own host ID, a non-peer host ID,
  `ctl`, a bad key, more than 64 members — all refused before anything changes.
- An image without the `sshd_config` line is refused; one without `hc` warns.
- Credential warning: members with different `--agents` or scopes.

## Not testable in one dev container

- `link`/`unlink` between real hosts, CoreDNS resolving `<name>.h<ID>` for remote
  members from inside a node, and the khaos source address arriving unchanged over
  WireGuard (which `from=` relies on; by the firewall rules it isn't NATed, but it isn't
  verified). Import's checks are tested on one host; the transport is `remote_run`'s,
  tested from `ctl` to the local manager.
- hc over a real cross-host link: latency, and what hc does when the peer restarts
  (reconnect, or `hc machine add` again).

## Open questions

1. **Roles:** a one-way `lead` inside a group (lead → workers only) for an
   orchestrating node. The label (`khaos.trust-group=G[:lead]`) leaves room for it.
2. **Full SSH between members** (`git push b:…`, scp): a per-group `shell` mode with
   `restrict,pty` and no `command=`? It doesn't change the blast radius, only the
   interface.
3. **Automatic `hc machine add`:** at node start (the hc server is started by the
   entrypoint now) or at first login, from `/etc/ssh/trust/peers` — if `hc machine
   add` is idempotent and cheap for a peer that is down.
4. **The forced command and hc** (checked against the pinned 0.1.21, not yet in a
   test): `hc machine add` and `hc run --on` send one line,
   `sh -c 'p=$(command -v herdr-core) || p=$HOME/.local/bin/herdr-core; … exec "$p" connect'`,
   so `command="herdr-core connect"` gives hc what it asks for. A `--session` given to
   `hc machine add` would be dropped (only the default session is reachable). `hc
   machine update`, and `machine add --install` for a target it finds too old, send
   `uname -sm` and then an installer that writes an unpinned `~/.local/bin/herdr-core`
   and restarts the server from it — around the image's pin; the forced command blocks
   that, which is wanted. Pin all of this in a test.
5. **Exact `from=` addresses:** possible only with stable addresses (an `--ip` chosen
   for every member and kept on `--replace`). Worth it?
6. **Refuse instead of warn** when members get different agent credentials?
7. **Groups per host vs global names:** should `link` be implicit for groups with the
   same name on hosts the caller manages (`-H 2 node add c --trust-group dev` offering
   to link), or always explicit as above?
