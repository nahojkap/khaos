# Adding hosts

Joining hosts: WireGuard over Tailscale, and recording each host's node manager key.

On the new host, copy the repository and `khaos.conf` (with `HOST_ID=` empty — `up` asks for a new one), build the
images (including `khaos-wg`, unless `wireguard-tools` is installed). A host with peers
must be a Tailscale gateway:
on every host, first set `CONTROLLER_TAILSCALE=1` (and `CONTROLLER_INTERNET=1`), run
`controller start` and log `ctl` in ([Setting up Tailscale](tailscale.md#setting-up-tailscale));
`peer add`, `up` and `apply` refuse otherwise. The tunnel runs over the tailnet between
the gateways, so `wg-keys`
puts `ctl`'s tailnet address in the line, and needs `ctl` logged in. Then exchange keys:

```mermaid
sequenceDiagram
    participant H2 as new host 2
    participant H1 as host 1
    H2->>H2: khaos-setup.sh wg-keys
    Note over H2: prints: peer add '2|<wg key>|<ctl's 100.x>:51820|<sync key>'
    H2->>H1: run that line on host 1
    H1->>H1: khaos-setup.sh peer add '2|…' (applies immediately)
    Note over H1: prints host 1's own line
    H1->>H2: run that line on host 2
    H2->>H2: khaos-setup.sh up
    H1-->H2: tunnel up — check with: khaos-setup.sh peer list / test
```

- Hosts **behind NAT** need nothing special: Tailscale finds a path between the
  gateways, or relays through DERP. The tailnet's ACLs must let the gateways reach each
  other on UDP 51820 (the default policy allows everything).
- If a gateway's tailnet address changes (its machine was deleted and logged in again),
  run `wg-keys` there and `peer add` the new line on the other hosts.
- `peer list` shows each peer's gateway address. `(now …)` after it means WireGuard
  heard from that peer at another address, i.e. its packets bypassed the gateways.
- The fourth field of the line is the host's **sync key**, used for syncing proxy
  domains. `peer list` shows `SYNC yes/no` for each peer. For a peer added from an older
  line without it, run `wg-keys` on that host again and `peer add` the new line; that
  updates the peer.
- `peer list` shows each peer's handshake. A handshake older than about three minutes
  means that tunnel is down.
- Keep `CTRL_TO_KHAOS` and `static.hosts` consistent across hosts. Each host enforces
  its own rules for traffic arriving there (from each peer's `ctl` at `10.21.<ID>.3`).
- Each host needs its own controller, a Tailscale gateway: `controller start` there,
  and approve its route in the Tailscale admin console. `khaos-setup.sh test` fails if a
  host with peers has a controller that isn't a gateway.
