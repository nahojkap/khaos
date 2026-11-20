# ADR 0001: Custom khaos-node images via `--dockerfile`

- **Status:** Accepted, not yet implemented
- **Date:** 2026-11-20

## Context

Users want khaos nodes that run their own software, not only the stock `khaos-node` image.

Today `khaos-nodes.sh node add --image IMG` accepts any local image, but only
`images/khaos-node/entrypoint.sh` sets a node up: sshd, login user, host key, authorized
keys, sudo and proxy variables in SSH sessions. That entrypoint is bash on Debian. In
practice, then, only images built `FROM khaos-node` work:

- Any other image (e.g. `--image nginx`) starts without sshd. `cmd_add` waits for a host
  key, warns, and leaves a node nobody can log into.
- The check that keeps controller images off khaos (`khaos-nodes.sh`, `cmd_add`:
  `$image == "$CONTROLLER_IMAGE" || $image == "$NODE_MGR_IMAGE"`) compares names as
  strings. `--image khaos-controller` (no tag) or an image ID gets past it, and
  `nodemgr-run` lets remote callers pass `--image`. Other defences still hold
  (`ts-entrypoint.sh` refuses `TS_MODE=gateway` on khaos, and the firewall blocks
  internet access), but the invariant check itself can be bypassed.

## Options considered

1. **Inject a static kit at run time.** Mount a read-only volume containing static
   sshd, tini, su-exec, busybox and a POSIX-sh init into *any* image, and override its
   entrypoint. This works with distroless, scratch and non-root images, but it means
   maintaining static OpenSSH builds, editing `/etc/passwd` directly, replacing sudo,
   and handling images that need their own PID 1 (s6-overlay, systemd). Rejected:
   too much new surface for the benefit.
2. **Install packages on any base at build time** (`FROM <img>`, then apt/apk/dnf
   installs openssh). This needs per-distro detection and paths, fails on images
   without a package manager, and still requires a rebuilt image per base. Rejected.
3. **A Dockerfile that must derive from khaos-node** (chosen). It reuses the existing
   entrypoint, sshd_config, user setup and healthcheck unchanged, and the only new work
   is building safely and checking the result.

## Decision

### `node add NAME --dockerfile FILE`

- The Dockerfile is built with **no build context** (`docker build -` from stdin), so
  `COPY`/`ADD` of local files isn't possible. A `--context DIR` option (host-only) may
  come later.
- The image is tagged `khaos-custom/<node>:<sha256 of Dockerfile, 12 chars>` and
  labelled `khaos.dockerfile-sha=<full sha>`.
- The Dockerfile is stored in `$NODES_DIR/<name>/Dockerfile`.
  `node add NAME --replace --rebuild` rebuilds from it, e.g. after `khaos-node` is
  updated. `node remove --purge` also removes the image.
- `node info` shows the Dockerfile hash and the base image.

### Verify the built image, not the Dockerfile text

Parsing `FROM` is easy to fool (`ARG` in `FROM`, multi-stage builds, re-tagged images).
After the build, and for **every** `--image`, not only built ones:

1. The image's `RootFS.Layers` must start with the layers of `NODE_IMAGE` (from
   `khaos.conf`, default `khaos-node:latest`), so it really is `FROM` the configured
   base.
2. Its layers must **not** start with the layers of `CONTROLLER_IMAGE` or
   `NODE_MGR_IMAGE`. Both contain khaos-node's layers too, so check 1 alone isn't
   enough. This applies only to khaos nodes; controllers keep using the controller
   image.
3. If either check fails, `node add` stops with an error, and an image it just built is
   removed.

This replaces the name-string comparison in `cmd_add` and closes the gap described
above. As a side effect, `--image` now refuses images that aren't khaos nodes up front,
instead of starting a node without sshd.

### Run-time settings the Dockerfile can't override

A derived image can still change settings the node relies on, so `node add` always sets
them explicitly:

