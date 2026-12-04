# The security model

What khaos promises, and where it enforces it. For anyone deciding what to trust it with;
the same rules, for whoever changes khaos, are in [CLAUDE.md](../../CLAUDE.md).

## What can reach what

- **khaos never reaches the internet** but through the [edge proxy](proxy.md), and only
  the domains you allow. The proxy never connects to private, link-local or CGNAT
  addresses, whatever its mode. CoreDNS never resolves outside names for khaos
  ([DNS](dns.md)).
- **khaos never initiates to a controller**, and is never on the tailnet.
- **Only each host's controller, `ctl`, gets into khaos**, and only as `CTRL_TO_KHAOS`
  allows ([traffic policy](traffic-policy.md)). Remote access hops through a `ctl`.
- **Exactly one controller per host,** at `.3`, made only by `khaos controller start`.
  Nothing else is on the controller network but the node manager and CoreDNS.
- **Between hosts,** the WireGuard tunnel runs over the tailnet, relayed by each host's
  `ctl`, which relays only the host's WireGuard port. A host's WireGuard port accepts only
  its peers' gateways. No other port is published to `ctl` from outside but SSH and, if
  you set it, tailscaled's own (`CONTROLLER_TS_PORT`).

## Who can change what

- **Every node change goes through the [node manager](node-manager.md)'s gate**, the host's
  own too, and is in its audit log. Over SSH, the gate allows commands on khaos nodes
  only: never on the controller or the node manager. An SSH caller can never pass as the
  host.
- **Arguments are never parsed by a shell** on the way: they travel NUL-separated, and
  khaos builds every mount and option itself.
- **A client trusts a node manager only by the host key recorded for it** (`khaos host
  add`, `khaos host import`), never the one it's shown first.
- **Callers must be on the same release line** (the same X.Y of khaos) as the node
  manager.
- **A sync key can only read the proxy's domain list**, nothing else.

## Secrets

- **Credentials and Tailscale auth keys are never in an argv** (which anyone on the host
  can read in `/proc`), a log or output. They travel apart from the arguments and are
  redacted wherever a command is shown.
- **Credentials** are long-lived tokens only, stored root-only per host, and copied into
  a node as its user, never mounted. **No node can gain credentials through a [trust
  group](../guides/trust-groups.md):** its members must get the same ones.

## Mounts

- **Host folders only from the host itself**, only under `MOUNT_ROOTS`, read-only in the
  node manager. Targets are only `/mounts/NAME` and the workspace's `/workspace/data`.
  Nothing is ever mounted on `ctl` or the node manager but their own keys and state.
  `--purge` never deletes a volume ([volumes](../guides/volumes.md)).

## Releases

- **A release binary runs only its own release's infrastructure images,** by digest. It
  installs only once its signature checks out ([installing](../guides/install.md)).

What it doesn't promise is in the [limitations](overview.md#limitations): above all, a
node manager's SSH keys amount to root on its host.
