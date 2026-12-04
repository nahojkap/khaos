# khaos

Tooling for running Docker workloads on an **isolated network that spans several hosts**.
Workloads can't reach the internet or anything outside it, and only each host's one
management container, its *controller* (`ctl`), can get in.

Every host gets three Docker networks: **edge** (the internet side: the edge proxy, khaos's
only way out), **khaos** (the isolated workloads, "khaos nodes") and **controller**
(management: the controller, the node manager, DNS). Hosts are joined by WireGuard, over
Tailscale, so the khaos and controller networks span every host with no open ports. A
**node manager** on each host makes every node change, through one locked-down gate;
`khaos`, one binary, is how you talk to it, on the host or from anywhere.

```mermaid
flowchart LR
    you["you: khaos, ssh"] -->|Tailscale| ctl1
    subgraph h1["host 1"]
        ctl1["ctl (controller)"] --> n1["khaos nodes"]
        mgr1["node manager"] -.->|creates| n1
        n1 -->|allowed domains only| px1["edge proxy"]
    end
    subgraph h2["host 2"]
        ctl2["ctl"] --> n2["khaos nodes"]
        n2 --> px2["edge proxy"]
    end
    ctl1 <-->|WireGuard over Tailscale| ctl2
    px1 --> internet((internet))
    px2 --> internet
```

> **Heads-up: this is a very vibe-coded project.** Nearly all of it was written by an AI
> coding agent, with a human steering, reviewing and testing it on a couple of real hosts.
> It has tests and a firewall that tries hard, but it hasn't had an independent security
> review. Read the code before you trust it with anything that matters.

## Installing

```sh
curl -fsSL https://github.com/nahojkap/khaos/releases/latest/download/install.sh | sh
```

It needs `minisign` (`apt install minisign`, `brew install minisign`): the release is
verified against khaos's key before anything is installed. To check the script itself, on
a host, and for cosign: [Installing and verifying](docs/guides/install.md).

**Requirements:** Linux hosts with Docker 20.10 or newer, on its default iptables backend;
Bash 4.4 or newer, `iproute2` and `iptables`. For several hosts: a kernel with WireGuard
(5.6 or newer), `/dev/net/tun`, and a Tailscale account; no ports need opening, and hosts
may sit behind NAT. IPv4 only.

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
ssh web.h1 hostname
```

## Documentation

**How it works** (`docs/architecture/`):
[overview and limitations](docs/architecture/overview.md) ·
[traffic policy](docs/architecture/traffic-policy.md) ·
[DNS](docs/architecture/dns.md) ·
[the edge proxy](docs/architecture/proxy.md) ·
[the node manager](docs/architecture/node-manager.md) ·
[the controller](docs/architecture/controller.md) ·
[state on the host](docs/architecture/state.md) ·
[the security model](docs/architecture/security.md)

**Guides** (`docs/guides/`):
[installing and verifying](docs/guides/install.md) ·
[managing nodes](docs/guides/nodes.md) ·
[several hosts](docs/guides/several-hosts.md) ·
[Tailscale and remote clients](docs/guides/tailscale.md) ·
[allowing domains](docs/guides/domains.md) ·
[coding agents and credentials](docs/guides/coding-agents.md) ·
[GitHub CLI and AWS CLI](docs/guides/github-aws.md) ·
[trust groups](docs/guides/trust-groups.md) ·
[volumes, tmpfs and host folders](docs/guides/volumes.md) ·
[custom node images](docs/guides/custom-images.md)

**Reference** (`docs/reference/`):
[khaos commands](docs/reference/commands.md) ·
[khaos-setup.sh commands](docs/reference/khaos-setup.md) ·
[configuration](docs/reference/configuration.md) ·
[errors and exit codes](docs/reference/errors.md)

**Working on khaos:** [development](docs/development.md) ·
design decisions in [docs/adr/](docs/adr/) · behaviour specs in [docs/specs/](docs/specs/)
