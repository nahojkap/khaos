# DNS

How names resolve, on a host and across hosts. For anyone debugging a name.

```mermaid
sequenceDiagram
    autonumber
    participant C as container on host 1
    participant E as Docker embedded DNS<br/>127.0.0.11
    participant D1 as CoreDNS host 1<br/>10.20.1.2 / 10.21.1.2
    participant D2 as CoreDNS host 2<br/>10.20.2.2

    C->>E: web.h2
    E->>D1: web.h2.khaos.internal (via search domains)
    D1->>D2: forward zone h2.khaos.internal over WireGuard
    D2-->>D1: 10.20.2.20
    D1-->>C: 10.20.2.20
    C->>E: example.com
    E->>D1: example.com
    D1-->>C: SERVFAIL — outside names never resolve here
```

| Name | Resolves to |
|---|---|
| `<name>.h<ID>.khaos.internal` | khaos containers on host `<ID>` |
| `ctl.h<ID>.khaos.internal` | the controller of host `<ID>`, always `10.21.<ID>.3` (a fixed record, also while it's stopped) |
| `<name>.ctl.h<ID>.khaos.internal` | the rest of host `<ID>`'s controller network: `nodemgr.ctl.h<ID>…` |
| `<name>.khaos.internal` | your own aliases in `$STATE_DIR/dns/static.hosts` (`/etc/khaos` by default) |
| `dns.h<ID>…`, `dns.ctl.h<ID>…` | that host's CoreDNS |
| anything else | nothing (SERVFAIL), so DNS can't be used to get data out. Outside names are looked up by the [edge proxy](proxy.md#outbound-traffic-the-edge-proxy) |

- Records come from the running containers. Their container name is always used, plus
  any extra names in the `khaos.dns="app,api"` label. The records update as containers
  start and stop (`khaos-setup.sh dns-watch`).
- Each host's CoreDNS answers for itself and forwards other hosts' zones through the
  tunnel. No files need to be synced between hosts.
- In Compose, set `dns: [10.20.<ID>.2]` and
  `dns_search: [h<ID>.khaos.internal, khaos.internal]`, so short names like `web` and
  `web.h2` work. `khaos` sets this for you.
