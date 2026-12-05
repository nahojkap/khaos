#!/usr/bin/env bash
# khaos-setup.sh — three-tier Docker network that can span several hosts
#
#   edge        10.20.0.0/24 (br-edge)    Normal bridge with NAT -> internet. Local to each
#                                         host (same subnet on every host).
#   khaos       10.20.<ID>.0/24 (br-khaos) No internet. Talks freely to khaos on every host
#                                         (via WireGuard), plus only the edge IP:ports you allow.
#   controller  10.21.<ID>.0/24 (br-ctrl)  Management: the host's one controller, ctl at .3
#                                         (khaos controller start), the node manager
#                                         (.4) and CoreDNS (.2). ctl reaches khaos (default:
#                                         ssh + ping, on every host) and local edge. Nothing can
#                                         connect in, except ctl's published SSH port
#                                         (CONTROLLER_PUBLISH). No internet unless
#                                         CONTROLLER_INTERNET=1 (ctl only).
#
#   Between hosts: WireGuard (khaos-wg), and it runs over Tailscale: each
#     host's ctl is its Tailscale gateway and relays the tunnel's UDP port, so a host needs
#     no inbound port, port forward or public address.
#
#   DNS: each host runs CoreDNS at 10.20.<ID>.2 (khaos) and 10.21.<ID>.2 (controller).
#     <name>.h<ID>.khaos.internal       khaos containers on host <ID>
#     ctl.h<ID>.khaos.internal          the controller of host <ID> (always .3)
#     <name>.ctl.h<ID>.khaos.internal   the rest of its controller network (nodemgr)
#     <name>.khaos.internal             your own aliases, in $STATE_DIR/dns/static.hosts
#     Other hosts' names are answered by their CoreDNS over the tunnel. Internet names
#     don't resolve.
#
# Usage:  sudo khaos-setup.sh <command>    (as root — every command needs it; after
#                                          install.sh --host: /opt/khaos/khaos-setup.sh)
#   up               create networks, WireGuard link, firewall rules and CoreDNS
#   apply            re-apply WireGuard peers, firewall rules and DNS config after edits
#   down             remove all of the above (keys and DNS files are kept)
#   wg-keys          create this host's WireGuard key; print the line other hosts need
#                    (its endpoint is ctl's tailnet address: ctl must be logged in)
#   peer add LINE    add/update a peer: the line 'wg-keys' printed on that host, or
#   peer add ID PUBKEY TAILNET-IP:PORT [SYNCKEY]   (that host's ctl's 100.x address).
#                    A host with peers must be a Tailscale gateway (CONTROLLER_TAILSCALE=1):
#                    peer add, up and apply refuse otherwise
#   peer remove ID   remove a peer
#   peer list        configured peers and their tunnel status
#                    (add/remove re-apply right away; --no-apply to skip)
#   hosts            regenerate this host's DNS records now
#   dns-watch        keep DNS records updated as containers start/stop (used by the service)
#   test             check isolation, tunnel and DNS with throwaway containers
#   status           show networks, tunnel and rules
#   install-service  systemd units: run 'up' at boot and keep 'dns-watch' running
#
# Per-host settings go in khaos.conf next to this script (see khaos.conf.example).

set -euo pipefail

log()  { printf '\e[1;34m==>\e[0m %s\n' "$*"; }
warn() { printf '\e[1;33m!!\e[0m %s\n' "$*" >&2; }
die()  { printf '\e[1;31mxx\e[0m %s\n' "$*" >&2; exit 1; }

# every command changes or reads root-only state (iptables, /etc/khaos, wg); check before anything else
# usage [CODE] — the header above; exits CODE (1: no or an unknown command)
usage() { awk 'NR>1 && /^#/ {sub(/^# ?/, ""); print; next} NR>1 {exit}' "$0"; exit "${1:-1}"; }
case ${1:-} in
  -h|--help|help) usage 0 ;;
  '') usage ;;
  *) [[ $EUID -eq 0 ]] || die "khaos-setup.sh must run as root" ;;
esac

# ----------------------------------------------------------------- settings --
HOST_ID=""                    # unique per machine, 1-254 — no default: asked for and saved in $CONF

EDGE_NET=khaos-edge   EDGE_BR=br-edge    EDGE_SUBNET=10.20.0.0/24   EDGE_GW=10.20.0.1
KHAOS_NET=khaos       KHAOS_BR=br-khaos  KHAOS_PREFIX=10.20        # -> 10.20.<HOST_ID>.0/24
CTRL_NET=khaos-controller CTRL_BR=br-ctrl    CTRL_PREFIX=10.21         # -> 10.21.<HOST_ID>.0/24

# Allow-lists, format "proto:ip[/cidr]:port". Empty ip = any address in the target
# network; empty port = any port; proto may be tcp, udp, icmp or all.
KHAOS_TO_EDGE=()              # local khaos -> local edge
EDGE_TO_KHAOS=()              # local edge  -> local khaos
KHAOS_TO_HOST=()              # local khaos -> this host itself
CTRL_TO_KHAOS=("tcp::22" "icmp::")   # controller (any host) -> khaos (any host)
CTRL_TO_EDGE=("all::")        # local controller -> local edge
CTRL_TO_HOST=()               # local controller -> this host itself
CONTROLLER_INTERNET=0         # 1 = the controller (ctl) gets direct internet access
CONTROLLER_TAILSCALE=0        # 1 = ctl is this host's Tailscale gateway; required with peers
CONTROLLER_TS_PORT=""         # ctl's Tailscale UDP port, published on the host's LAN address
                              # let in, DNAT'ed, to ctl's tailscaled only

LOG_DROPS=1                   # log dropped packets (rate limited) with prefix "khaos-drop: "

# WireGuard: one entry per OTHER host, "id|public-key|tailnet-ip:port|sync-key", the endpoint
# being that host's ctl on the tailnet. WG_MTU: the tunnel and the khaos
# network; 1220 = Tailscale's 1280 less WireGuard's 60 bytes, so packets aren't fragmented.
WG_IF=khaos-wg   WG_PORT=51820   WG_MTU=1220
WG_IMAGE=""                   # runs `wg` when wireguard-tools isn't installed; empty: khaos's own
                              # (khaos version --images: a release's by digest, else khaos-wg:latest)
WG_PEERS=()

DNS_ENABLE=1
DNS_DOMAIN=khaos.internal
DNS_IMAGE=coredns/coredns:1.12.0
DNS_CONTAINER=khaos-coredns

STATE_DIR=/etc/khaos

[[ -z ${CONF:-} || -f $CONF ]] || die "CONF=$CONF does not exist (a stale CONF in the environment?)"
CONF="${CONF:-$(dirname "$(readlink -f "$0")")/khaos.conf}"
# The config is required, and never created here: without it every setting (HOST_ID,
# allow-lists, STATE_DIR) would silently be a default.
if [[ ! -f $CONF ]]; then
  _hint=""
  [[ -f $PWD/khaos.conf && $(readlink -f "$PWD/khaos.conf") != "$(readlink -f "$CONF")" ]] \
    && _hint=$'\n'"   there is one in the current directory — use it with: sudo env CONF=$PWD/khaos.conf $0 ${1:-}"
  die "no config at $CONF — copy khaos.conf.example there, or point CONF at yours
   (sudo drops CONF from the environment: sudo env CONF=/path/to/khaos.conf $0 ${1:-})$_hint"
fi
CONF=$(readlink -f "$CONF")
# shellcheck source=/dev/null
source "$CONF"

# the WireGuard image: the one khaos runs (the checkout's bin/khaos, else khaos on PATH)
if [[ -z $WG_IMAGE ]]; then
  _k=$(dirname "$(readlink -f "$0")")/bin/khaos; [[ -x $_k ]] || _k=$(command -v khaos || true)
  [[ -z $_k ]] || WG_IMAGE=$("$_k" version --images 2>/dev/null | sed -n 's/^wg=//p')
  WG_IMAGE=${WG_IMAGE:-khaos-wg:latest}
fi

