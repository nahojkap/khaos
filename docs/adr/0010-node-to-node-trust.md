# ADR 0010: Trust groups — khaos nodes that may drive each other's terminals

- **Status:** Accepted
- **Date:** 2026-11-25
- **Depends on:** ADR 0003 (one controller per host; `ctl` and the node manager are
  never khaos), ADR 0004 (labels as the record, mounts built by khaos-nodes.sh),
  ADR 0005 (agent credentials in the node's home). **Amends ADR 0005**'s "a khaos node
  is not trusted by other nodes": still true, except within one trust group.
- **Related:** ADR 0011 (hc on khaos nodes: its server starts with the node, what it
  sends over SSH, why the forced command below is enough for it).

## Context

khaos-node ships herdr-core (`hc`). On one node, `hc machine add b` runs
`ssh b … herdr-core connect` and attaches to b's hc server; from then on `hc ls` lists
b's terminals next to the local ones (`b/t1`), and the node can read them, send input
and start new ones (`hc run --on b CMD`, `hc exec --on b CMD`). The ask: when adding
nodes, make them able to do this to each other — "bi-directional trust/hc
connectivity".

What's there and what's missing (verified in the dev container):

- **The network already allows it.** khaos ↔ khaos is open on one host (Docker's
  default, `khaos-setup.sh`: same bridge → `RETURN`) and across hosts over WireGuard
  (khaos /24 → khaos /24, both directions). Names resolve as `<name>.h<ID>` from any
  host. Nothing in this ADR touches the firewall.
- **SSH auth is missing.** sshd read `/etc/ssh/authorized_keys/%u` (root-owned, mounted
  read-only, managed by khaos-nodes.sh) and `.ssh/authorized_keys` in the login user's
  home. Nodes had no keys of their own and no `known_hosts` for each other.
- With a key put in by hand, `hc machine add b` works and does all of the above. A link
  is one-way (a controls b); both directions need two links.
- `hc machine add` to a peer that is down fails at once and adds nothing; once added, a
  machine reconnects by itself after the peer restarts.
- `docker exec` runs with umask 0000; sshd's `StrictModes` rejects a world-writable
  `authorized_keys` or a world-writable folder on its path, and ssh a world-writable
  `ssh_config` include.

The hard part is what an SSH login means. **SSH from a to b gives a everything b's login
user has:** b's `/workspace`, its home with the agent credentials
(`~/.config/khaos/agents.env`, ADR 0005), its browser logins, root if b has sudo
(the default), and whatever b itself can reach — including its own links, so trust is
**transitive**. Two-way trust between a and b makes them one trust domain: whoever
compromises one has both. A narrower SSH interface doesn't change that: the hc
protocol itself starts arbitrary commands in new terminals, so "may use hc on b" is
"may run anything on b as its user".

Constraints from the invariants: all node changes go through the node manager; labels on
the node are the record; nothing remote may manage the controller or the node manager;
the sync key may only run `proxy state`; a remote node manager must not be able to grant
itself (or its host's callers) access to another host's nodes; controller → khaos is
`CTRL_TO_KHAOS` from `ctl` only; secrets never in an argv, a log or output; scripts
idempotent.

## Decision

### Model: trust groups — a mesh of members, plus one-way leads; off by default

| Option | Shape | Verdict |
|---|---|---|
| **Hub** — one lead drives workers, one-way | `--trust-lead L` on workers | Least privilege for an orchestrator, but workers can't see each other. Kept as a **role inside a group**. |
| **Per-pair links** — `--trust NODE` | arbitrary graph | Misleading: a→b and b→c means a reaches c through b, which no record shows. Many links to keep consistent across `--replace`/remove. |
| **Group by tag** (as agent scopes) | `--tag ai` grants trust | Rejected: tags pick nodes for credentials; tagging a node for an API key must not silently make it part of a trust domain. |
| **Trust group** — own label | `--trust-group G[:lead]` | **Chosen.** The record says exactly what the trust domain is: the group. |

- **Roles.** A **member** (`--trust-group G`) reaches every other member and is reached
  by every member and every lead. A **lead** (`--trust-group G:lead`) reaches every
  member and is reached by nobody — not by members, not by other leads. Compromising a
  member exposes the members, never a lead; compromising a lead exposes the members.
- A node is in **at most one** trust group: a node in two groups would bridge them
  (transitive trust again), so the group would no longer be the trust domain.
- **Off by default.** A node without `--trust-group` gets nothing new: no key, no
  mount, no `known_hosts`, and no other node's key in its files.
- The name: `G` is 1–32 lowercase letters, digits and `-`. The feature is called "trust
  group" to keep it apart from `KHAOS_TRUST` (who called the node manager) and from
  WireGuard peers (`peer add`).
- **Only hc.** Members can't use the trust key for a shell, scp/sftp, git over SSH or
  forwarding (below). Full SSH between members was considered and left out for now.

### CLI

```bash
khaos-nodes node add a --key-file id.pub --trust-group dev        # a joins dev
khaos-nodes node add b --key-file id.pub --trust-group dev        # a and b reach each other
khaos-nodes node add o --key-file id.pub --trust-group dev:lead   # o reaches a and b; they don't reach o
khaos-nodes node add b --replace --no-trust-group                 # b leaves (live for the others)
khaos-nodes trust-group list [G]          # members (local and linked), key fingerprints, state
khaos-nodes trust-group apply [G]         # write the files again from the records (idempotent)
khaos-nodes trust-group rekey NODE        # a new key in NODE, then apply
khaos-nodes -H 1,2 trust-group link dev   # dev on host 1 and dev on host 2: one group
khaos-nodes -H 1,2 trust-group unlink dev
```

- `--trust-group G[:lead]` on `node add`: kept on `--replace` unless given again or
  cleared with `--no-trust-group` (only with `--replace`), like tags. Docker labels
  can't change on a running container, so joining or leaving with an existing node is a
  `--replace` of **that** node only; the other members are updated live.
- `node info` shows `trust: dev, as a member — with b.h1, o.h1 (lead)`; `--machine`
  adds `trust_group=`. `node list` is unchanged.
- `trust-group export G` (read-only) and `trust-group import G --host ID …` are the two
  halves of `link`: node-manager commands, not meant to be typed.

### Keys: made in the node; only the public key leaves it

When a node joins (also on every `--replace` in a group, and on `rekey`), the node
manager runs a fixed script in it as its login user (`docker exec -u <user>`,
`umask 077`): it makes `~/.ssh/khaos_trust_ed25519` once (or anew for `rekey`) and
prints the public half. The manager checks it (exactly one `ssh-ed25519` key) and stores
it as `$NODES_DIR/<node>/trust-key.pub` (root, 0644) — the record the others' files are
made from.

Why not make it in the manager and copy it in (as agent credentials are)?

- The private key is the only secret here, and **it never exists outside the node's
  own home** (kept on the host in `data/home`, like everything else of the node's): not
  in `$STATE_DIR`'s records, not in a pipe through the manager. There is nothing to
  redact, nothing that can end up in an argv or a log.
- Whoever can use it is whoever can be the node's login user — exactly who could use it
  anyway (`ssh` needs it readable by that user).
- The home survives `--replace` and image updates, so the key does too; `--purge`
  deletes it with the home.
- A compromised node could report a key of its own choosing. That gives it nothing it
  doesn't have: it is already a member.

### What a member accepts: a root-owned file, never `~/.ssh/authorized_keys`

Each member gets one more read-only mount, built by khaos-nodes.sh:
`$NODES_DIR/<node>/trust/` → `/etc/ssh/trust/` (root, 0755; files root 0644, replaced
with a temp file and `mv`, so they change live). khaos-node's `sshd_config` (last stage
only — not the controller's or the node manager's) reads:

```
AuthorizedKeysFile /etc/ssh/authorized_keys/%u /etc/ssh/trust/%u .ssh/authorized_keys
```

`/etc/ssh/trust/<user>` has one line per node that reaches it (for a member: every
other member and every lead; for a lead: none):

```
from="10.20.2.0/24",restrict,command="herdr-core connect" ssh-ed25519 AAAA… khaos-trust:c.h2
```

- **Not in the user's `~/.ssh/authorized_keys`:** a member can't widen trust (add
  another node) or hide it; `trust-group apply` is the whole truth and removal is
  definitive. (The user can still put their own keys there, as before; that grants
  access to themselves only.)
- **Not in `/etc/ssh/authorized_keys/<user>`:** `node keys` (`--clear`, replace) stays
  about people's keys and never touches trust, and trust never touches them.
- **`from=` is the other node's host's khaos subnet** (`<KHAOS_PREFIX>.<ID>.0/24`), not
  its exact address: auto-assigned addresses change on restart, which would silently
  break links (and, across hosts, need a re-link). Exact addresses were considered and
  not taken. The subnet still makes the key useless from `ctl` (`CTRL_TO_KHAOS` reaches
  khaos SSH), the node manager, the tailnet and anything outside; inside the subnet the
  key itself is the credential, and only its node holds it.
- **`restrict,command="herdr-core connect"`:** no port, agent or X11 forwarding (so no
  `-L`, `-W`, `-J` through a member), no pty, no `~/.ssh/rc`, no sftp/scp, no shell;
  the client's own command is ignored. hc needs nothing else (ADR 0011). **This is not
  a security boundary:** the hc protocol runs arbitrary commands, so it is equivalent
  to a shell as the login user. What it buys is a smaller interface and a trust group
  that stays "hc between nodes", not a general SSH mesh.

### What a member uses: pinned host keys, Host entries, no TOFU

In the same `/etc/ssh/trust/`, for the members it reaches (a lead: all members; a
member: the other members; never a lead):

- `known_hosts`: `<name>.h<ID>.khaos.internal <host key>`, from the node manager's
  records (`$NODES_DIR/<n>/hostkeys/…pub` locally, the linked host's export
  otherwise). Names, not addresses (addresses change).
- `ssh_config`, included by `/etc/ssh/ssh_config.d/khaos-trust.conf` in the image
  (`Include /etc/ssh/trust/ssh_config`; a missing file is ignored, so nodes outside a
  group are unaffected):

  ```
  Host b.h1
    HostName b.h1.khaos.internal
    User admin
    HostKeyAlias b.h1.khaos.internal
    IdentityFile ~/.ssh/khaos_trust_ed25519
    IdentitiesOnly yes
    GlobalKnownHostsFile /etc/ssh/trust/known_hosts
    UserKnownHostsFile /dev/null
    StrictHostKeyChecking yes
    BatchMode yes
    ConnectTimeout 5
  ```

  Only `<name>.h<ID>` — the same name on every host, also as hc's machine name — so the
  entries never shadow a short name the user uses for something else. `User` is that
  node's `khaos.ssh-user`.
- `peers`: those names, one per line.

Strict pinning means a container that later gets a removed member's address or name
can't pose as it, and nothing ever stops at a host-key prompt. The user's own
`~/.ssh/config` still comes first in ssh's order, so a member can override this for its
own outgoing connections — that only affects itself.

### hc's machines are kept in step, in the node

`khaos-hc-peers` (in the image; started by the entrypoint as the login user, detached,
like the hc server — ADR 0011) makes the peers hc machines and keeps them so: every 15
seconds it adds each name in `/etc/ssh/trust/peers` that isn't one of hc's machines
(`hc machine add P --name P`; a peer that is down fails at once and is tried again), and
removes the machines it added that are no longer peers. It records what it added in
`~/.local/state/khaos/hc-peers` and never touches machines the user added. Without
`/etc/ssh/trust` (not, or no longer, in a group) it makes one pass — removing what it
added — and ends. So the manager never talks to hc: it writes files; the node does the
rest, also after restarts, and when a peer comes up later than it.

### Records

- **Membership:** the label `khaos.trust-group=G` or `G:lead` on the node — the only
  record, as for mounts and tags. Stopped members stay members.
- **Keys:** `$NODES_DIR/<node>/trust-key.pub` and the existing host key. Deleted (with
  `$NODES_DIR/<node>/trust/`) when the node leaves its group, on `node remove` (with or
  without `--purge`), and with everything on `--purge`.
- **Linked hosts:** `$STATE_DIR/trust/<G>/h<ID>` (`$STATE_DIR/trust` 0700, root), one
  line per member of G on host ID: `name role user key host-key credentials`. The one
  record that isn't a label: those nodes aren't containers here.
- **Rendered files** are derived: `trust-group apply` is a pure function of labels, keys
  and snapshots, writes only what changed, removes anything else in the folder, and runs
  after every `node add` (in a group, or leaving one), `node remove`, `rekey` and
  `import`. A lock (`$STATE_DIR/trust/.lock`) serialises them; it's always taken before
  the agent store's lock. `trust-group list` marks a member `stale` when its files
  differ from what apply would write, `no-key`, `stopped`, and `no-hc` when a running
  member has no herdr-core.

### Lifecycle

- **Join** (`node add` or `--replace` with `--trust-group`): checks first (the image,
  at most 64 members, agent credentials — below), then the node starts with the mount,
  its key is collected, and every member's files are written; the others see it at
  once, and their hc within seconds.
- **Leave** (`--replace --no-trust-group`, or another group): the node is recreated
  without the mount, its records are deleted, and the files of its old group are
  written again without it. Its private key stays in its home, unused (it's used again
  on a later join).
- **`node remove`:** the container (and label) is gone, so it's dropped the same way.
  Adding a node under the same name again does **not** rejoin without
  `--trust-group` (no name-squatting, as with host mounts in ADR 0004).
- **`--replace`** keeps the group, the key (home) and the host key, so nothing changes
  for the others.
- **Images:** `node add --trust-group` runs the image once (no network) and refuses it
  unless its `sshd -T` lists `/etc/ssh/trust/%u` and its ssh includes
  `/etc/ssh/trust/ssh_config` (an old image, or a custom one not built `FROM khaos-node`,
  ADR 0001); it warns when the image has no herdr-core.

### Agent credentials: no node gains any through trust

A node can read the credentials of every node it reaches. So **a node must get every
agent credential the nodes it reaches get**: members of a group get exactly the same
ones (same providers, same values), and a lead at least the members'. What a node
"gets" is what `agent push` would give it now: the stored providers its `--agents`
wants and whose scope (`--tag`, `--applies-to`) picks it.

Refused, before anything changes, wherever it could break:

- `node add` / `--replace` of a node in a group (its `--agents`, `--tag`, its name
  against `--applies-to` scopes);
- `agent set` (also through `agent share`/`login` on the receiving host): a new value or
  scope is checked against every group on the host, and not stored if it would break
  one;
- `trust-group import` (half of `link`): the other host's members, by credential
  fingerprint, against this host's.

`agent remove` can't break it (every node loses the provider). Across hosts it's checked
only when linking: a later `agent set` on one host isn't compared with the other host's
snapshot (that would make rotating a key on either host impossible). `trust-group list`
shows the state of each group.

Sudo is the same story without a check: a member with sudo hands root in it to whoever
reaches it; `--no-sudo` on all members limits it to the login user.

### Across hosts: linked by a caller who may manage both

A group name is per host: `dev` on host 1 and `dev` on host 2 are unrelated until
linked — **always explicitly**, never because the names match. `-H 1,2[,3…] trust-group
link dev` runs **on the client** (a host as root with
`--preserve-env=SSH_AUTH_SOCK`, `ctl`, or a remote client), through each host's node
manager with the caller's own access, like `agent share --to`, for every pair of the
hosts given:

1. `trust-group export dev` on each host: its local members (public trust keys, host
   keys, users, roles, credential fingerprints — what `agent list` shows anyway).
2. `trust-group import dev --host <other> --member … --dry-run` on each host, then the
   same without `--dry-run`: nothing is linked half-way when one side refuses.

Import replaces that host's snapshot of dev, then applies. `unlink` is an import with no
members on each side: the snapshot is deleted, and apply drops those members.

What it keeps:

- **Node managers never talk to each other for this.** The sync key stays
  `proxy state`-only; no node manager can pull or push trust. Only a caller who passes
  both managers' normal checks can link, so a host-2 key holder can't reach host 1's
  nodes this way.
- **Snapshots, not subscriptions.** A node that joins dev on host 2 later is not
  trusted on host 1 until someone with access to host 1 runs `link` again (also after a
  `rekey` there). Otherwise every node-manager key holder of host 2 could add a node to
  dev and reach host 1's.
- **Import is checked in the manager,** never trusted from the caller: the host ID is
  not this host's and is one of its WireGuard peers; names are valid node names and
  never `ctl` or `nodemgr`, each once; roles are `member` or `lead`; keys and host keys
  are single `ssh-ed25519` keys; credentials are `-` or `provider:fingerprint` lists of
  known providers; at most 64 members in the group; and `from=` is always built by
  khaos-nodes.sh as that host's khaos subnet, so no import can make a node accept a key
  from a controller network, the tailnet or this host's own khaos.
- Arguments travel NUL-separated as usual; there are no secrets in them.

### Who may do what

| | host (`host:<user>`) | remote node-manager key | sync key |
|---|---|---|---|
| `node add --trust-group`, `--no-trust-group` | ✅ | ✅ | ❌ |
| `trust-group list/apply/rekey/export` | ✅ | ✅ | ❌ |
| `trust-group import` (half of `link`) | ✅ | ✅ | ❌ |
| `trust-group link/unlink` in the manager | ❌ (client-side only) | ❌ | ❌ |

Remote callers are allowed because it adds nothing they can't do today: a node-manager
key holder can already `node keys b --append` their own key, or `--replace` b with their
own command. `nodemgr-run` allows `trust-group` with the same name checks as `node`
(`rekey` never `ctl` or `nodemgr`, khaos nodes only) and logs it.

## Consequences

- **Trust widens, on purpose and only on request:** a trust group is one trust domain
  (a lead outside it, looking in). One compromised member exposes every member's
  workspace, home, credentials and (with sudo) root. The README's "a khaos node is not
  trusted by other nodes" becomes "…unless they are in the same trust group".
- Credentials can't leak through trust by accident: it's refused, not warned about.
  The price: changing one member's `--agents` or a scope that splits a group needs the
  group changed first.
- Hosts don't get more exposed: controllers, the node manager, Tailscale and the
  firewall are untouched, and the keys work only from khaos, and only for hc.
- Joining or leaving recreates that node (ends its SSH sessions and its hc server's
  terminals); the other members change live.
- Cross-host groups need re-linking when a member is added, removed or rekeyed on
  either side, and a caller with access to both node managers.
- One more mount, one more process per node (`khaos-hc-peers`, idle in a loop), and
  three more image files; images not built from khaos-node need them to join.

## Tests

`tests/trust.sh` (`make demo-trust`, and part of `make demo`):

- The image: khaos-node's sshd reads `/etc/ssh/trust/%u` and its ssh includes the Host
  entries; `ctl`'s don't.
- Bad `--trust-group` values, twice, with `--no-trust-group`, `--no-trust-group`
  without `--replace`: refused, node unchanged. An old image refused; one without hc
  warns.
- Join: labels, the read-only mount, the key made in the node (0600 in a 0700 `.ssh`,
  the record equal to it, no copy outside the node's home), file modes, `node info`.
- The files: members accept members and the lead with `from=`, `restrict` and the
  forced command; a lead accepts nobody; peers and `known_hosts` as above.
- hc: the machines appear by themselves both ways and from the lead; `hc exec --on`
  and `hc run --on` work; a non-member has none.
- The trust key gets no shell, no `-W` forwarding, no pty, no sftp; it can't log in to
  the lead or a non-member, nor from `ctl`; a non-member can't log in to a member.
- A changed host key in the records makes the connection fail, never prompt.
- `apply` twice changes nothing; a hand-edited file is `stale` and restored.
- `--replace` keeps group, key and the others' files; `rekey` replaces the key
  everywhere; leaving drops it live (hc too) and deletes its records; two groups don't
  mix; `node remove` drops it, a re-add isn't a member, `--purge` deletes the key.
- Agent credentials: `--agents`/`--tag` that would split a group refused; an
  `agent set` scope that would split it refused with the store unchanged; a lead with
  more is fine, with less refused.
- From `ctl`: join, list, rekey, remove; `rekey ctl`/`nodemgr` denied; `link` denied in
  the manager; `-H` with one host or a host twice refused; a sync key can't run
  `trust-group`.
- Import, driven in the manager with a stand-in peer: every bad field, duplicates, more
  than 64, other credentials refused; `--dry-run` writes nothing; a snapshot renders the
  other host's member (`from="10.20.2.0/24"`, `known_hosts`, peers, `list`); `export`;
  an empty import unlinks.

## Not testable in one dev container

- `link`/`unlink` between real hosts, CoreDNS resolving `<name>.h<ID>` for remote
  members from inside a node, and the khaos source address arriving unchanged over
  WireGuard (which `from=` relies on; by the firewall rules it isn't NATed, but it isn't
  verified). Import's checks are tested on one host; the transport is `remote_send`'s.
- hc over a real cross-host link: latency, and reconnecting after the other host
  restarts.

## Answered questions

1. Roles: yes — `G:lead`, reaches the members, reached by nobody.
2. Full SSH between members: left out for now.
3. `hc machine add` done automatically: yes — `khaos-hc-peers` in the node.
4. The forced command and hc: kept, in ADR 0011.
5. Exact `from=` addresses: no — the host's khaos subnet.
6. Different agent credentials in a group: refused, not warned about.
7. Linking groups of the same name: always explicit (`link`).
