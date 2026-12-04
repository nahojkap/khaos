# Traffic policy

What may talk to what, and how the firewall enforces it. For anyone changing the
allow-lists.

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