# HOST_ID has no default, so two hosts never end up with the same one by accident.
# Asked for once (when someone is at the terminal) and saved in $CONF; at boot, it's there.
valid_host_id() { [[ $1 =~ ^[1-9][0-9]{0,2}$ ]] && (( $1 <= 254 )); }
ask_host_id() {
  [[ -t 0 ]] || die "HOST_ID is not set — add HOST_ID=<1-254, different on every host> to $CONF"
  local id
  printf '%s\n' "This host needs a HOST_ID: 1-254, different on every host. Its networks become" \
    "$KHAOS_PREFIX.<ID>.0/24 (khaos) and $CTRL_PREFIX.<ID>.0/24 (controller); it can't be changed later" \
    "without recreating them. It's saved in $CONF." >&2
  while :; do
    read -rp "HOST_ID for this host: " id || die "no HOST_ID given"
    valid_host_id "$id" && break
    echo "  must be a number from 1 to 254" >&2
  done
  if [[ -f $CONF ]] && grep -q '^HOST_ID=' "$CONF"; then
    sed -i --follow-symlinks "s/^HOST_ID=.*/HOST_ID=$id/" "$CONF"
  else
    printf '\n# unique per host (set by khaos-setup.sh)\nHOST_ID=%s\n' "$id" >>"$CONF"
  fi
  log "saved HOST_ID=$id in $CONF"
  HOST_ID=$id
}
[[ -n $HOST_ID ]] || ask_host_id
valid_host_id "$HOST_ID" || die "HOST_ID must be 1-254 (got '$HOST_ID' from $CONF)"
[[ $KHAOS_PREFIX != "$CTRL_PREFIX" ]] || die "KHAOS_PREFIX and CTRL_PREFIX must differ"
KHAOS_SUBNET=$KHAOS_PREFIX.$HOST_ID.0/24  KHAOS_GW=$KHAOS_PREFIX.$HOST_ID.1
KHAOS_DNS_IP=$KHAOS_PREFIX.$HOST_ID.2     KHAOS_IP_RANGE=$KHAOS_PREFIX.$HOST_ID.128/25
CTRL_SUBNET=$CTRL_PREFIX.$HOST_ID.0/24    CTRL_GW=$CTRL_PREFIX.$HOST_ID.1
CTRL_DNS_IP=$CTRL_PREFIX.$HOST_ID.2       CTRL_IP_RANGE=$CTRL_PREFIX.$HOST_ID.128/25
CTRL_ALL=$CTRL_PREFIX.0.0/16              # controller subnets of all hosts
CTRL_NAME=ctl CTRL_IP=$CTRL_PREFIX.$HOST_ID.3   # the host's one controller
# Docker auto-assigns .128-.254 on khaos and controller; pin your own IPs in .3-.127
[[ $KHAOS_SUBNET != "$EDGE_SUBNET" ]] || die "khaos subnet collides with edge subnet"
[[ $CONTROLLER_INTERNET =~ ^[01]$ ]] || die "CONTROLLER_INTERNET must be 0 or 1 (got '$CONTROLLER_INTERNET' from $CONF)"
[[ -z $CONTROLLER_TS_PORT || ( $CONTROLLER_TS_PORT =~ ^[1-9][0-9]{0,4}$ && $CONTROLLER_TS_PORT -le 65535 ) ]] \
  || die "CONTROLLER_TS_PORT must be a UDP port (1-65535) or empty (got '$CONTROLLER_TS_PORT' from $CONF)"
[[ $CONTROLLER_TAILSCALE =~ ^[01]$ ]] || die "CONTROLLER_TAILSCALE must be 0 or 1 (got '$CONTROLLER_TAILSCALE' from $CONF)"
WG_KEY=$STATE_DIR/wg.key
SYNC_KEY=$STATE_DIR/sync_key
SYNC_DIR=$STATE_DIR/sync
DNS_DIR=$STATE_DIR/dns
FWD_CHAIN=KHAOS-FWD
IN_CHAIN=KHAOS-IN
NAT_CHAIN=KHAOS-NAT

