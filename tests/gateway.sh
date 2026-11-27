#!/usr/bin/env bash
# tests/gateway.sh — a host with WireGuard peers must be a Tailscale gateway:
# khaos-setup.sh peer add / up / apply / test and controller start; and
# its tunnel runs over the tailnet through ctl: peers at their gateways'
# tailnet addresses, routed via ctl, the port open only to them. (The relay itself, in
# ctl: tests/wg-relay.sh.)
#
# For the dev container's sandbox only (run by 'make demo' and 'make suite'): starts the
# node manager and the controller; needs CONF (the dev conf: no peers,
# CONTROLLER_TAILSCALE=0) and KEY.
# Writes and removes $STATE_DIR/peers; brings khaos-wg up with a peer that isn't there,
# then takes it down again ('apply' with the dev conf). Makes the host's WireGuard and
# sync keys with 'wg-keys' if it has none, and removes them after.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${CONF:?CONF must point at the dev conf}" "${KEY:?KEY must be an SSH private key}"
STATE=$(bash -c '. "$1" && echo "$STATE_DIR"' _ "$CONF")
# shellcheck source=tests/lib.sh
. tests/lib.sh
PEERKEY=$(head -c 32 /dev/urandom | base64)
TSIP=100.64.250.2
PEER="2|$PEERKEY|$TSIP:51820|"
ks() { sudo env CONF="$1" ./khaos-setup.sh "${@:2}"; }
peers_t="" bad_t="" ts_t="" tsp_t=""
# the sandbox's peers file (peer add/remove leave a header-only one) is put back after
[[ -z $(sudo sh -c "grep -v '^#' '$STATE/peers' 2>/dev/null" | tr -d '[:space:]') ]] \
  || fail "$STATE/peers lists peers — this test needs a host without any"
saved=$(mktemp); had_peers=0
# shellcheck disable=SC2024 # our own temp file
if sudo test -f "$STATE/peers"; then sudo cat "$STATE/peers" >"$saved"; had_peers=1; fi
restore_peers() {
  if [[ $had_peers == 1 ]]; then sudo install -m 644 "$saved" "$STATE/peers"; else sudo rm -f "$STATE/peers"; fi
}
cleanup() {
  restore_peers
  drop_made_keys
  # a failed step 7 leaves the tunnel up: back to the dev conf's (none)
  if ip link show khaos-wg >/dev/null 2>&1; then ks "$CONF" apply >/dev/null 2>&1 || true; fi
  rm -f "$saved" ${peers_t:+"$peers_t"} ${bad_t:+"$bad_t"} ${ts_t:+"$ts_t"} ${tsp_t:+"$tsp_t"}
}
trap cleanup EXIT

step "set-up: the node manager and the controller; the host's WireGuard key"
manager_and_ctl
host_keys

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

step "5. peer add (a gateway): the endpoint must be a tailnet address, one per peer"
ts_t=$(conf_with 'CONTROLLER_TAILSCALE=1')
for ep in "" 192.0.2.2:51820 host2.example.com:51820 100.128.0.1:51820 100.63.255.1:51820 \
          100.64.0.256:51820 100.64.0.1:0 100.64.0.1:65536 100.64.0.1; do
  refused "the endpoint must be that host's ctl on the tailnet" ks "$ts_t" peer add --no-apply "2|$PEERKEY|$ep|"
done
refused "the endpoint must be that host's ctl on the tailnet" ks "$ts_t" peer add --no-apply 2 "$PEERKEY"
ks "$ts_t" peer add --no-apply "$PEER" >/dev/null
refused "the tailnet address $TSIP already belongs to peer 2" \
  ks "$ts_t" peer add --no-apply "3|$(head -c 32 /dev/urandom | base64)|$TSIP:51820|"
