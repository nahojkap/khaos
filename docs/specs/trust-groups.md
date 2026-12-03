# Spec: trust groups

Tests: `tests/trust.sh` (`make suite SUITE=trust`, part of `make demo`), and the unit tests
of `internal/trust`. Code: `internal/trust` in the node manager (list, apply, rekey,
export, import); `khaos-nodes.sh` for `node add|remove` (joining, leaving) and, on the
client, `link`/`unlink`.

## 1. Terms

- **Trust group:** khaos nodes that may drive each other's hc terminals (`hc machine
  add`, `hc run --on`) over SSH. Off by default.
- **Member, lead:** a node's role, from its label `khaos.trust-group=G` or `G:lead` — the
  only record of its membership. A node is in at most one group.
- **Reaches:** may log in to, with its trust key. A member reaches every other member; a
  lead reaches the members; nobody reaches a lead.
- **Trust key:** `~/.ssh/khaos_trust_ed25519` in the node, made there as its login user.
  Only its public half leaves the node: `$NODES_DIR/<n>/trust-key.pub`.
- **Link:** the same group on two WireGuard peers made one. Each host keeps a
  **snapshot** of the other's members, `$STATE_DIR/trust/<G>/h<ID>`: a copy, made by a
  client with access to both node managers; `link` again after members change there.

## 2. Commands

| Command | Where | Does |
|---|---|---|
| `trust-group list [G]` | node manager (`-H` works, several hosts too) | members here and linked, trust-key fingerprints, each local member's state |
| `trust-group apply [G]` | node manager | renders every local member's files again from the records |
| `trust-group rekey NODE` | node manager | a new trust key in the (running) node; the group gets it |
| `trust-group export G` | node manager | `host ID`, then `member NAME ROLE USER KEY HOSTKEY CREDS` per local member with both keys |
| `trust-group import G --host ID [--member LINE]... [--dry-run]` | node manager | replaces host ID's snapshot (no `--member`: deletes it), then applies |
| `-H A,B trust-group link\|unlink G` | the client only | export from each host, `import --dry-run` into every other, then `import` |

`list`'s states: `ok`, `stale` (a file differs, or is extra), `no-key`, then `, stopped`
or `, no-hc`; a linked member shows `linked` and when its snapshot was written; a node
whose labels can't be read shows `its labels can't be read`. Its header says
`credentials: ok`, `DIFFER` (with the reasons) or `can't be checked`.

## 3. Rendered files

Per local member, `$NODES_DIR/<n>/trust/` (root, 0755; files 0644, each replaced in one
step), mounted read-only at `/etc/ssh/trust`. Each file starts with
`# khaos trust group G — written by the node manager (trust-group apply); changes here are overwritten`.

| File | Lines, per other member M of the group |
|---|---|
| `<user>` | if this node is a member and M has a trust key: `from="PREFIX.<M's host>.0/24",restrict,command="herdr-core connect" KEY khaos-trust:<M>.h<ID>` |
| `known_hosts` | if M is a member with a host key: `<M>.h<ID>.DOMAIN KEY` |
| `ssh_config` | the same M: `Host <M>.h<ID>` with `HostName`, `User`, `HostKeyAlias`, the trust key, `GlobalKnownHostsFile /etc/ssh/trust/known_hosts`, `UserKnownHostsFile /dev/null`, `StrictHostKeyChecking yes`, `BatchMode yes`, `ConnectTimeout 5` |
| `peers` | the same M: `<M>.h<ID>` |

Members are in order: this host's by name (bytewise), then the snapshots' (files in
byte order, lines as written). Anything else in the folder is deleted. `PREFIX` and
`DOMAIN` are `KHAOS_PREFIX` and `DNS_DOMAIN` from khaos.conf (an invalid one is an
error). A user named `known_hosts`, `ssh_config` or `peers` can't be rendered.

Until `node add|remove` are ported, `khaos-nodes.sh`'s `trust_files` writes the same
bytes (`tests/trust.sh` step 10 compares them).

## 4. Checks

- **Credentials:** no node may gain credentials through trust: each member must get
  every credential of the members it reaches (members equal, a lead ⊇ members).
  Checked on `node add`, `cred set` and `import` (this host's members with the new
  snapshot); `list` shows it for this host's members.
- **`import`**, everything checked in the node manager, never trusted from the caller:
  - `--host`: 1-254, not this host, a WireGuard peer (`WG_PEERS`, or `$STATE_DIR/peers`
    from `peer add`);
  - at most 64 `--member`s, and at most 64 members in the group with them;
  - each line: one line, eight fields; a node name (never `ctl` or `nodemgr`), not
    twice; `member` or `lead`; a user name; both keys one `ssh-ed25519` key each;
    credentials `-` or `provider:fingerprint,...` with known providers;
  - refused, with nothing changed, if a local member's labels can't be read (the group
    can't be checked).
- **Unreadable records are left out:** a member whose labels can't be read, or a
  snapshot line that doesn't read, reaches nobody and nobody reaches it, with a warning.
  `apply` empties such a member's files and fails, naming it.
- **Locks:** `$STATE_DIR/trust/.lock` for every change, taken before
  `$STATE_DIR/creds/.lock`. `$STATE_DIR/trust` and each group's folder are root's, 0700,
  never symlinks; snapshots are 0600.
- **The gate:** `list`, `apply`, `rekey` (khaos nodes only), `export` and `import` for
  the host and remote callers; `link`/`unlink` are refused (the client runs them); a
  sync key runs none of them.

## 5. Tests (`tests/trust.sh`)

1. The image: khaos-node's sshd reads `/etc/ssh/trust/%u`, its ssh includes the Host
   entries; not ctl's.
2. Bad `--trust-group` options are refused before anything changes.
3. Images that can't be members are refused; without hc, a warning.
4. Join: label, read-only mount, key made in the node, modes.
5. The files: members accept members and the lead; a lead accepts nobody.
6. hc: the machines appear by themselves.
7. What the trust key can't do: a shell, forwarding, sftp, the lead, a non-member, from
   ctl.
8. Host keys are pinned.
9. `apply`: idempotent; a hand-edited or extra file is `stale`, and restored.
10. `--replace` keeps group and key; the files don't change (bash and Go render alike).
11. `rekey`.
12. Leave and come back, live.
13. Two groups don't mix.
14. `node remove`; `--purge`.
15. Credentials: refused on node add and `cred set`, nothing changed.
16. From ctl (`-H`): join, leave, list, rekey; never ctl or the node manager.
17. A sync key can't run trust-group commands.
18. `import`: every check above, `--dry-run` (also remote), the snapshot and its modes,
    `list`, `export`, a bad snapshot line left out, unlink. Host 2 is made a peer by a
    line in `$STATE_DIR/peers` for the step.
19. hc through the forced command.
20. Everything removed: no trust files left.

Not tested in one container: linking two real hosts (`link`/`unlink` end to end).
