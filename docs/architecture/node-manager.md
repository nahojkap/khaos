# Managing nodes through the node manager

The node manager and its gate: how every node change is made, and what a caller may do.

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
