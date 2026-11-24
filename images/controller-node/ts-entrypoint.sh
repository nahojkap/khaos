#!/usr/bin/env bash
# khaos-controller entrypoint: start Tailscale, then hand over to the khaos-node
# entrypoint (sshd + CMD). Tailscale only ever links the CONTROLLER networks — khaos is
# never advertised or forwarded to; remote clients reach khaos by hopping through a
# host's controller (ssh -J admin@ctl.h<ID>...), so CTRL_TO_KHAOS still decides everything.
#
# Modes (TS_MODE):
#   off      (default) a plain controller — no Tailscale
#   gateway  the host's controller, ctl (CONTROLLER_TAILSCALE=1). Advertises its
#            controller subnet to the tailnet so remote clients can reach it.
#   remote   runs off-host (a remote site, a laptop's Docker), never on a khaos host's
#            networks. Joins the tailnet, accepts the gateways' routes and uses tailnet
#            DNS, so it can reach the controller networks — a "remote client".
#
# Env:
#   TS_AUTHKEY / TS_AUTHKEY_FILE  auth key for the first login; without one, a login URL
#                      is printed in 'docker logs'. Not needed once logged in (state persists).
#                      Prefer the file: TS_AUTHKEY stays in 'docker inspect' (it's only
#                      passed on as a root-only file, never on a command line).
#   TS_HOSTNAME        tailnet machine name (default: container hostname)
#   TS_ROUTES          gateway: controller subnets to advertise, comma-separated
#                      (default: this host's, from KHAOS_HOST). Must be inside CTRL_PREFIX.
#   KHAOS_HOST, KHAOS_PREFIX (10.20), CTRL_PREFIX (10.21)
#   TS_SSH             1 = also enable Tailscale SSH (tailnet ACLs instead of SSH keys)
#   TS_USERSPACE       auto (default: kernel networking if /dev/net/tun exists), 1, 0.
#                      A gateway needs kernel networking to carry the host's WireGuard
#                      tunnel (khaos-ts-nat, docs/adr/0007)
#   KHAOS_WG_PORT      gateway: the host's WireGuard port (51820), relayed over the tailnet
#   TS_PORT            gateway: tailscaled's UDP port (default: any), which the host
#                      publishes on its LAN address (CONTROLLER_TS_PORT, docs/adr/0009)
#   TS_LAN_ENDPOINT    gateway: that LAN ADDR:PORT, offered to the tailnet as a direct path
#                      (tailscaled's TS_DEBUG_PRETENDPOINT): the other hosts' gateways on the
#                      same LAN reach this one there, not through the router or a DERP relay
#   TS_EXTRA_ARGS      extra 'tailscale up' flags, e.g. "--advertise-tags=tag:khaos-gw"
#   HTTPS_PROXY        if set, Tailscale reaches its servers through it (relayed via DERP)
set -euo pipefail

log()  { printf '[tailscale] %s\n' "$*"; }
warn() { printf '[tailscale] !! %s\n' "$*" >&2; }
die()  { printf '[tailscale] xx %s\n' "$*" >&2; exit 1; }

MODE=${TS_MODE:-off}
KHAOS_PREFIX=${KHAOS_PREFIX:-10.20}
CTRL_PREFIX=${CTRL_PREFIX:-10.21}
STATE=${TS_STATE_DIR:-/var/lib/tailscale}
SOCK=/var/run/tailscale/tailscaled.sock

# plain controller: no Tailscale at all
if [[ $MODE == off ]]; then exec /usr/local/bin/entrypoint.sh "$@"; fi
[[ $MODE == gateway || $MODE == remote ]] || die "TS_MODE must be off, gateway or remote"

# --- a gateway must sit on the controller network only, never on khaos
if [[ $MODE == gateway ]]; then
  addrs=$(ip -4 -o addr show scope global | awk '{print $4}')
  if grep -q "^${KHAOS_PREFIX//./\\.}\." <<<"$addrs"; then
    die "attached to a khaos network ($KHAOS_PREFIX.x.x) — Tailscale only runs on controllers. Refusing to start."
  fi
  grep -q "^${CTRL_PREFIX//./\\.}\." <<<"$addrs" \
    || warn "no controller address ($CTRL_PREFIX.x.x) found — is this on the controller network?"
