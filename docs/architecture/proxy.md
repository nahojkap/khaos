# Outbound traffic: the edge proxy

The edge proxy, khaos's only way out, and how its domain list is synced between hosts.

Khaos containers never look up outside names. They send the **hostname** to the proxy,
and the proxy, which is on edge, looks it up and connects.

```mermaid
sequenceDiagram
    autonumber
    participant N as khaos node<br/>HTTPS_PROXY=http://10.20.0.10:3128
    participant P as edge-proxy (Squid)<br/>10.20.0.10
    participant R as Docker DNS → host resolvers
    participant S as example.com

    N->>P: CONNECT example.com:443
    P->>P: client in 10.20/16 or 10.21/16? port 443?<br/>domain in the allow-list?
    P->>R: resolve example.com
    R-->>P: 203.0.113.10
    P->>P: not a private / link-local / CGNAT address?
    P->>S: TLS tunnel
    S-->>N: (end-to-end TLS, the proxy can't read it)
```

- **The only way out.** Khaos has no route to the internet and no outside DNS. Only
  HTTP(S) through the proxy gets out: `apt`, `pip`, `npm`, `curl`, `git` over https.
  SSH, `git://`, SMTP and other protocols have no way out, by design.
- **Allow-list mode is the default.** Only listed domains get through. In open mode
  (`proxy start --mode open`) any public destination does.
- **Some destinations are always blocked, whatever the mode:** private, loopback,
  link-local (cloud metadata at `169.254.169.254`), CGNAT/Tailscale and multicast
  addresses. These are checked *after* the DNS lookup, so a public name pointing at
  `10.x` doesn't work either. Only ports 80 and 443 are allowed, and CONNECT only to 443.
- **`proxy start` sets it up in `khaos.conf`:** it adds `"tcp:10.20.0.10:3128"` to
  `KHAOS_TO_EDGE` and `CTRL_TO_EDGE` (and applies them), and sets `NODE_PROXY`, which
  new nodes get as their proxy settings (`--proxy` overrides it; `proxy start
  --update-nodes` covers nodes that already exist).
  `NO_PROXY` covers `*.khaos.internal` and `10.20/16`, `10.21/16`.
- **Client caveats.** Use `socks5h://` rather than `socks5://` with SOCKS clients, and
  configure Java apps with `-Dhttps.proxyHost`. Apps that ignore proxy settings can't
  get out at all.
- **Each host has its own proxy, sharing one allow-list.** Requests go out through the
  local host's proxy; the [domain list is synced](#how-the-list-is-synced).

## How the list is synced

```mermaid
sequenceDiagram
    autonumber
    participant A as Admin
    participant M1 as nodemgr host 1
    participant M2 as nodemgr host 2
    participant P2 as edge-proxy host 2

    A->>M1: proxy domains add .github.com
    M1->>M1: state: .github.com add t1 h1<br/>update host 1's proxy
    loop every SYNC_INTERVAL (30 s)
        M2->>M1: ssh with host 2's sync key: proxy state
        M1-->>M2: every domain's latest change (time, host)
        M2->>M2: merge: per domain, the newest change wins
        M2->>P2: write effective list, squid reconfigure
    end
```

- **Every change is recorded, and the newest wins.** Each add or remove is stored with
  its time and the host that made it. When lists are merged, each domain gets its
  newest change. So all hosts end up with the same list, in any order, even if some
  were offline for a while.
- **Removals stick.** A removal is kept as a marker, so a host that missed it can't
  bring the domain back. A re-add has to be newer than the removal.
- **Pull-only.** Each host's node manager reads the other hosts' lists every
  `SYNC_INTERVAL` seconds (default 30) and merges them. Run `proxy sync` to do it now.
  An unreachable host is skipped, reported once, and caught up later.
- **Sync keys can only read.** A host's node manager reads the others with its own sync
  key, which `wg-keys` creates and the `peer add` line carries. On the receiving node
  manager, a sync key can run exactly one thing, `proxy state`, which only reads the
  list. Entries dated more than 5 minutes in the future are ignored, as is any line
  that isn't a well-formed domain, change, time and host ID.
- **Clocks matter.** "Newest wins" relies on the hosts' clocks, so keep them in sync
  with NTP.
- **Squid gets a trimmed list.** It reads the global entries plus the local ones, with
  entries covered by a broader `.domain` left out. Removing `.github.com` therefore
  brings back an `api.github.com` that was also listed.

| Entry | Matches |
|---|---|
| `example.com` | exactly `example.com` |
| `.example.com` or `*.example.com` | `example.com` and every subdomain |

- **Bad input changes nothing.** If any domain in a command is invalid, nothing is
  changed. If the proxy rejects a new list, the previous one is restored.
- **Starting and stopping the proxy, and its mode,** are set on the host only.
