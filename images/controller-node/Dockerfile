# khaos-controller: the controller image (never for khaos nodes): khaos-node plus
# khaos-nodes (manage khaos nodes on any host via its node manager: khaos-nodes -H <id>;
# defaults to its own host), tmux, jq, rsync — and Tailscale, which links controllers to each other; khaos is never
# advertised or forwarded to.
#
#   TS_MODE=off (default)      plain controller, no Tailscale
#   TS_MODE=gateway            on a khaos host's controller network: advertises that
#                              controller subnet so remote controllers can reach it.
#                              Refuses to start if attached to a khaos network.
#   TS_MODE=remote             anywhere else: a remote controller that joins the tailnet
#                              and reaches the gateways' controller subnets.
#
# Remote controllers reach khaos nodes by hopping through a local controller
# (ssh -J), so CTRL_TO_KHAOS in khaos.conf still decides what is reachable.
#
# Build (after khaos-base, the khaos-node image without its agent CLIs: see
# images/khaos-node/Dockerfile), from the folder holding khaos-nodes.sh:
#   docker build -f images/controller-node/Dockerfile -t khaos-controller .
# Gateway:  sudo ./khaos-nodes.sh node add gw --tailscale --ip 10.21.<ID>.5 --ts-authkey tskey-... --key-file ~/.ssh/id_ed25519.pub
# Remote:   see images/controller-node/remote-controller.compose.yaml
#
# Needs at run time: --cap-add NET_ADMIN --cap-add NET_RAW --device /dev/net/tun,
# a state volume on /var/lib/tailscale, internet access, and for a gateway also
# --sysctl net.ipv4.ip_forward=1 (khaos-nodes.sh --tailscale sets all of this).

ARG BASE_IMAGE=khaos-base:latest
ARG TAILSCALE_IMAGE=tailscale/tailscale:stable

FROM ${TAILSCALE_IMAGE} AS tailscale

FROM ${BASE_IMAGE}

RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      iptables jq tmux rsync \
 && rm -rf /var/lib/apt/lists/* \
 # herdr-core (hc) comes with khaos-node; controllers don't carry it
 && rm -rf /usr/local/bin/hc /usr/local/bin/herdr-core /usr/share/doc/herdr-core

COPY --from=tailscale /usr/local/bin/tailscale /usr/local/bin/tailscaled /usr/local/bin/
COPY images/controller-node/ts-entrypoint.sh /usr/local/bin/ts-entrypoint.sh
COPY khaos-nodes.sh /opt/khaos/khaos-nodes.sh
RUN chmod 755 /usr/local/bin/ts-entrypoint.sh /opt/khaos/khaos-nodes.sh \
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
