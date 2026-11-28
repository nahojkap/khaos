# ADR 0003: No sudo for `khaos`; a user-chosen state directory and config

- **Status:** Proposed — after the Go port (decided 2026-11-28); questions 1–2 open
- **Date:** 2026-11-28
- **Depends on:** [ADR 0002](0002-port-khaos-nodes-to-go.md) — after the whole Go port
  (it builds on its `manager` and client steps, 7 and 8); not one of its steps

## Context

**Root on the host.** `khaos-nodes.sh` requires root for almost every command, yet it
does almost nothing as root itself. Node, credential, trust, volume and proxy changes
already run in the node manager, as root in its container. What the host side needs is
the Docker socket. The few things it does do on the host itself:

- `manager start` and `controller start` create host keys, sync keys and Tailscale state
  in `$STATE_DIR`;
- `cred share` (and `cred login --to`) read the root-only credential store;
- the `MOUNT_ROOTS` check reads the host's folders.

**Running under sudo causes real trouble:**

- It drops `SSH_AUTH_SOCK`, so `-H` can't use your SSH agent.
- It drops `CONF`, the "stale CONF" problem.
- It makes `--ssh-config` and `~/.config/khaos` ambiguous between root and you.

**The state directory** defaults to `/etc/khaos`. It can be changed only by a
`STATE_DIR` line in `khaos.conf`, and the conf file is found through `CONF` or next to
the script. `/etc` is meant for configuration, not state.

## Decision (proposed)

**When:** after the Go port (ADR 0002, steps 0–8), not earlier in bash.

### No sudo

- **Who may manage a host:** on the host, anyone who can use the Docker socket — root, or
  a member of the `docker` group.
  - This is no new power: Docker access is root-equivalent, and such a user can already
    `docker exec` into the node manager today. The README says so plainly.
  - The caller recorded (`KHAOS_CALLER=host:<user>`) is the invoking user's name, from
    the uid, not `SUDO_USER`.
- **`khaos` never needs root** for `node`, `volume`, `cred`, `trust-group`, `proxy`,
  `controller`, `manager`, `status`, `host`, or `-H`.
  - Your own `SSH_AUTH_SOCK` works, and the "sudo drops your agent" warning goes.
  - Under sudo, `khaos` refuses only where it would write to root's home by mistake
    (`--ssh-config`, `~/.config/khaos`), and says so.
- **The host side never touches the state directory itself.** What it does there today
  moves into the node manager:
  - `manager start` creates and checks the state directory with a one-shot container of
    the node manager image (`khaos manager init`), run by Docker as root, with the
    directory mounted at the same path. The files stay root-owned, and the user never
    writes them.
  - `controller start` creates its host keys and Tailscale state through the node manager.
  - `cred share` (and `login --to`): the node manager hands this host's stored value to
    its own host caller in the reply's NUL frame (`KHAOS_TRUST=host` only, never
    printed). The client sends it on to the other host's manager. This is the one place
    a node manager returns a secret, and the credentials invariant states it as an
    exception (see Open questions).
  - The `MOUNT_ROOTS` check and the image checks use the Docker API (no file access).
- **`khaos-setup.sh` still needs root** (iptables, WireGuard, systemd), with `sudo`, until
  it's ported. It reads the same config.
  - So `khaos`, without root, can't run `khaos-setup.sh apply` itself. Today it does
    that from `proxy start` and `controller start` when the firewall rules need to
    change (ADR 0002, step 8).
  - Instead, `khaos` updates `khaos.conf` through the node manager (the conf becomes
    writable there, or the host side writes only the user's own config), and then tells
    you to run `sudo khaos-setup.sh apply`, with the reason.
  - Alternatively it runs that one command through `sudo` itself, if allowed by a
    sudoers rule that names only `khaos-setup.sh apply`. Which of the two is an open
    question.

### The state directory and the config file

- **Chosen by the user**, in this order:
  1. `--state-dir DIR` or `--config FILE` on the command line;
  2. `KHAOS_STATE_DIR` or `KHAOS_CONFIG` in the environment;
  3. `state_dir` in the config file;
  4. the defaults.
- **The defaults:**
  - config: `~/.config/khaos/khaos.conf`, then `/etc/khaos/khaos.conf`;
  - state: `/var/lib/khaos`, since state is not configuration.

  There's no migration from `/etc/khaos` (no backwards compatibility). The README says
  how to move it by hand, or to point `state_dir` at it.
- **Checked by the node manager before any use,** since it writes there as root:
  - an absolute path, not a symlink;
  - every ancestor owned by root or the invoking user, and not group- or world-writable;
  - the directory itself root-owned, 0755, with the root-only parts (`creds`, `trust`)
    0700 as today.

  A path such as `/tmp/khaos` is refused, with the reason and a fix. This keeps other
  users from swapping a directory under the node manager's writes.
- **One state directory per host.** The option chooses where it is, not how many:
  networks, container names and addresses are per host.
  - The running node manager carries its state directory as a label (`khaos.state-dir`).
    `khaos` refuses a `--state-dir` or `KHAOS_STATE_DIR` that differs from it, showing
    both.
  - `khaos-setup.sh` takes the same `--config`.
  - `khaos status` shows the config file and the state directory in use, and where each
    came from.
- **The mount invariant is unchanged:** `$STATE_DIR` is mounted at the same path in the
  manager, wherever it is.

### Tests

- The suites run as a non-root user in the `docker` group, without sudo.
- The dev container keeps its own state directory, now through `--state-dir` or
  `KHAOS_STATE_DIR` instead of a `STATE_DIR` line in the dev conf.
- A suite covers:
  - the precedence order;
  - the ancestor checks (a user-writable parent, a symlink, `/tmp`);
  - a mismatch with the running manager's state directory;
  - `cred share` without root;
  - the refusals under sudo where they apply.

## Consequences

- **Invariants (CLAUDE.md):**
  - `khaos` runs without root: host access is Docker access.
  - The host side never writes the state directory; only the node manager does.
  - The state directory passes the ownership checks before any write.
  - The one secret a node manager returns is `cred share`'s, to its host caller only.
- **Docs:** the README drops `sudo` from every `khaos` example (not from
  `khaos-setup.sh`), and explains the `docker` group and what it implies.
- **The dev conf** drops its `STATE_DIR` line.

## Open questions

1. **`cred share` without root:** the node manager returns the stored value to its host
   caller (proposed, the one exception), or `cred share` stays the single command that
   needs `sudo` and reads the store itself?
2. **Default state location:** `/var/lib/khaos` (proposed), or something else?
3. **Firewall changes without root:** `khaos` asks you to run `sudo khaos-setup.sh apply`
   (proposed), or runs it through a narrow sudoers rule?
