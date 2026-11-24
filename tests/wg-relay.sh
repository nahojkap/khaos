#!/usr/bin/env bash
# tests/wg-relay.sh — the WireGuard tunnel between hosts runs over the tailnet, relayed by
# each host's ctl (khaos-ts-nat, docs/adr/0007). Two stand-in hosts, each behind a
# stand-in gateway (the controller image running khaos-ts-nat), on a stand-in tailnet
# (a Docker network with Tailscale's MTU, its interface renamed tailscale0):
#
#   hostA 10.99.201.1 -- gwA 10.99.201.3 | 100.64.250.11 ==tailnet== 100.64.250.12 | gwB 10.99.202.3 -- hostB 10.99.202.1
#                                                       client 100.64.250.20
#
# Real Tailscale isn't involved (no tailnet here): this tests the gateway's rules and the
# routing around them. Needs the khaos-controller and khaos-wg images and the WireGuard
# kernel module; uses CTRL_PREFIX=10.99 so nothing overlaps khaos's own networks.
# Starts and removes kr-* containers and networks.
set -euo pipefail
cd "$(dirname "$0")/.."
# shellcheck source=tests/lib.sh
. tests/lib.sh
IMG=khaos-controller WG_IMG=khaos-wg P=51820
NETS=(kr-tnet kr-a kr-b) CTRS=(kr-gwa kr-gwb kr-hosta kr-hostb kr-client)
cleanup() {
  docker rm -f "${CTRS[@]}" >/dev/null 2>&1 || true
  local n; for n in "${NETS[@]}"; do docker network rm "$n" >/dev/null 2>&1 || true; done
}
trap cleanup EXIT
cleanup
x() { docker exec "$@"; }
wgc() { local h=$1; shift; docker run --rm --network "container:$h" --cap-add NET_ADMIN "$WG_IMG" "$@"; }

step "1. stand-in networks and containers"
docker network create --internal --subnet 100.64.250.0/24 --gateway 100.64.250.254 \
  -o com.docker.network.driver.mtu=1280 kr-tnet >/dev/null
docker network create --internal --subnet 10.99.201.0/24 --gateway 10.99.201.254 kr-a >/dev/null
docker network create --internal --subnet 10.99.202.0/24 --gateway 10.99.202.254 kr-b >/dev/null
ctr() {   # ctr NAME NET IP [TAILNET-IP] — the controller image, just sleeping
  docker create --name "$1" --network "$2" --ip "$3" --cap-add NET_ADMIN \
    --sysctl net.ipv4.ip_forward=1 --entrypoint sleep "$IMG" infinity >/dev/null
  [[ -z ${4:-} ]] || docker network connect --ip "$4" kr-tnet "$1"
  docker start "$1" >/dev/null
  if [[ -n ${4:-} ]]; then   # the tailnet side is tailscale0, as in a real gateway
    x "$1" sh -c "i=\$(ip -o -4 addr show | awk '\$4 ~ /^${4//./\\.}\\// {print \$2}'); ip link set \$i down && ip link set \$i name tailscale0 && ip link set tailscale0 up"
  fi
}
ctr kr-gwa kr-a 10.99.201.3 100.64.250.11
ctr kr-gwb kr-b 10.99.202.3 100.64.250.12
ctr kr-hosta kr-a 10.99.201.1
ctr kr-hostb kr-b 10.99.202.1
docker create --name kr-client --network kr-tnet --ip 100.64.250.20 --cap-add NET_ADMIN \
  --entrypoint sleep "$IMG" infinity >/dev/null
docker start kr-client >/dev/null
x kr-client ip route add 10.99.202.0/24 via 100.64.250.12

step "2. the gateways' NAT (khaos-ts-nat); idempotent"
for g in a:201 b:202; do
  x -e KHAOS_HOST="${g#*:}" -e CTRL_PREFIX=10.99 "kr-gw${g%:*}" khaos-ts-nat
  x -e KHAOS_HOST="${g#*:}" -e CTRL_PREFIX=10.99 "kr-gw${g%:*}" khaos-ts-nat
done
eq "$(x kr-gwa iptables -t nat -S PREROUTING | grep -c -- '-j KHAOS-TS-PRE')" 1 "PREROUTING jumps"
eq "$(x kr-gwa iptables -t nat -S POSTROUTING | grep -c -- '-j KHAOS-TS-POST')" 1 "POSTROUTING jumps"
eq "$(x kr-gwa iptables -t nat -S KHAOS-TS-PRE | grep -c DNAT)" 1 "DNAT rules"
x kr-gwa iptables -t nat -S KHAOS-TS-PRE | matches -F -- '--to-destination 10.99.201.1:51820' || fail "no relay to the host"
refused "KHAOS_HOST must be 1-254" x -e KHAOS_HOST=0 kr-gwa khaos-ts-nat
refused "KHAOS_WG_PORT must be 1-65535" x -e KHAOS_HOST=1 -e KHAOS_WG_PORT=70000 kr-gwa khaos-ts-nat

