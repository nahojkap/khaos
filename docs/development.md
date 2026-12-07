# Development

Working on khaos: the repository, the dev container, tests, CI and releases.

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
`SHA256SUMS` (of those, `install.sh`, and a host's `khaos-setup.sh` and `khaos.conf.example`)
with minisign; checks `install.sh` against all of it; and makes the GitHub
release, marked latest. A pull request that changes it runs it dry (nothing pushed, a
throwaway key).

A tag's run is in the GitHub environment `release` (Settings → Environments), which holds
the secrets `MINISIGN_SECRET_KEY` (the secret key file's contents) and `MINISIGN_PASSWORD`,
allows only tags `v*` (deployment branches and tags: selected, tag pattern `v*`), and has
you as a required reviewer: the run waits for your approval before anything is pushed or
signed. Don't keep the minisign secrets as repository secrets: every workflow could read
them.

**Releasing khaos-node** (the workload image, on a release line of its own): a tag
`node-YYYY.MM.DD` (`node-YYYY.MM.DD.N` for another that day) on `main`. It's made for you
after every khaos release (a new `khaos-base`) and every merge to `main` that changes
`images/khaos-node/` (the weekly pins), or push one by hand.
`.github/workflows/node-release.yml` builds it for amd64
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

## A host from the checkout

khaos built here instead of a release: `make images` builds the images and `bin/khaos`,
which finds this checkout's `khaos.conf` and `khaos-setup.sh` (the folder above its
`bin/`), also through a link.

```bash
cp khaos.conf.example khaos.conf
make images
sudo ln -sf "$PWD/bin/khaos" /usr/local/bin/khaos
sudo ./khaos-setup.sh up
```

then the [quick start](../README.md#quick-start-one-host) from step 3. After a change:
`make images`, then `sudo khaos manager start`.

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
