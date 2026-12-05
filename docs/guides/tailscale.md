# Remote clients via Tailscale

Tailscale: each host's controller as a gateway, and remote clients. For setting it up.

```mermaid
flowchart LR
    subgraph TN["Tailnet"]
        laptop["remote client<br/>Tailscale client, accepts routes"]
    end
    subgraph H1["Host 1"]
        subgraph ctrl["controller 10.21.1.0/24"]
            ctl["ctl .3 — the controller, Tailscale gateway<br/>advertises 10.21.1.0/24 ONLY"]
            mgr["nodemgr .4"]
        end
        subgraph khaos["khaos 10.20.1.0/24"]
            web["web"]
        end
    end

    laptop -- "WireGuard (Tailscale)" --> ctl
    ctl -- "SNAT, same subnet" --> mgr
    laptop -- "ssh -J ctl" --> ctl
    ctl -- "CTRL_TO_KHAOS" --> web
```

- A host's **gateway** is its controller with `CONTROLLER_TAILSCALE=1`. It advertises
  only controller subnets. It refuses to start if it's attached to a khaos network,
  refuses routes outside `10.21.0.0/16`, and drops anything from the tailnet that isn't
  for itself or an advertised controller subnet. With `CONTROLLER_INTERNET=1` it's also
  the only container with public DNS servers (`TS_GATEWAY_DNS`, after CoreDNS), so
  Tailscale can find its own servers.
- A **remote client** is any tailnet device that accepts routes: a laptop, or the
  `khaos-controller` image with `TS_MODE=remote` (which refuses to start on a khaos
  host's networks). It isn't a controller: it reaches the controllers and node managers,
  and hops through a host's `ctl` to reach khaos, so `CTRL_TO_KHAOS` still decides
  what's allowed:
  ```bash
  ssh -J admin@ctl.h1.khaos.internal admin@web.h1.khaos.internal
  khaos -H 1,2 node list
  ```

**One bastion for everything from outside.** Through the tunnel, a host's controller
reaches every host's nodes and node managers (CoreDNS forwards every peer's names, and
`CTRL_TO_KHAOS` allows every host's `ctl`). So pick one host's `ctl` as your bastion, the
one your gateway (or published port) leads to, and set it once where you connect from:

```bash
export KHAOS_JUMP=admin@ctl.h1.khaos.internal   # e.g. in your laptop's shell profile
khaos -H 2 node list             # reaches host 2's manager through it
khaos -H 2 node add web --key-file ~/.ssh/id_ed25519.pub --ssh-config
ssh web.h2                                # its entry jumps through the same bastion
```

`-J` overrides it for one command. In a controller it's ignored: the controller reaches
nodes directly. On a host, `-H` reaches node managers through the tunnel without it, but
`--ssh-config` does need a jump: your own `ssh` on the host doesn't resolve khaos
names. Without `-J` or `KHAOS_JUMP` (which sudo drops unless you pass
`--preserve-env=KHAOS_JUMP`), it jumps through that host's `ctl` and pins its host key
in your `known_hosts` too (the controller's own entry uses its fixed address, no jump):

```bash
sudo khaos node add web --key-file ~/.ssh/id_ed25519.pub --ssh-config
ssh web.h1                                # ProxyJump admin@10.21.1.3
```

Any host's `ctl` can be the bastion: with peers, every host is a gateway, so the node
managers are reachable directly from the tailnet, and if one host's tunnels are down you
can jump through another host's `ctl`.

---

## Setting up Tailscale

1. Make the host's controller its gateway: in `khaos.conf` set `CONTROLLER_TAILSCALE=1`
   and `CONTROLLER_INTERNET=1` (direct connections; without it Tailscale goes through
   the proxy, slower), then
   `sudo khaos controller start --ts-authkey-file tskey.txt`
   (or `TS_AUTHKEY` in `khaos.conf`; without a key, `docker logs ctl` shows a login URL).
   It re-applies the firewall for `CONTROLLER_INTERNET` and recreates `ctl` as the
   gateway, keeping its host key and keys.
2. In the Tailscale admin console:
   - **approve the route** `10.21.<ID>.0/24`;
   - add **split DNS**: send `khaos.internal` to `10.21.<ID>.2`;
   - restrict `10.21.0.0/16` to your admin group with **ACLs**.
3. Remote clients need nothing more than accepting routes. You can also run
   [`remote-client.compose.yaml`](../../images/controller-node/remote-client.compose.yaml)
   on any machine with Docker (not on a khaos host), with the release's controller image:
   `KHAOS_CONTROLLER_IMAGE=$(khaos version --images | sed -n 's/^controller=//p')`.

A host with WireGuard peers must be a gateway, so with several hosts every host's
`ctl` advertises its own subnet: approve each route. The gateways also carry the hosts'
WireGuard tunnel between them:
if your ACLs aren't "allow all", let them reach each other on UDP 51820 (for example,
log them in with a tagged auth key, `tag:khaos-gw`, and allow `tag:khaos-gw` →
`tag:khaos-gw:51820`). Split DNS can point at any one
host's CoreDNS (it forwards the other hosts' zones over the mesh). A gateway can also
carry other hosts' subnets as a fallback, `CONTROLLER_TS_ROUTES="10.21.1.0/24,10.21.2.0/24"`
(reached over its tunnels).

**Hosts on the same LAN.** Each `ctl` sits behind its host's NAT, so the only local
address Tailscale knows for it is `10.21.<ID>.3`, which the other hosts can reach only
through the khaos tunnel (that path is blocked: it would put Tailscale inside itself).
Two hosts behind the same router then share one public address and talk through a
Tailscale relay (DERP), unless the router hairpins UDP; most home routers don't, for
anything but a static port forward. `sudo khaos controller status` shows it:
`!! … through Tailscale's relay`. Set `CONTROLLER_TS_PORT=41641` (and
`CONTROLLER_INTERNET=1`) on those hosts, then `controller start`: the host publishes
that UDP port on its LAN address (the default route's source, or `CONTROLLER_TS_ADDR`)
to `ctl`'s tailscaled, which offers `<LAN address>:41641` to the tailnet as a direct
path. Only tailscaled's
port is let in, and only from outside the host's Docker networks; the tunnel's port stays
closed. `controller status` then shows `ok lan …` and, once Tailscale switches over,
`direct to 192.168.x.x:41641`. It also helps a host whose router forwards that UDP port
from the internet (a hard NAT on the other side). Each host on the same address needs a
port of its own if the router forwards them.
