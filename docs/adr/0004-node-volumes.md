# ADR 0004: Custom volume mounts for khaos nodes

- **Status:** Accepted (2026-11-21); implemented 2026-11-21 except step 9 (`NODE_VOLUMES`)
- **Date:** 2026-11-20; decisions recorded 2026-11-21
- **Depends on:** ADR 0003 (one controller per host) and the persistent `/home/<user>` and
  `/workspace` per node. Both are on main.
- **Spec:** [docs/specs/node-volumes.md](../specs/node-volumes.md)

## Context

Khaos nodes have no way to get data in except SSH: no shared folders between nodes (a
repo cache, datasets), no read-only view of a host checkout, no scratch space. Today
`node add` only mounts what khaos-nodes.sh itself needs (host key, authorized keys,
Tailscale state).

The hard part is security. An arbitrary host bind mount is root on the host (`/`,
`/etc`, `/var/run/docker.sock`, `$STATE_DIR` with every node's keys and the manager's
state). And a mount on a khaos node is effectively granted to **everyone who can manage
khaos nodes on that host**: node-manager key holders and `ctl` users can `node keys` the
node or `--replace` it with their own command, then log in.

Two constraints from the code:

- `cmd_add` runs inside the node manager and can't tell today whether the caller was the
  host or a remote SSH caller; only `nodemgr-run` knows.
- The manager only sees `$STATE_DIR` (same path as on the host), the conf and
  docker.sock. A host path is resolved by the Docker daemon on the host, so the manager
  can't `realpath` or `stat` it.

## Decision

### Kinds of mount

| Kind | Syntax on `node add` | Who may ask | Default |
|---|---|---|---|
| **Workspace volume** — a managed volume at the fixed path `/workspace/data` | `--workspace V` | host and remote | rw |
| **Managed volume** — a folder khaos creates, shareable by nodes on the same host | `--volume V:DST[:ro]` | host and remote | rw |
| **tmpfs** — scratch space in RAM | `--tmpfs DST[:SIZE]` | host and remote | 64m, capped by `TMPFS_MAX` (default 1g) |
| **Host folder** | `--mount SRC:DST[:rw]` | **host only**, under `MOUNT_ROOTS` | **ro** |

Not supported: arbitrary named Docker volumes (a remote caller could attach volumes that
belong to something else), mounts on `ctl` or the node manager, sharing across hosts.

### Managed volumes

- `volume create V [--owner UID:GID] [--mode MODE]` (default `1000:1000`, `2770`),
  `volume list` (name, owner, size, used by), `volume remove V`.
- Data in `$STATE_DIR/volumes/V/data`; `$STATE_DIR/volumes` and `…/V` are root-only
  (0700). Only `data/` is mounted, so a node can't replace the mounted folder itself.
- `--volume` never creates a volume: it must exist (no empty shares from typos).
- `volume remove` is refused while any container uses it, running or stopped. "In use"
  is read from container labels, not a counter that could drift. Create, remove and the
  check in `node add` share a lock.
- `node remove --purge` never deletes a volume (volumes are never under `$NODES_DIR`).
- Mounted with `--mount type=bind,src=…,dst=…[,readonly],bind-propagation=rprivate`:
  a plain bind keeps the same-path invariant and keeps data with the rest of the state.

### Workspace volume

A persistent place for the node's work that other nodes **on the same host** can share
(e.g. several agents on one repository).

- `--workspace V` mounts the managed volume V read-write at `/workspace/data`. At most
  one per node; any number of nodes may use the same V.
- Managed volumes only: no host folder (`--mount`) and no tmpfs there. V must exist, as
  for `--volume`.
- Coordinating concurrent work is the caller's job: e.g. one git worktree per node.
  khaos doesn't lock anything inside the volume.
- The node's own `/workspace` stays per node, as today. `/workspace/data` is reserved:
  other mounts can't target it (they go under `/mounts`, below).
- Without `--workspace` nothing is mounted there. If the node created its own
  `/workspace/data`, a workspace volume mounted later hides it (it isn't deleted, and
  reappears with `--no-workspace`). The docs say so; khaos doesn't detect it.
- Ownership: the default volume owner (`1000:1000`, `2770`) fits the login user. The
  entrypoint's `own_tree` already prunes mount points, so it never re-owns the volume.
