#!/usr/bin/env bash
# khaos-ts-nat — a Tailscale gateway's NAT (docs/adr/0007). Run by ts-entrypoint.sh in
# gateway mode with kernel networking, before tailscaled starts; 'tailscale up' gets
# --snat-subnet-routes=false, because this does Tailscale's subnet-router SNAT itself.
#
#   WireGuard relay: the host's khaos tunnel (udp/WG_PORT) runs over the tailnet, between
#     the hosts' gateways, so no host needs an inbound port. Each host routes its peers'
#     gateway addresses (100.x/32) to its ctl.
#       out: host (CTRL_PREFIX.<ID>.1:WG_PORT) -> peer gateway's 100.x:WG_PORT, masqueraded
#            to this gateway's tailnet address
#       in:  this gateway's 100.x:WG_PORT -> the host, DNATed, the sender's 100.x kept
#            (the host's firewall accepts only its peers' gateways; WireGuard roams to
#            the address it saw, which must stay the one it routes back through ctl)
#   Remote clients (from the tailnet into the controller subnets): masqueraded to this
#     gateway's controller address, as Tailscale's own SNAT did.
#
# Only the host's WireGuard socket gets out to the tailnet as this gateway: anything else
# from the controller network keeps its own address, which no tailnet peer accepts.
#
# Env: KHAOS_HOST (this host's ID), CTRL_PREFIX (10.21), KHAOS_WG_PORT (51820),
#      TS_IF (tailscale0; tests only)
set -euo pipefail

die() { printf '[tailscale] xx %s\n' "$*" >&2; exit 1; }

CTRL_PREFIX=${CTRL_PREFIX:-10.21}
TS_IF=${TS_IF:-tailscale0}
port=${KHAOS_WG_PORT:-51820}
TAILNET=100.64.0.0/10
[[ ${KHAOS_HOST:-} =~ ^[1-9][0-9]{0,2}$ ]] && (( KHAOS_HOST <= 254 )) || die "KHAOS_HOST must be 1-254"
[[ $port =~ ^[1-9][0-9]{0,4}$ ]] && (( port <= 65535 )) || die "KHAOS_WG_PORT must be 1-65535"
host=$CTRL_PREFIX.$KHAOS_HOST.1   # the host, on the controller network

chain() {   # chain TABLE NAME HOOK: an empty chain of ours, jumped to from HOOK once
  iptables -t "$1" -N "$2" 2>/dev/null || iptables -t "$1" -F "$2"
  iptables -t "$1" -C "$3" -j "$2" 2>/dev/null || iptables -t "$1" -A "$3" -j "$2"
}

chain nat KHAOS-TS-PRE PREROUTING
iptables -t nat -A KHAOS-TS-PRE -i "$TS_IF" -p udp --dport "$port" -m addrtype --dst-type LOCAL \
  -j DNAT --to-destination "$host:$port"

chain nat KHAOS-TS-POST POSTROUTING
iptables -t nat -A KHAOS-TS-POST -o "$TS_IF" -s "$host" -p udp --sport "$port" -j MASQUERADE
iptables -t nat -A KHAOS-TS-POST ! -o "$TS_IF" -m conntrack --ctstate DNAT -j RETURN
iptables -t nat -A KHAOS-TS-POST ! -o "$TS_IF" -s "$TAILNET" -j MASQUERADE
