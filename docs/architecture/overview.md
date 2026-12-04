# Architecture overview

How khaos is built: the three networks on each host, and how hosts are joined. For
anyone setting it up or reasoning about it.

## One host

```mermaid
flowchart TB
    internet((Internet))
    tailnet((Tailnet))

    subgraph host["Host — HOST_ID 1"]
        fw{{"iptables<br/>KHAOS-FWD · KHAOS-IN · KHAOS-NAT"}}
        wg["khaos-wg<br/>WireGuard udp/51820<br/>(over the tailnet, via ctl)"]

        subgraph edge["edge — 10.20.0.0/24"]
            proxy["edge-proxy .10<br/>Squid :3128"]
        end

        subgraph khaos["khaos — 10.20.1.0/24"]
            web["web .20"]
            db["db .21"]
            dnsk["khaos-coredns .2"]
        end

        subgraph ctrl["controller — 10.21.1.0/24"]
            dnsc["khaos-coredns .2<br/>(same container)"]
            ctl["ctl .3<br/>the controller (bastion, tools,<br/>optionally the Tailscale gateway)"]
            mgr["nodemgr .4<br/>node manager"]
        end
    end

    proxy <--> internet
    edge -. "EDGE_TO_KHAOS<br/>(allow-list)" .-> khaos
    khaos -. "KHAOS_TO_EDGE<br/>(the proxy :3128)" .-> edge
    ctl -- "CTRL_TO_KHAOS<br/>(default: ssh, ping)" --> khaos
    ctl -- "CTRL_TO_EDGE" --> edge
    db -- "blocked" --x internet
    khaos <-- "khaos ↔ khaos" --> wg
    ctrl <-- "controller ↔ controller" --> wg
    ctl <-- "controller subnet only" --> tailnet
    wg <-. "the tunnel's UDP,<br/>relayed by ctl" .-> ctl
```

- **edge** is an ordinary Docker bridge with NAT. It's local to each host, so
  `10.20.0.10` always means "this host's proxy".
- **khaos** and **controller** are bridges with NAT turned off. All their traffic goes
  through the `KHAOS-FWD` chain, which is hooked into Docker's `DOCKER-USER` chain and runs
  before Docker's own rules. Anything not explicitly allowed is dropped and logged with
  the prefix `khaos-drop:`.
- One CoreDNS container (`khaos-coredns`) is attached to both khaos and controller, at
  `.2` on each.
- The controller network holds exactly three containers: CoreDNS (`.2`), the controller
  `ctl` (`.3`) and the node manager (`.4`). Only `ctl` has the controller rights.
- Docker assigns automatic addresses from `.128` to `.254`. Pin your own khaos IPs in `.3`–`.127`.

## Several hosts

```mermaid
flowchart LR
    subgraph H1["Host 1"]
        k1["khaos 10.20.1.0/24"]
        c1["controller 10.21.1.0/24"]
    end
    subgraph H2["Host 2"]
        k2["khaos 10.20.2.0/24"]
        c2["controller 10.21.2.0/24"]
    end
    subgraph H3["Host 3"]
        k3["khaos 10.20.3.0/24"]
        c3["controller 10.21.3.0/24"]
    end

    H1 <== "WireGuard (over the tailnet)" ==> H2
    H2 <== "WireGuard (over the tailnet)" ==> H3
    H1 <== "WireGuard (over the tailnet)" ==> H3

    subgraph TN["Tailnet"]
        laptop["remote client<br/>(laptop or remote-client container)"]
    end
    laptop -- "10.21.1.0/24<br/>via host 1's ctl (gateway)" --> c1
    laptop -- "10.21.2.0/24<br/>via host 2's ctl (gateway)" --> c2
```

- Each host has its **own** khaos and controller subnet (`10.20.<ID>`, `10.21.<ID>`).
  Traffic between hosts is *routed*, not bridged, so there are no duplicate IPs and no
  broadcast traffic crossing the tunnel.
- WireGuard is a **full mesh**: every host peers with every other host, and no host
  relays traffic for another. `khaos-setup.sh peer add/remove` manages the peer list.
- **Every host with peers is a Tailscale gateway** (`CONTROLLER_TAILSCALE=1`): remote
  clients reach each host's controller subnet directly. Between hosts, WireGuard is still
  the only path.
- **The tunnel runs over the tailnet**. A peer's endpoint is its
  `ctl`'s tailnet address (`100.x`). The host routes it through its own `ctl`, which
  masquerades the tunnel's UDP as itself and forwards what arrives on its own `100.x`
  port 51820 to the host. Tailscale does the NAT traversal (or relays through DERP), so
  no host needs an inbound port. The host's UDP 51820 accepts only its peers' gateways,
  through `ctl`, and is closed to everything else. Khaos traffic stays inside WireGuard:
  the tailnet only carries its encrypted packets between gateways, and khaos is still
  never advertised. Why khaos keeps its own tunnel instead of routing over Tailscale:
  `ctl` relays only encrypted UDP, so a compromised `ctl` can't read or inject khaos
  traffic; khaos subnets stay off the tailnet and its ACLs; packets leave `khaos-wg` with
  their real sources, so the host's firewall stays the one policy; and a host joins the
  mesh only when the others `peer add` its key.
- Only khaos and controller traffic crosses the tunnel. Edge traffic, host services and
  anything else are dropped at both ends.
- MTU: the tunnel and the khaos network use 1220, which is Tailscale's 1280 less
  WireGuard's 60 bytes, so nothing is fragmented. The controller network keeps Docker's
  MTU, so `ctl`'s own Tailscale packets fit; TCP across the tunnel is clamped to 1220.

## Limitations

- **IPv4 only.** No IPv6 rules are set.
- **iptables only.** Docker's experimental nftables backend isn't supported.
- **Full mesh.** N hosts need N−1 peers each, and no host relays traffic for another.
- **Two layers.** Between hosts, packets are encrypted twice (WireGuard inside
  Tailscale), and the tunnel's MTU is 1220. Throughput between hosts is lower than with
  a direct WireGuard link.
- **Networks can't be changed in place.** Changing `HOST_ID`, a prefix or the MTU means
  recreating the networks: detach containers, then `down` and `up`.
- **Shared trust.** Every host's controller can reach every other host's controller
  SSH; keys are what protect it. Anyone allowed to use a gateway's route can reach every
  controller.
- **The gateway is the bastion.** With `CONTROLLER_TAILSCALE=1`, the container that
  holds SSH access to khaos is also on the tailnet (and, with `CONTROLLER_INTERNET=1`,
  on the internet). Khaos is still never advertised.
- **One controller is enforced, not made impossible.** Root can `docker rm -f ctl`;
  `node list` warns, `khaos-setup.sh test` fails, and `controller start` restores it.
- **HTTP(S) only out of khaos.** Anything that can't use an HTTP proxy has no way out.
- **Root on the host.** The node manager holds the Docker socket, so its SSH keys
  amount to root on that host. Treat them like it.
