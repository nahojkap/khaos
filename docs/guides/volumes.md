# Shared data: volumes, tmpfs, host folders

Data nodes share or keep: managed volumes, tmpfs, host folders.

Three kinds of mount for khaos nodes (never for `ctl` or the node manager), specified in
[docs/specs/node-volumes.md](../specs/node-volumes.md):

```bash
# managed volumes: folders khaos keeps in $STATE_DIR/volumes/<V>/data on this host
sudo khaos volume create shared            # owner 1000:1000 (admin), mode 2770
sudo khaos volume create sets --owner 1000:1000 --mode 2750
sudo khaos volume list                     # NAME OWNER MODE SIZE USED-BY
# a workspace several nodes share (e.g. agents on one repository, a worktree each)
sudo khaos node add a --key-file id.pub --workspace shared   # at /workspace/data
sudo khaos node add b --key-file id.pub --workspace shared
# volumes, scratch space and host folders at /mounts/<name>
sudo khaos node add web --replace --volume sets:/mounts/sets:ro \
    --tmpfs /mounts/tmp:256m --mount /srv/khaos-share/src:/mounts/src
sudo khaos node add web --replace --no-tmpfs   # change mounts: recreate the node
sudo khaos volume remove sets                  # deletes the data; refused while used
```

| Kind | Option | Who | Default |
|---|---|---|---|
| Workspace volume | `--workspace V` (once) — always at `/workspace/data` | host and remote | rw |
| Managed volume | `--volume V:DST[:ro\|:rw]` | host and remote | rw |
| tmpfs (RAM, gone when the node stops) | `--tmpfs DST[:SIZE]` | host and remote | 64m, at most `TMPFS_MAX` (1g) |
| Host folder | `--mount SRC:DST[:ro\|:rw]` | **the host only**, under `MOUNT_ROOTS` | **ro** |

- **Targets.** Everything but the workspace volume goes to `/mounts/<name>`, exactly one
  level (never `/etc`, `/home`, `/workspace`…); no target twice; 16 mounts per node at
  most.
- **Volumes must exist** (`volume create`): a typo never creates an empty share. Volume
  commands work remotely too (`khaos -H 2 volume list`); `volume remove` is refused
  while any node, running or stopped, uses the volume. `node remove --purge` never
  deletes a volume.
- **Changing mounts means `--replace`** — Docker can't change a running container's
  mounts. Each kind is kept as it was unless you give new ones (they replace the old
  set) or clear it: `--no-workspace`, `--no-volumes`, `--no-tmpfs`, `--no-mounts`. A
  plain `node add` (after `node remove`, say) starts with none.
- **`/workspace/data`**: if a node made its own folder there before it got a workspace
  volume, the volume hides it; it's back after `--replace --no-workspace` (nothing is
  deleted, and khaos doesn't warn about it). The rest of `/workspace` stays the node's own.
- **Ownership.** The default owner (1000:1000, mode 2770) fits the default login user
  `admin`. For another `--user`, or an app user, create the volume with `--owner`; khaos
  never re-owns a volume (`volume create` sets it once; change it on the host if needed).
- **Host folders are host-only**: `--mount` is refused from `ctl`, with `-H`, and
  over SSH (logged as `DENIED`), because a mount on a node is in effect given to everyone
  who can manage that host's nodes. Remote callers can keep a node's host mounts on
  `--replace`, or drop them with `--no-mounts`, but never add or change one. Only
  folders under `MOUNT_ROOTS` (khaos.conf; restart the manager after changing it) can be
  mounted, given as their real path (no symlinks), never a file, socket or device, never
  `/etc`, `/run`, docker's state, `$STATE_DIR` or khaos.conf's folder, and no folder
  inside or above another node's read-write one. Submounts under a host folder aren't
  passed on. **A root trusts every host user who can write inside it**: `manager start`
  warns when a root or a folder above it is writable by others. Needs Docker 25+.
- **Per host, no sync.** Volumes, roots and host folders are this host's: `-H 2 volume
  create shared` is host 2's `shared`. Share across hosts with git, or something the
  nodes reach through the proxy.
- **Disk.** Volumes have no size limit: `volume list` shows their size. Put `$STATE_DIR`
  (or `$STATE_DIR/volumes`) on its own filesystem so one node can't fill the host's.

## Working in a shared volume

**There's no concurrency control.** khaos doesn't lock or merge anything in a shared
volume. Nodes that work on the same repository there must each use their own git
worktree (or branch): two agents in one checkout overwrite each other's work.

## Sharing data across hosts

Volumes are per host. To share data across hosts, or with machines outside khaos, mount a
network drive (NFS, SMB) on each host under `MOUNT_ROOTS` and give it to nodes as a host
folder (`--mount`): nodes can't reach the drive themselves, since khaos never reaches the
LAN. The same rules apply: a worktree per node, and no two hosts writing the same files.
For code, a git remote is often simpler than a shared drive.
