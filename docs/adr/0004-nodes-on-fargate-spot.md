# ADR 0004: khaos nodes on AWS Fargate Spot, reached over SSM

- **Status:** Proposed — after the Go port (ADR 0002); open questions below
- **Date:** 2026-11-28
- **Depends on:** [ADR 0002](0002-port-khaos-nodes-to-go.md) (the `docker` interface
  in the Go code)

## Context

Today every khaos node is a container on a host the user runs, so the number of nodes
is limited by that host's CPU and memory. Fargate Spot runs containers on spare AWS
capacity at a large discount. AWS can stop a task at any time, with two minutes'
warning. That's a good fit for coding agents and other work that can be restarted, if
a node's home and workspace survive the restart.

**Only the nodes run in AWS**, plus an optional edge proxy next to them. The
controller, node manager and CoreDNS stay on the user's host, which remains the only
khaos host. Fargate tasks get:

- no Docker socket and no `docker exec`;
- no `NET_ADMIN` and no `/dev/net/tun`, so no WireGuard;
- a new address each time a task is replaced.

AWS Systems Manager (SSM) Session Manager can forward a port into a Fargate task
(through ECS Exec). The task only connects out to SSM, so it needs no inbound port, no
public address and no VPN.

## Decision (proposed)

### A stand-in on the host for each Fargate node

```
your host                                         AWS (private subnet: no internet, no NAT)
 khaos network
 ├─ proxy, CoreDNS, ctl
 └─ stand-in for "web"  ──── SSM session ───────── Fargate task "web" (SSM agent, sshd)
    at web's khaos address    (the task connects     no inbound at all
    :22, hc → web             out to SSM endpoints)
    proxy ← web (ssh -R)
```

- **The stand-in is a small container (`khaos-standin`)** on the host's khaos network,
  at the node's khaos address and with its name. It holds the node's SSM session:
  - **In:** SSH and hc to the stand-in are forwarded to the node's sshd and hc,
    unchanged. SSH runs end to end, so the node's host key is checked as today.
  - **Out (fallback):** one SSH connection from the stand-in to the node, as a
    `khaos-tunnel` user that has no shell and may only listen on `localhost:3128`
    (`restrict`, `permitlisten`). Its `-R` gives the node the host's proxy at
    `localhost:3128`, and nothing else. It's used only when there's no VPC proxy (see
    below), or while that proxy is down.
- **The host's firewall applies unchanged.** To the rest of khaos, the stand-in is the
  node: `CTRL_TO_KHAOS`, trust group rules and the proxy's checks all see its address.
- **TCP only.** The node has no DNS: the proxy resolves outside names. The khaos names
  it needs (`ctl`, its trust group members) go into its `/etc/hosts`, written by the
  node manager over SSH.
- **Source addresses are lost in the node:** everything arrives from `127.0.0.1`. So
  the trust keys' `from=` checks are dropped on Fargate nodes. The host firewall
  enforces who reaches a stand-in, and `command=` and `restrict` still apply.

### SSM sessions

- **The node manager starts each session** (`ssm:StartSession` on the task) and gives
  the stand-in only the session's stream URL and token, on stdin. The stand-in runs
  `session-manager-plugin` with them and never holds AWS credentials.
- **Sessions end:** after an idle timeout (up to 60 minutes), after the maximum
  duration (up to 24 hours), and when the task is replaced. The stand-in sends
  keepalives. When the session drops, it asks the node manager for a new one and
  reconnects. While it does, the node has no proxy, and `node list` says so.
- **The stand-in reaches AWS only through the edge proxy** (HTTPS `CONNECT`). The SSM
  endpoints for the region go on the stand-ins' own allow list, never the nodes'. That
  keeps "khaos reaches the internet only through the proxy" true.

### A proxy in the VPC

Without it, everything a node downloads goes AWS → the host → the internet, through
SSM. That's slow, AWS egress is paid on it, and it stops when the host is down. So
`deploy/aws` creates an edge proxy in the VPC by default (`proxy = true`).

- **The proxy is a small ECS service** running the khaos edge proxy image, on
  on-demand Fargate (0.25 vCPU).
  - It runs in its own public subnet, with a public IP and no NAT gateway.
  - Its security group allows in only 3128, only from the nodes' security group.
    Outbound, it allows only 80 and 443.
- **Nodes use it directly:** their security group allows out to it, and their
  `HTTP(S)_PROXY` points at it. When it's down, the stand-in's `-R` to the host's
  proxy takes over.
- **The same rules as the host's proxy:**
  - It never connects to private, link-local or CGNAT addresses, which covers the VPC's
    own range and the metadata endpoints.
  - It resolves names itself, through the VPC resolver.
- **The domain list is pushed over SSM** by the host's node manager, the same way it
  reaches a node:
  - on every change to the global or local list, and on every (re)connect;
  - as the whole effective list (global and local merged), on stdin to the proxy's
    reload command, so the AWS proxy never holds a partial list.
  - The AWS proxy has no sync key and never writes the global list. It's an extension
    of the host's proxy, not a second host, so the merge and tombstones are
    unchanged.
- **Logs:** the node manager pulls the access logs over SSM, so `khaos proxy logs` shows
  both proxies.
- **`khaos status`** shows the VPC proxy's state, and when its list was last pushed.

### The Fargate backend

- **`node add --on fargate`** (default in `khaos.conf`). The Go `docker` interface
  becomes a `backend` interface (create, start, stop, remove, inspect, list, run a
  command as a user). `node`, `cred`, `trust-group` and `volume` don't know which
  backend a node is on.
