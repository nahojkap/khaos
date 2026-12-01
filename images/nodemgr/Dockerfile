# khaos-nodemgr: the node manager. One per host, on the CONTROLLER network, started
# with 'khaos-nodes.sh manager start'. Lets controllers anywhere (other hosts, remote
# controllers via Tailscale) add/remove/manage this host's KHAOS nodes over SSH:
#
#   khaos-nodes.sh -H <host-id> node add web --key-file ~/.ssh/id_ed25519.pub
#
# It holds the Docker socket and /etc/khaos, so SSH is locked down: one user
# (nodemgr), key-only, no shell, no tty, no forwarding, no sftp — every login runs
# nodemgr-run, which only allows khaos-node operations and logs them to
# $STATE_DIR/khaos-nodemgr.log (/etc/khaos/khaos-nodemgr.log by default).
#
# It also keeps the proxy's allowed domains in sync: every SYNC_INTERVAL seconds it
# reads the other hosts' lists (as nodemgr@10.21.<id>.4, with this host's sync key)
# and merges them. A sync key can only read that list.
#
# Build from the folder holding khaos-setup.sh and khaos-nodes.sh (after khaos-base, the
# khaos-node image without its agent CLIs: see images/khaos-node/Dockerfile, and
# khaos-bin, the khaos binary: images/khaos-bin/Dockerfile):
#   docker build -f images/nodemgr/Dockerfile -t khaos-nodemgr .

ARG BASE_IMAGE=khaos-base:latest
ARG DOCKER_CLI_IMAGE=docker:28-cli
ARG BIN_IMAGE=khaos-bin:latest

FROM ${DOCKER_CLI_IMAGE} AS dockercli

FROM ${BIN_IMAGE} AS khaosbin

FROM ${BASE_IMAGE}

RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends iptables \
 && rm -rf /var/lib/apt/lists/* \
 # no general-purpose login user in this image
 && userdel -r admin 2>/dev/null || true \
 && rm -f /etc/sudoers.d/admin \
 # nor herdr-core: the manager holds the Docker socket, so it carries only what it needs
 && rm -rf /usr/local/bin/hc /usr/local/bin/herdr-core /usr/share/doc/herdr-core \
 && useradd -m -s /bin/bash nodemgr \
 && usermod -p '*' nodemgr

COPY --from=dockercli /usr/local/bin/docker /usr/local/bin/docker
COPY --from=khaosbin /khaos /usr/local/bin/khaos
COPY khaos-setup.sh khaos-nodes.sh /opt/khaos/
COPY images/nodemgr/nodemgr-run images/nodemgr/nodemgr-sync /usr/local/bin/

# nodemgr may run exactly one thing as root: the restricted wrapper
COPY images/nodemgr/sudoers /etc/sudoers.d/khaos-nodes

COPY images/nodemgr/sshd_config /etc/ssh/sshd_config
# modes set here, not with COPY --chmod: that needs BuildKit (Docker 20's default builder lacks it)
RUN chmod 755 /opt/khaos/khaos-setup.sh /opt/khaos/khaos-nodes.sh \
      /usr/local/bin/nodemgr-run /usr/local/bin/nodemgr-sync \
 && chown root:root /etc/sudoers.d/khaos-nodes && chmod 440 /etc/sudoers.d/khaos-nodes \
 && visudo -cf /etc/sudoers.d/khaos-nodes >/dev/null

ENV SSH_USER=nodemgr \
    SSH_SUDO=0 \
    NODEMGR=1 \
    SYNC_INTERVAL=30

# main process: keep this host's proxy domain list in sync with the other hosts
# (sshd runs alongside it, started by the khaos-node entrypoint)
CMD ["/usr/local/bin/nodemgr-sync"]