fi

# --- a remote client runs off-host: never on a khaos host's networks, where the only
#     Tailscale is the host's controller (CONTROLLER_TAILSCALE=1, docs/adr/0003)
if [[ $MODE == remote ]]; then
  addrs=$(ip -4 -o addr show scope global | awk '{print $4}')
  if grep -qE "^(${KHAOS_PREFIX//./\\.}|${CTRL_PREFIX//./\\.})\." <<<"$addrs"; then
    die "attached to a khaos host's network ($KHAOS_PREFIX.x.x / $CTRL_PREFIX.x.x) — a remote client runs off-host. Refusing to start."
  fi
fi

mkdir -p "$STATE" /var/run/tailscale
chmod 700 "$STATE"

# --- kernel or userspace networking
userspace=${TS_USERSPACE:-auto}
if [[ $userspace == auto ]]; then
  if [[ -c /dev/net/tun ]]; then userspace=0; else userspace=1; fi
fi
targs=(--state="$STATE/tailscaled.state" --statedir="$STATE" --socket="$SOCK")
tenv=()   # tailscaled's environment
if [[ $MODE == gateway && -n ${TS_PORT:-} ]]; then
  [[ $TS_PORT =~ ^[1-9][0-9]{0,4}$ ]] && (( TS_PORT <= 65535 )) || die "TS_PORT must be 1-65535"
  targs+=(--port="$TS_PORT")
  if [[ -n ${TS_LAN_ENDPOINT:-} ]]; then
    [[ $TS_LAN_ENDPOINT =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}:${TS_PORT}$ ]] \
      || die "TS_LAN_ENDPOINT must be IPv4:$TS_PORT (TS_PORT), got '$TS_LAN_ENDPOINT'"
    tenv+=("TS_DEBUG_PRETENDPOINT=$TS_LAN_ENDPOINT")
    log "offering $TS_LAN_ENDPOINT (the host's LAN address) as a direct path"
  fi
elif [[ -n ${TS_LAN_ENDPOINT:-} ]]; then
  die "TS_LAN_ENDPOINT needs TS_MODE=gateway and TS_PORT"
fi
if [[ $userspace == 1 ]]; then
  targs+=(--tun=userspace-networking)
  log "userspace networking (no /dev/net/tun)"
  [[ $MODE == remote ]] && warn "remote mode without /dev/net/tun: tools here can't reach controller IPs directly"
fi

