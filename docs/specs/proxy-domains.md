# Spec: the proxy's allowed domains

Tests: `tests/proxy.sh` (`make suite SUITE=proxy`, part of `make demo`), and the unit
tests of `internal/proxy`. Code: `internal/proxy` in the node manager (`proxy domains`,
`state`, `sync`, `start`, `stop`, `logs`, and `khaos sync`, its main process).

## 1. Terms

- **Global list:** synced to every host. Kept as a **state**: per domain, its latest
  change.
- **Local list:** one host's own, never synced.
- **Effective list:** what the proxy reads: the global adds and the local entries, each
  once, without those a broader `.domain` covers.
- **Entry:** `example.com` (that name), or `.example.com` (it and its subdomains;
  `*.example.com` is written so). Lowercase (ASCII), no trailing dot.

## 2. Commands

| Command | Where | Does |
|---|---|---|
| `proxy domains list` | node manager (`-H` works) | the header (`# host H proxy: MODE mode[, not running]`), then each entry with `global`/`local`, and `(covered by E)` where a broader one covers it |
| `proxy domains add [--local] DOMAIN...` | node manager | adds them; every domain is checked first, so a bad one changes nothing |
| `proxy domains remove [--local] DOMAIN...` | node manager | removes them: a `del` change in the state, or the line from the local list |
| `proxy state` | node manager; the only thing a sync key may run | the merged state |
| `proxy sync` | node manager (`-H` works) | reads every peer's state now, merges, applies |
| `khaos sync` | the node manager's main process | `proxy sync` every `SYNC_INTERVAL` seconds, quietly |
| `proxy start [--ip IP] [--mode allowlist\|open] [--image IMAGE] [--update-nodes]` | host only | writes the effective list and (re)starts the proxy with it, under the lock; the old proxy goes only once the lists are read; `--update-nodes`: khaos nodes without a proxy get `/etc/profile.d/khaos-proxy.sh` |
| `proxy stop` | host only | removes the proxy (only a container labelled `khaos.node=proxy`) |
| `proxy logs [N]` | node manager (`-H` works) | the last N lines (default 50), control characters escaped |

On the host, `khaos proxy start` first puts the proxy's lines into
`khaos.conf` (`KHAOS_TO_EDGE`, `CTRL_TO_EDGE`, `NODE_PROXY`) and applies the firewall;
then it goes to the node manager like the rest.

`proxy domains` without a subcommand is a usage error (it listed before).

## 3. Files

In `$STATE_DIR/proxy/` (0755; the proxy has it read-only at `/etc/squid/allow`), each
0644, replaced in one step, never through a symlink:

| File | Holds |
|---|---|
| `domains.state` | `domain<TAB>add\|del<TAB>time<TAB>host`, sorted by domain; time is 20 digits, nanoseconds since 1970 |
| `local-domains` | one entry per line |
| `allowed-domains` | the effective list, sorted bytewise |
| `.lock` | `flock(2)`: every change and every sync |

## 4. Rules

- **Merge:** per domain the newest change; the same time: the higher host ID; the same
  both: the first. Whatever order changes arrive in, every host ends with the same
  state, and deletions stick.
- **A change here always wins over what's there:** its time is now, or a nanosecond
  after the domain's latest change if that's later (another host's clock ahead).
- **A line that doesn't read is left out**, in this host's state and in what another
  host sends: a domain in its one form, `add` or `del`, 20 digits, a host ID 1-254
  without leading zeros. From another host, also nothing dated more than 5 minutes
  ahead, and at most 4 MiB.
- **Applying:** the effective list is written only where it differs, then a running
  proxy (the container `PROXY_CONTAINER`, labelled `khaos.node=proxy`) checks it (`squid
  -k parse`) and reads it (`squid -k reconfigure`). If it rejects it, all three files
  go back to what they were, and it's an error (`list not changed`). Without a running
  proxy the list is kept for when it starts.
- **Sync:** pull-only, from the node manager. Each peer (`WG_PEERS`, `$STATE_DIR/peers`)
  at `CTRL_PREFIX.ID.4`, as `nodemgr`, with `$STATE_DIR/sync_key`, host keys in
  `$STATE_DIR/sync/known_hosts` (accepted the first time), 20 s per host. A peer that
  can't be read is said, with why (quietly: only the first time, and when why changes),
  and noted in `$STATE_DIR/sync/.down-ID`: its time is when it was first missed, its
  line why (what ssh or that node manager said: a refused key, another khaos version,
  no answer) — `manager status` shows both; the file goes when it answers again. No sync key: an error, if there are peers;
  without peers there's nothing to read (before, every round failed).
- **`khaos sync`:** reads the host's khaos.conf each round (`SYNC_INTERVAL`, default 30,
  1-86400); a failed round is said, and the next one comes anyway. It links
  `/var/log/khaos-nodemgr.log` to the gate's audit log.

## 5. Tests (`tests/proxy.sh`)

1. `khaos sync` is the node manager's main process; the log link.
2. `add`: normalized, the state's lines, the effective list in the proxy, modes, `list`,
   adding twice.
3. Local: never in the state; a global remove of a local entry points at `--local`.
4. Refused: bad domains, after good ones too, change nothing; an unknown option; no
   subcommand.
5. Remote from ctl: list, add, remove, state, sync; never start or stop.
6. A sync key reads the state, and nothing else.
7. Sync: no peers; an unreachable peer, its warning, and since when.
8. The proxy stopped: the list still changes; `proxy start` writes the effective list
   and the proxy has it; its container (label, restart policy, address, the read-only
   mount); `--mode` and a missing image refused; a foreign container named like the
   proxy is left alone by start and stop; `proxy logs N`, remotely too.

Not tested in one container: reading another host's state over the tunnel (the merge
and the checks are unit-tested).
