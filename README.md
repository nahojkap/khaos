# khaos

Tooling for running Docker workloads on an **isolated network that spans several hosts**.
Workloads can't reach the internet or anything outside it, and only each host's one
management container, its *controller* (`ctl`), can get in.

Every host gets three Docker networks:

| Network (Docker name) | Subnet | Purpose |
|---|---|---|
| **edge** (`khaos-edge`) | `10.20.0.0/24` (same on every host) | Talks to the internet: the edge proxy (khaos's only way out), reverse proxies, mirrors |
| **khaos** (`khaos`) | `10.20.<HOST_ID>.0/24` | Isolated workloads ("khaos nodes"), plus CoreDNS (`.2`, the same container as on controller). No internet. Reaches khaos on every host, plus only the edge ports you allow |
| **controller** (`khaos-controller`) | `10.21.<HOST_ID>.0/24` | Management: exactly one **controller**, `ctl` at `.3`, plus the node manager (`.4`) and CoreDNS (`.2`). Only `ctl` reaches khaos (SSH and ping by default) on every host. Nothing can connect in |

Hosts are joined by **WireGuard**, so khaos and controller networks span every host.
The tunnel runs over **Tailscale**, relayed by each host's `ctl`, so hosts need no open
ports, port forwards or public addresses.
Each host runs **CoreDNS**, so containers have stable names on all hosts. **Tailscale**
links remote clients in, at the controller layer only (a host's `ctl` can be its
gateway); khaos is never on the tailnet. An **edge proxy** (Squid) on each host is khaos's only way out. It allows listed
domains only, and it does the DNS lookups. The domain list is **synced between all
hosts**. A **node manager** on each host is
the only thing that creates and manages nodes: the host's own `khaos` goes
through it too, and controllers anywhere reach it (khaos nodes and the proxy's domain
list only) over a locked-down SSH command. Every change is in its audit log.
Each host has **exactly one controller**, `ctl` at `10.21.<HOST_ID>.3`
(`ctl.h<HOST_ID>.khaos.internal`), never more and never none while it has khaos nodes.

All of it is plain Bash, iptables, Docker, WireGuard and CoreDNS. No orchestrator is needed.

> **Heads-up: this is a very vibe-coded project.** Nearly all of it was written by an AI
> coding agent, with a human steering, reviewing and testing it on a couple of real hosts.
> It has tests and a firewall that tries hard, but it hasn't had an independent security
> review. Read the scripts before you trust them with anything that matters.

---

## Contents

- [Architecture](#architecture)
  - [One host](#one-host)
  - [Several hosts](#several-hosts)
  - [Traffic policy](#traffic-policy)
  - [DNS](#dns)
  - [Outbound traffic: the edge proxy](#outbound-traffic-the-edge-proxy)
  - [Managing nodes through the node manager](#managing-nodes-through-the-node-manager)
  - [The controller](#the-controller)
  - [Remote clients via Tailscale](#remote-clients-via-tailscale)
- [Repository layout](#repository-layout)
- [Requirements](#requirements)
- [Installing khaos](#installing-khaos)
- [Quick start (one host, from the checkout)](#quick-start-one-host-from-the-checkout)
- [Adding hosts](#adding-hosts)
- [Managing nodes](#managing-nodes)
  - [Shared data: volumes, tmpfs, host folders](#shared-data-volumes-tmpfs-host-folders)
- [Allowing domains](#allowing-domains)
  - [Coding agents: Claude Code, Copilot, Codex, Gemini](#coding-agents-claude-code-copilot-codex-gemini)
  - [Credentials: log in once per host](#credentials-log-in-once-per-host)
  - [Trust groups: nodes that drive each other's terminals](#trust-groups-nodes-that-drive-each-others-terminals)
- [Remote clients via Tailscale](#setting-up-tailscale)
- [Configuration reference](#configuration-reference)
- [Command reference](#command-reference)
- [Development](#development)
- [Limitations](#limitations)

---

## Architecture

### One host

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

### Several hosts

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

### Traffic policy

Read each row as **from**, each column as **to**. ✅ = allowed, ❌ = dropped, and
`NAME` = allowed by that allow-list in `khaos.conf`.

| From ↓ / To → | Internet | edge (local) | khaos (local) | khaos (other hosts) | controller (any host) | the host itself |
|---|---|---|---|---|---|---|
| **edge** | ✅ | ✅ | `EDGE_TO_KHAOS` | ❌ | ❌ | (not managed) |
| **khaos** | only via the edge proxy | `KHAOS_TO_EDGE` | ✅ | ✅ | ❌ | `KHAOS_TO_HOST` |
| **controller** (`ctl`) | `CONTROLLER_INTERNET` | `CTRL_TO_EDGE` (default: all) | `CTRL_TO_KHAOS` (default: ssh, ping) | `CTRL_TO_KHAOS` | ✅ | `CTRL_TO_HOST` |
| **rest of the controller network** (node manager) | ❌ | ❌ | ❌ | ❌ | ✅ | ❌ |
| **tailnet** (remote client) | — | ❌ | ❌ (hop via a host's `ctl`) | ❌ | advertised controller subnets | ❌ |
| **outside → published port** | — | ✅ (Docker default) | ❌ | — | `ctl`'s SSH (`CONTROLLER_PUBLISH`) | — |

Replies to allowed connections always pass. Rules are written as `proto:ip:port`. An
empty IP means "the whole target network" and an empty port means "any port", for
example `tcp::22`, `tcp:10.20.0.10:3128`, `icmp::`, `all::`.

### DNS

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
| `<name>.khaos.internal` | your own aliases in `/etc/khaos/dns/static.hosts` |
| `dns.h<ID>…`, `dns.ctl.h<ID>…` | that host's CoreDNS |
| anything else | nothing (SERVFAIL), so DNS can't be used to get data out. Outside names are looked up by the [edge proxy](#outbound-traffic-the-edge-proxy) |

- Records come from the running containers. Their container name is always used, plus
  any extra names in the `khaos.dns="app,api"` label. The records update as containers
  start and stop (`khaos-setup.sh dns-watch`).
- Each host's CoreDNS answers for itself and forwards other hosts' zones through the
  tunnel. No files need to be synced between hosts.
- In Compose, set `dns: [10.20.<ID>.2]` and
  `dns_search: [h<ID>.khaos.internal, khaos.internal]`, so short names like `web` and
  `web.h2` work. `khaos` sets this for you.

### Outbound traffic: the edge proxy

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

### Managing nodes through the node manager

```mermaid
sequenceDiagram
    autonumber
    participant A as Admin<br/>(any host's ctl)
    participant K as khaos -H 2
    participant M as nodemgr on host 2<br/>sshd: one user, no shell
    participant R as khaos gate (root)
    participant D as Docker on host 2

    A->>K: node add web --key-file ~/.ssh/id.pub -- my-app
    K->>K: read key files / GitHub keys locally
    K->>M: ssh nodemgr@nodemgr.ctl.h2.khaos.internal<br/>its khaos version, then the arguments, NUL-separated on stdin
    M->>R: ForceCommand → sudo khaos gate
    R->>R: allow-list check (khaos nodes only)<br/>audit → $STATE_DIR/khaos-nodemgr.log
    R->>D: khaos node add web …
    D-->>A: IP, DNS name, known_hosts line, ssh config
```

The node manager holds the Docker socket, so it's locked down:
- **SSH:** one user, key-only. Logins get no shell, terminal, port forwarding or file
  transfer.
- **Commands:** every login runs the gate, `khaos gate`. It accepts `node add`, `node remove`,
  `node keys`, `node info`, `node list` and `node status` **only for khaos nodes**, plus `proxy domains`, `proxy sync` and
  `proxy logs`. Other hosts' sync keys may only run `proxy state`, which reads the
  domain list. It refuses the controller (`controller …`, and the name `ctl` in any
  node command, whether or not its container exists) and the node manager itself.
- **No shell parsing:** arguments arrive NUL-separated on stdin, so a shell never
  interprets them. Anything after `--` is only ever the command run inside the new node.
- **The same release line:** a caller states its khaos version first, and the gate refuses
  one of another X.Y (a patch release apart is fine): update the older one.
- **The host goes through it too:** on the host, `khaos` doesn't touch Docker
  itself for nodes or the proxy. It hands the command to the node manager with
  `docker exec` (no SSH), into the same gate. As the host's root, that caller
  may also manage the controller (`controller start/stop`) and the proxy. Only
  `manager start/stop/logs/status` run directly on the host (khaos itself: the
  checkout's `bin/khaos`), so the node manager must be running for anything else. Its
  khaos must be the same version as `bin/khaos`; `make images` builds both. After an
  update, `make images` and `manager start`. Until then the host's commands are refused
  (a newer khaos would pass options the old one doesn't know), and `manager status`
  says so.
- **Audit log:** every command, allowed or refused, is logged with the caller's IP and
  SSH key fingerprint, or `host:<user>` for the host's own commands. Tailscale auth
  keys are blanked out.
- **Changing access:** who may manage nodes is set on the host itself
  (`khaos node keys nodemgr …`).

### The controller

Each host has **exactly one controller: `ctl` at `10.21.<HOST_ID>.3`**, named
`ctl.h<HOST_ID>.khaos.internal`.
It's the admin's way in (SSH bastion and tools, `khaos`), and optionally the
host's Tailscale gateway.

- **Created from `khaos.conf`:** `sudo khaos controller start --key-file
  ~/.ssh/id_ed25519.pub` makes it from the `CONTROLLER_*` settings (user, Tailscale
  gateway, published SSH port, direct internet), through the node manager. Run it again
  after changing them: it recreates `ctl` only when its settings or image changed
  (`--replace` always), keeps its host key and keys, and starts it if it's stopped. When
  `CONTROLLER_INTERNET` changed, it re-applies the firewall too.
- **Never more:** the name `ctl` and the address `.3` are fixed, and `controller start`
  refuses while anything else is on the controller network. There's no other way to make
  a controller.
- **Never none:** a khaos node can't be added while the host has no `ctl`, and
  `controller stop` is refused while khaos nodes exist. `ctl` runs with
  `--restart always`; `node list` warns and `khaos-setup.sh test` fails if it's missing
  or stopped.
- **Only `ctl` has the controller rights:** `CTRL_TO_KHAOS`, `CTRL_TO_EDGE` and
  `CTRL_TO_HOST` apply to its address (and to each other host's `.3` over the tunnel),
  not to the node manager or anything else on the controller network.
- **Nothing remote touches it:** the node manager refuses `controller …` from anyone but
  the host, and the name `ctl` in any node command, whether or not its container exists.

**Coming from several controllers per host** (no automatic migration): rebuild the
images; in `khaos.conf` replace `CTRL_INTERNET`, `CTRL_INTERNET_IPS`, `PUBLISHED_TO_CTRL`
and `NODE_CTRL_IMAGE` with the `CONTROLLER_*` settings (see `khaos.conf.example`); remove
the old controllers and gateways (`docker rm -f <name>`, their data in
`/etc/khaos/nodes/<name>/` with it) and anything else attached to `khaos-controller`;
`khaos-setup.sh apply`; `manager start` again; `controller start --key-file …`; then
re-run `--ssh-config` where you use it and point `KHAOS_JUMP` at
`admin@ctl.h<ID>.khaos.internal`.

### Remote clients via Tailscale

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

## Repository layout

```
.
├── khaos-setup.sh            per-host networks, firewall, WireGuard peers, CoreDNS, tests
├── cmd/, internal/           khaos (Go): create/manage nodes — locally, or on any host with -H
├── khaos.conf.example        per-host settings (copy to khaos.conf)
├── docs/adr/                 architecture decisions not implemented yet (0001: --dockerfile)
├── docs/specs/               implementation specs (node-volumes.md, credentials.md)
├── tests/                    sandbox test suites, part of make demo, each runnable alone
│                             (make suite SUITE=…): volumes.sh (volumes, tmpfs, host folders),
│                             creds.sh (tags, credentials), ts-authkey.sh, gateway.sh,
│                             wg-relay.sh (the tunnel through stand-in gateways), status.sh,
│                             ts-lan.sh, trust.sh (trust groups, hc), help.sh; lib.sh (helpers)
├── images/                   Docker images (build them with `make images`)
│   ├── khaos-node/           node image: Debian + sshd (key-only) + login user + hc (herdr-core)
│   │                         + claude, copilot, codex, gemini (+ Node.js); its 'base' stage
│   │                         (khaos-base) is without those
│   │   ├── Dockerfile
│   │   ├── entrypoint.sh
│   │   ├── sshd_config       key-only; allows ssh -J through it, no agent forwarding; a trust
│   │   │                     group's keys from /etc/ssh/trust (khaos-node only)
│   │   ├── workspace.sh      /etc/profile.d: interactive logins start in /workspace
│   │   ├── khaos-creds.sh   /etc/profile.d: the credentials the node manager gave it
│   │   ├── khaos-hc-peers.sh keeps hc's machines in step with the node's trust group
│   │   └── compose.yaml      plain-Compose example
│   ├── controller-node/      khaos-controller image: khaos-base + khaos + Tailscale
│   │   ├── Dockerfile
│   │   ├── ts-entrypoint.sh  TS_MODE=off | gateway | remote
│   │   ├── ts-nat.sh         khaos-ts-nat: a gateway relays the host's WireGuard port, SNATs clients
│   │   └── remote-client.compose.yaml   a remote client (TS_MODE=remote), off-host
│   ├── edge-proxy/           khaos-proxy image: Squid on edge, khaos's only way out
│   │   ├── Dockerfile
│   │   └── entrypoint.sh     builds squid.conf (mode, blocked ranges, allow-list)
│   ├── nodemgr/              khaos-nodemgr image: the node manager
│   │   ├── Dockerfile
│   │   ├── sshd_config       one user, no shell/tty/forwarding, ForceCommand khaos gate
│   │   └── sudoers           nodemgr may run only 'khaos gate' as root
│   └── wg-tools/             khaos-wg image: `wg`, for hosts without wireguard-tools
│       └── Dockerfile
├── .devcontainer/            dev container (Docker-in-Docker sandbox + Claude Code)
├── Makefile                  lint, images, test, demo
└── CLAUDE.md                 notes for Claude Code: layout and invariants
```

## Requirements

- Linux hosts with Docker 20.10 or newer. The images build with the classic builder or
  BuildKit (the Dockerfiles use no BuildKit-only syntax). Docker must use its default **iptables** firewall backend,
  not the experimental nftables one. `khaos-setup.sh` uses Docker's `DOCKER-USER` chain.
- Bash 4.4 or newer, `iproute2`, and `iptables`.
- For several hosts: a kernel with WireGuard (5.6 or newer), `/dev/net/tun`, and a
  Tailscale account. Each host's `ctl` is its Tailscale gateway and carries the tunnel,
  so no ports need opening and hosts may sit behind NAT. The host OS doesn't run
  Tailscale: if it does, its routes can take the tunnel's packets past `ctl`.
  `wireguard-tools` is optional: without it, `khaos-setup.sh` runs `wg` from the
  `khaos-wg` image (`make images`), and makes keys with `openssl`.
- For remote clients: a Tailscale account.
- IPv4 only.

## Installing khaos

A release of khaos is one binary, verified as it's installed:

```sh
curl -fsSL https://github.com/nahojkap/khaos/releases/latest/download/install.sh | sh
```

It needs `minisign` (`apt install minisign`, `brew install minisign`): `install.sh` checks
the release's `SHA256SUMS` against the release key it carries (`release/minisign.pub`:
`RWT48xTTBCbG9nyzfY2fLP080pjKu84QD/sj+PAfoPhV8iC6MxeQWBut`), then the binary's checksum,
and installs nothing otherwise. The line doesn't check `install.sh` itself; to do that,
download it with `SHA256SUMS` and `SHA256SUMS.minisig` from the release, check them
(`minisign -Vm SHA256SUMS -P <the key>`, `sha256sum -c --ignore-missing SHA256SUMS`), read
it, run it. Options after `sh -s --`: `--version vX.Y.Z`, `--prefix DIR` (default
`/usr/local`).

- **A client** (a laptop, a remote client): that's all; then `khaos host add ID` for each host.
- **A host** still needs the repository's checkout (`khaos-setup.sh`, `khaos.conf`): install
  the release into it, so khaos finds them (`… | sh -s -- --prefix "$PWD"` in the checkout,
  then `sudo ln -sf "$PWD/bin/khaos" /usr/local/bin/khaos`). A release runs its own
  images, by digest, and pulls them; `make images` isn't needed.

Every binary and image is also signed with cosign (keyless, by the release workflow):

```sh
cosign verify-blob khaos-linux-amd64 --bundle khaos-linux-amd64.sigstore.json \
  --certificate-identity-regexp '^https://github.com/nahojkap/khaos/.github/workflows/release.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
cosign verify ghcr.io/nahojkap/khaos-nodemgr:X.Y.Z \
  --certificate-identity-regexp '^https://github.com/nahojkap/khaos/.github/workflows/release.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## Quick start (one host, from the checkout)

```bash
# 1. configuration
cp khaos.conf.example khaos.conf        # allow-lists etc.; `up` asks for the HOST_ID

# 2. images, and bin/khaos (the same khaos the node manager runs) — on your PATH
make images                                     # each image: see 'images:' in the Makefile
sudo ln -sf "$PWD/bin/khaos" /usr/local/bin/khaos   # it finds this checkout (khaos.conf) through the link

# 3. networks, firewall, DNS (as root)
./khaos-setup.sh up
./khaos-setup.sh test                           # isolation + DNS checks with throwaway containers
./khaos-setup.sh install-service                # re-apply at boot, keep DNS records in sync

# 4. the node manager — every node and proxy command below goes through it
sudo khaos manager start --key-file ~/.ssh/id_ed25519.pub --ssh-config

# 5. the way out: proxy + allowed domains (proxy start also adds its firewall rules
#    and NODE_PROXY to khaos.conf)
sudo khaos proxy start
sudo khaos proxy domains add deb.debian.org .pypi.org files.pythonhosted.org

# 6. the controller, ctl at 10.21.<ID>.3 (settings: CONTROLLER_* in khaos.conf) —
#    khaos nodes need it
sudo khaos controller start --key-file ~/.ssh/id_ed25519.pub --ssh-config

# 7. a node (--ssh-config: straight into your ~/.ssh/config and known_hosts)
sudo khaos node add web --ip 10.20.1.20 --key-file ~/.ssh/id_ed25519.pub --ssh-config -- my-app
```

## Adding hosts

On the new host, copy the repository and `khaos.conf` (with `HOST_ID=` empty — `up` asks for a new one), build the
images (including `khaos-wg`, unless `wireguard-tools` is installed). A host with peers
must be a Tailscale gateway:
on every host, first set `CONTROLLER_TAILSCALE=1` (and `CONTROLLER_INTERNET=1`), run
`controller start` and log `ctl` in ([Setting up Tailscale](#setting-up-tailscale));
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

## Managing nodes

```bash
khaos node        # a command on its own (or with --help): its help — also
                             # volume, cred, trust-group, controller, manager, proxy
# on a host (as root) — this host
sudo khaos node add web --key-file id.pub --from 10.21.0.0/16 --alias www -- my-app
sudo khaos node keys web --append --github alice # live, no restart
sudo khaos node add web --replace -- my-app:v2    # keeps host key, keys, home, /workspace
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

### Shared data: volumes, tmpfs, host folders

Three kinds of mount for khaos nodes (never for `ctl` or the node manager), specified in
[docs/specs/node-volumes.md](docs/specs/node-volumes.md):

```bash
# managed volumes: folders khaos keeps in $STATE_DIR/volumes/<V>/data on this host
sudo khaos volume create shared            # owner 1000:1000 (admin), mode 2770
sudo khaos volume create sets --owner 1000:1000 --mode 2750
sudo khaos volume list                     # NAME OWNER MODE SIZE USED-BY
# a workspace several nodes share (e.g. agents on one repository, a worktree each)
sudo khaos node add a --key-file id.pub --workspace shared   # at /workspace/data
sudo khaos node add b --key-file id.pub --workspace shared
# volumes, scratch space and host folders at /mounts/<name>
sudo khaos node add web --replace --volume sets:/mounts/sets:ro \
    --tmpfs /mounts/tmp:256m --mount /srv/khaos-share/src:/mounts/src
sudo khaos node add web --replace --no-tmpfs   # change mounts: recreate the node
sudo khaos volume remove sets                  # deletes the data; refused while used
```

| Kind | Option | Who | Default |
|---|---|---|---|
| Workspace volume | `--workspace V` (once) — always at `/workspace/data` | host and remote | rw |
| Managed volume | `--volume V:DST[:ro\|:rw]` | host and remote | rw |
| tmpfs (RAM, gone when the node stops) | `--tmpfs DST[:SIZE]` | host and remote | 64m, at most `TMPFS_MAX` (1g) |
| Host folder | `--mount SRC:DST[:ro\|:rw]` | **the host only**, under `MOUNT_ROOTS` | **ro** |

- **Targets.** Everything but the workspace volume goes to `/mounts/<name>`, exactly one
  level (never `/etc`, `/home`, `/workspace`…); no target twice; 16 mounts per node at
  most.
- **Volumes must exist** (`volume create`): a typo never creates an empty share. Volume
  commands work remotely too (`khaos -H 2 volume list`); `volume remove` is refused
  while any node, running or stopped, uses the volume. `node remove --purge` never
  deletes a volume.
- **Changing mounts means `--replace`** — Docker can't change a running container's
  mounts. Each kind is kept as it was unless you give new ones (they replace the old
  set) or clear it: `--no-workspace`, `--no-volumes`, `--no-tmpfs`, `--no-mounts`. A
  plain `node add` (after `node remove`, say) starts with none.
- **`/workspace/data`**: if a node made its own folder there before it got a workspace
  volume, the volume hides it; it's back after `--replace --no-workspace` (nothing is
  deleted, and khaos doesn't warn about it). The rest of `/workspace` stays the node's own.
- **Ownership.** The default owner (1000:1000, mode 2770) fits the default login user
  `admin`. For another `--user`, or an app user, create the volume with `--owner`; khaos
  never re-owns a volume (`volume create` sets it once; change it on the host if needed).
- **Host folders are host-only**: `--mount` is refused from `ctl`, with `-H`, and
  over SSH (logged as `DENIED`), because a mount on a node is in effect given to everyone
  who can manage that host's nodes. Remote callers can keep a node's host mounts on
  `--replace`, or drop them with `--no-mounts`, but never add or change one. Only
  folders under `MOUNT_ROOTS` (khaos.conf; restart the manager after changing it) can be
  mounted, given as their real path (no symlinks), never a file, socket or device, never
  `/etc`, `/run`, docker's state, `$STATE_DIR` or khaos.conf's folder, and no folder
  inside or above another node's read-write one. Submounts under a host folder aren't
  passed on. **A root trusts every host user who can write inside it**: `manager start`
  warns when a root or a folder above it is writable by others. Needs Docker 25+.
- **Per host, no sync.** Volumes, roots and host folders are this host's: `-H 2 volume
  create shared` is host 2's `shared`. Share across hosts with git, or something the
  nodes reach through the proxy.
- **Disk.** Volumes have no size limit: `volume list` shows their size. Put `$STATE_DIR`
  (or `$STATE_DIR/volumes`) on its own filesystem so one node can't fill the host's.

## Allowing domains

Every host runs its own proxy, and they all share one **global** domain list. Add or
remove a domain on any host, or from any host's controller through any node manager,
and every host's proxy picks it up. A host can also keep **local** entries that never
leave it.

```bash
khaos proxy domains add .github.com deb.debian.org   # global: all hosts
khaos proxy domains add --local mirror.internal.lan  # this host only
khaos proxy domains remove deb.debian.org            # removed on all hosts
khaos proxy domains list                             # global + local, with what's covered
khaos -H 1,2,3 proxy sync                            # sync now instead of waiting
khaos -H 2 proxy logs 50                             # recent requests on host 2
```

### How the list is synced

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

### Coding agents: Claude Code, Copilot, Codex, Gemini

`khaos-node` comes with [Claude Code](https://code.claude.com/docs) (`claude`),
[GitHub Copilot CLI](https://github.com/github/copilot-cli) (`copilot`),
[OpenAI Codex CLI](https://github.com/openai/codex) (`codex`) and
[Gemini CLI](https://github.com/google-gemini/gemini-cli) (`gemini`, run by Debian's
Node.js), pinned in `images/khaos-node/Dockerfile`. Controllers and the node manager
don't have them. Their self-updates are off, and they can't replace themselves anyway
(root-owned): to update, change the pinned versions and rebuild. Each keeps its settings
in the login user's home (`~/.claude` and `~/.claude.json`, `~/.copilot`, `~/.codex`,
`~/.gemini`), which is kept on the host (see [Managing nodes](#managing-nodes)): it
survives `--replace` and image updates. Only `node remove --purge` deletes it.

Sign in either per node, in a browser (below), or once per host, with long-lived
tokens and API keys the node manager hands out to the nodes
([Credentials](#credentials-log-in-once-per-host)).

- **Start them in `/workspace`** (interactive sessions start there) or a repository
  inside it. They remember which folders you trust: say yes once for `/workspace` and
  once for each repository you clone into it. Claude Code never remembers trust for the
  home folder itself, so it would ask every time there.
- **Copilot asks whether to store its token in plain text**: the node has no keychain,
  so answer yes, or it asks you to sign in again in every session. The token ends up in
  `~/.copilot/config.json`, on the host in the node's root-only `data/` folder.
- **`ssh node 'claude -p …'`** starts in the home folder, in a non-login shell (no
  proxy, no stored credentials): use `ssh node 'bash -lc "cd /workspace && claude -p …"'`.
- **hc** (herdr-core): its server starts with the node, as the login user, in
  `/workspace`, with a login shell's environment (the proxy, the credentials the node
  has then). herdr-app and other machines (`hc machine add`, over SSH) attach to it, so
  terminals keep running when they disconnect. A new terminal with no command is a
  login shell, like an SSH session (`/workspace`, the proxy, the current credentials),
  set in `~/.config/herdr-core/config.toml`, which a node writes when there is none (it
  never changes yours: add `shell = ["env", "-u", "KHAOS_IN_WORKSPACE", "bash", "-l"]`
  to it). `hc run CMD` and `hc exec CMD` run `sh -c CMD` with the server's environment,
  in the caller's folder (`hc` on the node) or `/workspace` (herdr-app); credentials
  pushed later reach them only after a node restart or `hc server restart` in an SSH
  session (the new server takes that session's environment and folder; terminals keep
  running), or use `hc run 'bash -lc CMD'`.
  Nodes in one [trust group](#trust-groups-nodes-that-drive-each-others-terminals)
  are each other's hc machines.
- Browser sign-ins aren't shared between nodes: one compromised node would expose them all.

Like everything in khaos, they reach the internet only through the edge proxy
(`HTTPS_PROXY` is set in SSH sessions; all four use it). Allow their domains once,
for all hosts:

```bash
# Claude Code: API, sign-in (claude.ai or Console account)
khaos proxy domains add api.anthropic.com claude.ai platform.claude.com
# Copilot CLI: sign-in (device flow), API
khaos proxy domains add github.com api.github.com .githubcopilot.com \
  copilot-proxy.githubusercontent.com origin-tracker.githubusercontent.com
# Codex CLI: API (and auth.openai.com chatgpt.com for a ChatGPT sign-in)
khaos proxy domains add api.openai.com
# Gemini CLI: API (and oauth2.googleapis.com accounts.google.com
# cloudcode-pa.googleapis.com for a Google sign-in)
khaos proxy domains add generativelanguage.googleapis.com
```

Sign in from an SSH session (`claude`; `copilot` then `/login`; `codex`; `gemini`): each
prints a URL to open in a browser on your own machine, which doesn't need the proxy.

Not in the list above, add them if you want what they're for: for Claude Code,
`http-intake.logs.us5.datadoghq.com` (telemetry; off with `DISABLE_TELEMETRY=1`),
`raw.githubusercontent.com` (`/release-notes`), `mcp-proxy.anthropic.com` (claude.ai
connectors), `registry.npmjs.org` and `github.com` (plugins); for Copilot,
`collector.github.com`, `copilot-telemetry.githubusercontent.com` and
`default.exp-tas.com` (telemetry, experiments). The lists come from
[Claude Code's network requirements](https://code.claude.com/docs/en/network-config#network-access-requirements)
and [GitHub's Copilot allowlist](https://docs.github.com/en/copilot/reference/copilot-allowlist-reference);
the Codex and Gemini lists are the API hosts only. If something is still refused,
`khaos proxy logs` shows what was asked for.

### GitHub CLI and AWS CLI

`khaos-node` also comes with the [GitHub CLI](https://cli.github.com/) (`gh`, with
Debian's `git`) and the [AWS CLI v2](https://docs.aws.amazon.com/cli/) (`aws`), pinned
in `images/khaos-node/Dockerfile` like the agent CLIs; controllers and the node manager
don't have them. They can't update themselves (root-owned) and gh's update notices are
off: to update, change the pinned versions and rebuild. Their settings and sign-ins
live in the login user's home (`~/.config/gh`, `~/.aws`), kept on the host like the
agents' (see [Managing nodes](#managing-nodes)). The node has no keychain, so
`gh auth login` stores its token in plain text in `~/.config/gh/hosts.yml`.

Both use the edge proxy (`HTTPS_PROXY`, in SSH sessions). Allow what you use:

```bash
# gh and git over HTTPS: API, sign-in (device flow), clones, release downloads
khaos proxy domains add github.com api.github.com codeload.github.com \
  objects.githubusercontent.com
# aws: every service endpoint, and IAM Identity Center sign-in (aws sso login)
khaos proxy domains add .amazonaws.com
```

`aws sso login` and `gh auth login` print a URL to open in a browser on your own
machine. `git` over SSH (`git@github.com:…`) doesn't go through the proxy, so it
doesn't work from a khaos node: use HTTPS, which git does with gh's token (the image
sets gh as git's credential helper for github.com). Rather than `gh auth login` on
every node, store a token once per host: `cred set github` (below).

### Credentials: log in once per host

Instead of signing in on every node, store long-lived credentials once per host; the
node manager writes them into the khaos nodes:

| Provider | What to store | The node gets |
|---|---|---|
| `claude` | a token from `claude setup-token` (Claude subscription, about a year) or an API key | `CLAUDE_CODE_OAUTH_TOKEN` / `ANTHROPIC_API_KEY` |
| `copilot` | a fine-grained GitHub token with the "Copilot Requests" permission (classic `ghp_` tokens don't work) | `COPILOT_GITHUB_TOKEN` |
| `codex` | an OpenAI API key | `OPENAI_API_KEY`, and a `codex login --with-api-key` |
| `gemini` | a Gemini API key | `GEMINI_API_KEY` (Gemini asks once to use it) |
| `github` | a GitHub personal access token (fine-grained `github_pat_…` or classic `ghp_…`) or `gh auth token`'s `gho_…`; short-lived app tokens (`ghu_`, `ghs_`) are refused | `GH_TOKEN`, for `gh` and `git` over HTTPS |

```bash
sudo khaos cred login claude            # a throwaway container runs 'claude setup-token':
                                                   # sign in, then paste the token it prints
sudo khaos cred set copilot             # asks for the token (hidden)
sudo khaos cred set codex --value-file key.txt --tag ai   # only nodes tagged ai
sudo khaos cred set gemini --nodes 'dev-*,ci'           # nodes named dev-... and ci
sudo khaos cred set github --tag ci     # gh and git push on nodes tagged ci
sudo khaos cred list                    # fingerprints, scopes, what each node has
sudo khaos cred push                    # bring nodes up to date (e.g. after a restart)
sudo khaos cred remove codex            # from the store and every node
khaos -H 2,3 cred set claude                 # from a controller: asked once, set on hosts 2 and 3
sudo khaos cred share claude --to 2,3   # this host's stored value to hosts 2 and 3
sudo khaos cred login claude --to 2,3   # ...or right after signing in
```

- **Where they live:** on the host, root-only in `$STATE_DIR/creds`; in a node, in
  `~/.config/khaos/creds.env` (0600), read by login shells (SSH sessions, `bash -lc`, new hc terminals),
  not by the node's app. Pushing works on running nodes, without a restart; a new node
  (`node add`, `--replace`) gets them right away. A stopped node keeps its last copy;
  `cred list` shows it as `old` or `missing` until `cred push`.
- **Which nodes:** a provider's scope is set with it (`--tag T`; `--nodes LIST`, node
  names or globs, comma-separated — `web,dev-*`, `*` any characters, `?` one; both: both
  must match; none: every node) and kept until it's set again. `cred list` shows each
  provider's scope, and `cred set` prints which nodes got it. A node can opt out or limit itself: `node add --creds none` or
  `--creds claude,codex` (kept on `--replace`). Tags: `node add --tag ai,web`.
  `cred push|clear --tag/--nodes` only pick the nodes acted on now.
- **Never shown:** values aren't printed, logged (the audit log says `<redacted>`), put
  in a command line or in a container's environment; `cred list` shows fingerprints.
- **Trust:** everyone who may manage khaos nodes on a host (the host, node-manager key
  holders) can get and replace these, and every node in scope holds them (and every
  node of its [trust group](#trust-groups-nodes-that-drive-each-others-terminals) can read them). Scope them,
  use keys with limits, rotate them (`cred set` again, then revoke the old one with the
  provider: `cred remove` doesn't).
- **`cred login`** needs the proxy and its Claude domains (it warns otherwise); the
  container is khaos-node's `claude`, read-only, without mounts or capabilities.

### Trust groups: nodes that drive each other's terminals

A khaos node is not trusted by other nodes — unless they are in the same **trust
group**. Members can drive each other's [hc](https://herdr.dev/core/) terminals: list
them, read them, type into them, start new ones (`hc run --on`, `hc exec --on`), for
example a lead agent handing work to others. Off by default.

```bash
sudo khaos node add a --key-file id.pub --trust-group dev        # a member
sudo khaos node add b --key-file id.pub --trust-group dev        # a <-> b
sudo khaos node add o --key-file id.pub --trust-group dev:lead   # o -> a, b
sudo khaos trust-group list                      # members, keys, state
sudo khaos node add b --replace --no-trust-group # b leaves
khaos -H 1,2 trust-group link dev                     # from ctl: dev on hosts 1 and 2
```

```bash
# on a: the others are hc machines already, named <name>.h<ID>
hc ls                                    # a's terminals, and b.h1/t1 ...
hc run --on b.h1 --bg claude             # an agent on b
hc exec --on b.h1 'git -C /workspace/repo status'
```

- **Roles:** members reach every other member; a lead (`G:lead`) reaches the members
  and nobody reaches it. A node is in at most one group; `--replace` keeps it (leave
  with `--no-trust-group`). Joining or leaving recreates that node only.
- **One trust domain:** whoever is in a node can be its login user in every node it
  reaches — the workspace, the home, the credentials, and root with sudo. So
  members must get the **same credentials**, a lead at least theirs: `node add`
  (`--creds`, `--tag`) and `cred set` (scopes) refuse anything else. Put only nodes
  that work on the same thing in one group; `--no-sudo` keeps it to the login user.
- **Only hc:** each node gets a key of its own (made in it, `~/.ssh/khaos_trust_ed25519`;
  only the public half leaves it). The others accept it from that node's host's khaos
  subnet, for `herdr-core connect` only — no shell, scp/sftp, git over SSH or
  forwarding. Host keys are pinned (`/etc/ssh/trust/known_hosts`), so nothing prompts.
  Nothing lands in your own `~/.ssh`.
- **hc's machines follow by themselves:** within ~15 s of a change, each member adds
  the nodes it may reach as hc machines and removes the ones that left (machines you
  add yourself are left alone). A member that's down is added when it comes up.
- **Across hosts:** `-H A,B trust-group link G` (from a controller, a remote client or a
  host) joins G on host A and G on host B, for every pair of the hosts given, through
  both node managers with your access to them; each side checks the other's members and
  their credentials first. It's a snapshot: link again after members change or
  `rekey` on either side. `unlink` undoes it.
- **Keys:** `trust-group rekey NODE` makes a new one; `node remove` (and leaving) drops
  the node from every member at once; a node added later under that name isn't a member
  without `--trust-group`. `trust-group apply` writes all files again (it's run after
  every change anyway); `list` says `stale` if one was edited.
- **Images:** `--trust-group` needs an image built from khaos-node (its sshd reads
  `/etc/ssh/trust/<user>`); older or other images are refused.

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
   `images/controller-node/remote-client.compose.yaml` on any machine with Docker
   (not on a khaos host).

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
anything but a static port forward. `khaos controller status` shows it:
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

## Configuration reference

`khaos.conf` is plain Bash (khaos reads it without running it; `khaos-setup.sh` sources
it), and required: it's looked for in the checkout (next to `khaos-setup.sh`, and the
`bin/khaos` a link on your PATH points to), not in the current directory. Set `CONF=` to use a different file (`sudo`
drops it from the environment: `sudo env CONF=/path/khaos.conf ./khaos-setup.sh up`).
`install-service` writes the config's path into the systemd units.

| Setting | Default | Meaning |
|---|---|---|
| `HOST_ID` | — (asked for) | Unique per host, 1–254. Picks `10.20.<ID>` and `10.21.<ID>`. If empty, `up` asks for it and saves it here |
| `KHAOS_PREFIX` / `CTRL_PREFIX` | `10.20` / `10.21` | First two octets of the khaos and controller subnets |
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
| `WG_PEERS` | — | peers as `id\|pubkey\|tailnet-ip:port\|synckey` (the peer's `ctl` on the tailnet); prefer `peer add`, which stores them in `/etc/khaos/peers` |
| `WG_PORT` / `WG_MTU` | `51820` / `1220` | WireGuard port (`ctl` relays it, read by khaos and `khaos-setup.sh`); MTU of the tunnel and the khaos network (Tailscale's 1280 less 60) |
| `DNS_DOMAIN` | `khaos.internal` | DNS domain |
| `LOG_DROPS` | `1` | log dropped packets (`journalctl -k \| grep khaos-drop`) |
| `STATE_DIR` | `/etc/khaos` | keys, peers, DNS files, node data |
| `NODE_IMAGE` / `CONTROLLER_IMAGE` / `NODE_MGR_IMAGE` / `PROXY_IMAGE` | khaos's own (`khaos version --images`) | the images khaos runs. A release runs its own infrastructure images, by digest, pulled when needed, and `ghcr.io/nahojkap/khaos-node:latest`; a development build what `make images` builds. Setting them is for development: `manager status` and `controller status` say when they differ from a release's |
| `WG_IMAGE` | khaos's (`wg=` in `khaos version --images`) | runs `wg` for `khaos-setup.sh` when wireguard-tools isn't installed |
| `NODE_PROXY` | — | default HTTP(S) proxy for new nodes; `proxy start` sets it |
| `SYNC_INTERVAL` | `30` | seconds between proxy-domain syncs (node manager) |
| `PROXY_MODE` | `allowlist` | edge proxy: `allowlist` or `open`; private ranges are always blocked |
| `TS_GATEWAY_DNS` | `1.1.1.1 9.9.9.9` | public DNS for the controller as a Tailscale gateway with direct internet |
| `TS_AUTHKEY` | — | Tailscale auth key for the controller's first login (keep the file root-only) |
| `MOUNT_ROOTS` | `()` (off) | host folders `node add --mount` may use, e.g. `(/srv/khaos-share)`; read by `manager start` (restart it after a change) |
| `TMPFS_MAX` | `1g` | largest `node add --tmpfs` size |

## Command reference

**`khaos-setup.sh`** (as root on a host)

| Command | |
|---|---|
| `up` / `apply` / `down` | create / re-apply / remove networks, WireGuard, rules, CoreDNS |
| `wg-keys` | create this host's key; print the `peer add` line for other hosts |
| `peer add LINE` · `peer add ID KEY TAILNET-IP:PORT [SYNCKEY]` · `peer remove ID` · `peer list` | manage WireGuard peers (the endpoint: that host's `ctl` on the tailnet) |
| `test` | isolation, tunnel and DNS checks with throwaway containers |
| `status` | networks, tunnel, rules |
| `hosts` / `dns-watch` | regenerate DNS records now / keep them in sync |
| `install-service` | systemd units for boot and DNS sync |

**`khaos`** — `[-H ID[,ID]] [-i KEY] [-J JUMP] [--via ADDR] [--debug] <command>` (`khaos help`, `khaos help COMMAND`)

| Command | |
|---|---|
| `node add NAME [options] [-- CMD…]` | create a khaos node (`--ip`, `--alias`, `--user`, `--no-sudo`, `--proxy`, `--env NAME=VALUE`, `--run-as`, `--image`, `--replace`, `--ssh-config`, `--tag`/`--no-tags`, `--creds all\|none\|P,…`); needs the host's controller. Its home and `/workspace` are kept on the host; `--replace` keeps them, its host key and its keys (unless new ones are given). `--image`: built `FROM khaos-node` (its `khaos.node-interface` label must be one this khaos runs; never the controller's or node manager's image) |
| `node add … --workspace V` · `--volume V:DST[:ro\|:rw]` · `--tmpfs DST[:SIZE]` · `--mount SRC:DST[:ro\|:rw]` | mounts ([Shared data](#shared-data-volumes-tmpfs-host-folders)); `--replace` keeps each kind unless given anew or cleared with `--no-workspace` / `--no-volumes` / `--no-tmpfs` / `--no-mounts`. `--mount`: host only |
| `volume create V [--owner UID:GID] [--mode MODE]` · `volume list` · `volume remove V` | managed volumes on a host (also with `-H`; several IDs only for `list`); `remove` deletes the data and is refused while a node uses it |
| `cred set P [--value-file F\|-] [--tag T] [--nodes LIST]` · `cred remove P` · `cred list` · `cred push\|clear [--tag T] [--nodes LIST]` | credentials (P: `claude`, `copilot`, `codex`, `gemini`, `github`), stored per host and written into khaos nodes ([Credentials](#credentials-log-in-once-per-host)); also with `-H` |
| `cred login claude [--to IDS] [--tag T] [--nodes LIST]` · `cred share P --to IDS […]` | sign in with `claude setup-token` in a throwaway container / send this host's value to other hosts (host only) |
| `node add … --trust-group G[:lead]` · `--no-trust-group` | join (as a member, or its lead) or leave a trust group ([Trust groups](#trust-groups-nodes-that-drive-each-others-terminals)); kept on `--replace` |
| `trust-group list [G]` · `apply [G]` · `rekey NODE` | members and their state / write their files again / a new trust key (also with `-H`; several IDs only for `list`) |
| `-H A,B[,…] trust-group link G` · `unlink G` | one group across those hosts (every pair), through each node manager with your access; a snapshot of each side |
| `node keys NAME` | replace (`--append`, `--clear`) authorized keys, live |
| `node remove NAME [--purge] [--ssh-config]` | remove a node; its home and `/workspace` are kept. `--purge` deletes them too, with its keys and host key |
| `node info NAME` / `node list` | details, mounts, tags, trust group, known_hosts line, ssh config / all nodes (with `MOUNTS` and `TAGS` columns) |
| `node status [NAME…]` | khaos nodes: state, health (sshd), since when, restarts, and whether their image was rebuilt since they started (then `node add NAME --replace`). Exit 1 if one is stopped or unhealthy; also with `-H` |
| `--ssh-config` on `node add`, `node remove`, `controller start`, `controller stop`, `manager start`, `manager stop` | right after the command, write the node into your `~/.ssh/config` (marked block) and its host key into `~/.ssh/known_hosts` — or take both out again. Replaces old entries for its names and IP (Docker reuses IPs). `ProxyJump` is your `-J` / `KHAOS_JUMP`, on a host too (under sudo: `--preserve-env=KHAOS_JUMP`), else on a host that host's `ctl` (its host key pinned too); none in a controller, and none for `ctl`'s own entry (its fixed address). Handled where you type it (with `-H` from a controller), never sent to the node manager; needs a single host; under sudo it edits the invoking user's files |
| `controller start [key options] [--ts-authkey-file FILE] [--replace]` | create or update the host's one controller, `ctl` at `.3`, from `CONTROLLER_*` in `khaos.conf` (host only). Recreated only when its settings or image changed; keeps its host key and keys; starts it if stopped. Refused while anything else is on the controller network |
| `controller stop [--purge]` | remove its container, keeping its keys and host key (`--purge`: those too); `controller start` brings it back (host only; refused while khaos nodes exist) |
| `manager start [key options]` / `manager stop` | the node manager, always at `.4` (host only); its image must be `bin/khaos`'s version |
| `controller status` · `manager status` | health checks, one line each: `ok`, `!!` (works, but look at it) or `xx` (broken; exit 1). Read straight from Docker on the host, so they work while the node manager is down (host only). **Controller:** running and healthy; made from `khaos.conf` as it is now (else `controller start`); its keys; as a gateway: logged in, its subnet route approved, the tunnel relayed, and how it reaches each peer's gateway: direct, through Tailscale's relay (slower), offline, missing from the tailnet, or through the khaos tunnel itself (a loop: Tailscale inside the tunnel that runs over Tailscale). **Manager:** running and healthy; current image, `khaos.conf` and `MOUNT_ROOTS` (else `manager start`); its khaos is the host's version (`bin/khaos`); its keys; the proxy-domain sync with each peer host; its last log entry |
| `manager logs [N]` | the node manager's audit log: every node, volume, cred, trust-group and proxy command, the host's own too, secrets redacted (host only; also in `docker logs nodemgr`) |
| `proxy start [--mode allowlist\|open] [--ip IP]` / `proxy stop` | the edge proxy (host only). `start` also brings `khaos.conf` in line: `"tcp:IP:3128"` in `KHAOS_TO_EDGE` / `CTRL_TO_EDGE` if not already allowed (then `khaos-setup.sh apply`), and `NODE_PROXY=http://IP:3128` |
| `proxy start --update-nodes` | give existing khaos nodes without a proxy the settings in `/etc/profile.d/khaos-proxy.sh`: new SSH sessions use it. A container's environment can't change, so the node's app gets it only when the node is recreated (`node add NAME --replace`, with `NODE_PROXY` set). Nodes with their own `--proxy` are left alone |
| `proxy domains list` · `add [--local] DOMAIN…` · `remove [--local] DOMAIN…` | allowed domains: global (synced) or this host only (also with `-H`) |
| `proxy sync` | pull the other hosts' lists now (also with `-H`) |
| `proxy logs [N]` | recent proxy requests (also with `-H`) |
| `host add ID [--via ADDR] [--fingerprint SHA256:…] [--replace]` · `host import FILE\|-` · `host list` · `host remove ID` | the node managers' host keys this client trusts: `-H` reaches only those ([Managing nodes](#managing-nodes)) |

**`Host key verification failed` on a jump.** The controller you jump through was
recreated with a new host key (`controller stop --purge`, then `start`) and
`~/.ssh/known_hosts` still has the old one. The jump runs as its own ssh, so `-o`
options on your command line don't reach it. Re-run `--ssh-config` on the host (it pins
the controller's current key), or drop the old key: `ssh-keygen -R 10.21.<ID>.3` /
`ssh-keygen -R ctl.h<ID>.khaos.internal`, or `ssh-keygen -R '[host]:2222'` for a
published port, then connect to it once by hand. `controller start` and
`node add --replace` keep the host key.

Key options: `--key "ssh-ed25519 …"`, `--key-file FILE`, `--github USER` and
`--from CIDR`; all except `--from` can be repeated. `khaos help` lists the commands,
`khaos help GROUP` (or a group on its own) a group's, and `khaos help hosts` how `-H` works.

## Development

Open the repository in the **dev container** (`.devcontainer/`). It runs its own Docker
daemon (Docker-in-Docker), so everything below changes networking inside the container,
never on your machine. It includes **Claude Code**; see `CLAUDE.md` for the project
notes it uses.

```bash
make lint      # shellcheck + hadolint + golangci-lint
make unit      # Go unit tests (in Docker, no Go needed)
make bin       # the khaos binary, in bin/
make images    # build the images, and bin/khaos from them (make hostbin: only that)
make test      # khaos-setup.sh up + isolation/DNS tests
make demo      # demo-core, then every suite in tests/
make demo-core # node manager + controller; add/ssh/remove a khaos node through it
make suite SUITE=volumes   # one suite in tests/ on its own (also: creds, trust, …)
make down      # tear down    (make clean also removes state and images)
```

CI (`.github/workflows/ci.yml`) runs `make lint` on every push, and `make test`,
`make demo-core` and each suite on pull requests to `main` and on `main`, on
GitHub-hosted runners (images built once with `docker-bake.hcl`, from a shared cache).

**Releasing khaos**: push a tag `vX.Y.Z` on `main`. `.github/workflows/release.yml` builds
the infrastructure images (amd64, arm64) and pushes them to ghcr.io, signed with cosign;
builds khaos for linux and darwin (amd64, arm64) with their digests built in; signs
`SHA256SUMS` with minisign (the secrets `MINISIGN_SECRET_KEY` and `MINISIGN_PASSWORD`);
checks `install.sh` against all of it; and makes the GitHub release, marked latest. A
pull request that changes it runs it dry (nothing pushed, a throwaway key).

**Releasing khaos-node** (the workload image, on a release line of its own): push a tag
`node-YYYY.MM.DD` from `main`. `.github/workflows/node-release.yml` builds it for amd64
and arm64, pushes `ghcr.io/nahojkap/khaos-node:YYYY.MM.DD` and `:latest`, signs it with
cosign (keyless) and makes a GitHub release listing the tools' versions (never marked
"latest": that's khaos's). It's built FROM the newest khaos release's `khaos-base`, by
digest (`khaos.base` says which). Its labels say what's in it: `khaos.tool.claude`, … and
`khaos.node-interface`, the version of what khaos relies on inside a node. Run the
workflow by hand for a dry run (both built, nothing pushed). Every Monday,
`.github/workflows/node-pins.yml` checks for newer releases of the pinned tools and opens
a pull request bumping them (`images/khaos-node/pins.sh update`: versions and checksums;
the AWS CLI's zips checked against its signing key, `images/khaos-node/aws-cli.asc`).
With a `NODE_PINS_TOKEN` secret (fine-grained: this repository, contents and pull
requests read/write) its CI starts by itself; without, start it by hand. Check a release:

```bash
cosign verify ghcr.io/nahojkap/khaos-node:2026.12.04 \
  --certificate-identity-regexp '^https://github.com/nahojkap/khaos/.github/workflows/node-release.yml@refs/tags/node-' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The sandbox is a single host. WireGuard between hosts and Tailscale need real hosts to
test. `tests/wg-relay.sh` stands in for them: two hosts' tunnel through two gateways'
relay rules, over a Docker network in Tailscale's place.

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