ks "$ts_t" peer add --no-apply "2|$PEERKEY|100.127.255.254:51820|" >/dev/null   # updating 2 itself: fine
restore_peers
tsp_t=$(conf_with "CONTROLLER_TAILSCALE=1
WG_PEERS=(\"2|$PEERKEY|192.0.2.2:51820|\")")
refused "the endpoint must be that host's ctl on the tailnet" ks "$tsp_t" apply

step "6. wg-keys: the line carries ctl's tailnet address, so ctl must be a logged-in gateway"
refused "wg-keys: the other hosts reach this one through its ctl on the tailnet" ks "$CONF" wg-keys
refused "wg-keys: ctl has no tailnet address yet" ks "$ts_t" wg-keys   # ctl isn't a gateway here

step "7. apply with a peer (a gateway conf): the tunnel goes to its gateway, through ctl"
CTL_IP=$(docker inspect -f '{{(index .NetworkSettings.Networks "khaos-controller").IPAddress}}' ctl)
CTL_GW=${CTL_IP%.*}.1
rm -f "$tsp_t"; tsp_t=$(conf_with "CONTROLLER_TAILSCALE=1
WG_PEERS=(\"$PEER\")")
ks "$tsp_t" apply >/dev/null 2>&1 || { ks "$tsp_t" apply; fail "apply with a peer"; }
[[ $(ip -4 route get "$TSIP") == *" via $CTL_IP dev br-ctrl "* ]] || { ip -4 route get "$TSIP"; fail "no route to $TSIP via ctl"; }
sudo wg show khaos-wg endpoints | matches -F "$TSIP:51820" || fail "endpoint not the peer's gateway"
inr=$(sudo iptables -S KHAOS-IN)
grep -qF -- "-A KHAOS-IN -s $TSIP/32 -d $CTL_GW/32 -i br-ctrl -p udp -m udp --dport 51820 -j ACCEPT" <<<"$inr" \
  || { echo "$inr"; fail "the tunnel's port isn't open to the peer's gateway"; }
grep -qF -- "-A KHAOS-IN -p udp -m udp --dport 51820 -j DROP" <<<"$inr" || { echo "$inr"; fail "the tunnel's port is open to all"; }
eq "$(sudo iptables -S KHAOS-FWD | sed -n 2p)" \
  "-A KHAOS-FWD -o khaos-wg -p tcp -m tcp --tcp-flags SYN,RST SYN -j TCPMSS --clamp-mss-to-pmtu" "first rule: MSS clamp"
# no Tailscale inside the tunnel: ctl <-> the peer's ctl, UDP, dropped both ways — before
# the conntrack accepts, so a path already in use stops too
CTL_PREFIX=${CTL_IP%.*.*}
eq "$(sudo iptables -S KHAOS-FWD | sed -n 3,4p)" \
"-A KHAOS-FWD -s $CTL_IP/32 -d $CTL_PREFIX.2.3/32 -i br-ctrl -o khaos-wg -p udp -j DROP
-A KHAOS-FWD -s $CTL_PREFIX.2.3/32 -d $CTL_IP/32 -i khaos-wg -o br-ctrl -p udp -j DROP" "ctl <-> ctl UDP over the tunnel"
eq "$(cat /sys/class/net/khaos-wg/mtu)" 1220 "the tunnel's MTU"
# the peer moves to another gateway address: the old route goes
rm -f "$tsp_t"; tsp_t=$(conf_with "CONTROLLER_TAILSCALE=1
WG_PEERS=(\"2|$PEERKEY|100.64.250.3:51820|\")")
ks "$tsp_t" apply >/dev/null 2>&1 || fail "apply with a moved peer"
eq "$(ip -4 route show dev br-ctrl via "$CTL_IP" | awk '{print $1}')" 100.64.250.3 "routes via ctl"
out=$(ks "$tsp_t" test 2>&1) || true
grep -q 'PASS.*the tunnel to 100.64.250.3 goes through ctl' <<<"$out" || { echo "$out"; fail "no route check in test"; }
grep -q 'FAIL.*ctl relays the tunnel' <<<"$out" || { echo "$out"; fail "test: a plain ctl relays?"; }
ks "$CONF" apply >/dev/null 2>&1 || fail "apply without peers"
ip link show khaos-wg >/dev/null 2>&1 && fail "khaos-wg is still up"
eq "$(ip -4 route show dev br-ctrl via "$CTL_IP" | awk '{print $1}')" "" "routes via ctl, after"
sudo iptables -S KHAOS-IN | matches -- '--dport 51820' && fail "the tunnel's rules are still there"

step "clean-up"
cleanup; trap - EXIT
echo "gateway: all checks passed"