- Label `khaos.workspace=V`. `--replace` keeps it unless `--workspace W` or
  `--no-workspace`. `volume remove` counts it as a use. `node info` shows it,
  `--machine` adds `workspace=`.

### Host folders

- Off unless khaos.conf sets `MOUNT_ROOTS=(…)`. `manager start` mounts each root into
  the manager **read-only at the same path** (the existing same-path rule) and records
  them in a label; if the conf's roots differ from the label, `node add` refuses and says
  to restart the manager. `manager start` refuses roots that hit the denylist below and
  warns about roots (or ancestors) that are group/world-writable or not root-owned.
- Checked in the manager before anything changes:
  1. syntax: `^/[A-Za-z0-9._/@+-]+$`, no `.`/`..` components, no `//`, no trailing `/`;
  2. no symlinks: `realpath -e SRC` must equal SRC (refuse, don't canonicalize);
  3. under a root, compared by path component (`/srv/k` doesn't match `/srv/khaos`);
  4. a directory only: refuses sockets (docker.sock), devices, FIFOs, files;
  5. a fixed denylist even from the host, whatever the roots: `/`, `/etc`, `/usr`,
     `/bin`, `/sbin`, `/lib*`, `/boot`, `/dev`, `/proc`, `/sys`, `/run`, `/var/run`,
     `/var/lib/docker`, `/root`, `$STATE_DIR`, the khaos.conf folder — both "under" and
     "contains".
  6. a new host mount may not be inside or above another node's **rw** host mount (and a
     new rw one may not nest with any host mount), so no node can write into a folder
     above another mount's source.
- Mount options are always built by khaos-nodes.sh:
  `type=bind,…,readonly,bind-propagation=rprivate,bind-recursive=disabled`. Users only
  choose `:ro`/`:rw`. No `:z`/`:Z`, no shared propagation, no submounts.
- Remote callers are refused `--mount` twice: in `nodemgr-run`'s option check (logged as
  `DENIED`), and in `cmd_add`, which gets `KHAOS_TRUST=host|remote` from `nodemgr-run`
  (set unconditionally; an SSH caller can't inject it). `-H` with `--mount` is refused
  even from another host's root: a host path only means something on its own host.

### Where a mount may land in the node

- The workspace volume: always `/workspace/data`.
- Everything else (`--volume`, `--mount`, `--tmpfs`): only `/mounts/<name>`, exactly one
  level, `<name>` matching `^[A-Za-z0-9._@+-]+$` and not `.` or `..`. The image creates
  `/mounts` (root-owned, 0755).
- So never `/`, `/etc`, `/usr`, `/proc`, `/run`, `/tmp`, the SSH keys or authorized keys,
  `/home/**` (the persistent home), `/workspace` or anything in it.
- No duplicate targets. One level means no target can be inside another.

### Recording, `--replace`, info

- Labels on the container are the only record: `khaos.workspace`, `khaos.volumes`,
  `khaos.mounts`, `khaos.tmpfs` (the character rules make `,` and `:` safe separators).
- Changing mounts means re-creating the node (`--replace`): Docker can't add or remove
  mounts on a running container. Mount propagation or `nsenter` could, but would break
  the `rprivate` rule and bypass the node manager, so they're not used.
- `--replace`: per kind, new options replace the old set, `--no-workspace` /
  `--no-volumes` / `--no-mounts` / `--no-tmpfs` clear it, otherwise the old set is kept (like keys — losing access to
  data on an image update is the worse failure). Everything is validated **before** the
  old container is removed. A remote caller may keep existing host mounts as they are
  (keeping isn't granting; denylist and nesting are re-checked) but never add, change or
  turn them rw.
- After a `remove` without `--purge`, a re-add does not regain host mounts (no
  name-squatting, as with `ctl` in ADR 0003).
- `node info` shows each mount; `--machine` adds `volumes=`/`mounts=`/`tmpfs=`;
  `node list` gets a short `MOUNTS` column.
- The audit log already records the arguments; add `volume` to the logged commands.

### Other rules

- The node entrypoint never changes ownership of mounts. Its home/`/workspace`
  ownership fix (`own_tree`) already prunes every mount point, so `/workspace/data`
  keeps the volume's owner; a test pins that.
- Volumes, host folders and `MOUNT_ROOTS` are per host. `-H 2 volume create shared` is
  host 2's own `shared`. No replication or sync between hosts: use git, an artifact store
  reachable through the proxy, or a copy per host.
- No size limits for now: plain folders can't be limited without XFS project quotas or
  loop images. `volume list` shows usage; put `$STATE_DIR` (or its `volumes/`) on its own
  filesystem so one node can't fill the host.

## Consequences

- Shared and scratch data become possible without giving remote managers any host
  access; host folders stay a deliberate, host-only, read-only-by-default opt-in.
- **A `MOUNT_ROOTS` entry trusts every host user who can write inside it**, and a host
  mount is in effect granted to everyone who can manage khaos nodes on the host.
- Leftover race: a path is checked at time T and Docker resolves it a moment later;
  someone who can write to an ancestor inside a root could swap in a symlink. The
  symlink and nesting rules shrink this; the docs say so instead of claiming it's closed.
- One node can fill `$STATE_DIR`'s filesystem through a volume.
- More state to reason about on `--replace`; labels keep it in one place.

## Implementation (one commit per step, `make lint` + `make demo`)

1. This ADR accepted, help text skeleton.
2. `KHAOS_TRUST` from `nodemgr-run`; `volume` command plumbing for host and remote.
3. `volume create/list/remove`, lock, in-use check.
4. `/mounts` in the node image; `--volume` on `node add`, labels, `node info`/`list`.
5. `--workspace`.
6. `--replace` keep/replace/clear.
7. `--tmpfs`.
8. Host folders: `MOUNT_ROOTS`, read-only roots in the manager, the checks above, remote
   refusal.
9. (Later) `NODE_VOLUMES` defaults in khaos.conf: managed volumes only.
10. README, khaos.conf.example, CLAUDE.md invariants (host paths only from the host under
   `MOUNT_ROOTS`, built options only; `--purge` never deletes volumes; volume data under
   `$STATE_DIR/volumes`).

## Tests

- A file written through a shared volume in one node is visible in another; writes to a
  `:ro` mount fail.
- Unknown volume, bad targets (`/etc`, `/home/admin`, `/workspace`, `/workspace/data`,
  `/mounts`, `/mounts/a/b`, `/mounts/..`, `/mounts/x,y`, duplicates) refused before any
  container changes.
- Workspace: two nodes with `--workspace shared` see each other's files at
  `/workspace/data`, owned by the login user; the node's own `/workspace` files stay
  separate; a second `--workspace` and `--workspace` with a missing volume are refused;
  `--no-workspace` on `--replace` unmounts it and the volume data stays.
- `volume remove` refused while a stopped node uses it; `--purge` leaves the volume data.
- `--replace` keeps, replaces, clears; with a missing volume it fails and the old node
  keeps running.
- tmpfs size as given; above `TMPFS_MAX` refused; kept on `--replace`.
- Host folders: ro by default, `:rw` works; refused from `ctl` and from outside via `-H`
  (`DENIED` in the log); refused from the host: `docker.sock`, `/etc`,
  `$STATE_DIR/nodes/ctl`, `…/../../etc`, a symlink to `/etc`, a path outside the roots,
  nesting under an rw mount; `MOUNT_ROOTS` containing `$STATE_DIR` stops `manager start`;
  changed roots without a manager restart refused; a remote `--replace` can't add or turn
  rw.
- Not testable in the dev container: SELinux hosts, NFS or other submounts under a root,
  a real full disk, the symlink race itself, a daemon restart with mounts, several hosts.

## Decisions on the open questions (2026-11-21)

1. Host folders: yes, host only, behind `MOUNT_ROOTS` (empty = off).
2. `--volume` never creates a volume.
3. Remote `volume remove`: allowed when unused, logged.
4. `--replace` keeps mounts unless respecified or cleared.
5. Mount targets: `/mounts/<name>` only, plus the workspace volume at `/workspace/data`.
   Nothing under `/home/<user>`.
6. Size limits: none now; put `$STATE_DIR` on its own filesystem.
7. Host mounts are folders only.
8. `NODE_VOLUMES` defaults: later, managed volumes only.
