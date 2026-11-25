# ADR 0011: hc (herdr-core) on khaos nodes

- **Status:** Accepted
- **Date:** 2026-11-25
- **Related:** ADR 0005 (agent credentials, read by login shells), ADR 0010 (trust
  groups: nodes that drive each other's hc terminals).

## Context

khaos-node ships herdr-core (`hc`), a runtime that keeps terminals (and the coding
agents in them) running, pinned in the image (`HC_VERSION`, checksums in the
Dockerfile), root-owned in `/usr/local/bin`, and removed again from the controller and
node-manager images. Clients reach it over SSH: herdr-app, or another machine's hc
(`hc machine add NODE`), both run `herdr-core connect` there and speak hc's protocol
over the SSH channel.

What we found (hc 0.1.21, in the dev container):

- **The server's environment is everything.** A terminal inherits the hc server's
  environment, not the client's: `hc run CMD` and `hc exec CMD` run `sh -c CMD` with it.
  The folder is the caller's (CLI) or the server's (API, i.e. herdr-app).
- **Who starts the server owns it.** `hc connect` attaches to a running server (same
  user, same session: `~/.local/state/herdr-core/default/default.sock`) or starts one.
  Without systemd ("no systemd user manager here: the core ends with whatever started
  it"), a server started by `ssh node hc connect` is tied to that connection, and starts
  in `~` with a non-login environment: no proxy, no agent credentials.
- **New terminals with no command** use `shell` from `~/.config/herdr-core/config.toml`
  (default: a non-login bash). A server started from an SSH session inherits
  `KHAOS_IN_WORKSPACE=1`, so a login shell there wouldn't move to `/workspace`.
- **What hc sends over SSH.** `hc machine add` and `hc run --on` send one line:
  `sh -c 'p=$(command -v herdr-core) || p=$HOME/.local/bin/herdr-core; [ -x "$p" ] || …; exec "$p" connect'`.
  `hc machine update` — and `hc machine add --install` for a target it finds too old —
  send `uname -sm` and then an installer that writes an unpinned
  `~/.local/bin/herdr-core` and restarts the server from it: around the image's pin.
  A `--session` given to `hc machine add` travels in that line too.

## Decision

1. **The server starts with the node.** The entrypoint starts `hc server start` as the
   login user, in `/workspace`, in a login shell's environment (the proxy, the agent
   credentials the node has then, the update switches), detached so that tini adopts
   it. herdr-app and other machines attach to it and never own it; terminals outlive
   every connection. A failure only warns: `hc` then starts one as before.
2. **New terminals are login shells.** The entrypoint writes, once and as the login
   user, `~/.config/herdr-core/config.toml` with
   `shell = ["env", "-u", "KHAOS_IN_WORKSPACE", "bash", "-l"]`: `/workspace`, the
   proxy, the *current* credentials. An existing `config.toml` (or a link) is never
   changed.
3. **Credentials pushed later** reach new terminals at once (each login shell reads
   `agents.env`), and `hc run CMD` / `hc exec CMD` after a node restart or an
   `hc server restart` from an SSH session (the new server takes that session's
   environment and folder; terminals keep running). Restarting the server on
   `agent push` was left out: it would take the push's environment, not a login's.
4. **The pin holds.** `hc update` can't replace the root-owned binary. Where khaos
   itself lets one node reach another — trust groups — the key's forced command is
   `herdr-core connect` (ADR 0010): the connect line above is all hc needs, the
   installer of `hc machine update`/`--install` gets the connect protocol instead and
   fails (`install_failed`), so no unpinned hc lands in a home. Only the default hc
   session is reachable that way. A user's own keys (`node keys`) aren't restricted:
   with a shell, the user can put anything in their home anyway.
5. **Tests pin hc's behaviour,** so an update of the pin that changes it fails loudly:
   the server's folder, parent and environment, a client attaching to it (`make demo`);
   the connect line, and `hc machine update` refused through the forced command
   (`tests/trust.sh`).

## Consequences

- herdr-app needs no special setup on a node: the server is there, in `/workspace`,
  with the proxy and credentials; closing the app or losing the connection changes
  nothing.
- One more long-lived process per node (the hc server), started even if nobody uses hc.
- `hc run CMD` gets the credentials of the server's start; documented in the README
  (with `bash -lc` or a server restart as the way round).
- Updating hc means changing the pin and rebuilding the image, and re-running the tests
  above; an hc that changes its connect line breaks trust groups until the forced
  command follows.
