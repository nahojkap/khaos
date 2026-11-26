#!/usr/bin/env bash
# Runs once after the dev container is created.
set -euo pipefail

chmod +x ./*.sh images/nodemgr/nodemgr-run 2>/dev/null || true

# The docker-in-docker feature selects iptables-legacy; on kernels without the legacy
# tables (no legacy 'nat') dockerd then fails to start. Use nft there, and start Docker
# again (the choice is kept across restarts of this container).
if ! sudo iptables-legacy -t nat -S >/dev/null 2>&1 \
  && [[ $(readlink -f /etc/alternatives/iptables) == */iptables-legacy ]]; then
  echo "note: no legacy iptables in this kernel — switching to iptables-nft"
  sudo update-alternatives --set iptables /usr/sbin/iptables-nft
  sudo update-alternatives --set ip6tables /usr/sbin/ip6tables-nft
  docker info >/dev/null 2>&1 || (sudo /usr/local/share/docker-init.sh true >/dev/null 2>&1 &)
  for _ in $(seq 1 30); do docker info >/dev/null 2>&1 && break; sleep 1; done
  docker info >/dev/null 2>&1 || echo "warning: Docker didn't start — see /tmp/dockerd.log"
fi

# an SSH key for trying out nodes and the node manager inside the sandbox
if [[ ! -f ~/.ssh/id_ed25519 ]]; then
  mkdir -p ~/.ssh && chmod 700 ~/.ssh
  ssh-keygen -q -t ed25519 -N '' -C "devcontainer" -f ~/.ssh/id_ed25519
fi

# WireGuard is a host kernel module; it's only needed for multi-host experiments
if ! sudo modprobe wireguard 2>/dev/null && ! grep -qw wireguard /proc/modules 2>/dev/null; then
  echo "note: WireGuard kernel module not available — single-host testing still works"
fi

cat <<'EOF'

khaos dev container — all networking runs in this container's own Docker.
  make lint      shellcheck + hadolint
  make images    build khaos-node, khaos-controller, khaos-nodemgr
  make test      bring up the networks and run khaos-setup.sh's isolation tests
  make demo      + node manager and a khaos node, managed through the manager
  make demo-volumes  only the volume/tmpfs/host-folder tests (tests/volumes.sh)
  make down      tear it all down
  claude         Claude Code (see CLAUDE.md)
EOF
