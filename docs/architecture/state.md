# State on the host

What khaos keeps in `$STATE_DIR` (`STATE_DIR` in `khaos.conf`, default `/etc/khaos`), and
who writes it. For anyone backing a host up, moving it, or wondering what a file is.

`$STATE_DIR` is root's. The node manager has it mounted at the same path, so the paths
below mean the same inside it and on the host. Most of it is written only by the node
manager; `khaos-setup.sh` writes the host's own parts (keys, peers, DNS, the firewall's
record).

| Path | What | Written by |
|---|---|---|
| `nodes/NAME/authorized_keys/USER` | a node's login keys (read-only in the node) | node manager |
| `nodes/NAME/hostkeys/` | its SSH host keys: kept across `--replace`, so its fingerprint stays | node manager |
| `nodes/NAME/data/` | a khaos node's home and `/workspace` (root, 0700); kept by `node remove`, deleted by `--purge` | node manager |
| `nodes/NAME/trust-key.pub` | a trust group member's public key ([trust groups](../guides/trust-groups.md)) | node manager |
| `nodes/ctl/`, `nodes/nodemgr/` | the controller's and node manager's keys and host keys; `nodes/ctl/tailscale/` its Tailscale state, `nodes/ctl/ts-authkey` its auth key (0600) | node manager, `manager start` |
| `volumes/V/data/` | managed volume V, the only part ever mounted ([volumes](../guides/volumes.md)) | node manager |
| `creds/P`, `creds/P.meta`, `creds/nodes/NODE` | stored credentials (root-only), their scopes, and what each node was given ([credentials](../guides/coding-agents.md#credentials-log-in-once-per-host)) | node manager |
| `trust/G/` | trust groups' records and other hosts' snapshots | node manager |
| `proxy/` | the allowed domains: the global list's state, the local list, what the proxy reads | node manager |
| `khaos-nodemgr.log` | the audit log: every command the node manager ran or refused, secrets redacted (`khaos manager logs`) | node manager |
| `sync/authorized_keys`, `sync/known_hosts`, `sync/.down-ID` | the other hosts' sync keys (for the proxy-domain sync), their node managers' host keys, and peers it couldn't reach (since the file's time, and why) | `khaos-setup.sh`, node manager |
| `wg.key`, `sync_key`, `peers` | this host's WireGuard key and sync key, and the peers added with `peer add` | `khaos-setup.sh` |
| `dns/` | CoreDNS's configuration and records | `khaos-setup.sh` |
| `controller.rules` | which `CONTROLLER_INTERNET` and `CONTROLLER_TS_PORT` the firewall was last applied for | `khaos-setup.sh` |

The labels on a node's container are the only record of its role, user, mounts, tags,
credentials and trust group: there's no separate database to keep in step.

Every change goes through `flock(2)` locks (`creds/.lock`, `trust/.lock`, `proxy/.lock`,
`volumes/.lock`), and files are replaced whole, never half-written.

**Backing it up:** `$STATE_DIR` holds secrets (stored credentials, the Tailscale auth key,
private host and WireGuard keys): keep a backup as root-only as the original. The node
manager's host key is in it; a host set up again with a new one means
`khaos host add ID --replace` on each client.
