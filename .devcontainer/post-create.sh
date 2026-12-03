#!/usr/bin/env bash
# Runs once after the dev container is created.
set -euo pipefail

chmod +x ./*.sh images/nodemgr/nodemgr-sync 2>/dev/null || true

# iptables-nft for this container's Docker; it prints why if Docker doesn't start
.devcontainer/docker-nft.sh || true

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
  make demo      + node manager and a khaos node, managed through the manager, and every suite
  make suite SUITE=volumes   one suite in tests/ on its own
  make down      tear it all down
  claude         Claude Code (see CLAUDE.md)
EOF