# --- routes (gateway): controller subnets only
up_args=(--reset --hostname="${TS_HOSTNAME:-$(hostname)}")
if [[ $MODE == gateway ]]; then
  if [[ -z ${TS_ROUTES+x} ]]; then
    [[ -n ${KHAOS_HOST:-} ]] || die "set KHAOS_HOST (or TS_ROUTES) so the gateway knows its controller subnet"
    TS_ROUTES="$CTRL_PREFIX.$KHAOS_HOST.0/24"
  fi
  for r in ${TS_ROUTES//,/ }; do
    [[ $r =~ ^${CTRL_PREFIX//./\\.}\.[0-9]+\.[0-9]+/([0-9]+)$ ]] && (( BASH_REMATCH[1] >= 16 )) \
      || die "TS_ROUTES: '$r' is not inside the controller range $CTRL_PREFIX.0.0/16 — only controller subnets may be advertised"
  done
  [[ -n $TS_ROUTES ]] || die "TS_ROUTES is empty — a gateway with nothing to advertise is pointless"
  [[ $userspace == 1 || $(cat /proc/sys/net/ipv4/ip_forward) == 1 ]] \
    || die "net.ipv4.ip_forward=0 — run with --sysctl net.ipv4.ip_forward=1"
  up_args+=(--advertise-routes="$TS_ROUTES"
            --accept-routes=false   # don't let other tailnet routes override our own networks
            --accept-dns=false)     # keep using CoreDNS here

  # belt and braces: from the tailnet, only this container and the advertised
  # controller subnets are reachable — anything else (khaos, edge, LAN) is dropped
  if [[ $userspace == 0 ]]; then
    iptables -t raw -N KHAOS-TS 2>/dev/null || iptables -t raw -F KHAOS-TS
    iptables -t raw -A KHAOS-TS -m addrtype --dst-type LOCAL -j RETURN
    for r in ${TS_ROUTES//,/ }; do iptables -t raw -A KHAOS-TS -d "$r" -j RETURN; done
    iptables -t raw -A KHAOS-TS -j DROP
    iptables -t raw -C PREROUTING -i tailscale0 -j KHAOS-TS 2>/dev/null \
      || iptables -t raw -A PREROUTING -i tailscale0 -j KHAOS-TS
    # the host's WireGuard tunnel over the tailnet, and the remote clients' SNAT
    # (Tailscale's own would also rewrite the tunnel's packets: off)
    /usr/local/bin/khaos-ts-nat
    up_args+=(--snat-subnet-routes=false)
  else
    warn "userspace networking: this gateway can't carry the host's WireGuard tunnel (needs /dev/net/tun)"
  fi
else
  up_args+=(--advertise-routes=
            --accept-routes=true    # reach the gateways' controller subnets
            --accept-dns=true)      # tailnet DNS, incl. split DNS for khaos.internal
fi
if [[ ${TS_SSH:-0} == 1 ]]; then up_args+=(--ssh); fi
read -ra extra <<<"${TS_EXTRA_ARGS:-}"
up_args+=("${extra[@]}")

# --- tailscaled, restarted if it exits
( while true; do
    env "${tenv[@]}" tailscaled "${targs[@]}" --verbose=0 || true
    warn "tailscaled exited — restarting in 2s"; sleep 2
  done ) &

for _ in $(seq 1 30); do [[ -S $SOCK ]] && break; sleep 0.5; done
[[ -S $SOCK ]] || warn "tailscaled socket not up yet"

# --- log in (auth key only if not logged in yet)
backend_state() { tailscale --socket="$SOCK" status --json 2>/dev/null | jq -r '.BackendState // empty'; }
state=""
for _ in $(seq 1 30); do
  state=$(backend_state || true)
  [[ -n $state && $state != NoState ]] && break
  sleep 0.5
done
# 'tailscale up' gets the key as file:PATH, never on its command line (readable by
# everyone on the host); TS_AUTHKEY goes to a root-only file first, and out of the env
key_file="" tmp_key=""
if [[ -n ${TS_AUTHKEY:-} ]]; then
  tmp_key=/run/khaos-ts-authkey key_file=$tmp_key
  (umask 077; printf '%s' "$TS_AUTHKEY" >"$tmp_key")
elif [[ -n ${TS_AUTHKEY_FILE:-} && -r ${TS_AUTHKEY_FILE} ]]; then
  key_file=$TS_AUTHKEY_FILE
fi
unset TS_AUTHKEY
if [[ $state == NeedsLogin ]]; then
  if [[ -n $key_file ]]; then
    up_args+=(--auth-key="file:$key_file")
  else
    log "not logged in and no auth key — open the login URL printed below"
  fi
fi

# in the background, so a pending interactive login doesn't hold up sshd / the app
( if tailscale --socket="$SOCK" up "${up_args[@]}"; then
    log "$MODE connected as $(tailscale --socket="$SOCK" ip -4 2>/dev/null || echo '?')"
    if [[ $MODE == gateway ]]; then
      log "advertising $TS_ROUTES — approve it in the Tailscale admin console"
      log "(Machines > ${TS_HOSTNAME:-$(hostname)} > Edit route settings)"
    fi
  else
    warn "'tailscale up' failed — see messages above"
  fi
  if [[ -n $tmp_key ]]; then rm -f "$tmp_key"; fi ) &

exec /usr/local/bin/entrypoint.sh "$@"
