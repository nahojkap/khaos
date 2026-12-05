# Spec: volumes and mounts for khaos nodes

What was built, exactly. Where it and the code differ, fix one of them.

- **Status:** Implemented, 2026-11-21 (tests: `tests/volumes.sh`, run by `make demo`).
  Step 9 (`NODE_VOLUMES` defaults) is still open.
- **Scope:** khaos nodes only. Never `ctl`, the node manager, CoreDNS or the proxy.
- **Requires:** Docker Engine 25+ (API 1.44) for `bind-recursive=disabled`. `manager start`
  checks `docker version` and refuses `MOUNT_ROOTS` on older engines (volumes and tmpfs
  still work).

## 1. Terms

| Term | Meaning |
|---|---|
| **volume** | A managed volume: a folder khaos creates in `$STATE_DIR/volumes/<V>/data` on one host. |
| **workspace volume** | A volume mounted at `/workspace/data` with `--workspace`. |
| **host folder** | An existing host directory under one of `MOUNT_ROOTS`, mounted with `--mount`. |
| **tmpfs** | Scratch space in RAM, gone when the container stops. |
| **caller trust** | `host` (the host's own khaos via `docker exec`) or `remote` (anything over SSH). |

## 2. Command line

### 2.1 `node add` options

```
--workspace V              volume V, read-write, at /workspace/data      (host, remote)
--no-workspace             --replace only: drop the workspace volume
--volume V:DST[:ro|:rw]    volume V at DST (default rw), repeatable       (host, remote)
--no-volumes               --replace only: drop all --volume mounts
--tmpfs DST[:SIZE]         tmpfs at DST, SIZE like 64m (default 64m)      (host, remote)
--no-tmpfs                 --replace only: drop all tmpfs mounts
--mount SRC:DST[:ro|:rw]   host folder SRC at DST (default ro), repeatable (host only)
--no-mounts                --replace only: drop all host-folder mounts    (host, remote)
```

- `--workspace` at most once. The others are repeatable.
- `--no-X` with an `X` option of the same kind on one command line is an error.
- `--no-X` without `--replace` is an error ("only with --replace").
- All mounts on one node, every kind together: at most 16.

### 2.2 `volume` command (new)

```
volume create V [--owner UID:GID] [--mode MODE]   (host, remote)
volume list                                       (host, remote)
volume remove V                                   (host, remote)
```

- `-H ID` works as for `node` commands. Several IDs only for `volume list`.
- They run in the node manager, in Go (`internal/volume`), from its gate: the host's own
  calls too.
- `--owner`: numeric only, `^[0-9]{1,10}:[0-9]{1,10}$`, each at most 4294967294
  (chown's 4294967295 means "unchanged"). Default `1000:1000`.
- `--mode`: `^[0-7]{3,4}$`. Default `2770`.
- `volume create` on an existing V is an error ("exists"). Owner and mode aren't changed
  after creation (non-goal; recreate it, or fix it on the host).
- `volume list` columns: `NAME OWNER MODE SIZE USED-BY`. SIZE is as `du -sh` shows it;
  USED-BY lists node names, with `(ws)` after a node that uses it as its workspace, e.g.
  `a(ws),b`. Empty list: just the header.
- `volume remove` deletes the data (`rm -rf`). It's refused if any khaos container,
  running or stopped, references V (§5.3).

### 2.3 khaos.conf

```bash
MOUNT_ROOTS=()     # host folders allowed for --mount, e.g. (/srv/khaos-share /data/sets); empty = off
TMPFS_MAX=1g       # largest --tmpfs SIZE
```

Both go in `khaos.conf.example`, commented, with a pointer to this spec.

## 3. Name and path rules

All checks run in the node manager, before anything changes. Each failure is a `die`
with the offending value and the rule it broke.

| What | Rule |
|---|---|
| Volume name V | `valid_name` (as for nodes): `^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$` |
| Mount name in `/mounts/<name>` | `^[A-Za-z0-9._@+-]{1,64}$`, not `.` or `..` |
| Target DST (`--volume`, `--mount`, `--tmpfs`) | exactly `/mounts/<name>` |
| Target of `--workspace` | always `/workspace/data`; not given by the user |
| SRC (`--mount`) | `^/[A-Za-z0-9._/@+-]+$`; no `.` or `..` component; no `//`; no trailing `/` |
| SIZE (`--tmpfs`) | `^[1-9][0-9]{0,5}[kmg]$`, ≤ `TMPFS_MAX` |
| Mode suffix | `ro` or `rw`, nothing else |

- With these rules `,` and `:` can't appear in a name or path, so they're safe label
  separators.
- Duplicate DSTs on one node are an error. Targets are one level deep, so one can't be
  inside another.
- Parsing splits on `:` from the left: `V:DST` or `V:DST:MODE` (2 or 3 fields), and the
  same for SRC. `--tmpfs` takes `DST` or `DST:SIZE`.

## 4. Caller trust (`KHAOS_TRUST`)

- The gate (`khaos gate`) sets `KHAOS_TRUST=host` for the host's own calls and
  `KHAOS_TRUST=remote` for everyone else, unconditionally, before every `exec`. It never
  passes on a value from its own environment.
- khaos (`internal/node`'s `node add`) takes the caller's trust from the gate, never
  from the environment: only the gate's `host` is the host.
- The gate, for remote callers: `--mount` anywhere before `--` in a `node add` →
  refused with "--mount (host folders) only from the host itself", which is logged as
  `DENIED`. `--no-mounts` is allowed.
- `node add` with `--mount` from a `remote` caller → refused, before any other option is
  read. This is the second check, and the one that holds where the gate's scan stops at
  a `--` that is an option's value (`--env -- --mount …`).
- The client side refuses `--mount` with `-H` (`remote=1`) before connecting: "a host
  folder only means something on its own host; run it there without -H". This is only
  for a better message; the two checks above enforce it.
- The gate accepts `volume` from both kinds of caller:
  `volume (create|remove) NAME [options]` and `volume list`. Anything else → deny.

## 5. Volumes

### 5.1 Layout

```
$STATE_DIR/volumes/            root:root 0700
$STATE_DIR/volumes/.lock       flock file for create/remove/use
$STATE_DIR/volumes/<V>/        root:root 0700
$STATE_DIR/volumes/<V>/data/   --owner, --mode   ← the only thing ever mounted
```

### 5.2 Create

Under the lock: refuse if `<V>` exists. Then `mkdir` → `chown` → `chmod` on `data/`.
On failure, remove the half-created `<V>`.

### 5.3 In use

- Scan `docker ps -aq --filter label=khaos.node=khaos`.
- A container uses V if its `khaos.workspace` is V, or any entry of `khaos.volumes`
  starts with `V:`.
- Labels are the record; there's no counter.

### 5.4 Remove

Under the lock: refuse if it's in use (name the nodes). Then `rm -rf -- "$STATE_DIR/volumes/<V>"`.

### 5.5 Use in `node add`

- Take the lock (shared with create and remove) from the in-use and exists checks until
  `docker run` has returned. That way, no `volume remove` can slip in between.
- V must exist (`data/` is a directory and not a symlink), else `die "no volume 'V' —
  volume create V"`.

### 5.6 Mount options

```
--mount type=bind,src=$STATE_DIR/volumes/V/data,dst=DST[,readonly],bind-propagation=rprivate
```

### 5.7 Never deleted by node commands

`node remove --purge` deletes only `$NODES_DIR/<name>`. Volumes aren't under it.

## 6. Workspace volume

- Mounted like §5.6 with `dst=/workspace/data`, always read-write.
- Mount order: the node's own `/workspace` bind comes first, and the volume is mounted
  over it.
- **Mount-point guard.** Docker creates the mount point inside the node's own workspace
  folder, `$NODES_DIR/<name>/data/workspace/data`. The node owns that folder, so:
  - **Before** removing an old container: if `…/workspace/data` exists and is a symlink
    or not a directory, `die` with a message. Nothing has changed at that point.
  - **After** removing the old container and right before `docker run`, check again. The
    old node could have changed it in between. If the check fails now, move it aside to
    `…/workspace/data.moved-<YYYYmmddHHMMSS>`, `warn`, and continue. That way, the node
    doesn't stay down and nothing is deleted.
- A plain folder the node made at `/workspace/data` is hidden while a volume is mounted
  there, and it comes back after `--no-workspace`. This is documented in
  [volumes](../guides/volumes.md) and not detected.
- The entrypoint's `own_tree` already prunes mount points, so the volume keeps its owner.
  A test pins this (§11).

## 7. tmpfs

```
--mount type=tmpfs,dst=DST,tmpfs-size=SIZE,tmpfs-mode=1777
```

- The size is compared in bytes against `TMPFS_MAX`. The same `k/m/g` parser handles
  both, and a bad `TMPFS_MAX` is a `die`.

## 8. Host folders

### 8.1 `manager start`

On the host (khaos's `internal/manager`), before the old node manager is removed:

1. Read `MOUNT_ROOTS` from the host's khaos.conf. If it's empty, skip the rest.
2. Each root must pass the SRC syntax (§3), `realpath -e R == R`, and be a directory.
3. Denylist (§8.3): refuse any root that is in the list, under an entry, or contains an
   entry.
4. Warn (don't refuse) if the root or any of its ancestors is group- or world-writable or
   not owned by root.
5. Add `--mount type=bind,src=R,dst=R,readonly,bind-propagation=rprivate` to the manager
   for each root, and the label `khaos.mount-roots=R1,R2,…` (the order as in the conf).

### 8.2 `node add --mount` (trust `host` only)

- **Host side, before `manager_run`:** if `--mount` is used and the conf's `MOUNT_ROOTS`
  (joined with `,`) ≠ the manager's `khaos.mount-roots` label → `die "MOUNT_ROOTS
  changed — restart the node manager: khaos manager start"`. The host's conf is
  fresh. The manager's single-file mount of it may be stale.
- **In the manager:** the roots come from its own `khaos.mount-roots` label (what's
  actually mounted), never from its copy of the conf. For each SRC, in order:
  1. syntax (§3);
  2. `realpath -e SRC` must equal SRC (it exists, and there's no symlink anywhere in the
     path);
  3. under a root, by path component: `SRC == R || SRC == R/*`;
  4. `[[ -d SRC && ! -L SRC ]]`, which rules out sockets, devices, FIFOs and files;
  5. not in, under, or containing a denylist entry (§8.3);
  6. nesting against the `khaos.mounts` of every *other* khaos container, running or
     stopped:
     - a new SRC may not be inside or above another node's **rw** SRC;
     - a new **rw** SRC may not be inside or above **any** other host-folder SRC.
     
     Equal paths count as nesting.

  Mount options, always built here:
  ```
  --mount type=bind,src=SRC,dst=DST[,readonly],bind-propagation=rprivate,bind-recursive=disabled
  ```
  - `readonly` unless the mode is `:rw`.
  - Nothing else is ever passed through: no `:z`/`:Z`, no propagation choice.

### 8.3 Denylist (fixed, applies whatever `MOUNT_ROOTS` says)

```
/  /etc  /usr  /bin  /sbin  /lib  /lib32  /lib64  /libx32  /boot  /dev  /proc  /sys
/run  /var/run  /var/lib/docker  /root  $STATE_DIR  <dir of the host's khaos.conf>
```

- "Under" and "contains" are both checked by path component.
- `/` is special: it only matches itself, otherwise it would deny everything.
- In the manager, the khaos.conf dir comes from the manager's `khaos.conf` label (the
  host path).

## 9. Labels, `--replace`, info, list

### 9.1 Labels

These are the only record:

```
khaos.workspace=V
khaos.volumes=V:DST:MODE[,V:DST:MODE...]
khaos.mounts=SRC:DST:MODE[,...]
khaos.tmpfs=DST:SIZE[,...]
```

- A label is left out when its list is empty.
- MODE is always written out (`ro`/`rw`).

### 9.2 `--replace`

For each of the four kinds independently:
- new options given → they replace the old set;
- `--no-X` → the set is cleared;
- neither → the old set is read from the old container's labels and kept.

Then:
- The **resulting** set is validated in full (§3, §5.5, §6, §8.2) **before** the old
  container is removed. On any failure, the old container keeps running untouched.
- Kept host mounts are re-validated even for a remote caller: denylist, nesting, root
  still configured. If one fails, the error says to use `--no-mounts` or to fix it on the
  host.
- A remote caller may keep host mounts or clear them with `--no-mounts`, but never send
  `--mount`. So it can't add one, change one, or turn one rw.
- `node add` without `--replace` starts from empty sets. After `node remove` (without
  `--purge`), a re-add doesn't get the old mounts back.

### 9.3 `node info`

Human-readable output: one line per mount, after `data:`, for example:

```
workspace: shared  (/workspace/data, rw)
mount:     /mounts/sets  volume datasets, ro
mount:     /mounts/src   host /srv/khaos-share/src, ro
mount:     /mounts/tmp   tmpfs 256m
```

`--machine` output adds `workspace=`, `volumes=`, `mounts=` and `tmpfs=`, each the label
value verbatim (empty if not set). Existing keys don't change.

### 9.4 `node list`

New column `MOUNTS` between USER and STATUS:
- `ws:V` if there's a workspace volume;
- `+N` for the count of the other mounts;
- `-` if there are none.

Examples: `ws:shared +2`, `+1`, `-`.

## 10. Help, docs, invariants

- **Usage header:** the §2.1 options under "Other node add options", the `volume`
  commands as a new block, and `MOUNT_ROOTS`/`TMPFS_MAX` among the settings.
- **[Volumes guide](../guides/volumes.md):** a section with the three kinds, what host-only means, the
  `/workspace/data` hiding note, "per host, no sync", and "put `$STATE_DIR` on its own
  filesystem".
- **CLAUDE.md invariants (add):**
  - host folders only from the host, only under `MOUNT_ROOTS`, mount options always built
    by khaos;
  - `--purge` never deletes volumes; volume data only under `$STATE_DIR/volumes`;
  - never mounts on `ctl` or the node manager (except the manager's read-only roots).

## 11. Tests (`make demo` unless noted; `make lint` clean)

Each line is one demo step that fails loudly. "Refused" means non-zero exit with the
expected message, and nothing changed (the container ID and labels are the same as
before).

**Volumes**
1. `volume create shared`; `volume list` shows `1000:1000 2770`; a second `create shared`
   is refused.
2. `volume create` with bad names, owner or mode (`Bad`, `a_b`, `--owner admin`,
   `--mode 9777`) is refused.
3. Nodes a and b with `--volume shared:/mounts/s`: a file written in a is visible in b and
   owned by the login user.
4. `--volume shared:/mounts/s:ro`: a write fails.
5. `--volume nope:/mounts/x` is refused ("no volume").

**Targets**
6. All of these are refused: `/etc`, `/home/admin`, `/workspace`, `/workspace/data`,
   `/mounts`, `/mounts/a/b`, `/mounts/..`, `/mounts/x,y`, `/mounts/a:b`, `mounts/a`, and a
   duplicate DST.

**Workspace**
7. a and b with `--workspace shared`: they see each other's files at `/workspace/data`;
   a's own `/workspace/x` isn't visible in b.
8. `own_tree` doesn't re-own the volume: a volume created `--owner 2000:2000`, mounted on
   a fresh node (so `own_tree` runs), is still owned by 2000 inside.
9. Refused: `--workspace` given twice; `--workspace nope`.
10. `--replace --no-workspace` unmounts it and the volume data stays. A file a made at
    `/workspace/data` before it got the volume is back.
11. A symlink `…/workspace/data → /etc` in the node's data: `--replace --workspace
    shared` is refused and the old node keeps running.
12. The post-removal guard on its own (the race is hard to time from outside): run the
    guard function in the manager on a prepared node data dir with a symlink → it's moved
    aside to `data.moved-*` with a warning.

**In use / remove**
13. `volume remove shared` is refused while a stopped node uses it; it succeeds after
    `node remove`.
14. `node remove --purge` leaves `$STATE_DIR/volumes/shared/data` intact.

**`--replace`**
15. `--replace` keeps the mounts; with new `--volume` it replaces them; `--no-volumes`
    clears them; `--no-volumes --volume …` is refused; `--no-volumes` without `--replace`
    is refused.
16. `--replace` with a volume whose folder is gone (deleted directly on the host, since
    `volume remove` refuses while in use) fails, and the old node keeps running.

**tmpfs**
17. `--tmpfs /mounts/t:8m`: `df` shows 8M; it's writable by the login user.
18. `--tmpfs /mounts/t:2g` with `TMPFS_MAX=1g` is refused; it's kept on `--replace`.

**Remote** (from `ctl` with `-H`)
19. `volume create/list/remove` work and appear in `manager logs`.
20. `node add … --mount …` → `DENIED` in the log.
21. On the client with `-H`, `--mount` is refused before connecting.
22. A remote `--replace` keeps an existing host mount, and `--no-mounts` clears it.

**Host folders** (dev conf with `MOUNT_ROOTS=(/srv/khaos-test)`)
23. Read-only by default (a write fails); `:rw` works.
24. Refused: `/var/run/docker.sock`, `/etc`, `$STATE_DIR/nodes/ctl`,
    `/srv/khaos-test/../../etc`, a symlink to `/etc` inside the root, a file, a FIFO, a
    path outside the roots, `/srv/khaos-tes` (a prefix that isn't a path component).
25. Nesting: b's `/srv/khaos-test/x` is refused under a's rw `/srv/khaos-test`; b's rw
    mount above a's ro one is refused; two ro mounts of the same path are allowed.
26. `MOUNT_ROOTS=(/etc/khaos-dev)` (= `$STATE_DIR`) or `(/)` → `manager start` refuses.
27. Changing `MOUNT_ROOTS` without restarting the manager → `--mount` is refused ("restart
    the node manager").
28. `node info` and `--machine` show all four kinds; `node list` shows `ws:shared +2`.

**Not testable here** (stated in the PR): SELinux hosts, NFS or other submounts under a
root, a real full disk, the symlink race in §8.2 itself, a daemon restart with mounts,
several hosts.

## 12. Implementation order (one commit each; `make lint` + `make demo` per step)

1. `KHAOS_TRUST` in the gate (then `nodemgr-run`) and khaos; routing for
   `volume` (host, `-H`, the gate).
2. `volume create/list/remove`, the lock, the in-use scan. Tests 1–2, 13, 19.
3. `/mounts` target rules, `--volume`, labels, `node info`/`list`. Tests 3–6, 14, 28 (in
   part).
4. `--workspace` with the mount-point guard. Tests 7–12.
5. `--replace` semantics for all kinds. Tests 15–16.
6. `--tmpfs` and `TMPFS_MAX`. Tests 17–18.
7. Host folders: `MOUNT_ROOTS`, the manager's roots and label, the checks, refusal at all
   three layers. Tests 20–27.
8. The volumes guide, `khaos.conf.example`, CLAUDE.md invariants, usage text.
9. (Later) `NODE_VOLUMES` defaults: volumes only.

## 13. Non-goals

- Changing mounts on a running node: Docker can't, and propagation or `nsenter` would
  break the rules above. Use `--replace`.
- Sharing or syncing across hosts.
- Size limits on volumes.
- Changing a volume's owner or mode after creation.
- Named Docker volumes.
- Single-file host mounts.
- Mounts under `/home`.
- Mounts on `ctl` or the node manager.
- Locking inside a shared workspace: one git worktree per node is the caller's job.
