# Configuration reference

Every khaos.conf setting.

`khaos.conf` is plain Bash (khaos reads it without running it; `khaos-setup.sh` sources
it), and required: it's looked for next to `khaos-setup.sh` and above khaos's `bin/`
(also through the link on your PATH): `/opt/khaos/khaos.conf` for an `install.sh --host`
install, a checkout's own otherwise; not in the current directory. Set `CONF=` to use a
different file (`sudo` drops it from the environment: `sudo env
CONF=/path/khaos.conf /opt/khaos/khaos-setup.sh up`). Root-only (it may hold
`TS_AUTHKEY`).
`install-service` writes the config's path into the systemd units.

| Setting | Default | Meaning |
|---|---|---|
| `HOST_ID` | — (asked for) | Unique per host, 1–254. Picks `10.20.<ID>` and `10.21.<ID>`. If empty, `up` asks for it and saves it here |
| `KHAOS_PREFIX` / `CTRL_PREFIX` | `10.20` / `10.21` | First two octets of the khaos and controller subnets |
| `EDGE_SUBNET` | `10.20.0.0/24` | the edge network (each host's own) |
| `EDGE_NET` / `KHAOS_NET` / `CTRL_NET` | `khaos-edge` / `khaos` / `khaos-controller` | the Docker networks' names |
| `EDGE_BR` / `KHAOS_BR` / `CTRL_BR` | `br-edge` / `br-khaos` / `br-ctrl` | their bridges |
| `KHAOS_TO_EDGE` | — | local khaos → local edge |
| `EDGE_TO_KHAOS` | — | local edge → local khaos |
| `CTRL_TO_KHAOS` | `tcp::22 icmp::` | the controller `ctl` (any host's) → khaos (any host) |
| `CTRL_TO_EDGE` | `all::` | the local `ctl` → local edge |
| `KHAOS_TO_HOST` / `CTRL_TO_HOST` | — | khaos / the local `ctl` → this host's own services |
| `CONTROLLER_USER` / `CONTROLLER_SUDO` | `admin` / `1` | the controller's login user, and passwordless sudo for it |
| `CONTROLLER_PUBLISH` | — | a host port for the controller's SSH (a bastion), e.g. `2222` |
| `CONTROLLER_INTERNET` | `0` | `1` = direct internet for `ctl` (only; `controller start` re-applies the firewall) |
| `CONTROLLER_TAILSCALE` | `0` | `1` = `ctl` is also this host's Tailscale gateway (needs `CONTROLLER_INTERNET=1` or the proxy). Required on a host with WireGuard peers |
| `CONTROLLER_TS_ROUTES` / `CONTROLLER_TS_SSH` | — / `0` | gateway: controller subnets to advertise (default: this host's); Tailscale SSH |
| `CONTROLLER_TS_PORT` / `CONTROLLER_TS_ADDR` | — / the default route's source | gateway: tailscaled's UDP port, published on this host address and offered to the tailnet as a direct path, for hosts on the same LAN; needs `CONTROLLER_INTERNET=1`, not `WG_PORT`. Read by khaos and `khaos-setup.sh` (the firewall lets it in) |
| `WG_PEERS` | — | peers as `id\|pubkey\|tailnet-ip:port\|synckey` (the peer's `ctl` on the tailnet); prefer `peer add`, which stores them in `$STATE_DIR/peers` |
| `WG_IF` | `khaos-wg` | the WireGuard interface |
| `WG_PORT` / `WG_MTU` | `51820` / `1220` | WireGuard port (`ctl` relays it, read by khaos and `khaos-setup.sh`); MTU of the tunnel and the khaos network (Tailscale's 1280 less 60) |
| `DNS_DOMAIN` | `khaos.internal` | DNS domain |
| `DNS_ENABLE` | `1` | `0` = no CoreDNS (`khaos-setup.sh`) |
| `DNS_IMAGE` / `DNS_CONTAINER` | `coredns/coredns:1.12.0` / `khaos-coredns` | CoreDNS's image and container |
| `LOG_DROPS` | `1` | log dropped packets (`journalctl -k \| grep khaos-drop`) |
| `STATE_DIR` | `/etc/khaos` | keys, peers, DNS files, node data |
| `NODE_IMAGE` / `CONTROLLER_IMAGE` / `NODE_MGR_IMAGE` / `PROXY_IMAGE` | khaos's own (`khaos version --images`) | the images khaos runs. A release runs its own infrastructure images, by digest, pulled when needed, and `ghcr.io/nahojkap/khaos-node:latest`, pulled again on every `node add` (any registry image tagged `latest` is); a development build what `make images` builds. Setting them is for development: `manager status` and `controller status` say when they differ from a release's |
| `WG_IMAGE` | khaos's (`wg=` in `khaos version --images`) | runs `wg` for `khaos-setup.sh` when wireguard-tools isn't installed |
| `NODE_PROXY` | — | default HTTP(S) proxy for new nodes; `proxy start` sets it |
| `PROXY_IP` / `PROXY_CONTAINER` | the edge subnet's `.10` / `edge-proxy` | the edge proxy's address (`proxy start --ip`'s default) and container |
| `SYNC_INTERVAL` | `30` | seconds between proxy-domain syncs (node manager) |
| `PROXY_MODE` | `allowlist` | edge proxy: `allowlist` or `open`; private ranges are always blocked |
| `TS_GATEWAY_DNS` | `1.1.1.1 9.9.9.9` | public DNS for the controller as a Tailscale gateway with direct internet |
| `TS_AUTHKEY` | — | Tailscale auth key for the controller's first login (keep the file root-only) |
| `MOUNT_ROOTS` | `()` (off) | host folders `node add --mount` may use, e.g. `(/srv/khaos-share)`; read by `manager start` (restart it after a change) |
| `TMPFS_MAX` | `1g` | largest `node add --tmpfs` size |