step "3. the hosts' tunnel (as khaos-setup.sh sets it up): peers at their gateways' tailnet addresses"
key() { docker run --rm "$WG_IMG" genkey; }
pub() { docker run --rm -i "$WG_IMG" pubkey <<<"$1"; }
ka=$(key) kb=$(key); pa=$(pub "$ka") pb=$(pub "$kb")
tunnel() {   # tunnel HOST KEY ID PEER-PUB PEER-ID PEER-GATEWAY-TAILNET-IP
  local h=$1 id=$3 ppub=$4 pid=$5 pts=$6
  x "$h" sh -c "ip route replace $pts/32 via 10.99.$id.3 && ip link add khaos-wg type wireguard"
  docker run --rm -i --network "container:$h" --cap-add NET_ADMIN "$WG_IMG" set khaos-wg private-key /dev/stdin listen-port "$P" \
    peer "$ppub" allowed-ips "10.20.$pid.0/24" persistent-keepalive 25 endpoint "$pts:$P" <<<"$2"
  x "$h" sh -c "ip addr add 10.20.$id.1/32 dev khaos-wg && ip link set khaos-wg mtu 1220 up && ip route add 10.20.$pid.0/24 dev khaos-wg"
}
tunnel kr-hosta "$ka" 201 "$pb" 202 100.64.250.12
tunnel kr-hostb "$kb" 202 "$pa" 201 100.64.250.11

step "4. through it, both ways, at the full MTU with DF (1220 = 1280 less 60)"
x kr-hosta ping -c3 -W3 10.20.202.1 >/dev/null || fail "hostA -> hostB over the tunnel"
x kr-hostb ping -c3 -W3 10.20.201.1 >/dev/null || fail "hostB -> hostA over the tunnel"
x kr-hosta ping -c2 -W3 -M 'do' -s 1192 10.20.202.1 >/dev/null || fail "a full-size packet didn't get through"

step "5. each host sees its peer at the peer's gateway's tailnet address and port"
eq "$(wgc kr-hostb show khaos-wg endpoints)" "$pa	100.64.250.11:$P" "hostB's endpoint for A"
eq "$(wgc kr-hosta show khaos-wg endpoints)" "$pb	100.64.250.12:$P" "hostA's endpoint for B"

step "6. remote clients: masqueraded to the gateway's controller address"
x -d kr-hostb sh -c 'timeout 10 nc -n -l -v -p 9000 >/tmp/nc.out 2>&1'
sleep 1
x kr-client nc -n -z -w3 10.99.202.1 9000 2>/dev/null || fail "client -> hostB:9000"
sleep 1
x kr-hostb cat /tmp/nc.out | matches -F 'Connection received on 10.99.202.3' || { x kr-hostb cat /tmp/nc.out; fail "not masqueraded"; }

step "7. only the host's WireGuard socket gets out as the gateway; only its port is relayed in"
# (whether the client would get it is up to Docker here, and up to Tailscale for real
# — it accepts only the gateway's own address — so: what gwA sends out on tailscale0)
masq() { x kr-gwa iptables -t nat -L KHAOS-TS-POST -nvx | awk '/MASQUERADE/ && $7 == "tailscale0" {print $1}'; }
x kr-gwa iptables -t mangle -A POSTROUTING -o tailscale0 -s 10.99.201.1 -p udp --sport 5000 -j RETURN
m0=$(masq)
(( m0 >= 1 )) || fail "the tunnel wasn't masqueraded on its way out"
x kr-hosta ip route replace 100.64.250.20/32 via 10.99.201.3
x kr-hosta sh -c 'echo hi | timeout 2 nc -u -w1 -p 5000 100.64.250.20 9001' || true
eq "$(x kr-gwa iptables -t mangle -L POSTROUTING -nvx | awk '/spt:5000/ {print $1}')" 1 "packets out on tailscale0, from the host"
eq "$(masq)" "$m0" "masqueraded (only the WireGuard port may be)"
x -d kr-hostb sh -c 'timeout 6 nc -n -u -l -v -p 9002 >/tmp/nc2.out 2>&1'
sleep 1
x kr-client sh -c 'echo hi | timeout 2 nc -u -w1 100.64.250.12 9002' || true
sleep 1
x kr-hostb cat /tmp/nc2.out | matches 'Connection received' && fail "a port other than WireGuard's was relayed"

step "clean-up"
cleanup; trap - EXIT
echo "wg-relay: all checks passed"
