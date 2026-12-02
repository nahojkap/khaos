# khaos-controller: the controller image (never for khaos nodes) — each host's one
# controller, ctl: khaos-node plus khaos-nodes (manage khaos nodes on any
# host via its node manager: khaos-nodes -H <id>; defaults to its own host), tmux, jq,
# rsync — and Tailscale, which links remote clients to the controller networks; khaos is
# never advertised or forwarded to.
#
#   TS_MODE=off (default)      plain controller, no Tailscale
#   TS_MODE=gateway            the host's ctl with CONTROLLER_TAILSCALE=1: advertises its
#                              controller subnet so remote clients can reach it.
#                              Refuses to start if attached to a khaos network.
#   TS_MODE=remote             off-host only: a remote client that joins the tailnet and
#                              reaches the gateways' controller subnets. Refuses to start
#                              on a khaos host's networks.
#
# Remote clients reach khaos nodes by hopping through a host's controller (ssh -J
# admin@ctl.h<ID>.khaos.internal), so CTRL_TO_KHAOS in khaos.conf still decides what is
# reachable.
#
# Build (after khaos-base, the khaos-node image without its agent CLIs: see
# images/khaos-node/Dockerfile, and khaos-bin: images/khaos-bin/Dockerfile), from the
# folder holding khaos-nodes.sh:
#   docker build -f images/controller-node/Dockerfile -t khaos-controller .
# Controller: sudo ./khaos-nodes.sh controller start --key-file ~/.ssh/id_ed25519.pub
#             (settings, e.g. CONTROLLER_TAILSCALE=1 for the gateway, in khaos.conf)
# Remote:     see images/controller-node/remote-client.compose.yaml
#
# Needs at run time: --cap-add NET_ADMIN --cap-add NET_RAW --device /dev/net/tun,
# a state volume on /var/lib/tailscale, internet access, and for a gateway also
# --sysctl net.ipv4.ip_forward=1 ('controller start' sets all of this).

ARG BASE_IMAGE=khaos-base:latest
ARG TAILSCALE_IMAGE=tailscale/tailscale:stable
ARG BIN_IMAGE=khaos-bin:latest

FROM ${TAILSCALE_IMAGE} AS tailscale

FROM ${BIN_IMAGE} AS khaosbin

FROM ${BASE_IMAGE}

RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      iptables jq tmux rsync \
 && rm -rf /var/lib/apt/lists/* \
 # herdr-core (hc) comes with khaos-node; controllers don't carry it
 && rm -rf /usr/local/bin/hc /usr/local/bin/herdr-core /usr/share/doc/herdr-core

COPY --from=tailscale /usr/local/bin/tailscale /usr/local/bin/tailscaled /usr/local/bin/
COPY images/controller-node/ts-entrypoint.sh /usr/local/bin/ts-entrypoint.sh
COPY images/controller-node/ts-nat.sh /usr/local/bin/khaos-ts-nat
COPY --from=khaosbin /khaos /usr/local/bin/khaos
COPY khaos-nodes.sh /opt/khaos/khaos-nodes.sh
RUN chmod 755 /usr/local/bin/ts-entrypoint.sh /usr/local/bin/khaos-ts-nat /opt/khaos/khaos-nodes.sh \
 && ln -s /opt/khaos/khaos-nodes.sh /usr/local/bin/khaos-nodes

ENV TS_MODE=off \
    TS_STATE_DIR=/var/lib/tailscale \
    TS_USERSPACE=auto \
    TS_SSH=0 \
    TS_EXTRA_ARGS=""

VOLUME /var/lib/tailscale

# healthy = sshd running and (if Tailscale is on) logged in to the tailnet
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s \
  CMD pgrep -x sshd >/dev/null && { [ "$TS_MODE" = off ] || tailscale status --peers=false >/dev/null; } || exit 1

ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/ts-entrypoint.sh"]
CMD []
