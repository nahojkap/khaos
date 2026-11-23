#!/usr/bin/env bash
# tests/gateway.sh — a host with WireGuard peers must be a Tailscale gateway
# (docs/adr/0006): khaos-setup.sh peer add / up / apply / test and controller start.
#
# For the dev container's sandbox only (run by 'make demo'): needs the node manager and
# the controller running, CONF (the dev conf: no peers, CONTROLLER_TAILSCALE=0) and KEY.
# Writes and removes $STATE_DIR/peers; nothing here brings a tunnel up.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${CONF:?CONF must point at the dev conf}" "${KEY:?KEY must be an SSH private key}"
STATE=$(bash -c '. "$1" && echo "$STATE_DIR"' _ "$CONF")
# shellcheck source=tests/lib.sh
. tests/lib.sh
PEERKEY=$(head -c 32 /dev/urandom | base64)
PEER="2|$PEERKEY|192.0.2.2:51820|"
ks() { sudo env CONF="$1" ./khaos-setup.sh "${@:2}"; }
peers_t="" bad_t=""
# the sandbox's peers file (peer add/remove leave a header-only one) is put back after
[[ -z $(sudo sh -c "grep -v '^#' '$STATE/peers' 2>/dev/null" | tr -d '[:space:]') ]] \
  || fail "$STATE/peers lists peers — this test needs a host without any"
saved=$(mktemp); had_peers=0
# shellcheck disable=SC2024 # our own temp file
if sudo test -f "$STATE/peers"; then sudo cat "$STATE/peers" >"$saved"; had_peers=1; fi
restore_peers() {
  if [[ $had_peers == 1 ]]; then sudo install -m 644 "$saved" "$STATE/peers"; else sudo rm -f "$STATE/peers"; fi
}
cleanup() { restore_peers; rm -f "$saved" ${peers_t:+"$peers_t"} ${bad_t:+"$bad_t"}; }
trap cleanup EXIT

step "1. peer add: refused without CONTROLLER_TAILSCALE=1, nothing written"
before=$(sudo cat "$STATE/peers" 2>/dev/null || true)
refused "peer add: a host with peers must be a Tailscale gateway" ks "$CONF" peer add "$PEER"
eq "$(sudo cat "$STATE/peers" 2>/dev/null || true)" "$before" "peer add changed $STATE/peers"

step "2. up / apply: refused with peers (khaos.conf's WG_PEERS) and no gateway"
peers_t=$(conf_with "WG_PEERS=(\"$PEER\")")
refused "up: this host has WireGuard peers, so its controller must be a Tailscale gateway" ks "$peers_t" up
refused "apply: this host has WireGuard peers" ks "$peers_t" apply
ip link show khaos-wg >/dev/null 2>&1 && fail "a tunnel came up"
refused "set CONTROLLER_TAILSCALE=1 in $peers_t" ks "$peers_t" apply
bad_t=$(conf_with 'CONTROLLER_TAILSCALE=yes')
refused "CONTROLLER_TAILSCALE must be 0 or 1" ks "$bad_t" apply

step "3. controller start: refused with peers (khaos.conf, or the peers file) and no gateway"
refused "this host has WireGuard peers, so its controller must be a Tailscale gateway" \
  sudo env CONF="$peers_t" ./khaos-nodes.sh controller start
printf '%s\n' "# test" "$PEER" | sudo tee "$STATE/peers" >/dev/null
refused "this host has WireGuard peers" kn controller start
refused "this host has WireGuard peers" mgr_fn 'controller_check admin 1 0 0 0 "" "" ""'
mgr_fn 'controller_check admin 1 1 0 1 "" "" ""' || fail "a gateway with peers was refused"
restore_peers
kn controller start >/dev/null   # no peers: fine without a gateway

step "4. khaos-setup.sh test: with peers, a FAIL for a controller that isn't a gateway"
out=$(ks "$peers_t" test 2>&1) && { echo "$out"; fail "test passed with peers and no gateway"; }
grep -q 'FAIL.*with peers, ctl is a Tailscale gateway' <<<"$out" || { echo "$out"; fail "no gateway check"; }
out=$(ks "$CONF" test 2>&1) || { echo "$out"; fail "test failed without peers"; }
grep -q 'Tailscale gateway' <<<"$out" && fail "the gateway check ran without peers"

step "clean-up"
cleanup; trap - EXIT
echo "gateway: all checks passed"
