#!/usr/bin/env bash
# tests/ts-lan.sh — ctl's Tailscale port on the host's LAN address (CONTROLLER_TS_PORT):
# the settings' checks (khaos-nodes.sh, the node manager, khaos-setup.sh,
# the controller image), and a gateway ctl with it: published on that address only,
# tailscaled on that port offering ADDR:PORT, the firewall letting in exactly that, and
# 'controller status' reporting it.
#
# For the dev container's sandbox only (run by 'make demo' and 'make suite'): starts the
# node manager and the controller; needs CONF (the dev conf: CONTROLLER_TAILSCALE=0) and KEY. Recreates
# ctl as a gateway with direct internet (not logged in: no tailnet here), then puts it and
# the firewall back as the dev conf has them. Needs /dev/net/tun for the gateway part.
# shellcheck disable=SC2016  # '...' code runs in an inner bash
set -euo pipefail
cd "$(dirname "$0")/.."
: "${CONF:?CONF must point at the dev conf}" "${KEY:?KEY must be an SSH private key}"
# shellcheck source=tests/lib.sh
. tests/lib.sh
PORT=41641
ADDR=$(ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p')
[[ -n $ADDR ]] || fail "no default route here"
tmps=()
LAN_NS=khaos-tslan LAN_IF=khaos-tslan0   # the stand-in LAN host (step 5)
cleanup() {
  sudo ip netns del "$LAN_NS" 2>/dev/null || true   # takes its end of the veth, so both go
  sudo ip link del "$LAN_IF" 2>/dev/null || true
  if [[ $(docker inspect -f '{{index .Config.Labels "khaos.tailscale"}}' ctl 2>/dev/null) == 1 ]]; then
    kn controller start >/dev/null 2>&1 || true   # back to the dev conf's (re-applies the firewall)
    ctl_key
  fi
  rm -f "${tmps[@]}"
}
trap cleanup EXIT
tconf() { local t; t=$(conf_with "$1"); tmps+=("$t"); echo "$t"; }
kc() { sudo env CONF="$1" ./khaos-nodes.sh "${@:2}"; }
GW='CONTROLLER_TAILSCALE=1
CONTROLLER_INTERNET=1'

step "set-up: the node manager and the controller"
manager_and_ctl

step "1. controller_check: CONTROLLER_TS_PORT and CONTROLLER_TS_ADDR"
ok() { mgr_fn "controller_check admin 1 $1" >/dev/null || fail "refused: controller_check admin 1 $1"; }
ok '1 0 1 "" "" "" 51820 41641 192.168.1.10'
ok '1 0 1 "" "" "" 51820 41641 203.0.113.7'
ok '0 0 0 "" "" "" 51820 "" ""'
refused "CONTROLLER_TS_PORT needs CONTROLLER_TAILSCALE=1" mgr_fn 'controller_check admin 1 0 0 1 "" "" "" 51820 41641 192.168.1.10'
refused "CONTROLLER_TS_PORT needs CONTROLLER_INTERNET=1" mgr_fn 'controller_check admin 1 1 0 0 "" "" "http://10.20.0.10:3128" 51820 41641 192.168.1.10'
refused "CONTROLLER_TS_PORT can't be WG_PORT (51820)" mgr_fn 'controller_check admin 1 1 0 1 "" "" "" 51820 51820 192.168.1.10'
for p in 0 65536 x 4164a -1; do
  refused "CONTROLLER_TS_PORT must be a UDP port" mgr_fn "controller_check admin 1 1 0 1 '' '' '' 51820 '$p' 192.168.1.10"
done
for a in 127.0.0.1 0.1.2.3 100.64.0.1 100.127.255.254 10.20.1.5 10.21.1.3 10.20.0.10 256.1.1.1 1.2.3 224.0.0.1 a.b.c.d; do
  refused "CONTROLLER_TS_ADDR: '$a' isn't one of the host's LAN" mgr_fn "controller_check admin 1 1 0 1 '' '' '' 51820 41641 '$a'"
done
mgr_fn 'controller_check admin 1 1 0 1 "" "" "" 51820 41641 100.63.255.255 && controller_check admin 1 1 0 1 "" "" "" 51820 41641 100.128.0.1' \
  || fail "addresses just outside the tailnet's range refused"
refused "CONTROLLER_TS_ADDR needs CONTROLLER_TS_PORT" mgr_fn 'controller_check admin 1 1 0 1 "" "" "" 51820 "" 192.168.1.10'
refused "--ts-port needs --ts-addr" mgr_fn 'controller_start --tailscale 1 --internet 1 --ts-port 41641'

step "2. on the host: refused before anything changes"
id=$(docker inspect -f '{{.Id}}' ctl)
refused "CONTROLLER_TS_ADDR: 192.0.2.77 isn't an address of this host" \
  kc "$(tconf "$GW
CONTROLLER_TS_PORT=$PORT
CONTROLLER_TS_ADDR=192.0.2.77")" controller start
refused "CONTROLLER_TS_PORT needs CONTROLLER_INTERNET=1" kc "$(tconf "CONTROLLER_TAILSCALE=1
NODE_PROXY=http://10.20.0.10:3128
CONTROLLER_TS_PORT=$PORT")" controller start
refused "CONTROLLER_TS_PORT must be a UDP port (1-65535) or empty" \
  sudo env CONF="$(tconf 'CONTROLLER_TS_PORT=99999')" ./khaos-setup.sh apply
eq "$(docker inspect -f '{{.Id}}' ctl)" "$id" "ctl untouched"

step "3. the controller image: TS_PORT / TS_LAN_ENDPOINT checked before tailscaled starts"
img() { docker run --rm -e TS_MODE=gateway -e KHAOS_HOST=1 "$@" khaos-controller:latest true; }
refused "TS_PORT must be 1-65535" img -e TS_PORT=0
refused "TS_LAN_ENDPOINT must be IPv4:$PORT (TS_PORT)" img -e TS_PORT=$PORT -e TS_LAN_ENDPOINT=192.168.1.10:41642
refused "TS_LAN_ENDPOINT must be IPv4:$PORT (TS_PORT)" img -e TS_PORT=$PORT -e "TS_LAN_ENDPOINT=192.168.1.10:$PORT,1.2.3.4:$PORT"
refused "TS_LAN_ENDPOINT needs TS_MODE=gateway and TS_PORT" img -e TS_LAN_ENDPOINT=192.168.1.10:$PORT

if [[ ! -c /dev/net/tun ]]; then
  echo "    (no /dev/net/tun here: the gateway part is skipped)"
  cleanup; trap - EXIT; echo "ts-lan: all checks passed (gateway part skipped)"; exit 0
fi

step "4. a gateway with CONTROLLER_TS_PORT=$PORT: published on $ADDR only, tailscaled offers it"
T=$(tconf "$GW
CONTROLLER_TS_PORT=$PORT")
kc "$T" controller start >/dev/null 2>&1 || { kc "$T" controller start; fail "controller start"; }
eq "$(docker port ctl $PORT/udp)" "$ADDR:$PORT" "published"
eq "$(docker port ctl | grep -c udp)" 1 "UDP ports published"
envs=$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' ctl)
grep -qx "TS_PORT=$PORT" <<<"$envs" || fail "no TS_PORT"
grep -qx "TS_LAN_ENDPOINT=$ADDR:$PORT" <<<"$envs" || fail "no TS_LAN_ENDPOINT"
timeout 20 sh -c "until docker exec ctl pgrep -x tailscaled >/dev/null; do sleep 0.5; done" || fail "no tailscaled"
pid=$(docker exec ctl pgrep -x tailscaled | head -n1)
docker exec ctl cat /proc/"$pid"/cmdline | tr '\0' ' ' | matches -- "--port=$PORT " || fail "tailscaled not on port $PORT"
eq "$(docker exec ctl sh -c "tr '\0' '\n' </proc/$pid/environ" | grep '^TS_DEBUG_PRETENDPOINT=')" \
  "TS_DEBUG_PRETENDPOINT=$ADDR:$PORT" "tailscaled's endpoint"
timeout 20 sh -c "until docker exec ctl sh -c 'grep -qi \":$(printf %04X $PORT) \" /proc/net/udp'; do sleep 0.5; done" \
  || fail "tailscaled isn't listening on udp/$PORT"
docker logs ctl 2>&1 | matches -F "offering $ADDR:$PORT (the host's LAN address) as a direct path" || fail "no log line"
eq "$(sudo cat "$(bash -c '. "$1" && echo "$STATE_DIR"' _ "$CONF")/controller.rules")" \
  "CONTROLLER_INTERNET=1 CONTROLLER_TS_PORT=$PORT" "the firewall's stamp"
rules=$(sudo iptables -S KHAOS-FWD)
grep -E -- "-d 10\.21\.1\.3/32 ! -i br-\+ -o br-ctrl -p udp .*--ctstate DNAT .*--dport $PORT .*-j ACCEPT" <<<"$rules" >/dev/null \
  || { grep udp <<<"$rules"; fail "no firewall rule for udp/$PORT"; }

step "5. from the LAN (a stand-in host on a veth): $ADDR:$PORT reaches ctl; other ports don't"
# Not a container: from a Docker bridge, Docker skips its DNAT for the host's own address
# (Docker 28: '-A DOCKER -i docker0 -j RETURN') and its userland proxy relays instead, a
# new source port. A LAN packet comes in on another interface: DNAT, then KHAOS-FWD.
sudo ip netns add "$LAN_NS"
sudo ip link add "$LAN_IF" type veth peer name eth0 netns "$LAN_NS"
sudo ip addr add 192.0.2.1/30 dev "$LAN_IF"
sudo ip link set "$LAN_IF" up
sudo ip -n "$LAN_NS" addr add 192.0.2.2/30 dev eth0
sudo ip -n "$LAN_NS" link set eth0 up
sudo ip -n "$LAN_NS" route add default via 192.0.2.1
# the probe's packets (source port 40001, not masqueraded on the way in), whatever their port
docker exec ctl iptables -t mangle -I PREROUTING -i eth0 -p udp --sport 40001 -j ACCEPT
count() { docker exec ctl iptables -t mangle -L PREROUTING -v -n -x | awk '$3 == "ACCEPT" && /spt:40001/ {print $1; exit}'; }
before=$(count)
lan_send() { echo x | sudo ip netns exec "$LAN_NS" nc -u -p 40001 -w1 "$ADDR" "$1" || true; }
for _ in 1 2 3; do lan_send "$PORT"; done
lan_send 51820; lan_send $((PORT + 1))
after=$(count)
docker exec ctl iptables -t mangle -D PREROUTING -i eth0 -p udp --sport 40001 -j ACCEPT
(( after - before == 3 )) || fail "expected exactly the 3 packets to udp/$PORT in ctl, got $((after - before))"

step "6. controller status: the LAN line, and the settings as khaos.conf has them"
out=$(kc "$T" controller status 2>&1) || true
grep -qE "^  ok settings   as in khaos.conf" <<<"$out" || { echo "$out"; fail "settings not current"; }
grep -qF "  ok lan        offers $ADDR:$PORT to the tailnet: a direct path for gateways on the same LAN" <<<"$out" \
  || { echo "$out"; fail "no lan line"; }
# the firewall without the rule (khaos.conf lost the setting): status says so
sudo env CONF="$CONF" ./khaos-setup.sh apply >/dev/null 2>&1
out=$(kc "$T" controller status 2>&1) || true
grep -qF "  xx lan        the firewall doesn't let $ADDR:$PORT in — khaos-setup.sh apply" <<<"$out" || { echo "$out"; fail "no firewall line"; }
# another address: the settings line says ctl is stale
out=$(kc "$(tconf "$GW
CONTROLLER_TS_PORT=$PORT
CONTROLLER_TS_ADDR=192.0.2.1")" controller status 2>&1) || true
grep -qF "  !! settings   khaos.conf (CONTROLLER_*, NODE_PROXY, WG_PORT), the host's LAN address" <<<"$out" \
  || { echo "$out"; fail "a changed address not noticed"; }

step "7. back to the dev conf: no published port, no rule"
kn controller start >/dev/null 2>&1 || fail "controller start (dev conf)"
ctl_key   # a new ctl: the demo's key again, for the tests after this one
eq "$(docker port ctl)" "" "published ports"
sudo iptables -S KHAOS-FWD | matches -- "--dport $PORT " && fail "the rule is still there"
eq "$(sudo cat "$(bash -c '. "$1" && echo "$STATE_DIR"' _ "$CONF")/controller.rules")" \
  "CONTROLLER_INTERNET=0 CONTROLLER_TS_PORT=" "the firewall's stamp"

step "clean-up"
cleanup; trap - EXIT
echo "ts-lan: all checks passed"