- `--entrypoint /usr/bin/tini` with `-- /usr/local/bin/entrypoint.sh` placed before
  the command. This guards against a Dockerfile that sets its own `ENTRYPOINT` and so
  removes sshd.
- `--user 0`, because the entrypoint needs root. If the image's `Config.User` isn't
  root, it becomes the default for `RUN_AS`, so the app still runs as the user the
  image intended.
- The image's `CMD` is kept unless `-- cmd` is given. A `HEALTHCHECK` defined in the
  Dockerfile is kept.

### Builds are host-only

- `docker build` `RUN` steps run on Docker's default bridge with direct internet access.
  Buildx, which the node manager's Docker CLI has, only supports `default`, `host` and
  `none` networks. Sending builds through the edge proxy isn't possible: by design,
  `khaos-setup.sh test` asserts that the default bridge can't reach the proxy.
- Letting remote controllers submit Dockerfiles would let them make the host run
  arbitrary code with internet access. So `nodemgr-run` refuses `--dockerfile` and
  `--dockerfile-text` from remote (SSH) callers, the same way it already refuses
  `--key-file` and `--github`.
- Remote callers can still use `--image` with an image already on the host, subject to
  the layer checks above.
- The host's own `khaos-nodes.sh` goes through the node manager as usual
  (`docker exec`, `KHAOS_CALLER=host:<user>`). The client reads the file and passes its
  contents as one argument (`--dockerfile-text`, capped at about 64 KiB), so the manager
  never reads a client path and no shell parses anything. The audit log records the
  hash, not the contents.

## Consequences

- Custom nodes always share the khaos-node base (Debian, bash, OpenSSH). Images that
  can't be rebased onto it, such as distroless or vendor images that need their own
  init, aren't supported. Users can copy the binaries they need into a
  `FROM khaos-node` Dockerfile instead.
- Builds happen only on the host where the node runs. Each host builds its own copy;
  nothing about multi-host networking changes.
- When `khaos-node` is updated, custom nodes need `--replace --rebuild` to pick up the
  change. This is the same as for any derived image today.
- A bad `NODE_IMAGE` setting (e.g. pointing at the controller image) would weaken
  check 1. `node add` should refuse to run if `NODE_IMAGE`'s layers start with
  `CONTROLLER_IMAGE`'s or `NODE_MGR_IMAGE`'s layers.

## Implementation plan

1. Layer-based image checks for every `--image` and for `NODE_IMAGE` itself, replacing
   the name-string comparison. This is useful on its own.
2. `--dockerfile`, `--dockerfile-text`, `--rebuild`; build, tag, store the Dockerfile,
   remove the image on `--purge`, and add the fields to `node info`.
3. Forced `--entrypoint` and `--user 0`, and default `RUN_AS` from the image's `USER`.
4. `nodemgr-run`: refuse `--dockerfile` and `--dockerfile-text` from remote callers;
   log the hash in the audit log.
5. Docs: README, `khaos-nodes.sh` help, `images/khaos-node/compose.yaml` comments.

## Tests

Run in a new `make test-custom` target, plus the existing `make lint`, `make test` and
`make demo`:

- `FROM khaos-node` with an installed package: SSH from a controller works, the app
  runs, and the host key survives `--replace --rebuild`.
- A Dockerfile with `USER app` and its own `ENTRYPOINT`: sshd still runs, and the app
  runs as `app`.
- Refused: `FROM debian`; `FROM khaos-controller`; `ARG B=khaos-controller` with
  `FROM ${B}`; a multi-stage build whose final stage isn't khaos-node; and, as
  `--image`, `khaos-controller` with no tag and the controller image's ID.
- `nodemgr-run` refuses `--dockerfile` and `--dockerfile-text` over SSH and accepts
  them from the host.
- Not testable in the dev container: nothing here is specific to multi-host, but
  remote callers via Tailscale will only be exercised through `nodemgr-run`'s SSH path.
