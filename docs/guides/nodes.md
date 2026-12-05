# Managing nodes

Managing khaos nodes: adding, changing and removing them, on this host or another.

```bash
khaos node        # a command on its own (or with --help): its help — also
                             # volume, cred, trust-group, controller, manager, proxy
# on a host (as root) — this host
sudo khaos node add web --key-file id.pub --from 10.21.0.0/16 --alias www -- my-app
sudo khaos node keys web --append --github alice # live, no restart
sudo khaos node add web --replace --image my-node:2   # keeps host key, keys, home, /workspace
sudo khaos node info web                          # known_hosts line, ssh config
sudo khaos node remove web --purge                # deletes keys, home and /workspace too

# from a host's controller (ssh ctl.h1) — through a host's node manager, once its
# host key is recorded (below)
khaos host add 2                   # shows its fingerprint, records it once you say so
khaos node list                    # its own host (default)
khaos -H 2 node add web --key-file ~/.ssh/id_ed25519.pub
khaos -H 1,2,3 node list
```

| Where it runs | No `-H` | `-H 2` |
|---|---|---|
| On a host, as root | this host's node manager (`docker exec`) | host 2's node manager at `10.21.2.4` (or this one, if this is host 2) |
| In the controller (`ctl`) | its own host's node manager | host 2's node manager |
| Remote client | asks for `-H` | host 2's node manager |

A host doesn't use CoreDNS, so with `-H` it can't resolve `nodemgr.ctl.h2.khaos.internal`;
it goes to the manager's fixed address (`<CTRL_PREFIX>.<id>.4`) instead. Its connection
leaves through the tunnel from the host's controller-network gateway (`10.21.1.1` on
host 1), so host 2 treats it like traffic from host 1's controller network: node
managers yes, khaos no (only each host's `ctl` gets `CTRL_TO_KHAOS`). `sudo` drops your SSH agent, so pass it through (or give a key file with
`-i`); without either, khaos warns before connecting:

```bash
sudo --preserve-env=SSH_AUTH_SOCK khaos -H 2 node add web --key-file ~/.ssh/id_ed25519.pub
```

Over SSH, khaos only talks to a node manager whose host key it has recorded, never to
the one it's shown first (there's no "accept on first use"). Record each host's once,
where you run khaos:

```bash
khaos host add 2                         # fetched over the route -H 2 takes; compare
                                         # the fingerprint with 'manager status' on host 2
khaos host add 2 --fingerprint SHA256:…  # or give it: recorded only if it matches
ssh host2 sudo khaos manager status --machine | khaos host import -   # or import it
khaos host list                          # what's recorded, and the fingerprints
```

They're kept in `~/.config/khaos/known_hosts` (under `sudo`, the invoking user's), one
line per host. A host that was set up again has a new key: until `khaos host add 2
--replace` (which shows the old and the new fingerprint), khaos refuses to reach it.

Node data is kept on the host in `/etc/khaos/nodes/<name>/`. The node's authorized
keys are mounted read-only, so you can change them while the node runs. Its SSH host
key is kept too, so recreating a node doesn't change its identity.

A khaos node's **home and `/workspace`** live there as well, in `data/home` and
`data/workspace`, so they survive `--replace`, image updates and `node remove` (only
`--purge` deletes them, together with the keys). Interactive SSH sessions start in
`/workspace`; `ssh node cmd`, scp and sftp start in the home folder, where
`~/workspace` links to it. Details:

- **On the host, `data/` is root-only (0700).** The files inside belong to the node's
  login user (UID 1000 for `admin`), which on the host is some other user: the 0700
  keeps them, and the agents' logins in the home, away from that user. Root on the
  host and node-manager key holders can read them, as they can everything else.
- **Ownership is fixed by the node.** At start-up it gives home and `/workspace` to its
  login user when they aren't theirs yet (a new node, `--user` changed), and a new home
  gets the usual skeleton files. Mounts below them are left alone.
- **Disk use grows** with what you keep there (repositories, agent transcripts, the VS
  Code server): `sudo du -sh /etc/khaos/nodes/*/data`.
- **Custom images** that put files in `/home/<user>` won't see them, as the home is
  mounted over it: use `/etc/skel` (copied into a new, empty home) or a system path.
