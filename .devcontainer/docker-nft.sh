#!/usr/bin/env bash
# Makes this dev container use iptables-nft, and (re)starts its Docker with it.
# The docker-in-docker feature selects iptables-legacy, whose tables newer kernels no
# longer have (dockerd then fails to start). The choice is kept across restarts of the
# container. Safe to run again.
set -euo pipefail

INIT=${DOCKER_INIT:-/usr/local/share/docker-init.sh}   # the feature's; starts dockerd, with retries
WAIT=${DOCKER_WAIT:-40}                                # seconds; longer than the feature's own retries

docker_up() { docker info >/dev/null 2>&1; }
wait_up() { for _ in $(seq 1 "$1"); do docker_up && return 0; sleep 1; done; docker_up; }

if ! iptables --version | grep -q nf_tables; then
  echo "note: switching from iptables-legacy to iptables-nft"
  was_up=0; docker_up && was_up=1
  sudo update-alternatives --set iptables /usr/sbin/iptables-nft
  sudo update-alternatives --set ip6tables /usr/sbin/ip6tables-nft
  if (( was_up )); then
    # Docker's legacy rules would stay in force beside its nft ones: stop it, clear them
    sudo pkill -x dockerd || true
    for _ in $(seq 1 "$WAIT"); do docker_up || break; sleep 1; done
    for ipt in iptables-legacy ip6tables-legacy; do
      for t in raw mangle nat filter; do
        sudo "$ipt" -t "$t" -F 2>/dev/null || true
        sudo "$ipt" -t "$t" -X 2>/dev/null || true
      done
      sudo "$ipt" -P FORWARD ACCEPT 2>/dev/null || true
    done
    sudo "$INIT" true >/dev/null 2>&1 || true
  fi
fi

# the feature's entrypoint may still be retrying (then it succeeds now): start Docker
# ourselves only if it has given up
if ! wait_up "$WAIT"; then
  sudo "$INIT" true >/dev/null 2>&1 || true
  docker_up || { echo "warning: Docker didn't start — see /tmp/dockerd.log"; exit 1; }
fi
