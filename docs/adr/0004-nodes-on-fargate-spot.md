# ADR 0004: khaos nodes on AWS Fargate Spot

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

Fargate is not Docker on a host, so several things khaos relies on aren't there:

- No Docker socket and no `docker exec`. Credentials are pushed into nodes with
  `docker exec -u`.
- No bridge networks of our own and no iptables. Each task gets its own network
  interface in a VPC subnet (`awsvpc`), with security groups as its firewall.
- No `NET_ADMIN` and no `/dev/net/tun`, so no WireGuard in the task.
- No host folders. Volumes are EFS (or the task's ephemeral disk).
- A task's address changes when it is replaced.

## Decision (proposed)

### An AWS host, with nodes on Fargate

- **Everything except the nodes stays on an ordinary khaos host:** controller, node
  manager, proxy, CoreDNS and WireGuard run on a small EC2 instance (on-demand, not
  Spot) in the same VPC.
  - To other hosts it is just another khaos host: WireGuard over the tailnet, `ctl` as
    its gateway, the same invariants.
  - Only where its nodes run is different.
- **A node backend in the node manager:** `docker` (today) or `fargate`, chosen per
  node (`node add --on fargate`) with a default in `khaos.conf`.
  - The Go `docker` interface becomes a `backend` interface: create, start, stop,
    remove, inspect, list, run a command as a user.
  - `node`, `cred`, `trust-group` and `volume` call it and don't know which backend
    a node is on.

### The network tiers as subnets and security groups

| khaos | on AWS |
|---|---|
| the khaos network | a private subnet with **no internet gateway and no NAT route** |
| khaos → the internet only through the proxy | the nodes' security group allows out only the proxy (its port) and CoreDNS (53), on the EC2 host |
| `CTRL_TO_KHAOS` from `ctl` only | the nodes' security group allows in only SSH (and the hc port) from the host's security group |
| node ↔ node (trust groups) | off by default; a trust group adds an SSH rule between its members, by security group |

- **Image pulls:** Fargate pulls images through the task's own network interface. So
  the subnet needs VPC endpoints for ECR (`ecr.api`, `ecr.dkr`) and an S3 gateway
  endpoint, and these are the one other thing a node can reach.
  - Endpoint policies allow only the khaos repositories and ECR's layer bucket.
  - This is a gap compared with a Docker host, and the docs say so plainly.
- **Logs:** go to the EC2 host (the node manager collects them), not to CloudWatch, so
  no logs endpoint is needed.

### What changes for a Fargate node

- **Credentials:** pushed over SSH as the node's user, from the node manager, with a
  key used only for that (`command=` restricted to the `creds.env` writer). The value
  still goes on stdin, never in an argv.
  - Not ECS Exec: it needs the SSM endpoints, and an AWS API in the path.
- **The record:** ECS task tags replace container labels. The node manager is still
  the only one writing them.
- **Volumes:** a node's home and workspace are EFS access points, one per node, owned
  by the node's user. Managed volumes are EFS access points too, so they can be shared
  between Fargate nodes on the same host.
  - Host folders (`MOUNT_ROOTS`) aren't available. `node add --on fargate` refuses
    them.
  - Same as on a Docker host: no concurrency control, so one worktree per node.
- **Addresses:** the node manager watches the task's state (ECS events, or polling)
  and updates CoreDNS when a node's address changes. Names stay stable; addresses
  don't.
- **Trust groups:** `from=` uses the nodes' subnet, not a /24 on a bridge.
- **The image:** `khaos-node`, from the khaos node manager's registry or mirrored
  into the account's ECR. The node interface check (ADR 0002) is the same.

### Spot interruptions

- **A node is an ECS service with one task**, on the `FARGATE_SPOT` capacity provider.
  When AWS takes the capacity back, ECS starts a new task. The node comes back with the
  same name, home and workspace, but the running processes are lost.
- **On the two-minute warning** (SIGTERM), the entrypoint tells hc and logged-in users,
  then waits for processes to exit. The guide tells agents to commit and push often.
- **Fallback:** `--spot-fallback` adds the on-demand `FARGATE` provider as a fallback,
  at full price. It's off by default.
- `khaos node list` shows each Fargate node's backend, its state (running, being
  replaced, waiting for capacity) and its number of interruptions.

### AWS access

- **Only the node manager talks to AWS**, using the EC2 instance's role. No AWS keys
  are in `khaos.conf`, and the role is not in the nodes.
- **The instance role** allows only the following, all scoped to the khaos cluster,
  services and tags:
  - ECS run, stop, describe and tag;
  - `iam:PassRole` for the one task execution role;
  - EFS access points.
- **The task has no task role:** a node has no AWS credentials unless the user gives
  it some with `cred set aws`, as on any host.
- **Setting up the AWS side** (VPC, subnet, endpoints, security groups, cluster, EFS,
  roles) is a Terraform module in `deploy/aws/`, not something `khaos` creates. Then
  `khaos-setup.sh` runs on the EC2 instance as on any host.

## Consequences

- **CLAUDE.md invariants:** the network invariants are stated for both backends (bridge
  and iptables; subnet and security groups). The ECR/S3 endpoint exception is written
  down.
- **The credentials invariant** gains SSH as the user as a second way in, for Fargate
  only.
- **Testing:** the backend interface gets a fake. The Fargate backend gets a CI job
  that runs only against a real AWS account, on demand, and uses Spot. The dev
  container can't test it.
- **Cost and limits:** Fargate tasks are slower to start than containers (about 30–60
  seconds, longer for a large image), and EFS is slower than local disk for builds. The
  guide says when a plain EC2 host is the better choice.
- **Docs:** a guide, "Nodes on Fargate Spot", and the AWS module's README.

## Open questions

1. **The proxy and CoreDNS:** on the EC2 host (proposed, so it's a normal host), or as
   Fargate tasks themselves, so the always-on part is smaller?
2. **Credentials:** SSH as the user (proposed), or ECS Exec with the SSM endpoints?
3. **Images:** pull from `ghcr.io` through the proxy (needs a pull-through cache in
   ECR), or mirror releases into the account's ECR (proposed)?
4. **The home directory on EFS:** fast enough for agents, or keep home on the
   ephemeral disk and only the workspace on EFS?
5. **Scope:** Fargate only, or also an EC2 Spot instance as a whole khaos host?
   That needs no backend at all, only interruption handling in `khaos-setup.sh`.
