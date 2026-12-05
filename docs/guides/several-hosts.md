# Adding hosts

Joining hosts: WireGuard over Tailscale, and recording each host's node manager key.

A host with WireGuard peers must be a Tailscale gateway: its `ctl` carries the tunnel
between hosts over the tailnet (`peer add`, `up` and `apply` refuse otherwise). On a new
host, in this order:

1. **Install** with `install.sh --host` ([installing](install.md#a-client-a-host)), and
   in `/opt/khaos/khaos.conf` set `CONTROLLER_TAILSCALE=1` and `CONTROLLER_INTERNET=1`;
   leave `HOST_ID=` empty, `up` asks for one (different on every host).
2. **Networks and the node manager:**
   `sudo /opt/khaos/khaos-setup.sh up`, then
   `sudo khaos manager start --key-file ~/.ssh/id_ed25519.pub --ssh-config`.
3. **The proxy**, `sudo khaos proxy start`: khaos nodes' way out (`ctl` has its own,
   with `CONTROLLER_INTERNET=1`).
4. **The controller, as the gateway:**
   `sudo khaos controller start --key-file ~/.ssh/id_ed25519.pub --ts-authkey-file tskey.txt`,
   and approve its route in the Tailscale admin console
   ([Setting up Tailscale](tailscale.md#setting-up-tailscale)). `wg-keys` puts `ctl`'s
   tailnet address in its line, so `ctl` must be logged in first.
5. **Exchange keys** with each existing host (also a gateway). `peer add` applies at
   once and prints this host's line for the other side:

```mermaid
sequenceDiagram
    participant H2 as new host 2
    participant H1 as host 1
    H2->>H2: sudo /opt/khaos/khaos-setup.sh wg-keys
    Note over H2: prints: peer add '2|<wg key>|<ctl's 100.x>:51820|<sync key>'
    H2->>H1: run that line on host 1
    H1->>H1: sudo /opt/khaos/khaos-setup.sh peer add '2|…' (applies at once)
    Note over H1: prints host 1's own line
    H1->>H2: run that line on host 2
    H2->>H2: sudo /opt/khaos/khaos-setup.sh peer add '1|…' (applies at once)
    H1-->H2: tunnel up — check with: khaos-setup.sh peer list / test
```

6. **Check:** `sudo /opt/khaos/khaos-setup.sh peer list` (a recent handshake for each
   peer) and `sudo /opt/khaos/khaos-setup.sh test`.
7. **Clients** record the new host's node manager key once, comparing its fingerprint
   with `sudo khaos manager status` on that host: `khaos host add 2`
   ([managing nodes](nodes.md)). Then `khaos -H 2 …` works from them.

- Hosts **behind NAT** need nothing special: Tailscale finds a path between the
  gateways, or relays through DERP. The tailnet's ACLs must let the gateways reach each
  other on UDP 51820 (the default policy allows everything).
- If a gateway's tailnet address changes (its machine was deleted and logged in again),
  run `wg-keys` there and `peer add` the new line on the other hosts.
- `peer list` shows each peer's gateway address. `(now …)` after it means WireGuard
  heard from that peer at another address, i.e. its packets bypassed the gateways.
- The fourth field of the line is the host's **sync key**, used for syncing proxy
  domains. `peer list` shows `SYNC yes/no` for each peer; `peer add` with a new line
  from that host's `wg-keys` updates the peer.
- `peer list` shows each peer's handshake. A handshake older than about three minutes
  means that tunnel is down.
- Keep `CTRL_TO_KHAOS` and `static.hosts` consistent across hosts. Each host enforces
  its own rules for traffic arriving there (from each peer's `ctl` at `10.21.<ID>.3`).
- `khaos-setup.sh test` fails if a host with peers has a controller that isn't a
  gateway.