- **A node is an ECS service with one task**, on the `FARGATE_SPOT` capacity provider,
  with ECS Exec enabled. The image is `khaos-node`, mirrored into the account's ECR; the
  node interface check (ADR 0002) is the same.
- **The record:** ECS service and task tags on the AWS side, and the stand-in's labels
  on the host, both written only by the node manager.
- **Credentials:** pushed over SSH through the stand-in, as the node's user, with the
  value on stdin, like `docker exec -u` today.
- **Volumes:** a node's home and workspace are EFS access points, one per node, owned
  by its user. Managed volumes are EFS access points too, so Fargate nodes can share
  them.
  - Host folders (`MOUNT_ROOTS`) aren't available, and `node add --on fargate` refuses
    them.
  - As on the host: no concurrency control, so one worktree per node.

### Spot interruptions

- When AWS takes the capacity back, ECS starts a new task. The node comes back with the
  same name, home and workspace, but its running processes are lost. The stand-in
  reconnects to the new task.
- **On the two-minute warning** (SIGTERM), the entrypoint tells hc and the logged-in
  users, then waits for processes to exit. The guide tells agents to commit and push
  often.
- **`--spot-fallback`** adds on-demand `FARGATE` as a fallback, at full price. It's off
  by default.
- `node list` shows each Fargate node's state (running, reconnecting, being replaced,
  waiting for capacity) and its number of interruptions.

### AWS: network and access

- **The nodes' subnet** is private, with no internet gateway and no NAT. The task's
  security group allows **no inbound at all**. Outbound is 3128 to the VPC proxy, and
  443 to VPC endpoints only:
  - `ssmmessages` (the sessions);
  - `ecr.api`, `ecr.dkr` and an S3 gateway endpoint (image pulls);
  - NFS (2049) to EFS.

  Endpoint policies restrict ECR and S3 to the khaos repositories and ECR's layer
  bucket.
- **The proxy's subnet** is public, and holds only the proxy.
- **The task role** allows only `ssmmessages` (ECS Exec needs it). The proxy's is the
  same. No other AWS access
  in a node, unless the user gives it some with `cred set aws`, as on any host.
- **AWS credentials on the host:** an IAM user only the node manager uses. Its key is
  stored root-only in `$STATE_DIR` (like the credential store). It's allowed only:
  - ECS run, update, stop, describe and tag, on the khaos cluster;
  - `ssm:StartSession` on khaos-tagged tasks (the nodes and the proxy);
  - `iam:PassRole` for the khaos task and execution roles;
  - EFS access points.
- **Setting up the AWS side** (VPC, subnet, endpoints, security group, cluster, EFS,
  roles, ECR) is a Terraform module in `deploy/aws/`, not something `khaos` creates.

## Rejected alternatives

- **A WireGuard gateway in AWS** (a small EC2 instance as a peer of the host). It gives
  full IP and keeps source addresses. But it adds an always-on instance and a tailnet
  member, and puts khaos's firewall in two places.
- **Tailscale in each node** (userspace mode, no tun needed). It breaks "khaos is
  never on Tailscale", and puts every node on the tailnet.
- **ECS Exec for everything,** with no SSH. It has no stdin-only way to pass a value,
  no `-R` for the proxy, and doesn't let `ctl` and trust groups reach the node as
  they do today.

## Consequences

- **CLAUDE.md invariants:**
  - Fargate nodes are reached only through their stand-ins, which are on the host's
    khaos network and under its firewall.
  - A node in AWS has no inbound path, and outbound only to the VPC proxy and the SSM,
    ECR, S3 and EFS endpoints.
  - "Khaos reaches the internet only through the proxy" becomes "through a khaos
    proxy": the host's, or the VPC proxy. The VPC proxy's list is only ever pushed by
    the host's node manager, over SSM.
  - Stand-ins reach AWS only through the proxy, and never hold AWS credentials.
  - The AWS key is root-only, and used only by the node manager.
  - `from=` doesn't apply on Fargate nodes; the host firewall at the stand-in does
    that job.
- **Known gaps, stated in the docs:**
  - The task role's credentials can be read from inside the node (Fargate can't
    block the metadata endpoint). They allow only `ssmmessages`.
  - Throughput through SSM is a few MB/s at most. With the VPC proxy, that applies
    only to SSH and hc, not to downloads.
  - When the host is down, Fargate nodes keep their VPC proxy (with the last pushed
    list), but can't be reached and don't get list changes.
  - Without the VPC proxy, the node's internet traffic crosses AWS → the user's host →
    the internet, so AWS egress is paid on it.
  - The VPC proxy is the one thing in AWS with internet access, so its security group
    and image matter as much as the host's proxy.
- **Testing:**
  - Locally: the backend interface gets a fake. The stand-in is tested against a plain
    container that plays the node, with the SSM hop replaced by a direct connection.
  - The real Fargate path: a CI job against an AWS account, run on demand. The dev
    container can't test it.
- **Cost, always on:** the VPC proxy, about $9/month (0.25 vCPU on-demand Fargate),
  plus the interface endpoints (about $7/month each per availability zone).
- **Docs:** a guide, "Nodes on Fargate Spot", and the AWS module's README.

## Open questions

1. **The SSM session through the proxy:** does `session-manager-plugin`'s WebSocket
   work through an HTTPS `CONNECT` proxy as is, or does the stand-in need its own way
   out?
2. **`from=` on Fargate nodes:** drop it (proposed), or have the stand-in pass the
   source address on (e.g. a separate forwarded port per trust group member)?
3. **The home directory on EFS:** fast enough for agents, or keep home on the
   ephemeral disk and only the workspace on EFS?
4. **AWS credentials on the host:** an IAM user key (proposed), or IAM Roles Anywhere
   (no long-lived key, more setup)?