# Peers: WG_PEERS from khaos.conf, plus those managed with 'peer add/remove' in $PEERS_FILE
PEERS_FILE=$STATE_DIR/peers
CONF_PEERS=("${WG_PEERS[@]}")
load_peers() {
  WG_PEERS=("${CONF_PEERS[@]}")
  local l
  if [[ -f $PEERS_FILE ]]; then
    while IFS= read -r l; do
      [[ -z $l || $l == \#* ]] && continue
      WG_PEERS+=("$l")
    done <"$PEERS_FILE"
  fi
}
load_peers

# ------------------------------------------------------------------ helpers --
need_docker() {
  command -v docker >/dev/null   || die "docker not found"
  command -v iptables >/dev/null || die "iptables not found"
  docker info >/dev/null 2>&1    || die "docker daemon not reachable"
}
# `wg`: the host's own if installed, otherwise from the $WG_IMAGE container (host network
# + NET_ADMIN, so it manages the host's interface). The container gets only the private
# key, read-only, at the standard /etc/wireguard path — AppArmor's "wg" profile (e.g. on
# Ubuntu) lets wg read keys only under /etc/wireguard/.
WG_KEY_CTR=/etc/wireguard/$WG_IF.key
WG_BIN=$(type -P wg || true); [[ -x $WG_BIN ]] || WG_BIN=""
# a registry's image (a release's, by digest) is pulled when it isn't here yet
wg_image() {
  docker image inspect "$WG_IMAGE" >/dev/null 2>&1 && return 0
  [[ ${WG_IMAGE%%/*} == *[.:]* && $WG_IMAGE == */* ]] || return 1
  log "pulling $WG_IMAGE"; docker pull -q "$WG_IMAGE" >/dev/null
}
wg_available() { [[ -n $WG_BIN ]] || wg_image; }
# what to do about a $WG_IMAGE that isn't here: a registry's can't be pulled; another is built
wg_image_fix() {
  if [[ ${WG_IMAGE%%/*} == *[.:]* && $WG_IMAGE == */* ]]; then
    echo "pull $WG_IMAGE (is this host online?)"
  else
    echo "build $WG_IMAGE: make images in a checkout"
  fi
}
need_wg() {
  wg_available || die "wg not found — install wireguard-tools, or $(wg_image_fix)"
}
wg() {
  if [[ -n $WG_BIN ]]; then "$WG_BIN" "$@"; return; fi
  local mnt=()
  [[ -f $WG_KEY ]] && mnt=(-v "$WG_KEY:$WG_KEY_CTR:ro")
  docker run --rm -i --network host --cap-add NET_ADMIN "${mnt[@]}" "$WG_IMAGE" "$@"
}
wg_enabled()  { (( ${#WG_PEERS[@]} > 0 )); }
# Every host with WireGuard peers is a Tailscale gateway too: remote
# clients reach each host's ctl directly, not only through one bastion's tunnel.
GATEWAY_HOWTO="set CONTROLLER_TAILSCALE=1 in $CONF (with CONTROLLER_INTERNET=1, or the edge proxy), then 'khaos controller start'"
require_gateway() {   # require_gateway WHAT — refused when this host has peers but no gateway
  wg_enabled || return 0
  [[ $CONTROLLER_TAILSCALE == 1 ]] \
    || die "$1: this host has WireGuard peers, so its controller must be a Tailscale gateway — $GATEWAY_HOWTO"
}
peer_ids()    { local s; for s in "${WG_PEERS[@]}"; do echo "${s%%|*}"; done; }
# The tunnel runs over the tailnet: a peer's endpoint is its ctl's
# tailnet address (100.64.0.0/10), reached through our own ctl.
ts_endpoint_ok() {   # ts_endpoint_ok IP:PORT
  [[ $1 =~ ^100\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3}):([0-9]{1,5})$ ]] || return 1
  local b=${BASH_REMATCH[1]} c=${BASH_REMATCH[2]} d=${BASH_REMATCH[3]} p=${BASH_REMATCH[4]}
  (( 10#$b >= 64 && 10#$b <= 127 && 10#$c <= 255 && 10#$d <= 255 && 10#$p >= 1 && 10#$p <= 65535 ))
}
ctl_ts_ip() {   # this host's ctl's tailnet address, if it's a logged-in gateway
  local ip
  ip=$(docker exec "$CTRL_NAME" tailscale ip -4 2>/dev/null | head -n1) || return 1
  ts_endpoint_ok "$ip:1" && echo "$ip"
}
peer_ts_ips() { local s ep; for s in "${WG_PEERS[@]}"; do IFS='|' read -r _ _ ep _ <<<"$s"; echo "${ep%:*}"; done; }
ctl_routes() {   # our routes to the peers' gateways: every route via ctl on the controller bridge
  ip link show "$CTRL_BR" >/dev/null 2>&1 || return 0
  ip -4 route show dev "$CTRL_BR" via "$CTRL_IP" | awk '{print $1}'
}

add_allow() {   # add_allow CHAIN "proto:ip:port" <match args...>
  local chain=$1 spec=$2; shift 2
  local proto ip port
  IFS=: read -r proto ip port <<<"$spec"
  [[ -n $proto ]] || die "bad rule spec '$spec' (want proto:ip:port)"
  [[ -z ${port:-} || $proto == tcp || $proto == udp ]] || die "rule '$spec': a port needs tcp or udp"
  local args=("$@" -p "$proto")
  [[ -n ${ip:-} ]]   && args+=(-d "$ip")
  [[ -n ${port:-} ]] && args+=(--dport "$port")
  iptables -A "$chain" "${args[@]}" -m conntrack --ctstate NEW -j ACCEPT
}

# --------------------------------------------------------------- networks --
create_net() {   # name bridge subnet gateway ip-range masquerade(true|false) mtu gateway-mode
  local name=$1 br=$2 subnet=$3 gw=$4 range=$5 masq=$6 mtu=$7 gwmode=${8:-}
  if docker network inspect "$name" >/dev/null 2>&1; then
    local cur cur_masq cur_mtu
    cur=$(docker network inspect -f '{{range .IPAM.Config}}{{.Subnet}}{{end}}' "$name")
    [[ $cur == "$subnet" ]] \
      || die "existing network $name has subnet $cur, expected $subnet — detach its containers, run '$0 down', then '$0 up'"
    cur_masq=$(docker network inspect -f '{{index .Options "com.docker.network.bridge.enable_ip_masquerade"}}' "$name")
    [[ ${cur_masq:-true} == "$masq" ]] \
      || warn "$name: masquerade is ${cur_masq:-true} but config wants $masq — recreate the network"
    if [[ -n $mtu ]]; then
      cur_mtu=$(docker network inspect -f '{{index .Options "com.docker.network.driver.mtu"}}' "$name")
      [[ $cur_mtu == "$mtu" ]] \
        || warn "$name: MTU is '${cur_mtu:-default}', not $mtu — recreate it, or large transfers over the tunnel may stall"
    fi
    log "network $name exists"
    return
  fi
  # our bridge name taken by another network: Docker would fail with a less clear error
  local other
  other=$(docker network ls -q | xargs -r docker network inspect \
            -f '{{.Name}} {{index .Options "com.docker.network.bridge.name"}}' | awk -v b="$br" '$2 == b {print $1}')
  [[ -z $other ]] \
    || die "bridge $br is already used by network '$other' — detach its containers, 'docker network rm $other', then '$0 up' again"
  log "creating $name ($subnet)"
  local args=(--driver bridge --subnet "$subnet" --gateway "$gw"
              -o com.docker.network.bridge.name="$br"
              -o com.docker.network.bridge.enable_ip_masquerade="$masq")
  [[ -n $range ]] && args+=(--ip-range "$range")
  [[ -n $mtu ]]   && args+=(-o com.docker.network.driver.mtu="$mtu")
  [[ -n $gwmode ]] && args+=(-o com.docker.network.bridge.gateway_mode_ipv4="$gwmode")
  docker network create "${args[@]}" "$name" >/dev/null
}

create_networks() {
  # No masquerading on khaos and controller: the controller's internet access (if any)
  # is its own MASQUERADE rule in $NAT_CHAIN, for ctl's address only.
  # Docker >= 28 drops packets routed into a "nat" network from anywhere but its own
  # bridge (raw PREROUTING), which would block controller -> khaos, khaos/controller ->
  # the edge proxy, and the tunnel. "nat-unprotected" leaves filtering to KHAOS-FWD,
  # which runs first in DOCKER-USER (and drops what Docker would have: see edge guard).
  create_net "$EDGE_NET"  "$EDGE_BR"  "$EDGE_SUBNET"  "$EDGE_GW"  ""                true  ""        nat-unprotected
  create_net "$KHAOS_NET" "$KHAOS_BR" "$KHAOS_SUBNET" "$KHAOS_GW" "$KHAOS_IP_RANGE" false "$WG_MTU" nat-unprotected
  # the controller network keeps Docker's MTU: ctl's own Tailscale packets (1280 + their
  # header) go out there, and the host's tunnel packets (WG_MTU + 60) go to ctl there;
  # TCP over the tunnel is clamped to its MTU (apply_rules)
  create_net "$CTRL_NET"  "$CTRL_BR"  "$CTRL_SUBNET"  "$CTRL_GW"  "$CTRL_IP_RANGE"  false ""        nat-unprotected
}

remove_networks() {
  for n in "$CTRL_NET" "$KHAOS_NET" "$EDGE_NET"; do
    if docker network inspect "$n" >/dev/null 2>&1; then
      log "removing network $n"
      docker network rm "$n" >/dev/null || warn "could not remove $n (containers still attached?)"
    fi
  done
}

# ---------------------------------------------------------------- wireguard --
# WireGuard keys are X25519: openssl makes them without wireguard-tools. A key is the
# raw 32 bytes in base64 — the tail of the DER encoding (after a fixed 16-byte header).
X25519_DER_HEADER='\x30\x2e\x02\x01\x00\x30\x05\x06\x03\x2b\x65\x6e\x04\x22\x04\x20'
wg_genkey() {
  if command -v openssl >/dev/null; then
    openssl genpkey -algorithm X25519 -outform DER | tail -c 32 | base64
  else
    need_wg; wg genkey
  fi
}
wg_pubkey() {   # wg_pubkey KEYFILE
  if command -v openssl >/dev/null; then
    { printf '%b' "$X25519_DER_HEADER"; base64 -d <"$1"; } \
      | openssl pkey -inform DER -pubout -outform DER | tail -c 32 | base64
  else
    need_wg; wg pubkey <"$1"
  fi
}

wg_keys() {
  mkdir -p "$STATE_DIR"; chmod 755 "$STATE_DIR"
  if [[ ! -f $WG_KEY ]]; then
    (umask 077; wg_genkey >"$WG_KEY")
    log "generated $WG_KEY"
  fi
  ensure_sync_key
  [[ $CONTROLLER_TAILSCALE == 1 ]] \
    || die "wg-keys: the other hosts reach this one through its ctl on the tailnet, and it isn't a Tailscale gateway — $GATEWAY_HOWTO"
  local line
  line=$(self_line) \
    || die "wg-keys: $CTRL_NAME has no tailnet address yet — log it in (the URL in 'docker logs $CTRL_NAME', or an auth key) and approve its route, then run wg-keys again"
  log "on every other host run:"
  echo "  sudo $(readlink -f "$0") peer add '$line'"
}

self_line() {   # id|wireguard key|endpoint (ctl's tailnet address)|sync key
  local ip; ip=$(ctl_ts_ip) || return 1
  echo "$HOST_ID|$(wg_pubkey "$WG_KEY")|$ip:$WG_PORT|$(sync_pub_blob)"
}

# --- sync key: lets this host's node manager read the other hosts' proxy domain
#     lists (and nothing else). Its public half travels in the peer line.
SYNC_KEY_RE='^AAAAC3NzaC1lZDI1NTE5[A-Za-z0-9+/]+=*$'
ensure_sync_key() {
  [[ -f $SYNC_KEY ]] && return 0
  if ! command -v ssh-keygen >/dev/null; then
    warn "ssh-keygen not found (install openssh-client) — no sync key, so this host's proxy domains won't sync"
    return 0
  fi
  mkdir -p "$STATE_DIR"; chmod 755 "$STATE_DIR"
  ssh-keygen -q -t ed25519 -N '' -C "khaos-sync-h$HOST_ID" -f "$SYNC_KEY"
  chmod 600 "$SYNC_KEY"; chmod 644 "$SYNC_KEY.pub"
  log "generated proxy-domain sync key $SYNC_KEY"
}
sync_pub_blob() { if [[ -f $SYNC_KEY.pub ]]; then awk '{print $2}' "$SYNC_KEY.pub"; fi; }

write_sync_keys() {   # peers' sync keys -> file the node manager's sshd accepts (restricted)
  mkdir -p "$SYNC_DIR"; chmod 755 "$STATE_DIR" "$SYNC_DIR"
  local tmp spec id pub ep sk
  tmp=$(mktemp "$SYNC_DIR/.keys.XXXXXX")
  for spec in "${WG_PEERS[@]}"; do
    IFS='|' read -r id pub ep sk <<<"$spec"
    [[ -n $sk ]] && printf 'restrict ssh-ed25519 %s khaos-sync-h%s\n' "$sk" "$id"
  done >"$tmp"
  chmod 644 "$tmp"; mv -f "$tmp" "$SYNC_DIR/authorized_keys"
}

validate_peers() {   # unique ids and keys, sane values
  local spec id pub ep sk seen_id=" " seen_key=" " seen_ep=" "
  for spec in "${WG_PEERS[@]}"; do
    IFS='|' read -r id pub ep sk <<<"$spec"
    [[ $id =~ ^[0-9]+$ ]] && (( id >= 1 && id <= 254 )) && [[ $id != "$HOST_ID" ]] \
      || die "bad peer '$spec': id must be 1-254 and not this host's ($HOST_ID)"
    [[ $pub =~ ^[A-Za-z0-9+/]{43}=$ ]] || die "bad peer '$spec': not a WireGuard public key"
    ts_endpoint_ok "$ep" \
      || die "bad peer '$spec': the endpoint must be that host's ctl on the tailnet, 100.64-127.x.x:PORT"
    [[ -z $sk || $sk =~ $SYNC_KEY_RE ]] || die "bad peer '$spec': 4th field isn't an ed25519 sync key"
    [[ $seen_id  != *" $id "* ]]  || die "peer id $id is listed twice (khaos.conf and/or $PEERS_FILE)"
    [[ $seen_key != *" $pub "* ]] || die "peer key for id $id is listed twice"
    [[ $seen_ep != *" ${ep%:*} "* ]] || die "peer $id: another peer has the tailnet address ${ep%:*}"
    seen_id+="$id "; seen_key+="$pub "; seen_ep+="${ep%:*} "
  done
}

wg_up() {
  need_wg
  [[ -f $WG_KEY ]] || die "no WireGuard key — run '$0 wg-keys' first"
  validate_peers
  ip link show "$WG_IF" >/dev/null 2>&1 || ip link add "$WG_IF" type wireguard
  # the host's wg may not be allowed to read the key (Ubuntu's AppArmor profile for wg
  # allows only /etc/wireguard): then $WG_IMAGE, which sees it there, from here on
  if [[ -n $WG_BIN ]] && ! "$WG_BIN" set "$WG_IF" private-key "$WG_KEY" listen-port "$WG_PORT" 2>/dev/null; then
    wg_image \
      || die "$WG_BIN can't read $WG_KEY (AppArmor's wg profile?) — $(wg_image_fix)"
    warn "$WG_BIN can't read $WG_KEY (AppArmor's wg profile?) — using $WG_IMAGE"
    WG_BIN=""
  fi
  [[ -n $WG_BIN ]] || wg set "$WG_IF" private-key "$WG_KEY_CTR" listen-port "$WG_PORT"

  local spec id pub ep sk wanted=" "
  for spec in "${WG_PEERS[@]}"; do
    IFS='|' read -r id pub ep sk <<<"$spec"
    wg set "$WG_IF" peer "$pub" allowed-ips "$KHAOS_PREFIX.$id.0/24,$CTRL_PREFIX.$id.0/24" \
      persistent-keepalive 25 endpoint "$ep"
    wanted+="$pub "
  done
  local p
  for p in $(wg show "$WG_IF" peers); do
    [[ $wanted == *" $p "* ]] || { warn "removing stale peer $p"; wg set "$WG_IF" peer "$p" remove; }
  done

  ip link set "$WG_IF" mtu "$WG_MTU" up
  ip route flush dev "$WG_IF" 2>/dev/null || true
  for id in $(peer_ids); do
    ip route replace "$KHAOS_PREFIX.$id.0/24" dev "$WG_IF"
    ip route replace "$CTRL_PREFIX.$id.0/24"  dev "$WG_IF"
  done
  # the tunnel's own packets: to the peers' gateways through ours (it doesn't need to be
  # up yet: WireGuard keeps retrying)
  local t r wanted_ts=" "
  for t in $(peer_ts_ips); do
    ip route replace "$t/32" via "$CTRL_IP" dev "$CTRL_BR"
    wanted_ts+="$t "
  done
  for r in $(ctl_routes); do
    [[ $wanted_ts == *" ${r%/32} "* ]] || ip route del "$r" via "$CTRL_IP" dev "$CTRL_BR"
  done
  if ip link show tailscale0 >/dev/null 2>&1; then
    warn "this host runs Tailscale itself: its routes may take the tunnel's packets past $CTRL_NAME, and the other hosts accept them only from their peers' gateways"
  fi
  log "WireGuard $WG_IF up with ${#WG_PEERS[@]} peer(s), over the tailnet through $CTRL_NAME (udp/$WG_PORT)"
}

wg_down() {
  if ip link show "$WG_IF" >/dev/null 2>&1; then
    log "removing $WG_IF"; ip link del "$WG_IF"
  fi
  local r
  for r in $(ctl_routes); do ip route del "$r" via "$CTRL_IP" dev "$CTRL_BR"; done
}

# ------------------------------------------------------------------ firewall --
apply_rules() {
  local br
  for br in "$KHAOS_BR" "$CTRL_BR"; do
    ip link show "$br" >/dev/null 2>&1 || die "$br not found — run '$0 up' first"
  done
  iptables -nL DOCKER-USER >/dev/null 2>&1 || die "DOCKER-USER chain missing (is Docker using iptables?)"

  log "applying forward rules ($FWD_CHAIN via DOCKER-USER)"
  iptables -N "$FWD_CHAIN" 2>/dev/null || iptables -F "$FWD_CHAIN"
  local F=$FWD_CHAIN r id rk rc t

  # TCP across the tunnel: no bigger than it carries (the controller network's MTU is
  # larger). Doesn't decide anything, so it comes first.
  if wg_enabled; then
    iptables -A "$F" -o "$WG_IF" -p tcp --tcp-flags SYN,RST SYN -j TCPMSS --clamp-mss-to-pmtu
    # No Tailscale inside the tunnel that runs over Tailscale: each ctl
    # offers its controller address as a "direct" path, which the tunnel would carry —
    # Tailscale in WireGuard in Tailscale, without end. ctl needs no UDP to another ctl,
    # so none crosses, in either direction; before the conntrack accepts below, so a
    # path already in use stops too.
    for id in $(peer_ids); do
      iptables -A "$F" -i "$CTRL_BR" -o "$WG_IF" -s "$CTRL_IP" -d "$CTRL_PREFIX.$id.3" -p udp -j DROP
      iptables -A "$F" -i "$WG_IF" -o "$CTRL_BR" -s "$CTRL_PREFIX.$id.3" -d "$CTRL_IP" -p udp -j DROP
    done
  fi

  # return traffic for allowed connections
  for br in "$KHAOS_BR" "$CTRL_BR"; do
    iptables -A "$F" -i "$br" -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
    iptables -A "$F" -o "$br" -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
  done
  # same network on this host: leave to Docker (allowed by default)
  iptables -A "$F" -i "$KHAOS_BR" -o "$KHAOS_BR" -j RETURN
  iptables -A "$F" -i "$CTRL_BR"  -o "$CTRL_BR"  -j RETURN

  # khaos <-> edge (local)
  for r in "${KHAOS_TO_EDGE[@]}"; do add_allow "$F" "$r" -i "$KHAOS_BR" -o "$EDGE_BR"; done
  for r in "${EDGE_TO_KHAOS[@]}"; do add_allow "$F" "$r" -i "$EDGE_BR"  -o "$KHAOS_BR"; done

  # controller -> edge / khaos (local): from ctl's address only — not the node manager,
  # nor anything else that ends up on the controller network
  for r in "${CTRL_TO_EDGE[@]}";  do add_allow "$F" "$r" -i "$CTRL_BR" -s "$CTRL_IP" -o "$EDGE_BR"; done
  for r in "${CTRL_TO_KHAOS[@]}"; do add_allow "$F" "$r" -i "$CTRL_BR" -s "$CTRL_IP" -o "$KHAOS_BR"; done

  # ctl's published SSH (CONTROLLER_PUBLISH): only DNAT'ed traffic from outside, never
  # from other bridges. Without a published port no such DNAT exists, so nothing matches.
  add_allow "$F" "tcp:$CTRL_IP:22" ! -i "br-+" -o "$CTRL_BR" -m conntrack --ctstate DNAT
  # ctl's Tailscale port, published on the host's LAN address (CONTROLLER_TS_PORT):
  # the same, for tailscaled's UDP port only — the tunnel's port stays closed
  if [[ -n $CONTROLLER_TS_PORT ]]; then
    add_allow "$F" "udp:$CTRL_IP:$CONTROLLER_TS_PORT" ! -i "br-+" -o "$CTRL_BR" -m conntrack --ctstate DNAT
  fi

  # across the tunnel
  if wg_enabled; then
    for id in $(peer_ids); do
      rk=$KHAOS_PREFIX.$id.0/24; rc=$CTRL_PREFIX.$id.0/24
      # outgoing (the receiving host enforces controller -> khaos ports): to khaos only
      # from ctl; controller network -> controller network (node managers, -H, the
      # proxy-domain sync) from all of it
      iptables -A "$F" -i "$KHAOS_BR" -o "$WG_IF" -d "$rk" -j ACCEPT
      iptables -A "$F" -i "$CTRL_BR"  -o "$WG_IF" -s "$CTRL_IP" -d "$rk" -j ACCEPT
      iptables -A "$F" -i "$CTRL_BR"  -o "$WG_IF" -d "$rc" -j ACCEPT
      # incoming khaos -> khaos and controller -> controller
      iptables -A "$F" -i "$WG_IF" -o "$KHAOS_BR" -s "$rk" -j ACCEPT
      iptables -A "$F" -i "$WG_IF" -o "$CTRL_BR"  -s "$rc" -j ACCEPT
      # incoming: that host's controller (its ctl, always at .3) -> local khaos, same allow-list
      for r in "${CTRL_TO_KHAOS[@]}"; do add_allow "$F" "$r" -i "$WG_IF" -o "$KHAOS_BR" -s "$CTRL_PREFIX.$id.3"; done
    done
    # DNS between CoreDNS servers
    add_allow "$F" "udp:$KHAOS_DNS_IP:53" -i "$WG_IF" -o "$KHAOS_BR" -s "$CTRL_ALL"
    add_allow "$F" "tcp:$KHAOS_DNS_IP:53" -i "$WG_IF" -o "$KHAOS_BR" -s "$CTRL_ALL"
  fi

  if [[ $LOG_DROPS == 1 ]]; then
    for br in "$KHAOS_BR" "$CTRL_BR"; do
      iptables -A "$F" -i "$br" -m limit --limit 6/min -j LOG --log-prefix "khaos-drop: "
      iptables -A "$F" -o "$br" -m limit --limit 6/min -j LOG --log-prefix "khaos-drop: "
    done
  fi

  # everything else in/out of khaos, and anything new into controller, is dropped
  iptables -A "$F" -i "$KHAOS_BR" -j DROP
  iptables -A "$F" -o "$KHAOS_BR" -j DROP
  iptables -A "$F" -o "$CTRL_BR"  -j DROP
  # the tunnel only carries the traffic accepted above
  if wg_enabled; then
    iptables -A "$F" -i "$WG_IF" -j DROP
    iptables -A "$F" -o "$WG_IF" -j DROP
  fi
  # controller -> anything else: internet only for ctl, if enabled
  iptables -A "$F" -i "$CTRL_BR" -o "$EDGE_BR" -j DROP
  # edge guard: edge is nat-unprotected (see create_networks), so do what Docker's
  # protection did — nothing outside the edge bridge (LAN, other Docker networks)
  # opens connections straight to edge containers; only replies and published ports
  # (DNAT) get in. khaos/controller -> edge were decided above.
  iptables -A "$F" ! -i "$EDGE_BR" -o "$EDGE_BR" -m conntrack --ctstate ESTABLISHED,RELATED,DNAT -j RETURN
  iptables -A "$F" ! -i "$EDGE_BR" -o "$EDGE_BR" -j DROP
  if [[ $CONTROLLER_INTERNET == 1 ]]; then
    # never to other Docker networks, only out of the host
    iptables -A "$F" -i "$CTRL_BR" -o "br-+" -j DROP
    iptables -A "$F" -i "$CTRL_BR" -o docker0 -j DROP
    iptables -A "$F" -i "$CTRL_BR" -s "$CTRL_IP" -j ACCEPT
  fi
  iptables -A "$F" -i "$CTRL_BR" -j DROP

  iptables -C DOCKER-USER -j "$F" 2>/dev/null || iptables -I DOCKER-USER 1 -j "$F"

  log "applying host-input rules ($IN_CHAIN via INPUT)"
  iptables -N "$IN_CHAIN" 2>/dev/null || iptables -F "$IN_CHAIN"
  for br in "$KHAOS_BR" "$CTRL_BR"; do
    iptables -A "$IN_CHAIN" -i "$br" -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
  done
  for r in "${KHAOS_TO_HOST[@]}"; do add_allow "$IN_CHAIN" "$r" -i "$KHAOS_BR"; done
  for r in "${CTRL_TO_HOST[@]}";  do add_allow "$IN_CHAIN" "$r" -i "$CTRL_BR" -s "$CTRL_IP"; done
  if wg_enabled; then
    # the tunnel's port: only from the peers' gateways, relayed by ctl;
    # from anywhere else (the LAN, the internet) it's closed
    for t in $(peer_ts_ips); do
      iptables -A "$IN_CHAIN" -i "$CTRL_BR" -s "$t" -d "$CTRL_GW" -p udp --dport "$WG_PORT" -j ACCEPT
    done
    iptables -A "$IN_CHAIN" -p udp --dport "$WG_PORT" -j DROP
  fi
  iptables -A "$IN_CHAIN" -i "$KHAOS_BR" -j DROP
  iptables -A "$IN_CHAIN" -i "$CTRL_BR"  -j DROP
  if wg_enabled; then   # remote hosts can't reach this host's own services through the tunnel
    iptables -A "$IN_CHAIN" -i "$WG_IF" -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
    iptables -A "$IN_CHAIN" -i "$WG_IF" -j DROP
  fi
  iptables -C INPUT -j "$IN_CHAIN" 2>/dev/null || iptables -I INPUT 1 -j "$IN_CHAIN"

  log "applying no-NAT rules ($NAT_CHAIN via nat POSTROUTING)"
  # keep real source IPs between our networks and over the tunnel
  # (ACCEPT in the nat table = "don't NAT this connection")
  iptables -t nat -N "$NAT_CHAIN" 2>/dev/null || iptables -t nat -F "$NAT_CHAIN"
  iptables -t nat -A "$NAT_CHAIN" -s "$EDGE_SUBNET" -d "$KHAOS_SUBNET" -j ACCEPT
  iptables -t nat -A "$NAT_CHAIN" -s "$CTRL_SUBNET" -d "$EDGE_SUBNET"  -j ACCEPT
  iptables -t nat -A "$NAT_CHAIN" -s "$CTRL_SUBNET" -d "$KHAOS_SUBNET" -j ACCEPT
  iptables -t nat -A "$NAT_CHAIN" -s "$CTRL_SUBNET" -o "$WG_IF" -j ACCEPT
  # The host's own connections to other hosts' controller networks (khaos -H
  # <id> on a host): the tunnel only carries khaos/controller addresses, so they leave
  # from this host's controller gateway, and the other host treats them like any
  # controller of ours. Done with SNAT, not a route 'src': the kernel deletes routes
  # whose src address goes away (e.g. when the controller network is re-created).
  # Only to controller networks — the host gets no way into other hosts' khaos.
  iptables -t nat -A "$NAT_CHAIN" -o "$WG_IF" -d "$CTRL_ALL" ! -s "$CTRL_SUBNET" \
    -m addrtype --src-type LOCAL -j SNAT --to-source "$CTRL_GW"
  # controller network has no NAT of its own; masquerade ctl if it may go out
  if [[ $CONTROLLER_INTERNET == 1 ]]; then
    iptables -t nat -A "$NAT_CHAIN" -s "$CTRL_IP" ! -o "$CTRL_BR" -j MASQUERADE
  fi
  iptables -t nat -C POSTROUTING -j "$NAT_CHAIN" 2>/dev/null || iptables -t nat -I POSTROUTING 1 -j "$NAT_CHAIN"

  # what 'khaos controller start' checks, to re-apply when CONTROLLER_INTERNET changed
  mkdir -p "$STATE_DIR"
  echo "CONTROLLER_INTERNET=$CONTROLLER_INTERNET CONTROLLER_TS_PORT=$CONTROLLER_TS_PORT" >"$STATE_DIR/controller.rules"
  log "rules applied"
}

remove_rules() {
  log "removing firewall rules"
  while iptables -D DOCKER-USER -j "$FWD_CHAIN" 2>/dev/null; do :; done
  while iptables -D INPUT -j "$IN_CHAIN" 2>/dev/null; do :; done
  while iptables -t nat -D POSTROUTING -j "$NAT_CHAIN" 2>/dev/null; do :; done
  for c in "$FWD_CHAIN" "$IN_CHAIN"; do
    iptables -F "$c" 2>/dev/null || true
    iptables -X "$c" 2>/dev/null || true
  done
  iptables -t nat -F "$NAT_CHAIN" 2>/dev/null || true
  iptables -t nat -X "$NAT_CHAIN" 2>/dev/null || true
  rm -f "$STATE_DIR/controller.rules"
}

# ---------------------------------------------------------------------- dns --
write_corefile() {   # returns 0 if the Corefile changed
  local tmp id zone="h$HOST_ID.$DNS_DOMAIN"
  tmp=$(mktemp "$DNS_DIR/.Corefile.XXXXXX")
  {
    echo "# generated by khaos-setup.sh — edit the script config, not this file"
    printf '%s {\n    hosts /etc/coredns/local.hosts {\n        reload 5s\n    }\n    errors\n}\n' "$zone"
    for id in $(peer_ids); do
      printf 'h%s.%s {\n    forward . %s\n    cache 30\n    errors\n}\n' "$id" "$DNS_DOMAIN" "$KHAOS_PREFIX.$id.2"
    done
    printf '%s {\n    hosts /etc/coredns/static.hosts {\n        reload 5s\n    }\n    errors\n}\n' "$DNS_DOMAIN"
    # Every other name: SERVFAIL (not REFUSED), so a container with more DNS servers
    # configured after this one (only the Tailscale gateway) moves on to them.
    # Everything else has only CoreDNS, so outside names still never resolve there.
    printf '. {\n    template ANY ANY {\n        rcode SERVFAIL\n    }\n}\n'
  } >"$tmp"
  chmod 644 "$tmp"
  if cmp -s "$tmp" "$DNS_DIR/Corefile"; then rm -f "$tmp"; return 1; fi
  mv -f "$tmp" "$DNS_DIR/Corefile"
}

hosts_for() {   # hosts_for NETWORK ZONE [SKIP] -> "ip name.zone" for running containers (but SKIP)
  local net=$1 zone=$2 skip=${3:-} cid name label ip n
  for cid in $(docker ps -q --filter "network=$net"); do
    IFS='|' read -r name label ip < <(docker inspect -f \
      "{{.Name}}|{{index .Config.Labels \"khaos.dns\"}}|{{with index .NetworkSettings.Networks \"$net\"}}{{.IPAddress}}{{end}}" \
      "$cid" 2>/dev/null) || continue
    name=${name#/}
    [[ -n $ip && $name != "$DNS_CONTAINER" && $name != "$skip" ]] || continue
    # extra names from the label khaos.dns="app,api"
    for n in $name ${label//,/ }; do echo "$ip $n.$zone"; done
  done
}

gen_hosts() {
  mkdir -p "$DNS_DIR"
  local zone="h$HOST_ID.$DNS_DOMAIN" tmp
  tmp=$(mktemp "$DNS_DIR/.local.hosts.XXXXXX")
  {
    echo "# generated by khaos-setup.sh — overwritten automatically"
    echo "$KHAOS_DNS_IP dns.$zone"
    echo "$CTRL_DNS_IP dns.ctl.$zone"
    # the host's one controller: a fixed name for its fixed address, running or not
    echo "$CTRL_IP $CTRL_NAME.$zone"
    hosts_for "$KHAOS_NET" "$zone"
    hosts_for "$CTRL_NET"  "ctl.$zone" "$CTRL_NAME"
  } >"$tmp"
  chmod 644 "$tmp"
  mv -f "$tmp" "$DNS_DIR/local.hosts"
}

dns_up() {
  mkdir -p "$DNS_DIR"; chmod 755 "$STATE_DIR" "$DNS_DIR"
  [[ -f $DNS_DIR/static.hosts ]] || cat >"$DNS_DIR/static.hosts" <<EOF
# Your own names in the shared zone. Keep this file the same on every host if you
# want the same answers everywhere, e.g.:
# $KHAOS_PREFIX.2.20  db.$DNS_DOMAIN
EOF
  chmod 644 "$DNS_DIR/static.hosts"
  local changed=0
  if write_corefile; then changed=1; fi
  gen_hosts

  if docker container inspect "$DNS_CONTAINER" >/dev/null 2>&1; then
    if [[ $changed == 1 ]]; then
      log "Corefile changed — restarting CoreDNS"; docker restart "$DNS_CONTAINER" >/dev/null
    else
      docker start "$DNS_CONTAINER" >/dev/null
    fi
  else
    log "starting CoreDNS at $KHAOS_DNS_IP / $CTRL_DNS_IP"
    docker run -d --name "$DNS_CONTAINER" --restart unless-stopped \
      --network "$KHAOS_NET" --ip "$KHAOS_DNS_IP" --read-only \
      -v "$DNS_DIR:/etc/coredns:ro" \
      "$DNS_IMAGE" -conf /etc/coredns/Corefile >/dev/null
  fi
  if [[ -z $(docker inspect -f "{{with index .NetworkSettings.Networks \"$CTRL_NET\"}}y{{end}}" "$DNS_CONTAINER") ]]; then
    docker network connect --ip "$CTRL_DNS_IP" "$CTRL_NET" "$DNS_CONTAINER"
  fi
  log "DNS: <name>.h$HOST_ID.$DNS_DOMAIN (khaos), $CTRL_NAME.h$HOST_ID.$DNS_DOMAIN (the controller), <name>.ctl.h$HOST_ID.$DNS_DOMAIN (rest of the controller network)"
}

dns_down() {
  if docker container inspect "$DNS_CONTAINER" >/dev/null 2>&1; then
    log "removing $DNS_CONTAINER"; docker rm -f "$DNS_CONTAINER" >/dev/null
  fi
}

dns_watch() {
  gen_hosts
  log "watching $KHAOS_NET and $CTRL_NET for containers starting/stopping"
  docker events --filter type=network \
    --filter "network=$KHAOS_NET" --filter "network=$CTRL_NET" \
    --filter event=connect --filter event=disconnect --format '{{.Action}}' |
  while read -r _; do sleep 1; gen_hosts; done
}

# ---------------------------------------------------------------------- test --
any_allows() {   # any_allows PROTO PORT RULE... -> does a rule allow PROTO:PORT to any address?
  local want_p=$1 want_port=$2 r p ip port; shift 2
  for r in "$@"; do
    IFS=: read -r p ip port <<<"$r"
    [[ -z $ip ]] || continue
    [[ $p == all || $p == "$want_p" ]] || continue
    if [[ -z $port || $port == "$want_port" ]]; then return 0; fi
  done
  return 1
}
expect() { if "$@"; then echo 0; else echo 1; fi; }
khaos_edge_allows() {   # khaos_edge_allows IP PORT -> does KHAOS_TO_EDGE allow tcp to it?
  local r p ip port
  for r in "${KHAOS_TO_EDGE[@]}"; do
    IFS=: read -r p ip port <<<"$r"
    [[ $p == tcp || $p == all ]] || continue
    [[ -z $ip || $ip == "$1" ]] || continue
    [[ -z $port || $port == "$2" ]] && return 0
  done
  return 1
}

run_test() {
  local img=alpine:3 pass=0 fail=0
  check() {   # desc expected(0=should succeed, 1=should fail) cmd...
    local desc=$1 want=$2 got; shift 2
    if "$@" >/dev/null 2>&1; then got=0; else got=1; fi
    local tag="should work"; [[ $want == 1 ]] && tag="should be blocked"
    if [[ $got == "$want" ]]; then printf '  \e[32mPASS\e[0m %s (%s)\n' "$desc" "$tag"; ((pass++)) || true
    else printf '  \e[31mFAIL\e[0m %s (%s)\n' "$desc" "$tag"; ((fail++)) || true; fi
  }
  log "starting test containers"
  docker pull -q "$img" >/dev/null
  docker run -d --rm --name khaos-t-edge --network "$EDGE_NET"  "$img" sleep 300 >/dev/null
  docker run -d --rm --name khaos-t-k1   --network "$KHAOS_NET" "$img" sleep 300 >/dev/null
  docker run -d --rm --name khaos-t-k2   --network "$KHAOS_NET" "$img" sleep 300 >/dev/null
  docker run -d --rm --name khaos-t-c1   --network "$CTRL_NET"  "$img" sleep 300 >/dev/null
  # from the controller's address: in ctl's network namespace when it runs, else a
  # stand-in at its IP (none while ctl exists but is stopped)
  local c0=1
  if [[ $(docker inspect -f '{{.State.Running}}' "$CTRL_NAME" 2>/dev/null) == true ]]; then
    docker run -d --rm --name khaos-t-c0 --network "container:$CTRL_NAME" "$img" sleep 300 >/dev/null
  elif ! docker container inspect "$CTRL_NAME" >/dev/null 2>&1; then
    docker run -d --rm --name khaos-t-c0 --network "$CTRL_NET" --ip "$CTRL_IP" "$img" sleep 300 >/dev/null
  else
    c0=0
  fi
  trap 'docker rm -f khaos-t-edge khaos-t-k1 khaos-t-k2 khaos-t-c1 khaos-t-c0 >/dev/null 2>&1 || true' RETURN

  ipof() { docker inspect -f "{{(index .NetworkSettings.Networks \"$2\").IPAddress}}" "$1"; }
  local k2 edge c1
  k2=$(ipof khaos-t-k2 "$KHAOS_NET"); edge=$(ipof khaos-t-edge "$EDGE_NET"); c1=$(ipof khaos-t-c1 "$CTRL_NET")
  # listeners on k2 for the controller port tests (one connection each)
  docker exec -d khaos-t-k2 nc -l -p 22
  docker exec -d khaos-t-k2 nc -l -p 8080
  docker exec -d khaos-t-edge nc -l -p 8080
  sleep 1
  local K=(docker exec khaos-t-k1) C=(docker exec khaos-t-c1) E=(docker exec khaos-t-edge) C0=(docker exec khaos-t-c0)

  echo " edge / khaos"
  check "edge -> internet"            0 "${E[@]}" nc -z -w3 1.1.1.1 443
  check "khaos -> internet"           1 "${K[@]}" nc -z -w3 1.1.1.1 443
  check "khaos -> khaos ping"         0 "${K[@]}" ping -c1 -W2 "$k2"
  check "khaos -> edge (not listed)"  1 "${K[@]}" ping -c1 -W2 "$edge"
  check "edge -> khaos (not listed)"  1 "${E[@]}" ping -c1 -W2 "$k2"
  # stands in for the LAN: edge is nat-unprotected, KHAOS-FWD's edge guard must stop this
  check "other network -> edge :8080" 1 docker run --rm --network bridge "$img" nc -z -w3 "$edge" 8080
  check "khaos -> host"               1 "${K[@]}" nc -z -w3 "$KHAOS_GW" 22

  echo " the controller (exactly one: $CTRL_NAME at $CTRL_IP)"
  local ctls strays="" n st cip
  ctls=$(docker ps -a --filter label=khaos.node=controller --format '{{.Names}}' | sort | tr '\n' ' '); ctls=${ctls% }
  for n in $(docker ps -a --filter "network=$CTRL_NET" --format '{{.Names}}'); do
    case $n in "$CTRL_NAME"|nodemgr|"$DNS_CONTAINER"|khaos-t-*) ;; *) strays+="$n " ;; esac
  done
  if [[ -z $ctls ]] && ! docker container inspect nodemgr >/dev/null 2>&1; then
    echo "  (no node manager and no controller yet — 'khaos manager start', then 'controller start')"
  else
    st=$(docker inspect -f '{{.State.Status}}' "$CTRL_NAME" 2>/dev/null || true)
    cip=$(docker inspect -f "{{with index .NetworkSettings.Networks \"$CTRL_NET\"}}{{with .IPAMConfig}}{{.IPv4Address}}{{end}}{{end}}" \
            "$CTRL_NAME" 2>/dev/null || true)
    check "exactly one controller, $CTRL_NAME${ctls:+ (found: $ctls)}" 0 test "$ctls" = "$CTRL_NAME"
    check "$CTRL_NAME is at $CTRL_IP"                                  0 test "$cip" = "$CTRL_IP"
    check "$CTRL_NAME is running${st:+ ($st)}"                         0 test "$st" = running
  fi
  check "nothing else on the controller network${strays:+ (found: ${strays% })}" 0 test -z "$strays"
  if wg_enabled; then
    check "with peers, $CTRL_NAME is a Tailscale gateway" 0 \
      test "$(docker inspect -f '{{index .Config.Labels "khaos.tailscale"}}' "$CTRL_NAME" 2>/dev/null)" = 1
    # the tunnel goes through ctl, which relays it
    local t
    # shellcheck disable=SC2016  # $1.. are expanded by the inner bash
    check "$CTRL_NAME relays the tunnel (udp/$WG_PORT -> $CTRL_GW)" 0 bash -c \
      'docker exec "$1" iptables -t nat -S KHAOS-TS-PRE 2>/dev/null | grep -q -- "--to-destination $2:$3"' \
      _ "$CTRL_NAME" "$CTRL_GW" "$WG_PORT"
    for t in $(peer_ts_ips); do
      # shellcheck disable=SC2016  # $1.. are expanded by the inner bash
      check "the tunnel to $t goes through $CTRL_NAME" 0 bash -c \
        '[[ $(ip -4 route get "$1") == *" via $2 dev $3 "* ]]' _ "$t" "$CTRL_IP" "$CTRL_BR"
    done
  fi

  echo " controller"
  # the rest of the controller network first: a connection wrongly let through would use
  # up the one-shot listener the ctl checks below expect
  check "controller network (not ctl) -> khaos :22"  1 "${C[@]}" nc -z -w3 "$k2" 22
  check "controller network (not ctl) -> khaos ping" 1 "${C[@]}" ping -c1 -W2 "$k2"
  check "controller network (not ctl) -> edge ping"  1 "${C[@]}" ping -c1 -W2 "$edge"
  check "controller network (not ctl) -> internet"   1 "${C[@]}" nc -z -w3 1.1.1.1 443
  check "controller network (not ctl) -> host"       1 "${C[@]}" nc -z -w3 "$CTRL_GW" 22
  if [[ $c0 == 1 ]]; then
    check "ctl -> khaos ping"   "$(expect any_allows icmp '' "${CTRL_TO_KHAOS[@]}")" "${C0[@]}" ping -c1 -W2 "$k2"
    check "ctl -> khaos :22"    "$(expect any_allows tcp 22 "${CTRL_TO_KHAOS[@]}")"  "${C0[@]}" nc -z -w3 "$k2" 22
    check "ctl -> khaos :8080"  "$(expect any_allows tcp 8080 "${CTRL_TO_KHAOS[@]}")" "${C0[@]}" nc -z -w3 "$k2" 8080
    check "ctl -> edge ping"    "$(expect any_allows icmp '' "${CTRL_TO_EDGE[@]}")"  "${C0[@]}" ping -c1 -W2 "$edge"
    check "ctl -> internet"     "$( [[ $CONTROLLER_INTERNET == 1 ]] && echo 0 || echo 1)" "${C0[@]}" nc -z -w3 1.1.1.1 443
    check "ctl -> host :22"     "$(expect any_allows tcp 22 "${CTRL_TO_HOST[@]}")"   "${C0[@]}" nc -z -w3 "$CTRL_GW" 22
    check "khaos -> ctl"        1 "${K[@]}" ping -c1 -W2 "$CTRL_IP"
  else
    echo "  ($CTRL_NAME exists but isn't running — nothing checked from its address)"
  fi
  check "khaos -> controller network" 1 "${K[@]}" ping -c1 -W2 "$c1"
  check "edge -> controller network"  1 "${E[@]}" ping -c1 -W2 "$c1"

  # the edge proxy (if running) is tested in its own section below
  local r proto ip port id px pip=${PROXY_IP:-${EDGE_SUBNET%.*}.10}
  px=$(docker ps -q --filter label=khaos.node=proxy | head -1)
  [[ -z $px ]] || pip=$(ipof "$px" "$EDGE_NET")
  for r in "${KHAOS_TO_EDGE[@]}"; do
    IFS=: read -r proto ip port <<<"$r"
    [[ $proto == tcp && -n $port && -n $ip && $ip != */* ]] || continue
    [[ "$ip:$port" != "$pip:3128" ]] || continue
    check "khaos -> $ip:$port (listed; needs a listener)" 0 "${K[@]}" nc -z -w3 "$ip" "$port"
  done

  if docker container inspect "$DNS_CONTAINER" >/dev/null 2>&1; then
    echo " dns"
    gen_hosts
    local z="h$HOST_ID.$DNS_DOMAIN" _
    # CoreDNS re-reads local.hosts every 5s; wait for it to serve the test containers
    for _ in {1..10}; do
      "${K[@]}" nslookup "khaos-t-k2.$z" "$KHAOS_DNS_IP" >/dev/null 2>&1 && break
      sleep 1
    done
    check "khaos resolves khaos-t-k2.$z"             0 "${K[@]}" timeout 5 nslookup "khaos-t-k2.$z" "$KHAOS_DNS_IP"
    check "khaos resolves khaos-t-c1.ctl.$z"         0 "${K[@]}" timeout 5 nslookup "khaos-t-c1.ctl.$z" "$KHAOS_DNS_IP"
    check "controller resolves khaos-t-k2.$z"        0 "${C[@]}" timeout 5 nslookup "khaos-t-k2.$z" "$CTRL_DNS_IP"
    # shellcheck disable=SC2016  # expanded by the container's sh, from the args
    check "khaos resolves $CTRL_NAME.$z to $CTRL_IP"  0 "${K[@]}" sh -c 'timeout 5 nslookup "$1" "$2" | grep -q "Address.*$3\$"' _ "$CTRL_NAME.$z" "$KHAOS_DNS_IP" "$CTRL_IP"
    # shellcheck disable=SC2016
    check "controller resolves $CTRL_NAME.$z to $CTRL_IP" 0 "${C[@]}" sh -c 'timeout 5 nslookup "$1" "$2" | grep -q "Address.*$3\$"' _ "$CTRL_NAME.$z" "$CTRL_DNS_IP" "$CTRL_IP"
    check "internet names resolve"                 1 "${K[@]}" timeout 5 nslookup example.com "$KHAOS_DNS_IP"
  fi

  echo " proxy"
  if [[ -z $px ]]; then
    echo "  (no proxy running — start it with 'khaos proxy start' to test it)"
  else
    local pmode first
    pmode=$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$px" | sed -n 's/^PROXY_MODE=//p' | head -1)
    # via TARGET STATUS: a khaos container sends CONNECT TARGET, Squid answers STATUS
    via() {
      # shellcheck disable=SC2016  # expanded by the container's sh, from the args
      "${K[@]}" sh -c 'printf "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n" "$1" "$1" | nc -w5 "$2" 3128 | head -1 | grep -q " $3 "' \
        _ "$1" "$pip" "$2"
    }
    check "khaos -> proxy $pip:3128"   "$(expect khaos_edge_allows "$pip" 3128)" "${K[@]}" nc -z -w3 "$pip" 3128
    check "other network -> proxy"    1 docker run --rm --network bridge "$img" nc -z -w3 "$pip" 3128
    if khaos_edge_allows "$pip" 3128; then
      check "proxy refuses a private IP (403)"        0 via "$KHAOS_GW:443" 403
      check "proxy refuses CONNECT to :22 (403)"      0 via example.com:22 403
      if [[ $pmode == open ]]; then
        check "proxy: CONNECT example.com:443 (open mode)" 0 via example.com:443 200
      else
        check "proxy refuses an unlisted domain (403)" 0 via unlisted.khaos-test.invalid:443 403
        first=$(docker exec "$px" sed -n '1{s/^\.//;p}' /etc/squid/allow/allowed-domains 2>/dev/null || true)
        if [[ -n $first ]]; then
          check "proxy: CONNECT $first:443 (listed)"     0 via "$first:443" 200
        else
          echo "  (allow-list empty — no 'listed domain gets through' check)"
        fi
      fi
    else
      echo "  (khaos can't reach the proxy — add \"tcp:$pip:3128\" to KHAOS_TO_EDGE to test it)"
    fi
  fi

  for id in $(peer_ids); do
    echo " tunnel to host $id"
    check "khaos -> host $id khaos DNS"            0 "${K[@]}" ping -c1 -W3 "$KHAOS_PREFIX.$id.2"
    check "controller -> host $id controller DNS"  0 "${C[@]}" ping -c1 -W3 "$CTRL_PREFIX.$id.2"
    check "khaos -> host $id controller"           1 "${K[@]}" ping -c1 -W3 "$CTRL_PREFIX.$id.2"
    check "resolve dns.h$id.$DNS_DOMAIN"           0 "${K[@]}" timeout 5 nslookup "dns.h$id.$DNS_DOMAIN" "$KHAOS_DNS_IP"
    # the host itself (khaos -H): other hosts' controllers yes, their khaos no
    # (TCP to CoreDNS with bash's /dev/tcp, so the host needs no extra tools)
    # shellcheck disable=SC2016  # $1 is expanded by the inner bash
    check "this host -> host $id controller DNS"   0 timeout 5 bash -c 'exec 3<>"/dev/tcp/$1/53"' _ "$CTRL_PREFIX.$id.2"
    # shellcheck disable=SC2016  # $1 is expanded by the inner bash
    check "this host -> host $id khaos DNS"        1 timeout 5 bash -c 'exec 3<>"/dev/tcp/$1/53"' _ "$KHAOS_PREFIX.$id.2"
  done
  log "result: $pass passed, $fail failed"
  # 'return', not a failing test: set -e would exit right here, skipping the RETURN trap
  # that removes the test containers
  [[ $fail == 0 ]] || return 1
}

# -------------------------------------------------------------------- peers --
conf_has_id() { local s; for s in "${CONF_PEERS[@]}"; do [[ ${s%%|*} == "$1" ]] && return 0; done; return 1; }

do_apply() {   # bring the running setup in line with the config
  write_sync_keys
  if wg_enabled; then wg_up; else wg_down; fi
  apply_rules
  if [[ $DNS_ENABLE == 1 ]]; then dns_up; fi
}

maybe_apply() {
  if [[ $1 == 1 ]]; then log "not applied (--no-apply) — run '$0 apply' when ready"; return; fi
  if ! ip link show "$KHAOS_BR" >/dev/null 2>&1; then
    log "networks not up yet — run '$0 up'"; return
  fi
  need_docker; do_apply
}

cmd_peer_add() {
  local no_apply=0 args=()
  while (( $# )); do
    case $1 in --no-apply) no_apply=1; shift ;; *) args+=("$1"); shift ;; esac
  done
  local id pub ep="" sk=""
  if (( ${#args[@]} == 1 )) && [[ ${args[0]} == *"|"* ]]; then
    local line=${args[0]//[\"\' ]/}
    IFS='|' read -r id pub ep sk <<<"$line"
  elif (( ${#args[@]} >= 2 && ${#args[@]} <= 4 )); then
    id=${args[0]} pub=${args[1]} ep=${args[2]:-} sk=${args[3]:-}
  else
    die "usage: $0 peer add 'ID|PUBKEY|TAILNET-IP:PORT|SYNCKEY'   or   $0 peer add ID PUBKEY TAILNET-IP:PORT [SYNCKEY]"
  fi
  [[ -z $sk || $sk =~ $SYNC_KEY_RE ]] || die "4th field isn't an ed25519 sync key (from 'wg-keys' on that host)"
  [[ $CONTROLLER_TAILSCALE == 1 ]] \
    || die "peer add: a host with peers must be a Tailscale gateway — $GATEWAY_HOWTO"
  [[ $id =~ ^[0-9]+$ ]] && (( id >= 1 && id <= 254 )) || die "peer id must be 1-254"
  [[ $id != "$HOST_ID" ]] || die "id $id is this host's own HOST_ID"
  [[ $pub =~ ^[A-Za-z0-9+/]{43}=$ ]] || die "'$pub' is not a WireGuard public key"
  ts_endpoint_ok "$ep" \
    || die "the endpoint must be that host's ctl on the tailnet, 100.64-127.x.x:PORT (from 'wg-keys' there), got '${ep:-nothing}'"
  if [[ -f $WG_KEY && $(wg_pubkey "$WG_KEY") == "$pub" ]]; then
    die "that's this host's own key"
  fi
  conf_has_id "$id" && die "peer $id is defined in WG_PEERS in $CONF — change it there"
  local s sid spub sep
  for s in "${WG_PEERS[@]}"; do
    IFS='|' read -r sid spub sep _ <<<"$s"
    [[ $spub != "$pub" || $sid == "$id" ]] || die "that key already belongs to peer $sid"
    [[ ${sep%:*} != "${ep%:*}" || $sid == "$id" ]] || die "the tailnet address ${ep%:*} already belongs to peer $sid"
  done

  mkdir -p "$STATE_DIR"; chmod 755 "$STATE_DIR"
  local verb=added tmp
  [[ -f $PEERS_FILE ]] || printf '# managed by: khaos-setup.sh peer add/remove   (id|pubkey|endpoint|synckey)\n' >"$PEERS_FILE"
  grep -q "^$id|" "$PEERS_FILE" && verb=updated
  tmp=$(mktemp "$STATE_DIR/.peers.XXXXXX")
  awk -F'|' -v id="$id" '$1 != id' "$PEERS_FILE" >"$tmp"
  echo "$id|$pub|$ep|$sk" >>"$tmp"
  chmod 644 "$tmp"; mv -f "$tmp" "$PEERS_FILE"
  load_peers
  write_sync_keys
  log "peer $id $verb (its gateway: $ep)"
  [[ -n $sk ]] || warn "no sync key in that line — proxy domains won't sync with host $id (re-run 'wg-keys' there for a new line)"

  maybe_apply "$no_apply"
  local line
  if [[ -f $WG_KEY ]] && line=$(self_line); then
    log "if not done yet, on host $id run:"
    echo "  sudo $(readlink -f "$0") peer add '$line'"
  else
    log "if not done yet, add this host on host $id: the line 'wg-keys' prints here"
  fi
}

cmd_peer_remove() {
  local no_apply=0 id=""
  while (( $# )); do
    case $1 in --no-apply) no_apply=1; shift ;; *) id=$1; shift ;; esac
  done
  [[ $id =~ ^[0-9]+$ ]] || die "usage: $0 peer remove ID [--no-apply]"
  conf_has_id "$id" && die "peer $id is defined in WG_PEERS in $CONF — remove it there"
  [[ -f $PEERS_FILE ]] && grep -q "^$id|" "$PEERS_FILE" || die "no peer $id in $PEERS_FILE"
  local tmp; tmp=$(mktemp "$STATE_DIR/.peers.XXXXXX")
  awk -F'|' -v id="$id" '$1 != id' "$PEERS_FILE" >"$tmp"
  chmod 644 "$tmp"; mv -f "$tmp" "$PEERS_FILE"
  load_peers
  write_sync_keys
  log "peer $id removed — also run 'peer remove $HOST_ID' on host $id"
  maybe_apply "$no_apply"
}

ago() {   # seconds -> short human string
  local s=$1
  if   (( s < 120 ));   then echo "${s}s ago"
  elif (( s < 7200 ));  then echo "$((s / 60))m ago"
  elif (( s < 172800 )); then echo "$((s / 3600))h ago"
  else echo "$((s / 86400))d ago"; fi
}

cmd_peer_list() {
  local -A hs live
  local now pub ep t
  now=$(date +%s)
  if ip link show "$WG_IF" >/dev/null 2>&1 && wg_available; then
    while IFS=$'\t' read -r pub _ ep _ t _; do
      hs[$pub]=$t; live[$pub]=$ep
    done < <(wg show "$WG_IF" dump | tail -n +2)
  else
    warn "$WG_IF is not up — showing configuration only"
  fi
  printf '%-4s %-46s %-32s %-5s %-5s %s\n' ID PUBLIC-KEY ENDPOINT FROM SYNC HANDSHAKE
  local spec id src state shown sk
  for spec in "${WG_PEERS[@]}"; do
    IFS='|' read -r id pub ep sk <<<"$spec"
    src="file"; conf_has_id "$id" && src="conf"
    shown=$ep   # WireGuard follows the address it hears from: a different one means a bypass
    [[ -z ${live[$pub]:-} || ${live[$pub]} == "(none)" || ${live[$pub]} == "$ep" ]] || shown+=" (now ${live[$pub]})"
    if [[ -z ${hs[$pub]+x} ]]; then state="-"
    elif [[ ${hs[$pub]} == 0 ]]; then state="never"
    else state=$(ago $((now - hs[$pub]))); fi
    printf '%-4s %-46s %-32s %-5s %-5s %s\n' "$id" "$pub" "$shown" "$src" "$([[ -n $sk ]] && echo yes || echo no)" "$state"
  done
  (( ${#WG_PEERS[@]} )) || echo "(no peers)"
  echo
  echo "A handshake older than ~3 minutes means the tunnel to that host is down."
}

cmd_peer() {
  local sub=${1:-}; (( $# )) && shift
  case $sub in
    add)    cmd_peer_add "$@" ;;
    remove) cmd_peer_remove "$@" ;;
    list)   cmd_peer_list ;;
    *)      die "usage: $0 peer add|remove|list ..." ;;
  esac
}

# ------------------------------------------------------------------- status --
status() {
  echo "HOST_ID=$HOST_ID  khaos=$KHAOS_SUBNET  controller=$CTRL_SUBNET  edge=$EDGE_SUBNET"
  docker network ls --filter "name=^${EDGE_NET}$" --filter "name=^${KHAOS_NET}$" --filter "name=^${CTRL_NET}$"
  if ip link show "$WG_IF" >/dev/null 2>&1 && wg_available; then echo; wg show "$WG_IF"; fi
  echo; docker ps -a --filter "name=^${DNS_CONTAINER}$" --format '{{.Names}}: {{.Status}}'
  echo; iptables -L "$FWD_CHAIN" -nv --line-numbers 2>/dev/null || warn "$FWD_CHAIN not present"
  echo; iptables -L "$IN_CHAIN"  -nv --line-numbers 2>/dev/null || warn "$IN_CHAIN not present"
  echo; iptables -t nat -L "$NAT_CHAIN" -nv 2>/dev/null || warn "$NAT_CHAIN not present"
}

install_service() {   # the units name the config explicitly — systemd doesn't pass CONF
  local self; self=$(readlink -f "$0")
  cat >/etc/systemd/system/khaos.service <<EOF
[Unit]
Description=khaos docker networks, WireGuard link and firewall rules
After=docker.service network-online.target
Wants=network-online.target
Requires=docker.service

[Service]
Type=oneshot
ExecStartPre=/bin/sh -c 'until docker info >/dev/null 2>&1; do sleep 1; done'
Environment=CONF=$CONF
ExecStart=$self up
RemainAfterExit=yes

[Install]
WantedBy=multi-user.target
EOF
  local units=(khaos.service)
  if [[ $DNS_ENABLE == 1 ]]; then
    cat >/etc/systemd/system/khaos-dns.service <<EOF
[Unit]
Description=Keep khaos DNS records in sync with running containers
After=khaos.service
Requires=khaos.service

[Service]
Environment=CONF=$CONF
ExecStart=$self dns-watch
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
EOF
    units+=(khaos-dns.service)
  fi
  systemctl daemon-reload
  systemctl enable "${units[@]}"
  log "installed and enabled: ${units[*]}  (start now with: systemctl start ${units[*]})"
}

# --------------------------------------------------------------------- main --
case "${1:-}" in
  up)
    need_docker
    require_gateway up
    create_networks
    write_sync_keys
    if wg_enabled; then wg_up; fi
    apply_rules
    if [[ $DNS_ENABLE == 1 ]]; then dns_up; fi ;;
  apply)
    need_docker; require_gateway apply; do_apply ;;
  peer)
    shift; cmd_peer "$@" ;;
  down)
    need_docker
    dns_down; wg_down; remove_rules; remove_networks ;;
  wg-keys)         wg_keys ;;
  hosts)           need_docker; gen_hosts; log "wrote $DNS_DIR/local.hosts" ;;
  dns-watch)       need_docker; dns_watch ;;
  test)            need_docker; run_test ;;
  status)          status ;;
  install-service) install_service ;;
  *)               usage ;;
esac
