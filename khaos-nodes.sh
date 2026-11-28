#!/usr/bin/env bash
# khaos-nodes.sh — add/remove khaos nodes (khaos-node containers) and manage their SSH access,
# on this host or — through a host's node manager — on any host.
#
# Usage:  khaos-nodes.sh [-H ID[,ID...]] [-i FILE] [-J JUMP] [--via ADDR] <command> NAME [options]
#         khaos-nodes.sh COMMAND           (alone, or COMMAND --help) the help for COMMAND:
#                                          node, volume, cred, trust-group, controller,
#                                          manager, proxy
#
# Which host handles it — always through a node manager, never directly:
#   (no -H)        this host — run as root on a khaos host; the command goes to this
#                  host's node manager with 'docker exec' (it must be running: only
#                  'manager start/stop/logs' work without it). In a controller container
#                  the default is its own host (KHAOS_HOST, set when it was created).
#   -H ID[,ID]     the host(s) with these HOST_IDs, through their node manager
#                  (nodemgr.ctl.h<ID>.khaos.internal) over SSH — from any controller, any
#                  host, or a remote client via Tailscale. On a host (as root) it goes to
#                  the manager's address, 10.21.<ID>.4, as hosts don't resolve khaos names;
#                  sudo drops your SSH agent: use 'sudo --preserve-env=SSH_AUTH_SOCK', or -i.
#                  -H with this host's own ID uses 'docker exec' when possible. Several IDs
#                  only make sense for node list/info.
#   -i FILE        SSH identity for the node manager (default: ssh config / agent)
#   -J JUMP        SSH jump host [user@]host[:port], e.g. a bastion controller — for the
#                  node managers (-H) and the ProxyJump of --ssh-config entries.
#                  Default: KHAOS_JUMP from the environment, never in a controller; on a
#                  host only for --ssh-config (-H goes through the tunnel there). Set it
#                  where you connect from (e.g. a laptop): every host is reached through
#                  that one bastion. sudo drops it: use
#                  'sudo --preserve-env=KHAOS_JUMP', or -J. On a host without either,
#                  --ssh-config jumps through that host's controller, ctl.
#   --via ADDR     reach the node manager at ADDR instead of its DNS name (single -H only)
#   Through a node manager only khaos nodes can be managed (not the controller, not the
#   manager); --key-file and --github are read on this side and sent as keys.
#
# Commands:
#   node add NAME [options] [-- CMD...]
#                                    create a node; CMD is the app to run (default: just sshd)
#   node remove NAME [--purge]       remove a node; --purge also deletes its keys, host key,
#                                    home and /workspace
#   --ssh-config  (node add/remove, controller start/stop, manager start/stop) also put
#                 the node in YOUR ~/.ssh/config and its host key in ~/.ssh/known_hosts —
#                 or take them out again (replacing old entries for its names and IP:
#                 Docker reuses IPs). Done where you type it; under sudo, in the invoking
#                 user's files. Jump: -J / KHAOS_JUMP (see -J), on a host too, else that
#                 host's controller (its key is pinned too); none in a controller
#   node keys NAME [key options]     replace its authorized keys (live, no restart)
#                [--append]          ...or add to them
#                [--clear]           ...or remove them all
#   node info NAME                   IP, DNS names, mounts, known_hosts line, ~/.ssh/config snippet
#   node list                        nodes on this host
#   node status [NAME...]            khaos nodes: running? healthy (sshd)? since when,
#                                    restarts, and whether their image was rebuilt since
#                                    (then: node add NAME --replace). Exit 1 if one is down
#
# Managed volumes — folders in $STATE_DIR/volumes/V/data that nodes on the same host can
# share. Per host: -H ID works; several IDs only for 'volume list':
#   volume create V [--owner UID:GID] [--mode MODE]
#                                    (default 1000:1000 — the login user — and 2770)
#   volume list                      NAME OWNER MODE SIZE USED-BY ("a(ws)": a's workspace)
#   volume remove V                  delete it and its data; refused while any node,
#                                    running or stopped, uses it
#
# Credentials — long-lived tokens and API keys for the coding agents and gh, stored
# per host (root-only, $STATE_DIR/creds) and copied into khaos nodes as
# ~/.config/khaos/creds.env, read by login shells. PROVIDER: claude
# ('claude setup-token' token or API key), copilot (fine-grained GitHub token), codex
# (OpenAI API key), gemini (Gemini API key), github (GitHub token for gh and git). -H ID[,ID...] works for all of these:
#   cred set PROVIDER [--value-file FILE|-] [--tag T] [--nodes LIST]
#                                    store it (asked for, hidden, unless --value-file; -:
#                                    stdin) and give it to the nodes. --tag / --nodes
#                                    (node names or globs, comma-separated: web,dev-*;
#                                    both: both must match) limit which nodes get it,
#                                    until it's set again
#   cred remove PROVIDER             delete it, from the store and from every node
#   cred list                        what's stored (fingerprints, never values), for which
#                                    nodes, and what each node has
#   cred push [--tag T] [--nodes LIST]
#                                    give the nodes what they should have now
#   cred clear [--tag T] [--nodes LIST]
#                                    delete the file from those nodes ('cred push' brings
#                                    it back; --creds none keeps it away)
# On the host itself only (sending to other hosts takes your SSH access to their node
# managers, as -H does):
#   cred login claude [--to ID[,ID]] [--tag T] [--nodes LIST]
#                                    sign in with 'claude setup-token' in a throwaway
#                                    container (khaos-node, through the proxy: allow
#                                    claude.ai platform.claude.com api.anthropic.com), paste
#                                    the token it shows; stored as 'cred set claude', also
#                                    on the --to hosts
#   cred share PROVIDER --to ID[,ID] [--tag T] [--nodes LIST]
#                                    send this host's stored value to other hosts
#
# Trust groups — khaos nodes that may drive each other's hc terminals (hc machine add,
# hc run --on) over SSH. Off by default; 'node add --trust-group G'
# joins. Members reach every other member, a lead (G:lead) reaches the members and is
# reached by nobody. A group is one trust domain: its members must get the same
# credentials (a lead at least theirs) — refused otherwise. -H ID works:
#   trust-group list [G]             members (also from other hosts), trust-key
#                                    fingerprints, and whether their files are current
#   trust-group apply [G]            write the members' files again from the records
#   trust-group rekey NODE           a new trust key, made in the node
#   -H A,B trust-group link G        G on host A and G on host B: one group (a snapshot of
#                                    each side; link again after members change there).
#                                    Through both node managers with your access to them
#   -H A,B trust-group unlink G
#
# The controller — exactly one per host, ctl at 10.21.<ID>.3 (host only):
#   controller start [key options] [--ts-authkey KEY | --ts-authkey-file FILE] [--replace]
#                                    create or update it from the CONTROLLER_* settings in
#                                    khaos.conf (Tailscale gateway, published SSH port,
#                                    direct internet). Idempotent: recreated only when its
#                                    settings or image changed (--replace: always); keeps
#                                    its host key, and its keys unless new ones are given.
#                                    Refused while anything else is on the controller network.
#   controller stop [--purge]        remove it, keeping its keys and host key (--purge: those
#                                    too). Refused while khaos nodes exist (to tear a host down)
#   controller status                running and healthy? made from khaos.conf as it is now
#                                    (else: controller start)? its keys; as a Tailscale
#                                    gateway: logged in, its routes approved, the tunnel
#                                    relayed, and how it reaches the other hosts' gateways
#                                    (direct, relay, offline — or through the tunnel itself:
#                                    a loop). Works while the node manager is down. Exit 1
#                                    if anything is broken
#
#   manager start [key options]      run the node manager (nodemgr, controller network,
#                                    always at .4) so controllers anywhere can manage this
#                                    host's KHAOS nodes with 'khaos-nodes.sh -H <this ID>'.
#                                    The keys are those allowed to do that; change them
#                                    later with: node keys nodemgr ...  (host only)
#   manager stop                     stop it (host only)
#   manager logs [N]                 last N lines of its audit log, $STATE_DIR/khaos-nodemgr.log
#                                    (host only; 'docker logs nodemgr' has them too)
#   manager status                   running and healthy? current image, khaos.conf and
#                                    MOUNT_ROOTS (else: manager start)? its keys, the proxy
#                                    domain sync with each peer host, its last log entry.
#                                    Host only; exit 1 if anything is broken
#
# Edge proxy (the only way out of khaos; it does the DNS lookups):
#   proxy start [--mode allowlist|open] [--ip IP] [--update-nodes]
#                                    run Squid on edge (default IP .10, mode allowlist);
#                                    private/link-local destinations are always blocked
#                                    (host only). Keeps khaos.conf in line: "tcp:IP:3128" in
#                                    KHAOS_TO_EDGE / CTRL_TO_EDGE (then 'khaos-setup.sh
#                                    apply') and NODE_PROXY=http://IP:3128 for new nodes.
#                                    --update-nodes: give existing khaos nodes the proxy
#                                    settings (new SSH sessions; the node's app gets them
#                                    when it's recreated)
#   proxy stop                       stop it (host only)
#   proxy domains list               allowed domains (global + this host's local ones)
#   proxy domains add [--local] DOMAIN...
#                                    allow example.com (that host) or .example.com /
#                                    *.example.com (it and all subdomains). Global by
#                                    default: synced to every host's proxy; --local:
#                                    this host only. Live, no restart.
#   proxy domains remove [--local] DOMAIN...
#   proxy sync                       pull the other hosts' lists now (the node manager
#                                    also does it every SYNC_INTERVAL seconds)
#   proxy logs [N]                   last N access-log lines
#   'proxy domains', 'proxy sync' and 'proxy logs' also work from any controller with -H.
#
# Key options (node add, node keys) — at least one key is needed for a new node:
#   --key "ssh-ed25519 AAAA... me"   a public key (repeatable)
#   --key-file FILE                  file with one or more public keys (repeatable)
#   --github USER                    USER's public keys from github.com (repeatable)
#   --from CIDR[,CIDR]               only accept these keys from these addresses,
#                                    e.g. 10.21.0.0/16 = from controller nodes only
#
# Other node add options:
#   --user NAME        login user (default: admin)
#   --no-sudo          no passwordless sudo for the login user
#   --ip IP            pin the IP (<prefix>.<HOST_ID>.3-127; default: auto, .128 and up)
#   --alias a,b        extra DNS names (a.h<ID>.khaos.internal, ...)
#   --proxy URL       HTTP(S) proxy for the node (default: NODE_PROXY from khaos.conf,
#                      which 'proxy start' sets)
#   --env K=V          extra environment variable (repeatable)
#   --run-as USER      run CMD as this user instead of root
#   --image IMG        image (default: NODE_IMAGE from khaos.conf, else khaos-node:latest)
#   --replace          recreate an existing node, e.g. after an image update; keeps its
#                      host key, home and /workspace, and its keys unless new ones are given
#   --tag a,b          tags for the node (repeatable; at most 16; lowercase letters, digits,
#                      '-'), for picking nodes: 'cred push --tag a'. Kept on --replace
#                      unless given, or cleared with --no-tags (only with --replace)
#   --creds LIST       the credentials it gets: all (default), none, or providers,
#                      e.g. claude,codex. Kept on --replace unless given
#   --trust-group G    join trust group G (G:lead: as its lead); kept on --replace unless
#                      given, or left with --no-trust-group (only with --replace)
#   A khaos node's home and /workspace are kept on the host, root-only, in
#   $STATE_DIR/nodes/NAME/data; interactive SSH sessions start in /workspace.
#
# Mounts (node add; at most 16 per node; targets only /mounts/<name>):
#   --workspace V              volume V at /workspace/data, read-write (once)
#   --volume V:DST[:ro|:rw]    volume V at DST (default rw), repeatable
#   --tmpfs DST[:SIZE]         scratch space in RAM, e.g. /mounts/tmp:256m (default 64m,
#                              at most TMPFS_MAX), repeatable
#   --mount SRC:DST[:ro|:rw]   host folder SRC (under MOUNT_ROOTS) at DST (default ro),
#                              repeatable; only on the host itself, never with -H
#   --replace keeps each kind unless new ones are given, or it's cleared with
#   --no-workspace, --no-volumes, --no-tmpfs, --no-mounts (only with --replace).
#   --purge never deletes volumes.
#
# The controller's settings (khaos.conf, read by 'controller start'):
#   CONTROLLER_USER=admin  CONTROLLER_SUDO=1
#   CONTROLLER_TAILSCALE=1    also this host's Tailscale gateway (required on a host with
#                             WireGuard peers): it advertises the
#                             controller subnet (CONTROLLER_TS_ROUTES to list others) so
#                             remote clients reach it; khaos is never advertised. Needs
#                             internet: CONTROLLER_INTERNET=1 (direct), else NODE_PROXY
#                             (slower). Auth key: --ts-authkey(-file), else TS_AUTHKEY,
#                             else the login URL in 'docker logs ctl'. CONTROLLER_TS_SSH=1:
#                             Tailscale SSH too. It also carries the host's WireGuard
#                             tunnel to the other hosts' gateways (udp/WG_PORT).
#   CONTROLLER_TS_PORT=41641  hosts on the same LAN: tailscaled's UDP port, published on the
#                             host's LAN address (CONTROLLER_TS_ADDR, default: the default
#                             route's source) and offered to the tailnet as a direct path,
#                             instead of a Tailscale relay. Needs
#                             CONTROLLER_INTERNET=1
#   CONTROLLER_PUBLISH=2222   its SSH on that host port (a bastion)
#   CONTROLLER_INTERNET=1     direct internet for it (the firewall follows: 'controller
#                             apply' runs 'khaos-setup.sh apply' when it changed)
#
# Mount settings (khaos.conf):
#   MOUNT_ROOTS=(/srv/share)  host folders --mount may use (and their subfolders); empty
#                             = none. Read by 'manager start' (restart it after a change)
#   TMPFS_MAX=1g              largest --tmpfs SIZE
#
# Node data lives in /etc/khaos/nodes/<name>/ (authorized_keys/<user>, hostkeys/).
# Settings (HOST_ID, prefixes, DNS domain) are read from khaos.conf next to this script.

set -euo pipefail

log()  { printf '\e[1;34m==>\e[0m %s\n' "$*"; }
warn() { printf '\e[1;33m!!\e[0m %s\n' "$*" >&2; }
die()  { printf '\e[1;31mxx\e[0m %s\n' "$*" >&2; exit 1; }

SELF_DIR=$(dirname "$(readlink -f "$0")")
KHAOS_SETUP=$SELF_DIR/khaos-setup.sh

# defaults, overridden by khaos.conf
HOST_ID=""           # from khaos.conf (khaos-setup.sh asks for it and saves it there)
KHAOS_NET=khaos      KHAOS_PREFIX=10.20
CTRL_NET=khaos-controller CTRL_PREFIX=10.21
DNS_DOMAIN=khaos.internal
DNS_CONTAINER=khaos-coredns
STATE_DIR=/etc/khaos
NODE_IMAGE=khaos-node:latest
CONTROLLER_IMAGE=khaos-controller:latest # the controller ('controller start')
NODE_MGR_IMAGE=khaos-nodemgr:latest       # node manager ('manager start')
CONTROLLER_USER="admin"
CONTROLLER_SUDO=1
CONTROLLER_TAILSCALE=0
CONTROLLER_TS_ROUTES=""
CONTROLLER_TS_SSH=0
CONTROLLER_INTERNET=0
CONTROLLER_PUBLISH=""
CONTROLLER_TS_PORT=""   # ctl's Tailscale port, published on the host's LAN address
CONTROLLER_TS_ADDR=""   # that address; empty: the source of the host's default route
TS_AUTHKEY=""
NODE_PROXY=""
EDGE_NET=khaos-edge
EDGE_SUBNET=10.20.0.0/24
PROXY_IMAGE=khaos-proxy:latest
PROXY_CONTAINER=edge-proxy
PROXY_IP=""          # default: <edge prefix>.10
PROXY_MODE=allowlist # or open (any public destination; private ranges always blocked)
TS_GATEWAY_DNS="1.1.1.1 9.9.9.9"   # external resolvers for a Tailscale gateway with direct internet
SYNC_INTERVAL=30     # seconds between proxy-domain syncs (node manager)
WG_PEERS=()
WG_PORT=51820        # the host's WireGuard port: ctl, as a gateway, relays it
KHAOS_TO_EDGE=() CTRL_TO_EDGE=()   # read to keep khaos.conf in line
MOUNT_ROOTS=()       # host folders allowed for --mount; empty = off
TMPFS_MAX=1g         # largest --tmpfs SIZE

CONF="${CONF:-$SELF_DIR/khaos.conf}"
# shellcheck source=/dev/null
[[ -f "$CONF" ]] && source "$CONF"
NODES_DIR=$STATE_DIR/nodes
PROXY_DIR=$STATE_DIR/proxy
PROXY_LIST=$PROXY_DIR/allowed-domains     # effective list Squid reads (generated)
STATE_FILE=$PROXY_DIR/domains.state       # global list, synced between hosts
LOCAL_FILE=$PROXY_DIR/local-domains       # this host only
VOL_DIR=$STATE_DIR/volumes                # managed volumes: VOL_DIR/<V>/data
CRED_DIR=$STATE_DIR/creds               # credentials
[[ -n $PROXY_IP ]] || PROXY_IP=${EDGE_SUBNET%.*}.10

# Who called the node manager: 'host' (the host's own khaos-nodes.sh, via docker exec) or
# 'remote' (over SSH). nodemgr-run sets KHAOS_TRUST unconditionally; it's read only in
# the manager, and anything but 'host' counts as remote (fail closed).
TRUST=remote
if [[ -n ${NODEMGR:-} && ${KHAOS_TRUST:-} == host ]]; then TRUST=host; fi

# ------------------------------------------------------------------ helpers --
need_root()  { [[ $EUID -eq 0 ]] || die "run as root"; }
need_docker() {
  command -v docker >/dev/null || die "docker not found"
  docker info >/dev/null 2>&1  || die "docker daemon not reachable"
}
valid_name() {
  [[ ${1:-} =~ ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$ ]] \
    || die "invalid node name '${1:-}' (lowercase letters, digits and '-')"
}
is_node()    { [[ -n $(docker inspect -f '{{index .Config.Labels "khaos.node"}}' "$1" 2>/dev/null) ]]; }
label()      { docker inspect -f "{{index .Config.Labels \"$2\"}}" "$1"; }
conf_shown() {   # khaos.conf as the admin knows it: in the manager, the host's path
  local p=""
  [[ -n ${NODEMGR:-} ]] && p=$(label nodemgr khaos.conf 2>/dev/null || true)
  echo "${p:-$CONF}"
}
refresh_dns() {   # refresh_dns [NODE] — rewrite the DNS records; with NODE, wait until its name resolves
  if [[ -x $KHAOS_SETUP ]]; then "$KHAOS_SETUP" hosts >/dev/null 2>&1 || true; fi
  [[ -n ${1:-} ]] || return 0
  [[ $(docker inspect -f '{{.State.Running}}' "$DNS_CONTAINER" 2>/dev/null) == true ]] || return 0   # DNS off
  # CoreDNS re-reads the records every few seconds, so a node's name can take up to
  # ~5s to appear. Wait here, so whatever runs next (ssh, the demo) can use it.
  local node=$1 fqdn rc
  case $(label "$node" khaos.node) in
    manager) fqdn=$node.ctl.h$HOST_ID.$DNS_DOMAIN ;;
    *)       fqdn=$node.h$HOST_ID.$DNS_DOMAIN ;;    # khaos nodes, and ctl.h<ID>
  esac
  for _ in {1..20}; do
    docker exec "$node" getent hosts "$fqdn" >/dev/null 2>&1 && return 0
    rc=$?; (( rc == 126 || rc == 127 )) && return 0   # image without getent: can't check, don't wait
    sleep 0.5
  done
  warn "$fqdn doesn't resolve yet — check the $DNS_CONTAINER container"
}

# --- public keys
KEYS=()
add_keys_from() {   # add_keys_from TEXT  — validate and collect one or more key lines
  local line n=0
  while IFS= read -r line; do
    line=${line%$'\r'}
    [[ -z $line || $line == \#* ]] && continue
    [[ $line =~ ^(ssh-(ed25519|rsa|dss)|ecdsa-sha2-nistp(256|384|521)|sk-(ssh-ed25519|ecdsa-sha2-nistp256)@openssh\.com)\ [A-Za-z0-9+/]+=*( .*)?$ ]] \
      || die "not a public key: '${line:0:50}...'"
    KEYS+=("$line"); n=$((n + 1))
  done <<<"$1"
  (( n > 0 )) || die "no public keys found in the given input"
}
fetch_github_keys() {
  command -v curl >/dev/null || die "curl is needed for --github"
  local keys
  keys=$(curl -fsSL "https://github.com/$1.keys") || die "could not fetch keys for GitHub user '$1'"
  [[ -n $keys ]] || die "GitHub user '$1' has no public keys"
  add_keys_from "$keys"
}

write_keys() {   # write_keys NAME USER APPEND(0|1) FROM
  local name=$1 user=$2 append=$3 from=$4
  local dir=$NODES_DIR/$name/authorized_keys file tmp k
  file=$dir/$user
  mkdir -p "$dir"; chmod 755 "$STATE_DIR" "$NODES_DIR" "$NODES_DIR/$name" "$dir"
  tmp=$(mktemp "$dir/.keys.XXXXXX")
  {
    if [[ $append == 1 && -f $file ]]; then cat "$file"; fi
    for k in "${KEYS[@]}"; do
      if [[ -n $from ]]; then printf 'from="%s" %s\n' "$from" "$k"; else printf '%s\n' "$k"; fi
    done
  } | awk 'NF && !seen[$0]++' >"$tmp"
  chmod 644 "$tmp"
  mv -f "$tmp" "$file"
}

node_no_proxy() { echo ".$DNS_DOMAIN,$KHAOS_PREFIX.0.0/16,$CTRL_PREFIX.0.0/16,localhost,127.0.0.1"; }

key_count() { local f=$1; if [[ -f $f ]]; then grep -c . "$f" || true; else echo 0; fi; }   # grep -c says 0 too

CTRL=ctl                                  # this host's one controller
ctl_ip() { echo "$CTRL_PREFIX.$1.3"; }     # ...always at .3, on every host
MGR=nodemgr
mgr_ip() { echo "$CTRL_PREFIX.$1.4"; }     # every host's node manager is at .4 (other hosts rely on it)

# prepare_keys NAME USER FROM — the node's authorized keys: the new ones (KEYS), or the
# existing file (renamed if the login user changed); and its host-key directory
prepare_keys() {
  local name=$1 user=$2 from=$3 akdir=$NODES_DIR/$1/authorized_keys existing=""
  if (( ${#KEYS[@]} )); then
    write_keys "$name" "$user" 0 "$from"
    find "$akdir" -maxdepth 1 -type f ! -name "$user" ! -name '.*' -delete
  else
    [[ -d $akdir ]] && existing=$(find "$akdir" -maxdepth 1 -type f ! -name '.*' | head -n1)
    [[ -n $existing ]] || die "no SSH keys given — use --key, --key-file or --github"
    [[ -z $from ]] || warn "--from only applies to keys given in this command; existing keys unchanged"
    [[ $(basename "$existing") == "$user" ]] || mv -f "$existing" "$akdir/$user"
    log "keeping existing keys"
  fi
  mkdir -p "$NODES_DIR/$name/hostkeys"; chmod 700 "$NODES_DIR/$name/hostkeys"
}

RUN_ARGS=()
proxy_env() {   # proxy_env URL — the node's HTTP(S) proxy settings, into RUN_ARGS
  local np; np=$(node_no_proxy)
  RUN_ARGS+=(-e "HTTP_PROXY=$1" -e "HTTPS_PROXY=$1" -e "http_proxy=$1" -e "https_proxy=$1"
             -e "NO_PROXY=$np" -e "no_proxy=$np")
}

start_node() {   # start_node NAME IMAGE [CMD...] — docker run RUN_ARGS; wait for its host key; DNS; info
  local name=$1 image=$2; shift 2
  docker run "${RUN_ARGS[@]}" "$image" "$@" >/dev/null
  exec 8>&-   # the volume lock, if node add took it: the node's labels record its volumes now
  local pub=$NODES_DIR/$name/hostkeys/ssh_host_ed25519_key.pub
  for _ in $(seq 1 30); do
    [[ -f $pub ]] && break
    if [[ $(docker inspect -f '{{.State.Running}}' "$name") != true ]]; then
      docker logs --tail 20 "$name" >&2 || true
      die "$name stopped during start-up (logs above)"
    fi
    sleep 0.5
  done
  [[ -f $pub ]] || warn "host key not generated yet — check 'docker logs $name'"
  refresh_dns "$name"
  echo
  cmd_info "$name"
}

# copy_home NAME DATA — a node from before persistent homes: copy its home out once,
# before it's replaced, so its logins and files survive. Best effort.
copy_home() {
  local name=$1 data=$2 olduser
  olduser=$(label "$name" khaos.ssh-user)
  mkdir -p "$data/home"; chmod 700 "$data"
  if [[ -n $olduser ]] && docker cp "$name:/home/$olduser/." "$data/home/" >/dev/null 2>&1; then
    log "copied $name's home (/home/$olduser) to $data/home"
  else
    warn "couldn't copy $name's home — it starts empty"
  fi
}

# ---------------------------------------------------------- volumes, mounts --
# docs/specs/node-volumes.md. Three kinds of mount on khaos nodes (never
# on ctl or the node manager): managed volumes ($VOL_DIR/<V>/data, at /workspace/data
# with --workspace or at /mounts/<name> with --volume), tmpfs, and host folders under
# MOUNT_ROOTS (host only). The node's labels are the only record of them:
#   khaos.workspace=V  khaos.volumes=V:DST:MODE,...  khaos.mounts=SRC:DST:MODE,...
#   khaos.tmpfs=DST:SIZE,...
# The character rules keep ',' and ':' out of every name and path, so they're safe there.

MOUNT_MAX=16                               # every kind together, per node
WS_DST=/workspace/data                     # the workspace volume's fixed target
MOUNT_DENY=(/ /etc /usr /bin /sbin /lib /lib32 /lib64 /libx32 /boot /dev /proc /sys
            /run /var/run /var/lib/docker /root)   # + $STATE_DIR and khaos.conf's folder

path_nests() {   # path_nests A B — the same path, or one inside the other (by component)
  [[ $1 == "$2" || $1 == "$2"/* || $2 == "$1"/* ]]
}

valid_vol() {
  [[ ${1:-} =~ ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$ ]] \
    || die "invalid volume name '${1:-}' (lowercase letters, digits and '-')"
}
vol_ok() {   # vol_ok V — V exists: its data/ is a real folder, nothing on the way a symlink
  valid_vol "$1"
  [[ ! -L $VOL_DIR && ! -L $VOL_DIR/$1 && ! -L $VOL_DIR/$1/data && -d $VOL_DIR/$1/data ]] \
    || die "no volume '$1' — create it first: volume create $1"
}
# create, remove and node add (from its checks until docker run has returned) share it
vol_lock() {
  mkdir -p "$VOL_DIR"; chmod 700 "$VOL_DIR"
  exec 8>"$VOL_DIR/.lock"; flock 8
}

check_target() {   # check_target OPTION DST — mounts land only in /mounts/<name>
  local n=""
  [[ $2 != "$WS_DST" ]] || die "$1: target '$2' is the workspace volume's — use --workspace V"
  if [[ $2 =~ ^/mounts/([A-Za-z0-9._@+-]{1,64})$ ]]; then n=${BASH_REMATCH[1]}; fi
  [[ -n $n && $n != . && $n != .. ]] \
    || die "$1: bad target '$2' — only /mounts/<name> (name: 1-64 of A-Z a-z 0-9 . _ @ + -, not . or ..)"
}
check_mode() { [[ $2 == ro || $2 == rw ]] || die "$1: bad mode '$2' — ro or rw"; }
check_src() {   # host folder syntax: absolute, plain characters, no . / .. / '//' / trailing /
  local c parts=()
  [[ $1 =~ ^/[A-Za-z0-9._/@+-]+$ && $1 != *//* && $1 != */ ]] \
    || die "--mount: bad host folder '$1' — an absolute path of A-Z a-z 0-9 . _ / @ + -, no '//', no trailing /"
  IFS=/ read -ra parts <<<"${1#/}"
  for c in "${parts[@]}"; do
    [[ $c != . && $c != .. ]] || die "--mount: bad host folder '$1' — no . or .. in it"
  done
}
size_bytes() {   # size_bytes WHAT SIZE -> bytes (SIZE like 64m); call as $(...) || exit 1
  [[ $2 =~ ^([1-9][0-9]{0,5})([kmg])$ ]] || die "$1: bad size '$2' — 1-999999 and k, m or g, e.g. 64m"
  local n=${BASH_REMATCH[1]}
  case ${BASH_REMATCH[2]} in
    k) echo $(( n << 10 )) ;;
    m) echo $(( n << 20 )) ;;
    g) echo $(( n << 30 )) ;;
  esac
}
colons() { local c=${1//[^:]/}; echo "${#c}"; }
ro_opt() { if [[ $1 == ro ]]; then echo ,readonly; fi; }   # the --mount option for MODE

TAG_MAX=16                                 # tags per node
valid_tag() {
  [[ ${1:-} =~ ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$ ]] \
    || die "invalid tag '${1:-}' (lowercase letters, digits and '-')"
}
norm_tags() {   # norm_tags "a,b" "a" -> "a,b": each checked; sorted, no duplicates
  local a t parts tl=()
  for a in "$@"; do
    IFS=, read -ra parts <<<"$a,"
    for t in "${parts[@]}"; do valid_tag "$t"; tl+=("$t"); done
  done
  (( ${#tl[@]} )) || return 0
  mapfile -t tl < <(printf '%s\n' "${tl[@]}" | sort -u)
  (( ${#tl[@]} <= TAG_MAX )) || die "${#tl[@]} tags — at most $TAG_MAX per node"
  (IFS=,; echo "${tl[*]}")
}

conf_host() {   # khaos.conf's real path on the host (in the manager: from its label)
  if [[ -n ${NODEMGR:-} ]]; then label "$MGR" khaos.conf 2>/dev/null || true
  else readlink -f "$CONF"; fi
}
deny_hit() {   # deny_hit PATH — prints the protected path PATH is, is under, or contains
  local e c; c=$(conf_host)
  for e in "${MOUNT_DENY[@]}" "$STATE_DIR" "$(realpath -m -- "$STATE_DIR")" ${c:+"$(dirname "$c")"}; do
    [[ $e == / ]] || e=${e%/}
    if [[ $e == / ]]; then
      [[ $1 != / ]] || { echo /; return 0; }   # '/' only matches itself
    elif path_nests "$1" "$e"; then
      echo "$e"; return 0
    fi
  done
  return 1
}

node_mounts() {   # every khaos node (running or stopped): NAME|WORKSPACE|VOLUMES|MOUNTS
  local ids
  ids=$(docker ps -aq --filter label=khaos.node=khaos)
  [[ -n $ids ]] || return 0
  # shellcheck disable=SC2086 # one ID per word
  { docker inspect -f '{{.Name}}|{{index .Config.Labels "khaos.workspace"}}|{{index .Config.Labels "khaos.volumes"}}|{{index .Config.Labels "khaos.mounts"}}' $ids || true; } \
    | sed 's,^/,,' | sort
}
vol_users() {   # vol_users V NODE_MOUNTS — "a(ws),b": the nodes using V (labels are the record)
  local v=$1 n ws vols mn e users=()
  while IFS='|' read -r n ws vols mn; do
    [[ -n $n ]] || continue
    if [[ $ws == "$v" ]]; then users+=("$n(ws)"); continue; fi
    for e in ${vols//,/ }; do
      if [[ $e == "$v":* ]]; then users+=("$n"); break; fi
    done
  done <<<"$2"
  (IFS=,; echo "${users[*]}")
}

volume_create() {
  local v=${1:-} owner=1000:1000 mode=2770; valid_vol "$v"; shift
  while (( $# )); do
    case $1 in
      --owner) owner=${2:?--owner needs UID:GID}; shift 2 ;;
      --mode)  mode=${2:?--mode needs a mode}; shift 2 ;;
      *)       die "unknown option '$1'" ;;
    esac
  done
  [[ $owner =~ ^[0-9]{1,10}:[0-9]{1,10}$ ]] || die "--owner: numeric UID:GID, e.g. 1000:1000 (got '$owner')"
  [[ $mode =~ ^[0-7]{3,4}$ ]] || die "--mode: 3 or 4 octal digits, e.g. 2770 (got '$mode')"
  vol_lock
  local dir=$VOL_DIR/$v
  [[ ! -e $dir && ! -L $dir ]] || die "volume '$v' exists (owner and mode aren't changed; remove it and create it again)"
  if ! { mkdir -m 700 "$dir" && mkdir "$dir/data" && chown "$owner" "$dir/data" && chmod "$mode" "$dir/data"; }; then
    rm -rf -- "$dir"
    die "couldn't create volume '$v'"
  fi
  log "volume $v: $dir/data ($owner, $mode) — on a node: --workspace $v, or --volume $v:/mounts/<name>"
}

volume_list() {
  printf '%-24s %-12s %-5s %-7s %s\n' NAME OWNER MODE SIZE USED-BY
  [[ -d $VOL_DIR && ! -L $VOL_DIR ]] || return 0
  local d v nm users
  nm=$(node_mounts)
  for d in "$VOL_DIR"/*; do
    v=${d##*/}
    [[ -d $d && ! -L $d && -d $d/data && ! -L $d/data && $v =~ ^[a-z0-9-]+$ ]] || continue
    users=$(vol_users "$v" "$nm")
    printf '%-24s %-12s %-5s %-7s %s\n' "$v" "$(stat -c %u:%g "$d/data")" "$(stat -c %a "$d/data")" \
      "$(du -sh "$d/data" | cut -f1)" "${users:--}"
  done
}

volume_remove() {
  local v=${1:-}; valid_vol "$v"; shift
  (( $# == 0 )) || die "unknown option '$1'"
  vol_lock
  local dir=$VOL_DIR/$v users
  [[ -d $dir && ! -L $dir ]] || die "no volume '$v'"
  users=$(vol_users "$v" "$(node_mounts)")
  [[ -z $users ]] || die "volume '$v' is used by ${users//,/, } (running or stopped) — remove those nodes, or --replace them without it"
  rm -rf -- "$dir"
  log "volume $v removed, with its data"
}

cmd_volume() {
  local sub=${1:-}; (( $# )) && shift
  case $sub in
    create) volume_create "$@" ;;
    list)   (( $# == 0 )) || die "usage: $0 volume list"; volume_list ;;
    remove) volume_remove "$@" ;;
    *)      die "usage: $0 volume create V [--owner UID:GID] [--mode MODE]  |  $0 volume list  |  $0 volume remove V" ;;
  esac
}

# ws_guard DATA die|move — Docker makes the workspace volume's mount point in the node's
# own workspace folder, DATA/workspace/data, which the node controls. It must be a real
# folder (or absent). Before anything changed: die. After the old container is gone (it
# could have changed it in between): move it aside and go on, so the node doesn't stay down.
ws_guard() {
  local p=$1/workspace/data moved
  [[ -L $p || ( -e $p && ! -d $p ) ]] || return 0
  [[ $2 == move ]] || die "$p is a symlink or not a folder — the workspace volume's mount point must be a folder; fix it in the node (rm /workspace/data) or on the host"
  moved=$p.moved-$(date +%Y%m%d%H%M%S)
  mv -T -- "$p" "$moved"
  warn "$p was a symlink or not a folder: moved it to $moved"
}

host_roots() {   # the host folders the manager actually has (its label), one per line
  local r; r=$(label "$MGR" khaos.mount-roots 2>/dev/null || true)
  [[ -z $r ]] || tr , '\n' <<<"$r"
}

# host_folder_ok NODE SRC MODE NODE_MOUNTS — may NODE mount host folder SRC (MODE)? In the
# manager, before anything changes; also for host mounts kept on --replace.
host_folder_ok() {
  local node=$1 src=$2 mode=$3 roots=() r under=0 real hit n ws vols mn e osrc omode
  check_src "$src"
  mapfile -t roots < <(host_roots)
  (( ${#roots[@]} )) || die "--mount: no host folders on this host (MOUNT_ROOTS in khaos.conf is empty, or the node manager hasn't been restarted since)"
  real=$(realpath -e -- "$src" 2>/dev/null || true)
  [[ $real == "$src" ]] || die "--mount: '$src' doesn't exist, or there's a symlink in its path — give the real path"
  for r in "${roots[@]}"; do
    if [[ $src == "$r" || $src == "$r"/* ]]; then under=1; fi
  done
  (( under )) || die "--mount: '$src' isn't under MOUNT_ROOTS (${roots[*]})"
  [[ -d $src && ! -L $src ]] || die "--mount: '$src' isn't a folder (only folders: no files, sockets, devices or FIFOs)"
  if hit=$(deny_hit "$src"); then die "--mount: '$src' is, is under or contains $hit — never mounted"; fi
  # no node may write into a folder above (or below) another node's mount
  while IFS='|' read -r n ws vols mn; do
    [[ -n $n && $n != "$node" ]] || continue
    for e in ${mn//,/ }; do
      osrc=${e%%:*} omode=${e##*:}
      if path_nests "$src" "$osrc" && [[ $omode == rw || $mode == rw ]]; then
        die "--mount: '$src' ($mode) nests with $n's host folder $osrc ($omode) — a folder that's mounted rw can't be inside or above another mount"
      fi
    done
  done <<<"$4"
}

# Per kind, from 'node add': what was given (raw), whether it was cleared (--no-X)
M_WS="" M_VOLS=() M_MNTS=() M_TMPS=()
M_SET_WS=0 M_SET_VOLS=0 M_SET_MNTS=0 M_SET_TMPS=0     # 1 = given, 2 = cleared
MOUNT_ARGS=() MOUNT_LABELS=() MOUNT_WS=""

mount_kind() {   # mount_kind KIND -> its options: "--workspace --no-workspace", ...
  case $1 in
    WS)   echo "--workspace --no-workspace" ;;
    VOLS) echo "--volume --no-volumes" ;;
    MNTS) echo "--mount --no-mounts" ;;
    TMPS) echo "--tmpfs --no-tmpfs" ;;
  esac
}
mount_opt() {   # mount_opt KIND(WS|VOLS|MNTS|TMPS) given|clear — one option of that kind seen
  local var=M_SET_$1 want=1 opts
  [[ $2 == clear ]] && want=2
  opts=$(mount_kind "$1")
  if [[ ${!var} != 0 && ${!var} != "$want" ]]; then
    die "${opts% *} and ${opts#* } can't be used together"
  fi
  [[ $1 != WS || $want != 1 || ${!var} == 0 ]] || die "--workspace: at most once"
  printf -v "$var" %s "$want"
}

# mount_plan NAME EXISTS REPLACE — the node's resulting mounts (new, cleared, or kept from
# the old container's labels), all checked here, before anything changes. Sets
# MOUNT_ARGS (docker run), MOUNT_LABELS, MOUNT_WS; holds the volume lock if volumes are used.
mount_plan() {
  local name=$1 exists=$2 replace=$3 k
  MOUNT_ARGS=() MOUNT_LABELS=() MOUNT_WS=""
  for k in WS VOLS MNTS TMPS; do
    k=M_SET_$k
    [[ ${!k} != 2 || $replace == 1 ]] || { k=$(mount_kind "${k#M_SET_}"); die "${k#* } only with --replace"; }
  done
  [[ $M_SET_MNTS != 1 || $TRUST == host ]] || die "--mount (host folders) only from the host itself"

  local ws=$M_WS vols=("${M_VOLS[@]}") mnts=("${M_MNTS[@]}") tmps=("${M_TMPS[@]}") old
  if [[ $exists == 1 ]]; then   # --replace: what isn't given or cleared is kept
    if [[ $M_SET_WS == 0 ]]; then ws=$(label "$name" khaos.workspace); fi
    if [[ $M_SET_VOLS == 0 ]]; then old=$(label "$name" khaos.volumes); IFS=, read -ra vols <<<"$old"; fi
    if [[ $M_SET_MNTS == 0 ]]; then old=$(label "$name" khaos.mounts);  IFS=, read -ra mnts <<<"$old"; fi
    if [[ $M_SET_TMPS == 0 ]]; then old=$(label "$name" khaos.tmpfs);   IFS=, read -ra tmps <<<"$old"; fi
  fi
  [[ $M_SET_WS != 2 ]] || ws=""

  local total=$(( ${#vols[@]} + ${#mnts[@]} + ${#tmps[@]} )) dsts=() e v dst mode src size bytes max nm
  [[ -z $ws ]] || total=$(( total + 1 ))
  (( total <= MOUNT_MAX )) || die "$total mounts — at most $MOUNT_MAX per node"
  if [[ -n $ws || ${#vols[@]} != 0 ]]; then vol_lock; fi   # until docker run has returned
  local lv=() lm=() lt=()

  if [[ -n $ws ]]; then
    vol_ok "$ws"
    MOUNT_WS=$ws
    MOUNT_ARGS+=(--mount "type=bind,src=$VOL_DIR/$ws/data,dst=$WS_DST,bind-propagation=rprivate")
    MOUNT_LABELS+=(--label "khaos.workspace=$ws")
  fi
  for e in "${vols[@]}"; do
    [[ $(colons "$e") =~ ^[12]$ ]] || die "--volume: '$e' — V:DST or V:DST:ro|rw"
    IFS=: read -r v dst mode <<<"$e"; mode=${mode:-rw}
    vol_ok "$v"; check_target --volume "$dst"; check_mode --volume "$mode"
    [[ " ${dsts[*]} " != *" $dst "* ]] || die "--volume: target $dst is used twice"
    dsts+=("$dst"); lv+=("$v:$dst:$mode")
    MOUNT_ARGS+=(--mount "type=bind,src=$VOL_DIR/$v/data,dst=$dst$(ro_opt "$mode"),bind-propagation=rprivate")
  done
  if (( ${#tmps[@]} )); then max=$(size_bytes TMPFS_MAX "$TMPFS_MAX") || exit 1; fi
  for e in "${tmps[@]}"; do
    [[ $(colons "$e") =~ ^[01]$ ]] || die "--tmpfs: '$e' — DST or DST:SIZE"
    IFS=: read -r dst size <<<"$e"; size=${size:-64m}
    check_target --tmpfs "$dst"
    bytes=$(size_bytes --tmpfs "$size") || exit 1
    (( bytes <= max )) || die "--tmpfs: $size is more than TMPFS_MAX ($TMPFS_MAX)"
    [[ " ${dsts[*]} " != *" $dst "* ]] || die "--tmpfs: target $dst is used twice"
    dsts+=("$dst"); lt+=("$dst:$size")
    MOUNT_ARGS+=(--mount "type=tmpfs,dst=$dst,tmpfs-size=$bytes,tmpfs-mode=1777")
  done
  if (( ${#mnts[@]} )); then nm=$(node_mounts); fi
  for e in "${mnts[@]}"; do
    [[ $(colons "$e") =~ ^[12]$ ]] || die "--mount: '$e' — SRC:DST or SRC:DST:ro|rw"
    IFS=: read -r src dst mode <<<"$e"; mode=${mode:-ro}
    check_src "$src"; check_target --mount "$dst"; check_mode --mount "$mode"
    [[ " ${dsts[*]} " != *" $dst "* ]] || die "--mount: target $dst is used twice"
    if [[ $M_SET_MNTS == 0 ]]; then   # kept from the old container: checked again, all of it
      ( host_folder_ok "$name" "$src" "$mode" "$nm" ) \
        || die "$name's host folder $src (kept on --replace) doesn't pass the checks any more — --replace with --no-mounts, or fix it on the host"
    else
      host_folder_ok "$name" "$src" "$mode" "$nm"
    fi
    dsts+=("$dst"); lm+=("$src:$dst:$mode")
    MOUNT_ARGS+=(--mount "type=bind,src=$src,dst=$dst$(ro_opt "$mode"),bind-propagation=rprivate,bind-recursive=disabled")
  done
  if (( ${#lv[@]} )); then MOUNT_LABELS+=(--label "khaos.volumes=$(IFS=,; echo "${lv[*]}")"); fi
  if (( ${#lm[@]} )); then MOUNT_LABELS+=(--label "khaos.mounts=$(IFS=,; echo "${lm[*]}")"); fi
  if (( ${#lt[@]} )); then MOUNT_LABELS+=(--label "khaos.tmpfs=$(IFS=,; echo "${lt[*]}")"); fi
  return 0
}

# ----------------------------------------------------------- credentials --
# docs/specs/credentials.md. A store per host, in the manager:
# $CRED_DIR/<provider> ("VAR=value"), <provider>.meta (set=, by=, and its scope: tag=,
# nodes= — which nodes get it), and what each node was given, $CRED_DIR/nodes/<node>
# ("provider fingerprint" lines). A node gets a provider when it's stored, the node's
# khaos.creds label wants it, and the node is in its scope.
# Long-lived credentials only (tokens, API keys): nothing in a node refreshes them, so
# copies on many nodes and hosts can't invalidate each other. A node gets them as
# ~/.config/khaos/creds.env (export lines, sourced by login shells), written with
# 'docker exec' as its login user from stdin: a secret is never in any argv or a
# container's environment. In the manager the value comes in KHAOS_CRED_VALUE, which
# nodemgr-run sets (it takes '--value V' off the command line).

CRED_PROVIDERS=(claude copilot codex gemini github)
CRED_VALUE_RE='^[A-Za-z0-9._~+/=-]{8,4096}$'
# in the node, as its login user: the file from stdin, replaced in one step; or removed
# shellcheck disable=SC2016 # expanded by the node's sh
CRED_WRITE='set -e; umask 077; h=$(getent passwd "$(id -u)" | cut -d: -f6); d=$h/.config/khaos
mkdir -p "$d"; cat >"$d/.creds.env.new"; mv -f "$d/.creds.env.new" "$d/creds.env"'
# Codex takes an API key only from its own login (~/.codex/auth.json), not from the
# environment: 'codex login --with-api-key' (the key on stdin) when a node gets it,
# 'codex logout' when it no longer does (only a login khaos made: the node's record says
# so). Only where there is a codex. umask: 'docker exec' starts with 0000.
CODEX_LOGIN='command -v codex >/dev/null 2>&1 || exit 0; umask 077; codex login --with-api-key >/dev/null 2>&1'
CODEX_LOGOUT='command -v codex >/dev/null 2>&1 || exit 0; codex logout >/dev/null 2>&1 || true'
# shellcheck disable=SC2016 # expanded by the node's sh
CRED_CLEAR='h=$(getent passwd "$(id -u)" | cut -d: -f6); rm -f "$h/.config/khaos/creds.env"'

valid_provider() {
  [[ " ${CRED_PROVIDERS[*]} " == *" ${1:-} "* && -n ${1:-} ]] \
    || die "unknown provider '${1:-}' — one of: ${CRED_PROVIDERS[*]}"
}
cred_var() {   # cred_var PROVIDER VALUE -> the environment variable it goes into
  case $1 in
    claude)
      case $2 in
        sk-ant-oat*) echo CLAUDE_CODE_OAUTH_TOKEN ;;
        sk-ant-api*) echo ANTHROPIC_API_KEY ;;
        *) die "claude: not a token from 'claude setup-token' (sk-ant-oat...) or an API key (sk-ant-api...)" ;;
      esac ;;
    copilot)
      [[ $2 != ghp_* ]] || die "copilot: classic tokens (ghp_...) don't work — use a fine-grained token (github_pat_...) with the 'Copilot Requests' permission"
      echo COPILOT_GITHUB_TOKEN ;;
    codex)
      [[ $2 =~ ^[A-Za-z0-9_-]+$ ]] || die "codex: an OpenAI API key has only letters, digits, - and _"
      echo OPENAI_API_KEY ;;
    gemini) echo GEMINI_API_KEY ;;
    github)
      # long-lived only: ghu_/ghs_ (apps' tokens) expire within hours, ghr_ refreshes them
      case $2 in
        github_pat_*|ghp_*|gho_*) echo GH_TOKEN ;;
        *) die "github: not a personal access token (github_pat_... or ghp_...) or a 'gh auth token' (gho_...)" ;;
      esac ;;
  esac
}
cred_stored() {   # is anything in the store?
  local p
  for p in "${CRED_PROVIDERS[@]}"; do [[ -f $CRED_DIR/$p ]] && return 0; done
  return 1
}
fingerprint() { printf '%s' "$1" | sha256sum | cut -c1-12; }

norm_creds() {   # norm_creds all|none|P[,P...] -> all, none, or the providers sorted
  local p parts pl=()
  case $1 in all|none) echo "$1"; return ;; esac
  IFS=, read -ra parts <<<"$1,"
  for p in "${parts[@]}"; do
    [[ -n $p && " ${CRED_PROVIDERS[*]} " == *" $p "* ]] \
      || die "--creds: all, none, or providers from: $(IFS=,; echo "${CRED_PROVIDERS[*]}") (got '$1')"
    pl+=("$p")
  done
  mapfile -t pl < <(printf '%s\n' "${pl[@]}" | sort -u)
  (IFS=,; echo "${pl[*]}")
}
cred_wants() {   # cred_wants LABEL PROVIDER — does a node with khaos.creds=LABEL get it?
  case ${1:-all} in
    all)  return 0 ;;
    none) return 1 ;;
    *)    [[ ,$1, == *,$2,* ]] ;;
  esac
}

cred_lock() {
  mkdir -p "$CRED_DIR/nodes"; chmod 700 "$CRED_DIR"
  [[ ! -L $CRED_DIR && ! -L $CRED_DIR/nodes ]] || die "$CRED_DIR: a symlink — not using it"
  exec 7>"$CRED_DIR/.lock"; flock 7
}

# Which nodes: --tag T (nodes with that tag) and --nodes LIST (node names or globs —
# '*' any characters, '?' one — comma-separated; a node matching any of them); both
# given: both must match. On 'cred set' it's the provider's scope, kept in the store;
# on push/clear, the nodes acted on now. Sets SEL_TAG and SEL_NODES.
SEL_TAG="" SEL_NODES=""
NODES_MAX=32
sel_opt() {   # sel_opt OPTION VALUE
  case $1 in
    --tag)
      [[ -z $SEL_TAG ]] || die "--tag: once"
      valid_tag "$2"; SEL_TAG=$2 ;;
    --nodes)
      [[ -z $SEL_NODES ]] || die "--nodes: once (several: --nodes a,b,web-*)"
      SEL_NODES=$(norm_nodes "$2") || exit 1 ;;
  esac
}
norm_nodes() {   # norm_nodes LIST -> its names/globs, checked, duplicates dropped (order kept)
  local p parts out=() seen=,
  IFS=, read -ra parts <<<"$1,"
  (( ${#parts[@]} )) || die "--nodes: node names or globs, comma-separated (got '$1')"
  for p in "${parts[@]}"; do
    [[ $p =~ ^[a-z0-9*?-]{1,63}$ ]] \
      || die "--nodes: node names or globs (lowercase letters, digits, '-', and '*' or '?'), comma-separated (got '$1')"
    [[ $seen == *,"$p",* ]] || { out+=("$p"); seen+="$p,"; }
  done
  (( ${#out[@]} <= NODES_MAX )) || die "--nodes: at most $NODES_MAX names or globs"
  (IFS=,; echo "${out[*]}")
}
in_scope() {   # in_scope NAME TAGS TAG NODES — is the node (with TAGS) picked by TAG and NODES?
  if [[ -n $3 && ,$2, != *,"$3",* ]]; then return 1; fi
  [[ -n $4 ]] || return 0
  local g gs; IFS=, read -ra gs <<<"$4"
  # shellcheck disable=SC2053 # a glob, on purpose
  for g in "${gs[@]}"; do [[ $1 == $g ]] && return 0; done
  return 1
}
# scope_nodes P -> P's stored --nodes. A scope stored by the --applies-to of before
# (re=) matches no node — never every node — until P is set again
SCOPE_STALE='!applies-to'
scope_nodes() {
  if [[ -n $(meta_get "$1" re) ]]; then echo "$SCOPE_STALE"; else meta_get "$1" nodes; fi
}
cred_nodes() {   # khaos nodes (running or stopped) that the selection picks, one per line
  local n tags
  while IFS='|' read -r n tags; do
    [[ -n $n ]] || continue
    if in_scope "$n" "$tags" "$SEL_TAG" "$SEL_NODES"; then echo "$n"; fi
  done < <(docker ps -a --filter label=khaos.node=khaos --format '{{.Names}}|{{.Label "khaos.tags"}}' | sort)
}
meta_get() { sed -n "s/^$2=//p" "$CRED_DIR/$1.meta" 2>/dev/null || true; }   # meta_get PROVIDER KEY

# cred_push_node NAME — give a running khaos node the stored credentials it gets (its
# khaos.creds label, each provider's scope); with none, its file is removed. Prints one
# line; fails if the node is stopped or 'docker exec' fails. The caller holds the lock.
had_codex() { awk '$1 == "codex" {f=1} END {exit !f}' "$CRED_DIR/nodes/$1" 2>/dev/null; }
cred_push_node() {
  local name=$1 user want tags p var val fp content="" got=() rec="" codex=""
  if [[ $(docker inspect -f '{{.State.Running}}' "$name" 2>/dev/null) != true ]]; then
    echo "  $name: not running — skipped"; return 1
  fi
  user=$(label "$name" khaos.ssh-user); want=$(label "$name" khaos.creds); tags=$(label "$name" khaos.tags)
  for p in "${CRED_PROVIDERS[@]}"; do
    cred_wants "$want" "$p" && [[ -f $CRED_DIR/$p ]] || continue
    in_scope "$name" "$tags" "$(meta_get "$p" tag)" "$(scope_nodes "$p")" || continue
    IFS='=' read -r var val <"$CRED_DIR/$p"
    content+="export $var='$val'"$'\n'
    fp=$(fingerprint "$val"); got+=("$p"); rec+="$p $fp"$'\n'
    [[ $p != codex ]] || codex=$val
  done
  if (( ${#got[@]} )); then
    printf '# khaos: credentials, written by the node manager (cred push) — changes here are overwritten\n%s' "$content" \
      | docker exec -i -u "$user" -w / "$name" sh -c "$CRED_WRITE" \
      || { echo "  $name: failed to write ~/.config/khaos/creds.env"; return 1; }
  else
    docker exec -u "$user" -w / "$name" sh -c "$CRED_CLEAR" \
      || { echo "  $name: failed to remove ~/.config/khaos/creds.env"; return 1; }
  fi
  if [[ -n $codex ]]; then
    printf '%s\n' "$codex" | docker exec -i -u "$user" -w / "$name" sh -c "$CODEX_LOGIN" \
      || { echo "  $name: 'codex login --with-api-key' failed"; return 1; }
  elif had_codex "$name"; then
    docker exec -u "$user" -w / "$name" sh -c "$CODEX_LOGOUT" || true
  fi
  if (( ${#got[@]} )); then
    printf '%s' "$rec" >"$CRED_DIR/nodes/$name"
    echo "  $name: ${got[*]}"
  else
    rm -f "$CRED_DIR/nodes/$name"
    if [[ $want == none ]]; then echo "  $name: none (--creds none)"; else echo "  $name: none"; fi
  fi
}
cred_push() {   # cred_push — every node the selection picks; fails if any failed
  local n rc=0 any=0
  while IFS= read -r n; do
    [[ -n $n ]] || continue
    any=1
    cred_push_node "$n" || rc=1
  done < <(cred_nodes)
  (( any )) || echo "  (no khaos nodes${SEL_TAG:+ tagged $SEL_TAG}${SEL_NODES:+ named $SEL_NODES})"
  return "$rc"
}

cred_set() {
  local p=${1:-} value=${KHAOS_CRED_VALUE:-} var; valid_provider "$p"; shift
  while (( $# )); do
    case $1 in
      --tag|--nodes) sel_opt "$1" "${2?$1 needs a value}"; shift 2 ;;
      --value) die "--value is read by the node manager's gate (nodemgr-run) — run this through khaos-nodes.sh" ;;
      *) die "unknown option '$1'" ;;
    esac
  done
  [[ -n $value ]] || die "no value — give it at the prompt, or with --value-file FILE (- for stdin)"
  [[ $value =~ $CRED_VALUE_RE ]] || die "$p: that doesn't look like a token or key (8-4096 of A-Z a-z 0-9 . _ ~ + / = -)"
  var=$(cred_var "$p" "$value") || exit 1
  trust_lock; cred_lock   # this order everywhere: node add holds the first, then takes the second
  printf '%s=%s\n' "$var" "$value" >"$CRED_DIR/.$p.new"; chmod 600 "$CRED_DIR/.$p.new"
  printf 'set=%s\nby=%s\ntag=%s\nnodes=%s\n' "$(date -Is)" "${KHAOS_CLIENT:-?}" "$SEL_TAG" "$SEL_NODES" >"$CRED_DIR/.$p.meta.new"
  # kept until the trust groups are checked with the new value and scope
  local f; for f in "$p" "$p.meta"; do
    if [[ -f $CRED_DIR/$f ]]; then cp -p "$CRED_DIR/$f" "$CRED_DIR/.$f.old"; else rm -f "$CRED_DIR/.$f.old"; fi
  done
  mv -f "$CRED_DIR/.$p.new" "$CRED_DIR/$p"
  mv -f "$CRED_DIR/.$p.meta.new" "$CRED_DIR/$p.meta"
  if ! trust_check_all; then
    for f in "$p" "$p.meta"; do
      if [[ -f $CRED_DIR/.$f.old ]]; then mv -f "$CRED_DIR/.$f.old" "$CRED_DIR/$f"; else rm -f "$CRED_DIR/$f"; fi
    done
    die "$p not stored: with $(scope_text "$SEL_TAG" "$SEL_NODES") it would give members of a trust group different credentials"
  fi
  rm -f "$CRED_DIR/.$p.old" "$CRED_DIR/.$p.meta.old"
  log "$p stored on host $HOST_ID ($var, fingerprint $(fingerprint "$value"), for $(scope_text "$SEL_TAG" "$SEL_NODES")); the nodes now have:"
  SEL_TAG="" SEL_NODES=""   # every node: the new scope may also take it away from some
  cred_push
}
scope_text() {   # scope_text TAG NODES -> "every node", "nodes tagged T", ...
  local t=""
  [[ $2 != "$SCOPE_STALE" ]] || { echo "no node (its scope was set with --applies-to: set it again)"; return; }
  [[ -z $1 ]] || t="tagged $1"
  [[ -z $2 ]] || t="${t:+$t and }named ${2//,/ or }"
  if [[ -n $t ]]; then echo "nodes $t"; else echo "every node"; fi
}

cred_remove() {
  local p=${1:-}; valid_provider "$p"; shift
  (( $# == 0 )) || die "unknown option '$1' (cred remove takes every node: the store is the host's)"
  cred_lock
  [[ -f $CRED_DIR/$p ]] || die "no $p credentials stored on host $HOST_ID"
  rm -f "$CRED_DIR/$p" "$CRED_DIR/$p.meta"
  log "$p removed from host $HOST_ID; the nodes now have:"
  cred_push
}

cred_list() {
  (( $# == 0 )) || die "unknown option '$1'"
  local p var val when by n got held
  printf '%-8s %-24s %-12s %-25s %-24s %s\n' PROVIDER VARIABLE FINGERPRINT SET BY FOR
  for p in "${CRED_PROVIDERS[@]}"; do
    [[ -f $CRED_DIR/$p ]] || continue
    IFS='=' read -r var val <"$CRED_DIR/$p"
    when=$(meta_get "$p" set); by=$(meta_get "$p" by)
    printf '%-8s %-24s %-12s %-25s %-24s %s\n' "$p" "$var" "$(fingerprint "$val")" "${when:-?}" "${by:-?}" \
      "$(scope_text "$(meta_get "$p" tag)" "$(scope_nodes "$p")")"
  done
  echo
  # HAS: what the node was given — p(old): an older value, p(missing): not yet (stopped,
  # or added before it was stored), p(removed): no longer meant for it
  printf '%-24s %-24s %s\n' NODE CREDS HAS
  local want tags should had
  while IFS= read -r n; do
    [[ -n $n ]] || continue
    want=$(label "$n" khaos.creds); tags=$(label "$n" khaos.tags); held=()
    for p in "${CRED_PROVIDERS[@]}"; do
      should=0 val=""
      if [[ -f $CRED_DIR/$p ]]; then IFS='=' read -r var val <"$CRED_DIR/$p"; fi
      if [[ -n $val ]] && cred_wants "$want" "$p" \
         && in_scope "$n" "$tags" "$(meta_get "$p" tag)" "$(scope_nodes "$p")"; then should=1; fi
      had=$(awk -v p="$p" '$1 == p {print $2}' "$CRED_DIR/nodes/$n" 2>/dev/null || true)
      if (( should )) && [[ -n $had ]]; then
        if [[ $had == "$(fingerprint "$val")" ]]; then held+=("$p"); else held+=("$p(old)"); fi
      elif (( should )); then held+=("$p(missing)")
      elif [[ -n $had ]]; then held+=("$p(removed)"); fi
    done
    got=${held[*]}
    printf '%-24s %-24s %s\n' "$n" "${want:-all}" "${got:--}"
  done < <(cred_nodes)
}

cred_clear() {
  local n rc=0
  cred_lock
  while IFS= read -r n; do
    [[ -n $n ]] || continue
    if [[ $(docker inspect -f '{{.State.Running}}' "$n") != true ]]; then
      echo "  $n: not running — skipped"; rc=1; continue
    fi
    if docker exec -u "$(label "$n" khaos.ssh-user)" -w / "$n" sh -c "$CRED_CLEAR"; then
      if had_codex "$n"; then docker exec -u "$(label "$n" khaos.ssh-user)" -w / "$n" sh -c "$CODEX_LOGOUT" || true; fi
      rm -f "$CRED_DIR/nodes/$n"; echo "  $n: cleared"
    else
      echo "  $n: failed to remove ~/.config/khaos/creds.env"; rc=1
    fi
  done < <(cred_nodes)
  return "$rc"
}

# The login container (cred login, host only): khaos-node's claude, nothing else — no
# mounts, read-only, no capabilities, an unprivileged user, on khaos with the proxy like
# a node. The manager creates it; the host's khaos-nodes.sh attaches your terminal
# ('docker start -ai') and asks for the token it shows; then the manager removes it.
LOGIN=khaos-cred-login
LOGIN_DOMAINS=(claude.ai platform.claude.com api.anthropic.com)
login_create() {
  local p=${1:-}; shift || true
  [[ $TRUST == host ]] || die "cred login: only on the host itself"
  [[ $p == claude ]] || die "cred login: only claude — for the others: cred set PROVIDER (a key or token you paste)"
  (( $# == 0 )) || die "unknown option '$1'"
  [[ -n $NODE_PROXY ]] || die "no proxy for khaos nodes (NODE_PROXY): the login needs it — run 'proxy start' first"
  if [[ $NODE_IMAGE == "$CONTROLLER_IMAGE" || $NODE_IMAGE == "$NODE_MGR_IMAGE" ]]; then
    die "$NODE_IMAGE is for the controller or the node manager only — never run it on khaos"
  fi
  docker image inspect "$NODE_IMAGE" >/dev/null 2>&1 || die "image '$NODE_IMAGE' not found"
  login_remove
  local d e ok missing=() allowed=()
  if ! proxy_running; then
    warn "the edge proxy isn't running on this host — the login can't reach claude.ai"
  elif [[ $PROXY_MODE == allowlist ]]; then
    if [[ -f $PROXY_LIST ]]; then mapfile -t allowed <"$PROXY_LIST"; fi
    for d in "${LOGIN_DOMAINS[@]}"; do
      ok=0
      for e in "${allowed[@]}"; do if covers "$e" "$d"; then ok=1; break; fi; done
      (( ok )) || missing+=("$d")
    done
    (( ${#missing[@]} == 0 )) || warn "the proxy doesn't allow ${missing[*]} — the login needs them: proxy domains add ${missing[*]}"
  fi
  RUN_ARGS=(-it --name "$LOGIN" --label khaos.node=login
            --network "$KHAOS_NET" --dns "$KHAOS_PREFIX.$HOST_ID.2"
            --dns-search "h$HOST_ID.$DNS_DOMAIN" --dns-search "$DNS_DOMAIN"
            --user 1000:1000 -e HOME=/tmp -e DISABLE_AUTOUPDATER=1 -w /tmp
            --read-only --tmpfs "/tmp:size=64m,mode=1777" --cap-drop ALL
            --security-opt no-new-privileges --pids-limit 256
            --entrypoint /usr/local/bin/claude)
  proxy_env "$NODE_PROXY"
  docker create "${RUN_ARGS[@]}" "$NODE_IMAGE" setup-token >/dev/null
  echo "$LOGIN"
}
login_remove() {   # the login container, if there is one (and it's really ours)
  docker container inspect "$LOGIN" >/dev/null 2>&1 || return 0
  [[ $(label "$LOGIN" khaos.node) == login ]] || die "a container named $LOGIN exists that isn't the login container; not touching it"
  docker rm -fv "$LOGIN" >/dev/null   # -v: its anonymous volume (the image's /etc/ssh/keys)
}

cmd_cred() {
  local sub=${1:-}; (( $# )) && shift
  case $sub in
    set)    cred_set "$@" ;;
    login-create) login_create "$@" ;;
    login-done)
      [[ $TRUST == host ]] || die "cred login: only on the host itself"
      (( $# == 0 )) || die "unknown option '$1'"
      login_remove ;;
    remove) cred_remove "$@" ;;
    list)   cred_list "$@" ;;
    push|clear)
      while (( $# )); do
        case $1 in
          --tag|--nodes) sel_opt "$1" "${2?$1 needs a value}"; shift 2 ;;
          *) die "unknown option '$1'" ;;
        esac
      done
      if [[ $sub == push ]]; then
        cred_lock; log "giving the stored credentials to the nodes:"; cred_push
      else
        log "removing credentials from the nodes:"; cred_clear
      fi ;;
    *) die "usage: $0 cred set PROVIDER [--value-file F] [--tag T] [--nodes LIST] | remove PROVIDER | list | push|clear [--tag T] [--nodes LIST]" ;;
  esac
}

# ---------------------------------------------------------------- trust groups --
# Members of a trust group may drive each other's hc terminals over SSH
# (hc machine add / hc run --on). Each member has a key of its own, made in the node as
# its login user (~/.ssh/khaos_trust_ed25519); only the public key leaves it, to
# $NODES_DIR/<n>/trust-key.pub. Per member the manager renders $NODES_DIR/<n>/trust/,
# mounted read-only at /etc/ssh/trust:
#   <user>       the trust keys it accepts, each from="<that member's host's khaos /24>",
#                restrict,command="herdr-core connect" — never the user's own authorized_keys
#   known_hosts  the host keys of the members it reaches (pinned: no trust on first use)
#   ssh_config   their Host entries, <name>.h<ID>, with the trust key
#   peers        their names (khaos-hc-peers in the node adds them as hc machines)
# Roles: a member reaches every other member; a lead reaches every member, and nobody
# reaches a lead. khaos.trust-group=G[:lead] on the node is the only record of its
# membership. Members on other hosts come from snapshots, $TRUST_DIR/<G>/h<ID>, that a
# caller with access to both node managers made ('trust-group link', on the client).
# No node may gain credentials through trust: a node must get every credential the
# nodes it reaches get (members: the same ones; a lead: at least theirs) — refused
# otherwise, here on every change, across hosts when linking.
TRUST_DIR=$STATE_DIR/trust
TRUST_MAX=64                               # members per group, linked ones included
TRUST_KEY_RE='^ssh-ed25519 [A-Za-z0-9+/]{68}$'
TRUST_CRED_RE='^(-|[a-z]+:[0-9a-f]{12}(,[a-z]+:[0-9a-f]{12})*)$'
# in the node, as its login user: its trust key (made once; 'new': a new one), public half out
# shellcheck disable=SC2016 # expanded by the node's sh
TRUST_KEYGEN='set -e; umask 077; h=$(getent passwd "$(id -u)" | cut -d: -f6); k=$h/.ssh/khaos_trust_ed25519
mkdir -p "$h/.ssh"; if [ "${1:-}" = new ]; then rm -f "$k" "$k.pub"; fi
[ -f "$k" ] || ssh-keygen -q -t ed25519 -N "" -C khaos-trust -f "$k" </dev/null >/dev/null
[ -f "$k.pub" ] || ssh-keygen -y -f "$k" >"$k.pub"
cut -d" " -f1,2 "$k.pub"'

valid_group() {
  [[ ${1:-} =~ ^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$ ]] \
    || die "invalid trust group '${1:-}' (1-32 lowercase letters, digits and '-')"
}
trust_label() {   # trust_label G[:lead] -> the label value, checked
  local g=${1%%:*} r=member
  [[ $1 != *:* ]] || r=${1#*:}
  valid_group "$g"
  case $r in
    member) echo "$g" ;;
    lead)   echo "$g:lead" ;;
    *)      die "invalid trust group role in '$1' (--trust-group G or G:lead)" ;;
  esac
}
trust_lock() {
  mkdir -p "$TRUST_DIR"; chmod 700 "$TRUST_DIR"
  [[ ! -L $TRUST_DIR ]] || die "$TRUST_DIR: a symlink — not using it"
  exec 5>"$TRUST_DIR/.lock"; flock 5
}

# node_creds NAME TAGS CREDS -> "p:fp,..." — the stored credentials a node with these
# labels gets (as cred_push_node gives them), or "-"
node_creds() {
  local p var val out=()
  for p in "${CRED_PROVIDERS[@]}"; do
    [[ -f $CRED_DIR/$p ]] && cred_wants "$3" "$p" || continue
    in_scope "$1" "$2" "$(meta_get "$p" tag)" "$(scope_nodes "$p")" || continue
    IFS='=' read -r var val <"$CRED_DIR/$p"
    out+=("$p:$(fingerprint "$val")")
  done
  if (( ${#out[@]} )); then (IFS=,; echo "${out[*]}"); else echo -; fi
}

# A group's members, one per line: NAME|HOST|ROLE|USER|KEY|HOSTKEY|CREDS|ORIGIN
# (KEY, HOSTKEY "type base64" or empty; ORIGIN local or linked)
trust_local() {   # trust_local G [EXCEPT] — this host's members (running or stopped)
  local n lv user tags creds key hk pub
  while IFS='|' read -r n lv user tags creds; do
    [[ -n $n && ${lv%%:*} == "$1" && $n != "${2:-}" ]] || continue
    key=""; [[ ! -f $NODES_DIR/$n/trust-key.pub ]] || key=$(<"$NODES_DIR/$n/trust-key.pub")
    [[ $key =~ $TRUST_KEY_RE ]] || key=""
    pub=$NODES_DIR/$n/hostkeys/ssh_host_ed25519_key.pub hk=""
    [[ ! -f $pub ]] || hk=$(cut -d' ' -f1,2 "$pub")
    [[ $hk =~ $TRUST_KEY_RE ]] || hk=""
    printf '%s|%s|%s|%s|%s|%s|%s|local\n' "$n" "$HOST_ID" "$([[ $lv == *:lead ]] && echo lead || echo member)" \
      "$user" "$key" "$hk" "$(node_creds "$n" "$tags" "${creds:-all}")"
  done < <(docker ps -a --filter label=khaos.node=khaos --filter label=khaos.trust-group \
             --format '{{.Names}}|{{.Label "khaos.trust-group"}}|{{.Label "khaos.ssh-user"}}|{{.Label "khaos.tags"}}|{{.Label "khaos.creds"}}' | sort)
}
trust_linked() {   # trust_linked G [EXCEPT-HOST] — members on other hosts, from the snapshots
  local f id n r u kt kb ht hb c
  for f in "$TRUST_DIR/$1"/h*; do
    [[ -f $f ]] || continue
    id=${f##*/h}; [[ $id =~ ^[0-9]+$ && $id != "${2:-}" ]] || continue
    while read -r n r u kt kb ht hb c; do
      [[ -n $n && $n != \#* ]] || continue
      printf '%s|%s|%s|%s|%s|%s|%s|linked\n' "$n" "$id" "$r" "$u" "$kt $kb" "$ht $hb" "$c"
    done <"$f"
  done
}
trust_members() { trust_local "$1"; trust_linked "$1"; }
trust_groups() {   # every group with a member here, or a snapshot
  { docker ps -a --filter label=khaos.node=khaos --filter label=khaos.trust-group \
      --format '{{.Label "khaos.trust-group"}}' | cut -d: -f1
    if [[ -d $TRUST_DIR ]]; then find "$TRUST_DIR" -mindepth 1 -maxdepth 1 -type d -printf '%f\n'; fi
  } | { grep -E '^[a-z0-9-]+$' || true; } | sort -u
}

# trust_creds_ok G MEMBERS — no member reaches one that gets credentials it doesn't;
# says which on stderr
trust_creds_ok() {
  local g=$1 x y xn xh xr xc yn yh yr yc c bad=0 miss
  while IFS='|' read -r xn xh xr _ _ _ xc _; do
    [[ -n $xn ]] || continue
    while IFS='|' read -r yn yh yr _ _ _ yc _; do
      [[ -n $yn && $yr == member && "$xn.h$xh" != "$yn.h$yh" ]] || continue
      miss=()
      for c in ${yc//,/ }; do
        [[ $c != - && ,$xc, != *,"$c",* ]] && miss+=("${c%%:*}")
      done
      (( ${#miss[@]} )) || continue
      x="$xn.h$xh"; y="$yn.h$yh"; bad=1
      printf '\e[1;31mxx\e[0m trust group %s: %s (%s) reaches %s, which gets credentials it does not: %s\n' \
        "$g" "$x" "$xr" "$y" "${miss[*]}" >&2
    done <<<"$2"
  done <<<"$2"
  (( ! bad )) || { printf '   members of a group must get the same credentials, a lead at least theirs\n' >&2; return 1; }
}
trust_check_all() {   # every local group, as the store and the labels are now
  local g rc=0
  while IFS= read -r g; do
    [[ -n $g ]] || continue
    trust_creds_ok "$g" "$(trust_local "$g")" || rc=1
  done < <(trust_groups)
  return "$rc"
}

# trust_files NAME MEMBERS -> the node's rendered files, as "FILE<TAB>line" lines
trust_files() {
  local me=$1 n h r u k hk c o mr="" mu="" fq g
  while IFS='|' read -r n h r u k hk c o; do
    [[ $n == "$me" && $h == "$HOST_ID" ]] && { mr=$r; mu=$u; }
  done <<<"$2"
  [[ -n $mu ]] || return 0
  g=$(label "$me" khaos.trust-group); g=${g%%:*}
  local head="# khaos trust group $g — written by the node manager (trust-group apply); changes here are overwritten"
  printf '%s\t%s\n' "$mu" "$head" known_hosts "$head" ssh_config "$head" peers "$head"
  while IFS='|' read -r n h r u k hk c o; do
    [[ -n $n && "$n.h$h" != "$me.h$HOST_ID" ]] || continue
    # it accepts the trust keys of those who reach it: everyone, if it's a member
    if [[ $mr == member && -n $k ]]; then
      printf '%s\tfrom="%s.%s.0/24",restrict,command="herdr-core connect" %s khaos-trust:%s.h%s\n' \
        "$mu" "$KHAOS_PREFIX" "$h" "$k" "$n" "$h"
    fi
    # it reaches the members (a lead too), never a lead
    if [[ $r == member && -n $hk ]]; then
      fq=$n.h$h.$DNS_DOMAIN
      printf 'known_hosts\t%s %s\n' "$fq" "$hk"
      printf 'ssh_config\t%s\n' "Host $n.h$h" "  HostName $fq" "  User $u" "  HostKeyAlias $fq" \
        "  IdentityFile ~/.ssh/khaos_trust_ed25519" "  IdentitiesOnly yes" \
        "  GlobalKnownHostsFile /etc/ssh/trust/known_hosts" "  UserKnownHostsFile /dev/null" \
        "  StrictHostKeyChecking yes" "  BatchMode yes" "  ConnectTimeout 5"
      printf 'peers\t%s.h%s\n' "$n" "$h"
    fi
  done <<<"$2"
}
# trust_render NAME MEMBERS [check] — write the node's files where they differ (0644,
# replaced in one step; nothing else in the folder); with 'check': 1 if any differ
trust_render() {
  local name=$1 dir=$NODES_DIR/$1/trust all f want tmp stale=0
  all=$(trust_files "$name" "$2")
  [[ -n $all ]] || return 0
  if [[ ${3:-} != check ]]; then mkdir -p "$dir"; chmod 755 "$NODES_DIR/$name" "$dir"; fi
  local files; files=$(cut -f1 <<<"$all" | awk '!seen[$0]++')
  for f in $files; do
    want=$(awk -F'\t' -v f="$f" '$1 == f {sub(/^[^\t]*\t/, ""); print}' <<<"$all")
    if [[ -f $dir/$f && ! -L $dir/$f ]] && [[ $(<"$dir/$f") == "$want" ]]; then continue; fi
    stale=1
    [[ ${3:-} != check ]] || continue
    tmp=$(mktemp "$dir/.$f.XXXXXX"); printf '%s\n' "$want" >"$tmp"; chmod 644 "$tmp"; mv -f "$tmp" "$dir/$f"
  done
  # what isn't rendered: a renamed user's file, a temp file left behind (the lock is held)
  for f in "$dir"/* "$dir"/.[!.]*; do
    [[ -e $f || -L $f ]] || continue
    grep -qxF "${f##*/}" <<<"$files" && continue
    stale=1; [[ ${3:-} == check ]] || rm -f -- "$f"
  done
  [[ ${3:-} != check ]] || return "$stale"
}
trust_apply() {   # trust_apply G — render every local member's files (the caller holds the lock)
  local members n o
  members=$(trust_members "$1")
  while IFS='|' read -r n _ _ _ _ _ _ o; do
    [[ -n $n && $o == local ]] || continue
    trust_render "$n" "$members"
  done <<<"$members"
}
trust_forget() {   # trust_forget NAME — a node that left its group (or is gone): no records, no files
  rm -f -- "$NODES_DIR/$1/trust-key.pub"
  rm -rf -- "${NODES_DIR:?}/$1/trust"
}

# trust_collect NAME [new] — the node's public trust key, made in it, into its record
trust_collect() {
  local name=$1 user out
  user=$(label "$name" khaos.ssh-user)
  out=$(docker exec -u "$user" -w / "$name" sh -c "$TRUST_KEYGEN" sh "${2:-}" 2>/dev/null) \
    || { warn "$name: couldn't make or read its trust key — 'trust-group rekey $name' once it runs"; return 1; }
  [[ $out =~ $TRUST_KEY_RE ]] || { warn "$name: its trust key isn't one ed25519 public key — not using it"; return 1; }
  printf '%s\n' "$out" >"$NODES_DIR/$name/.trust-key.pub.new"; chmod 644 "$NODES_DIR/$name/.trust-key.pub.new"
  mv -f "$NODES_DIR/$name/.trust-key.pub.new" "$NODES_DIR/$name/trust-key.pub"
}

# trust_image_check IMAGE — can it be a member? Its sshd must read /etc/ssh/trust/%u
# and its ssh the trust Host entries (built FROM khaos-node, docs/adr/0001); hc is needed
# for anything to use them
trust_image_check() {
  local out
  # shellcheck disable=SC2016 # expanded by the image's sh
  out=$(docker run --rm --network none --user 0 --entrypoint /bin/sh "$1" -c \
    'k=$(mktemp -u); ssh-keygen -q -t ed25519 -N "" -f "$k" >/dev/null 2>&1 || exit 0
     /usr/sbin/sshd -T -h "$k" 2>/dev/null | grep -i "^authorizedkeysfile "
     grep -qx "Include /etc/ssh/trust/ssh_config" /etc/ssh/ssh_config.d/khaos-trust.conf 2>/dev/null && echo ssh-include
     command -v herdr-core >/dev/null && echo hc' 2>/dev/null || true)
  grep -qiE '^authorizedkeysfile .* /etc/ssh/trust/%u( |$)' <<<"$out" && grep -qx ssh-include <<<"$out" \
    || die "image '$1' can't be in a trust group: its sshd doesn't read /etc/ssh/trust/%u, or its ssh doesn't include /etc/ssh/trust/ssh_config — rebuild it (FROM khaos-node)"
  grep -qx hc <<<"$out" || warn "image '$1' has no hc (herdr-core): the trust group's keys only work with hc"
}

trust_list() {
  local want=${1:-} g members n h r u k hk c o fp st count
  [[ -z $want ]] || valid_group "$want"
  local any=0
  while IFS= read -r g; do
    [[ -n $g && ( -z $want || $g == "$want" ) ]] || continue
    any=1
    members=$(trust_members "$g"); count=$(grep -c . <<<"$members" || true)
    local why
    if why=$(trust_creds_ok "$g" "$(trust_local "$g")" 2>&1); then
      echo "trust group $g: $count member(s); credentials: ok"
    else
      echo "trust group $g: $count member(s); credentials: DIFFER"; printf '%s\n' "$why" | sed 's/^/  /'
    fi
    printf '  %-24s %-5s %-7s %-10s %-52s %s\n' NAME HOST ROLE USER TRUST-KEY STATE
    while IFS='|' read -r n h r u k hk c o; do
      [[ -n $n ]] || continue
      fp=-; [[ -z $k ]] || fp=$(ssh-keygen -lf - <<<"$k" 2>/dev/null | awk '{print $2}')
      if [[ $o == linked ]]; then
        st="linked $(date -r "$TRUST_DIR/$g/h$h" '+%Y-%m-%d %H:%M' 2>/dev/null)"
      else
        st=ok
        trust_render "$n" "$members" check || st=stale
        [[ -n $k ]] || st=no-key
        if [[ $(docker inspect -f '{{.State.Running}}' "$n" 2>/dev/null) != true ]]; then st="$st, stopped"
        elif ! docker exec "$n" sh -c 'command -v herdr-core' >/dev/null 2>&1; then st="$st, no-hc"; fi
      fi
      printf '  %-24s %-5s %-7s %-10s %-52s %s\n' "$n" "$h" "$r" "$u" "${fp:--}" "$st"
    done <<<"$members"
  done < <(trust_groups)
  (( any )) || echo "(no trust groups${want:+ named $want} on host $HOST_ID)"
}

# trust_export G — this host's members as 'member' lines, for 'trust-group link' (public
# keys, host keys and credential fingerprints only; 'cred list' shows those too)
trust_export() {
  local g=${1:-} n h r u k hk c o; valid_group "$g"
  echo "host $HOST_ID"
  while IFS='|' read -r n h r u k hk c o; do
    [[ -n $n ]] || continue
    if [[ -z $k || -z $hk ]]; then warn "$n: no trust key or host key yet — not exported"; continue; fi
    echo "member $n $r $u $k $hk $c"
  done < <(trust_local "$g")
}

# trust_import G --host ID [--member "NAME ROLE USER KTYPE KEY HTYPE HOSTKEY CREDS"]...
# [--dry-run] — replace host ID's snapshot of G (none: delete it, 'unlink'), then apply.
# Everything is checked here, never trusted from the caller.
trust_import() {
  local g=${1:-} id="" dry=0 lines=() line; valid_group "$g"; shift
  while (( $# )); do
    case $1 in
      --host)    id=${2:?--host needs an ID}; shift 2 ;;
      --member)  lines+=("${2?--member needs a value}"); shift 2 ;;
      --dry-run) dry=1; shift ;;
      *)         die "unknown option '$1'" ;;
    esac
  done
  [[ $id =~ ^[0-9]+$ ]] || die "--host: a host ID, got '$id'"
  [[ $id != "$HOST_ID" ]] || die "--host $id is this host — its members come from their labels"
  peer_host_ids | grep -qxF "$id" || die "host $id isn't a WireGuard peer of host $HOST_ID — trust groups are linked between peers only"
  (( ${#lines[@]} <= TRUST_MAX )) || die "${#lines[@]} members from host $id — at most $TRUST_MAX per group"
  local n r u kt kb ht hb c extra seen=" " snap="" new=""
  for line in "${lines[@]}"; do
    [[ $line != *$'\n'* ]] || die "--member: one line"
    read -r n r u kt kb ht hb c extra <<<"$line"
    [[ -z $extra && -n $c ]] || die "--member: NAME ROLE USER KEYTYPE KEY HOSTKEYTYPE HOSTKEY CREDS, got '${line:0:80}'"
    valid_name "$n"
    [[ $n != "$CTRL" && $n != "$MGR" ]] || die "--member: '$n' is never a khaos node"
    [[ $seen != *" $n "* ]] || die "--member: $n twice"; seen+="$n "
    [[ $r == member || $r == lead ]] || die "--member $n: role member or lead, got '$r'"
    [[ $u =~ ^[a-z_][a-z0-9_-]{0,31}$ ]] || die "--member $n: invalid user name '$u'"
    [[ "$kt $kb" =~ $TRUST_KEY_RE ]] || die "--member $n: the trust key must be one ssh-ed25519 key"
    [[ "$ht $hb" =~ $TRUST_KEY_RE ]] || die "--member $n: the host key must be one ssh-ed25519 key"
    [[ $c =~ $TRUST_CRED_RE ]] || die "--member $n: credentials must be - or p:fingerprint,..., got '$c'"
    local p; for p in ${c//,/ }; do [[ $p == - ]] || valid_provider "${p%%:*}"; done
    snap+="$n $r $u $kt $kb $ht $hb $c"$'\n'
    new+="$n|$id|$r|$u|$kt $kb|$ht $hb|$c|linked"$'\n'
  done
  trust_lock
  local here total
  here=$(trust_local "$g")
  total=$(( $(grep -c . <<<"$here" || true) + $(trust_linked "$g" "$id" | grep -c . || true) + ${#lines[@]} ))
  (( total <= TRUST_MAX )) || die "trust group $g would have $total members — at most $TRUST_MAX"
  if [[ -n $new ]]; then
    trust_creds_ok "$g" "$here${here:+$'\n'}$new" || die "not linked: host $id's members of $g get other credentials"
  fi
  if (( dry )); then echo "host $HOST_ID: ok"; return; fi
  if [[ -n $new ]]; then
    mkdir -p "$TRUST_DIR/$g"; chmod 700 "$TRUST_DIR/$g"
    [[ ! -L $TRUST_DIR/$g ]] || die "$TRUST_DIR/$g: a symlink — not using it"
    printf '%s' "$snap" >"$TRUST_DIR/$g/.h$id.new"; mv -f "$TRUST_DIR/$g/.h$id.new" "$TRUST_DIR/$g/h$id"
    log "host $HOST_ID: trust group $g now trusts host $id's ${#lines[@]} member(s) (a snapshot: 'link' again after changes there)"
  else
    rm -f -- "$TRUST_DIR/$g/h$id"; rmdir -- "$TRUST_DIR/$g" 2>/dev/null || true
    log "host $HOST_ID: trust group $g no longer trusts host $id's members"
  fi
  trust_apply "$g"
}

# trust_join_check NAME LABEL TAGS CREDS — may NAME (with these labels) be in the group?
# Before 'node add' changes anything; the caller holds the lock
trust_join_check() {
  local g=${2%%:*} role=member others total
  [[ $2 != *:lead ]] || role=lead
  others=$(trust_members "$g" | grep -v "^$1|$HOST_ID|" || true)
  total=$(( $(grep -c . <<<"$others" || true) + 1 ))
  (( total <= TRUST_MAX )) || die "trust group $g would have $total members — at most $TRUST_MAX"
  trust_creds_ok "$g" "$(grep '|local$' <<<"$others" || true)"$'\n'"$1|$HOST_ID|$role||||$(node_creds "$1" "$3" "$4")|local" \
    || die "$1 can't be in trust group $g with these credentials (--creds, --tag, or the scopes in 'cred list')"
}

trust_rekey() {
  local name=${1:-} lv; valid_name "$name"; shift || true
  (( $# == 0 )) || die "unknown option '$1'"
  docker container inspect "$name" >/dev/null 2>&1 && [[ $(label "$name" khaos.node) == khaos ]] \
    || die "no khaos node named $name"
  lv=$(label "$name" khaos.trust-group)
  [[ -n $lv ]] || die "$name isn't in a trust group"
  [[ $(docker inspect -f '{{.State.Running}}' "$name") == true ]] || die "$name isn't running — its key is made in it"
  trust_lock
  trust_collect "$name" new || die "$name: no new trust key"
  trust_apply "${lv%%:*}"
  log "$name has a new trust key; on other hosts linked to ${lv%%:*}: 'trust-group link' again"
}

cmd_trust() {
  local sub=${1:-}; (( $# )) && shift
  case $sub in
    list)   (( $# <= 1 )) || die "usage: $0 trust-group list [G]"; trust_list "${1:-}" ;;
    apply)
      (( $# <= 1 )) || die "usage: $0 trust-group apply [G]"
      [[ -z ${1:-} ]] || valid_group "$1"
      trust_lock
      local g; while IFS= read -r g; do
        [[ -n $g && ( -z ${1:-} || $g == "$1" ) ]] || continue
        trust_apply "$g"; log "trust group $g: files written"
      done < <(trust_groups) ;;
    rekey)  trust_rekey "$@" ;;
    export) (( $# == 1 )) || die "usage: $0 trust-group export G"; trust_export "$1" ;;
    import) trust_import "$@" ;;
    link|unlink) die "trust-group $sub runs on the client, with both hosts: $0 -H A,B trust-group $sub G" ;;
    *) die "usage: $0 trust-group list [G] | apply [G] | rekey NODE | -H A,B link G | -H A,B unlink G" ;;
  esac
}

# ------------------------------------------------------------------ commands --
cmd_add() {   # khaos nodes only: the controller is 'controller start', the manager 'manager start'
  local name=${1:-}; valid_name "$name"; shift
  local user=admin sudo=1 ip="" aliases="" proxy=$NODE_PROXY run_as="" image=$NODE_IMAGE
  local replace=0 from="" envs=() app=() data=$NODES_DIR/$name/data
  local tags="" tag_args=() set_tags=0   # 1 = --tag given, 2 = --no-tags
  local creds=""                         # --creds: kept on --replace unless given
  local trust="" set_trust=0             # --trust-group: 1 = given, 2 = --no-trust-group
  while (( $# )); do
    case $1 in
      --key)        add_keys_from "${2:?--key needs a value}"; shift 2 ;;
      --key-file)   [[ -r ${2:?} ]] || die "can't read $2"; add_keys_from "$(cat "$2")"; shift 2 ;;
      --github)     fetch_github_keys "${2:?}"; shift 2 ;;
      --from)       from=${2:?}; shift 2 ;;
      --user)       user=${2:?}; shift 2 ;;
      --no-sudo)    sudo=0; shift ;;
      --ip)         ip=${2:?}; shift 2 ;;
      --alias)      aliases=${2:?}; shift 2 ;;
      --proxy)      proxy=${2:?}; shift 2 ;;
      --env)        envs+=(-e "${2:?}"); shift 2 ;;
      --run-as)     run_as=${2:?}; shift 2 ;;
      --image)      image=${2:?}; shift 2 ;;
      --replace)    replace=1; shift ;;
      --tag)        [[ $set_tags != 2 ]] || die "--tag and --no-tags can't be used together"
                    set_tags=1; tag_args+=("${2?--tag needs NAME[,NAME...]}"); shift 2 ;;
      --no-tags)    [[ $set_tags != 1 ]] || die "--tag and --no-tags can't be used together"
                    set_tags=2; shift ;;
      --creds)     creds=$(norm_creds "${2?--creds needs all, none or PROVIDER[,PROVIDER...]}") || exit 1
                    shift 2 ;;
      --trust-group) [[ $set_trust != 2 ]] || die "--trust-group and --no-trust-group can't be used together"
                    [[ $set_trust != 1 ]] || die "--trust-group: once (a node is in at most one trust group)"
                    trust=$(trust_label "${2?--trust-group needs G or G:lead}") || exit 1
                    set_trust=1; shift 2 ;;
      --no-trust-group) [[ $set_trust != 1 ]] || die "--trust-group and --no-trust-group can't be used together"
                    set_trust=2; shift ;;
      --workspace)  mount_opt WS given;   M_WS=${2:?--workspace needs a volume}; shift 2 ;;
      --volume)     mount_opt VOLS given; M_VOLS+=("${2:?--volume needs V:DST[:ro|rw]}"); shift 2 ;;
      --mount)      mount_opt MNTS given; M_MNTS+=("${2:?--mount needs SRC:DST[:ro|rw]}"); shift 2 ;;
      --tmpfs)      mount_opt TMPS given; M_TMPS+=("${2:?--tmpfs needs DST[:SIZE]}"); shift 2 ;;
      --no-workspace) mount_opt WS clear; shift ;;
      --no-volumes) mount_opt VOLS clear; shift ;;
      --no-mounts)  mount_opt MNTS clear; shift ;;
      --no-tmpfs)   mount_opt TMPS clear; shift ;;
      --)           shift; app=("$@"); break ;;
      *)            die "unknown option '$1' (see '$0 help')" ;;
    esac
  done
  [[ $user =~ ^[a-z_][a-z0-9_-]{0,31}$ ]] || die "invalid user name '$user'"
  [[ $set_tags != 2 || $replace == 1 ]] || die "--no-tags only with --replace"
  [[ $set_trust != 2 || $replace == 1 ]] || die "--no-trust-group only with --replace"
  tags=$(norm_tags "${tag_args[@]}") || exit 1

  [[ $name != "$MGR" ]] || die "'$MGR' is reserved for the node manager — use '$0 manager start'"
  [[ $name != "$CTRL" ]] || die "'$CTRL' is this host's controller — use '$0 controller start'"
  local a
  for a in ${aliases//,/ }; do
    valid_name "$a"
    [[ $a != "$CTRL" && $a != "$MGR" ]] || die "--alias: '$a' is reserved"
  done
  if [[ $image == "$CONTROLLER_IMAGE" || $image == "$NODE_MGR_IMAGE" ]]; then
    die "$image is for the controller or the node manager only — never run it on khaos"
  fi

  if [[ -n $ip ]]; then
    local re="^${KHAOS_PREFIX//./\\.}\\.${HOST_ID}\\.([0-9]+)$"
    [[ $ip =~ $re ]] && (( BASH_REMATCH[1] >= 3 && BASH_REMATCH[1] <= 127 )) \
      || die "--ip must be $KHAOS_PREFIX.$HOST_ID.3 - $KHAOS_PREFIX.$HOST_ID.127 on this host's khaos network"
  fi

  docker network inspect "$KHAOS_NET" >/dev/null 2>&1 || die "network '$KHAOS_NET' missing — run 'khaos-setup.sh up' first"
  # never khaos nodes without the controller
  docker container inspect "$CTRL" >/dev/null 2>&1 \
    || die "this host has no controller yet — create it first, on the host: khaos-nodes.sh controller start --key-file <admin key.pub>"
  docker image inspect "$image" >/dev/null 2>&1 \
    || die "image '$image' not found — build it: docker build -t $image images/khaos-node/"

  local exists=0
  if docker container inspect "$name" >/dev/null 2>&1; then
    [[ $replace == 1 ]] || die "container '$name' exists — use --replace to recreate it"
    is_node "$name" || die "'$name' exists but wasn't created by this script; not touching it"
    local oldrole; oldrole=$(label "$name" khaos.node)
    [[ $oldrole == khaos ]] || die "'$name' is a $oldrole node, not a khaos node"
    exists=1
  fi
  # volumes, tmpfs, host folders: all checked before the old container goes
  mount_plan "$name" "$exists" "$replace"
  # tags: kept on --replace unless given or cleared
  if [[ $exists == 1 && $set_tags == 0 ]]; then tags=$(label "$name" khaos.tags); fi
  if [[ -z $creds ]]; then
    creds=all
    if [[ $exists == 1 ]]; then creds=$(label "$name" khaos.creds); creds=${creds:-all}; fi
  fi
  # trust group: kept on --replace unless given or cleared; checked
  # (image, size, credentials) before the old container goes
  local old_trust=""
  [[ $exists == 0 ]] || old_trust=$(label "$name" khaos.trust-group)
  [[ $set_trust != 0 || $exists == 0 ]] || trust=$old_trust
  if [[ -n $trust || -n $old_trust ]]; then trust_lock; fi
  if [[ -n $trust ]]; then
    trust_image_check "$image"
    trust_join_check "$name" "$trust" "$tags" "$creds"
  fi
  [[ -z $MOUNT_WS ]] || ws_guard "$data" die
  if [[ $exists == 1 ]]; then
    [[ -d $data ]] || copy_home "$name" "$data"
    log "removing existing $name"
    docker rm -f "$name" >/dev/null
  fi

  prepare_keys "$name" "$user" "$from"
  # home and /workspace live on the host, so they survive --replace and image updates;
  # root-only there (the files inside belong to the node's user, usually UID 1000)
  mkdir -p "$data/home" "$data/workspace"; chmod 700 "$data"
  RUN_ARGS=(-d --name "$name" --hostname "$name" --restart unless-stopped
            --network "$KHAOS_NET" --dns "$KHAOS_PREFIX.$HOST_ID.2"
            --dns-search "h$HOST_ID.$DNS_DOMAIN" --dns-search "$DNS_DOMAIN"
            --label khaos.node=khaos --label "khaos.ssh-user=$user"
            -e "SSH_USER=$user" -e "SSH_SUDO=$sudo"
            -v "$NODES_DIR/$name/hostkeys:/etc/ssh/keys"
            -v "$NODES_DIR/$name/authorized_keys:/etc/ssh/authorized_keys:ro"
            -v "$data/home:/home/$user" -v "$data/workspace:/workspace")
  [[ -n $ip ]]      && RUN_ARGS+=(--ip "$ip")
  [[ -n $aliases ]] && RUN_ARGS+=(--label "khaos.dns=$aliases")
  [[ -n $tags ]]    && RUN_ARGS+=(--label "khaos.tags=$tags")
  RUN_ARGS+=(--label "khaos.creds=$creds")
  if [[ -n $trust ]]; then
    mkdir -p "$NODES_DIR/$name/trust"; chmod 755 "$NODES_DIR/$name" "$NODES_DIR/$name/trust"
    RUN_ARGS+=(--label "khaos.trust-group=$trust" -v "$NODES_DIR/$name/trust:/etc/ssh/trust:ro")
  else
    trust_forget "$name"   # left its group (or never was in one): nothing of it stays
  fi
  [[ -n $run_as ]]  && RUN_ARGS+=(-e "RUN_AS=$run_as")
  [[ -n $proxy ]]   && proxy_env "$proxy"
  RUN_ARGS+=("${envs[@]}")
  # after the node's own /workspace (Docker mounts parents first): the workspace volume
  # over /workspace/data, then /mounts/*. The old node is gone now, so its mount point
  # can't change any more: check it once more.
  [[ -z $MOUNT_WS ]] || ws_guard "$data" move
  RUN_ARGS+=("${MOUNT_LABELS[@]}" "${MOUNT_ARGS[@]}")

  log "starting khaos node $name"
  start_node "$name" "$image" "${app[@]}"
  # its trust key (made in it), then every member's files, here; the old group's too
  if [[ -n $trust ]]; then
    echo; log "trust group ${trust%%:*}$([[ $trust == *:lead ]] && echo ' (as its lead)'):"
    trust_collect "$name" || true
    trust_apply "${trust%%:*}"
    trust_members "${trust%%:*}" | awk -F'|' -v me="$name|$HOST_ID|" 'index($0, me) != 1 {printf "  %s.h%s (%s)\n", $1, $2, $3}'
  fi
  if [[ -n $old_trust && ${old_trust%%:*} != "${trust%%:*}" ]]; then
    trust_apply "${old_trust%%:*}"; log "$name left trust group ${old_trust%%:*}"
  fi
  # the stored credentials it asks for, or none any more
  cred_lock
  if cred_stored || [[ -f $CRED_DIR/nodes/$name ]]; then
    echo; log "credentials:"
    cred_push_node "$name" || warn "$name: credentials not updated — 'cred push --nodes $name'"
  fi
}

# ---------------------------------------------------------------- controller --
# Exactly one per host: ctl at <CTRL_PREFIX>.<ID>.3. The host's
# khaos-nodes.sh reads CONTROLLER_* from khaos.conf and passes every setting explicitly,
# so the node manager never depends on its (possibly stale) copy of the file.

# controller_check USER SUDO TAILSCALE TS_SSH INTERNET PUBLISH TS_ROUTES PROXY [WG_PORT]
#                  [TS_PORT TS_ADDR]
controller_check() {
  [[ $1 =~ ^[a-z_][a-z0-9_-]{0,31}$ ]] || die "CONTROLLER_USER: invalid user name '$1'"
  local v
  for v in "SUDO=$2" "TAILSCALE=$3" "TS_SSH=$4" "INTERNET=$5"; do
    [[ ${v#*=} =~ ^[01]$ ]] || die "CONTROLLER_${v%%=*} must be 0 or 1, got '${v#*=}'"
  done
  if [[ -n $6 ]]; then
    [[ $6 =~ ^[1-9][0-9]{0,4}$ ]] && (( $6 <= 65535 )) \
      || die "CONTROLLER_PUBLISH must be a host port (1-65535) or empty, got '$6'"
  fi
  [[ $3 == 1 || ( -z $7 && $4 == 0 ) ]] || die "CONTROLLER_TS_ROUTES / CONTROLLER_TS_SSH need CONTROLLER_TAILSCALE=1"
  [[ ${9:-51820} =~ ^[1-9][0-9]{0,4}$ ]] && (( ${9:-51820} <= 65535 )) || die "WG_PORT must be 1-65535, got '${9:-}'"
  local r
  for r in ${7//,/ }; do
    [[ $r =~ ^${CTRL_PREFIX//./\\.}\.[0-9]+\.[0-9]+/([0-9]+)$ ]] && (( BASH_REMATCH[1] >= 16 )) \
      || die "CONTROLLER_TS_ROUTES: '$r' is not a controller subnet ($CTRL_PREFIX.x.x) — khaos is never advertised"
  done
  [[ $3 == 0 || $5 == 1 || -n $8 ]] \
    || die "CONTROLLER_TAILSCALE=1 needs internet: CONTROLLER_INTERNET=1, or the edge proxy (NODE_PROXY, set by 'proxy start')"
  # ctl's Tailscale port on the host's LAN address
  local tp=${10:-} ta=${11:-}
  if [[ -n $tp ]]; then
    [[ $tp =~ ^[1-9][0-9]{0,4}$ ]] && (( tp <= 65535 )) || die "CONTROLLER_TS_PORT must be a UDP port (1-65535) or empty, got '$tp'"
    [[ $3 == 1 ]] || die "CONTROLLER_TS_PORT needs CONTROLLER_TAILSCALE=1"
    [[ $5 == 1 ]] || die "CONTROLLER_TS_PORT needs CONTROLLER_INTERNET=1 (through the proxy, Tailscale has no UDP at all)"
    [[ $tp != "${9:-51820}" ]] || die "CONTROLLER_TS_PORT can't be WG_PORT ($tp): both are UDP ports on the host"
  fi
  if [[ -n $ta ]]; then
    [[ -n $tp ]] || die "CONTROLLER_TS_ADDR needs CONTROLLER_TS_PORT"
    valid_lan_addr "$ta" || die "CONTROLLER_TS_ADDR: '$ta' isn't one of the host's LAN (or public) IPv4 addresses — not 127.x, 0.x, 100.64.0.0/10, $KHAOS_PREFIX.x.x or $CTRL_PREFIX.x.x"
  fi
  # a host with WireGuard peers is a Tailscale gateway too
  if [[ $3 != 1 && -n $(peer_host_ids | tr -dc 0-9) ]]; then
    die "this host has WireGuard peers, so its controller must be a Tailscale gateway: set CONTROLLER_TAILSCALE=1 in $(conf_shown) (with CONTROLLER_INTERNET=1, or the edge proxy)"
  fi
}

valid_lan_addr() {   # valid_lan_addr IP — an IPv4 address the other hosts may reach this one at
  local o1 o2 o3 o4
  [[ $1 =~ ^([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})$ ]] || return 1
  o1=$((10#${BASH_REMATCH[1]})) o2=$((10#${BASH_REMATCH[2]})) o3=$((10#${BASH_REMATCH[3]})) o4=$((10#${BASH_REMATCH[4]}))
  (( o1 <= 255 && o2 <= 255 && o3 <= 255 && o4 <= 255 && o1 != 0 && o1 != 127 && o1 < 224 )) || return 1
  (( ! (o1 == 100 && o2 >= 64 && o2 <= 127) )) || return 1          # the tailnet
  [[ $1 != "$KHAOS_PREFIX".* && $1 != "$CTRL_PREFIX".* && $1 != "${EDGE_SUBNET%.*}".* ]]
}
ts_lan_addr() {   # the address CONTROLLER_TS_PORT is published on (host side)
  if [[ -n $CONTROLLER_TS_ADDR ]]; then echo "$CONTROLLER_TS_ADDR"; return; fi
  ip -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p' | head -n1
}

ctrl_strays() {   # containers on the controller network other than ctl, the manager and CoreDNS
  local c n
  for c in $(docker ps -aq --filter "network=$CTRL_NET"); do
    n=$(docker inspect -f '{{.Name}}' "$c"); n=${n#/}
    case $n in "$CTRL"|"$MGR"|"$DNS_CONTAINER") continue ;; esac
    printf '%s ' "$n"
  done
}

# ctl_config IMAGE-ID IP USER SUDO TS ROUTES TS-SSH TS-DNS HAS-KEY INTERNET PUBLISH PROXY
# WG-PORT TS-PORT TS-ADDR — what the controller is made from (its khaos.ctl-config label): any change
# recreates it. 'controller status' compares it with khaos.conf's.
ctl_config() { printf '%s\n' "$@" | sha256sum | cut -c1-16; }

controller_start() {   # in the node manager (host caller only)
  # the auth key comes only from nodemgr-run (taken off --ts-authkey), never in an argv
  local user=admin sudo=1 ts=0 ts_routes="" ts_ssh=0 ts_dns=$TS_GATEWAY_DNS ts_key=${KHAOS_TS_AUTHKEY:-}
  local internet=0 publish="" proxy="" image=$CONTROLLER_IMAGE replace=0 from="" wg_port=51820
  local ts_port="" ts_addr=""
  while (( $# )); do
    case $1 in
      --user)        user=${2:?}; shift 2 ;;
      --sudo)        sudo=${2:?}; shift 2 ;;
      --tailscale)   ts=${2:?}; shift 2 ;;
      --ts-routes)   ts_routes=${2?}; shift 2 ;;
      --ts-ssh)      ts_ssh=${2:?}; shift 2 ;;
      --ts-dns)      ts_dns=${2?}; shift 2 ;;
      --wg-port)     wg_port=${2:?}; shift 2 ;;
      --ts-port)     ts_port=${2?}; shift 2 ;;
      --ts-addr)     ts_addr=${2?}; shift 2 ;;
      --ts-authkey)  die "--ts-authkey is read by the node manager's gate (nodemgr-run) — run this through khaos-nodes.sh" ;;
      --internet)    internet=${2:?}; shift 2 ;;
      --publish)     publish=${2?}; shift 2 ;;
      --proxy)       proxy=${2?}; shift 2 ;;
      --image)       image=${2:?}; shift 2 ;;
      --key)         add_keys_from "${2:?--key needs a value}"; shift 2 ;;
      --from)        from=${2:?}; shift 2 ;;
      --replace)     replace=1; shift ;;
      *)             die "unknown option '$1'" ;;
    esac
  done
  controller_check "$user" "$sudo" "$ts" "$ts_ssh" "$internet" "$publish" "$ts_routes" "$proxy" "$wg_port" \
    "$ts_port" "$ts_addr"
  [[ -z $ts_port || -n $ts_addr ]] || die "--ts-port needs --ts-addr (the host's LAN address, found on the host)"

  local name=$CTRL ip; ip=$(ctl_ip "$HOST_ID")
  docker network inspect "$CTRL_NET" >/dev/null 2>&1 || die "network '$CTRL_NET' missing — run 'khaos-setup.sh up' first"
  docker image inspect "$image" >/dev/null 2>&1 \
    || die "image '$image' not found — build it: docker build -f images/controller-node/Dockerfile -t $image ."
  local strays; strays=$(ctrl_strays)
  [[ -z $strays ]] || die "other containers on the controller network: ${strays% } — a host has exactly one controller ($name); remove them first"

  # a gateway with direct internet: no proxy, and public resolvers after CoreDNS
  local direct=0; [[ $ts == 1 && $internet == 1 ]] && direct=1
  [[ $direct == 0 ]] || proxy=""
  if [[ $ts == 1 && $direct == 0 ]]; then
    warn "Tailscale will go through $proxy: works, but all traffic is relayed (slower) — CONTROLLER_INTERNET=1 connects it directly"
  fi
  local keyfile=$NODES_DIR/$name/ts-authkey
  if [[ -n $ts_key ]]; then
    mkdir -p "$NODES_DIR/$name"
    (umask 077; printf '%s' "$ts_key" >"$keyfile")   # root-only, not in the container's environment
  fi
  local has_key=0; [[ $ts == 1 && -f $keyfile ]] && has_key=1
  # what the container was made from: any change (or a rebuilt image) recreates it
  local config
  config=$(ctl_config "$(docker image inspect -f '{{.Id}}' "$image")" "$ip" "$user" "$sudo" "$ts" "$ts_routes" \
             "$ts_ssh" "$ts_dns" "$has_key" "$internet" "$publish" "$proxy" "$wg_port" "$ts_port" "$ts_addr")

  if docker container inspect "$name" >/dev/null 2>&1; then
    [[ $(label "$name" khaos.node) == controller ]] || die "a container named $name exists and isn't the controller — remove it first"
    if [[ $replace == 0 && $(label "$name" khaos.ctl-config) == "$config" ]]; then
      if (( ${#KEYS[@]} )); then
        write_keys "$name" "$user" 0 "$from"
        log "$name: $(key_count "$NODES_DIR/$name/authorized_keys/$user") key(s) for $user (active immediately)"
      fi
      if [[ $(docker inspect -f '{{.State.Running}}' "$name") != true ]]; then
        log "starting $name"; docker start "$name" >/dev/null
      else
        log "$name is up to date"
      fi
      echo; cmd_info "$name"
      return
    fi
    log "recreating $name ($([[ $replace == 1 ]] && echo '--replace' || echo 'its settings or image changed'))"
    docker rm -f "$name" >/dev/null
  fi

  prepare_keys "$name" "$user" "$from"
  RUN_ARGS=(-d --name "$name" --hostname "$name" --restart always
            --network "$CTRL_NET" --ip "$ip" --dns "$CTRL_PREFIX.$HOST_ID.2"
            --dns-search "ctl.h$HOST_ID.$DNS_DOMAIN" --dns-search "h$HOST_ID.$DNS_DOMAIN" --dns-search "$DNS_DOMAIN"
            --label khaos.node=controller --label "khaos.ssh-user=$user" --label "khaos.ctl-config=$config"
            -e "SSH_USER=$user" -e "SSH_SUDO=$sudo"
            # 'khaos-nodes' inside defaults to this host's node manager
            -e "KHAOS_HOST=$HOST_ID" -e "SSH_EXPORT_ENV=KHAOS_HOST"
            -v "$NODES_DIR/$name/hostkeys:/etc/ssh/keys"
            -v "$NODES_DIR/$name/authorized_keys:/etc/ssh/authorized_keys:ro")
  [[ -n $proxy ]]   && proxy_env "$proxy"
  [[ -n $publish ]] && RUN_ARGS+=(-p "$publish:22")
  if [[ $ts == 1 ]]; then
    # CoreDNS answers SERVFAIL for outside names, so Docker's DNS moves on to these
    local rs
    if [[ $direct == 1 ]]; then for rs in $ts_dns; do RUN_ARGS+=(--dns "$rs"); done; fi
    local tsdir=$NODES_DIR/$name/tailscale
    mkdir -p "$tsdir"; chmod 700 "$tsdir"
    RUN_ARGS+=(--cap-add NET_ADMIN --cap-add NET_RAW --device /dev/net/tun
               --sysctl net.ipv4.ip_forward=1
               -v "$tsdir:/var/lib/tailscale"
               --label khaos.tailscale=1
               -e "KHAOS_PREFIX=$KHAOS_PREFIX" -e "CTRL_PREFIX=$CTRL_PREFIX"
               -e TS_MODE=gateway -e "TS_HOSTNAME=$name-h$HOST_ID" -e "TS_SSH=$ts_ssh"
               -e "KHAOS_WG_PORT=$wg_port")   # relayed to the host over the tailnet
    [[ -n $ts_routes ]] && RUN_ARGS+=(-e "TS_ROUTES=$ts_routes")
    # a direct path for the other hosts' gateways on the same LAN: Docker
    # forwards the host's ADDR:PORT to tailscaled's port, and tailscaled offers it
    if [[ -n $ts_port ]]; then
      RUN_ARGS+=(-p "$ts_addr:$ts_port:$ts_port/udp"
                 -e "TS_PORT=$ts_port" -e "TS_LAN_ENDPOINT=$ts_addr:$ts_port")
    fi
    [[ $has_key == 1 ]] && RUN_ARGS+=(-v "$keyfile:/run/secrets/ts-authkey:ro" -e TS_AUTHKEY_FILE=/run/secrets/ts-authkey)
  fi

  log "starting the controller $name at $ip"
  start_node "$name" "$image"
}

controller_stop() {   # in the node manager (host caller only)
  local purge=0
  while (( $# )); do
    case $1 in
      --purge) purge=1; shift ;;
      *)       die "unknown option '$1'" ;;
    esac
  done
  # a host with khaos nodes always has its controller: only for tearing the host down
  local nodes
  nodes=$(docker ps -a --filter label=khaos.node=khaos --format '{{.Names}}' | sort | tr '\n' ' ')
  [[ -z $nodes ]] || die "khaos nodes still exist (${nodes% }) — a host with khaos nodes keeps its controller; remove them first"
  if docker container inspect "$CTRL" >/dev/null 2>&1; then
    [[ $(label "$CTRL" khaos.node) == controller ]] || die "$CTRL isn't the controller; not touching it"
    log "stopping the controller $CTRL ($([[ $purge == 1 ]] && echo "--purge: keys go too" || echo "keys kept; 'controller start' brings it back"))"
    docker rm -f "$CTRL" >/dev/null
  else
    warn "no controller ($CTRL) on this host"
  fi
  if [[ $purge == 1 && -d $NODES_DIR/$CTRL ]]; then
    log "deleting $NODES_DIR/$CTRL (keys, host key, Tailscale state)"
    rm -rf -- "${NODES_DIR:?}/$CTRL"
  fi
  refresh_dns
}

cmd_controller() {
  local sub=${1:-}; (( $# )) && shift
  case $sub in
    start)  controller_start "$@" ;;
    stop)   controller_stop "$@" ;;
    *)      die "usage: $0 controller start [key options] [--ts-authkey KEY] [--replace]  |  $0 controller stop [--purge]" ;;
  esac
}

cmd_remove() {
  local name=${1:-}; valid_name "$name"; shift
  local purge=0
  while (( $# )); do
    case $1 in
      --purge) purge=1; shift ;;
      *)       die "unknown option '$1'" ;;
    esac
  done
  local trust=""
  if docker container inspect "$name" >/dev/null 2>&1; then
    is_node "$name" || die "'$name' wasn't created by this script; not touching it"
    trust=$(label "$name" khaos.trust-group)
    [[ -z $trust ]] || trust_lock
    log "removing $name"
    docker rm -f "$name" >/dev/null
  else
    warn "no container named $name"
  fi
  # out of its trust group: no records, the others no longer accept or reach it. A node
  # added later under this name isn't in the group without --trust-group.
  [[ ! -d $NODES_DIR/$name ]] || trust_forget "$name"
  if [[ -n $trust ]]; then trust_apply "${trust%%:*}"; log "$name left trust group ${trust%%:*}"; fi
  if [[ $purge == 1 && -d $NODES_DIR/$name ]]; then
    log "deleting $NODES_DIR/$name (keys, host key, home and /workspace)"
    rm -rf -- "${NODES_DIR:?}/$name"
    rm -f -- "$CRED_DIR/nodes/$name"
  elif [[ $purge == 0 && -d $NODES_DIR/$name/data ]]; then
    log "kept $NODES_DIR/$name/data (home and /workspace; --purge deletes it)"
  fi
  refresh_dns
}

cmd_keys() {
  local name=${1:-}; valid_name "$name"; shift
  local append=0 clear=0 from=""
  while (( $# )); do
    case $1 in
      --key)      add_keys_from "${2:?--key needs a value}"; shift 2 ;;
      --key-file) [[ -r ${2:?} ]] || die "can't read $2"; add_keys_from "$(cat "$2")"; shift 2 ;;
      --github)   fetch_github_keys "${2:?}"; shift 2 ;;
      --from)     from=${2:?}; shift 2 ;;
      --append)   append=1; shift ;;
      --clear)    clear=1; shift ;;
      *)          die "unknown option '$1'" ;;
    esac
  done

  local user=""
  if docker container inspect "$name" >/dev/null 2>&1; then
    is_node "$name" || die "'$name' wasn't created by this script"
    user=$(label "$name" khaos.ssh-user)
  elif [[ -d $NODES_DIR/$name/authorized_keys ]]; then
    user=$(find "$NODES_DIR/$name/authorized_keys" -maxdepth 1 -type f ! -name '.*' -printf '%f\n' | head -n1)
  fi
  [[ -n $user ]] || die "unknown node '$name'"

  local file=$NODES_DIR/$name/authorized_keys/$user
  if [[ $clear == 1 ]]; then
    (( ${#KEYS[@]} == 0 )) || die "--clear can't be combined with new keys"
    : >"$file"; chmod 644 "$file"
    log "$name: all keys removed for $user — nobody can log in"
    return
  fi
  (( ${#KEYS[@]} )) || die "no keys given — use --key, --key-file or --github (or --clear)"
  write_keys "$name" "$user" "$append" "$from"
  log "$name: $(key_count "$file") key(s) for $user (active immediately)"
}

# ssh_snippet ROLE SHORT HOSTNAME USER JUMP PUBPORT — the ~/.ssh/config entry for a node.
# The comments say how this kind of node is reached. Never print a placeholder as a
# real setting: ssh would try to use it.
ssh_snippet() {
  local role=$1 short=$2 hostname=$3 user=$4 jump=$5 pubport=$6 from
  case $role in
    controller) from="Its host and other hosts' controllers reach it directly (a fixed address)" ;;
    manager)    from="The host's controller (and other hosts') reaches it directly" ;;
    *)          from="The host's controller (ctl) reaches it directly" ;;
  esac
  echo "Host $short"
  echo "  HostName $hostname"
  echo "  User $user"
  if [[ -n $pubport ]]; then
    echo "  # $from. It publishes SSH on port $pubport of its host"
    echo "  # (it's a bastion): from outside, connect to that port, no jump."
  elif [[ -n $jump ]]; then
    echo "  # $from; this jump through the bastion is for outside"
    echo "  ProxyJump $jump"
  else
    echo "  # $from. From outside khaos, set KHAOS_JUMP"
    echo "  # (your bastion controller) where you run khaos-nodes.sh --ssh-config"
    echo "  # (under sudo: --preserve-env=KHAOS_JUMP), or add a ProxyJump line yourself."
  fi
}

# host_controller NODE — the jump for NODE's entry when none is given, on a host: the
# host's controller (it reaches every host's nodes: CTRL_TO_KHAOS, through the tunnel),
# as "USER@IP STATUS KEYTYPE KEY". Nothing for the controller itself, or without one.
host_controller() {
  [[ $1 != "$CTRL" ]] || return 0
  local k v
  local -A d=()
  while IFS='=' read -r k v; do [[ -n $k ]] && d[$k]=$v; done \
    < <(manager_run node info "$CTRL" --machine 2>/dev/null || true)
  [[ -n ${d[user]:-} && -n ${d[hostkey]:-} ]] || return 0
  echo "${d[user]}@$(ctl_ip "$HOST_ID") ${d[status]:-?} ${d[hostkey]}"
}

jump_name() {   # USER@HOST[:PORT] -> its known_hosts name: HOST, or [HOST]:PORT
  local hp=${1#*@} h port=22
  h=${hp%:*}; [[ $hp == *:* ]] && port=${hp##*:}
  if [[ $port == 22 ]]; then echo "$h"; else echo "[$h]:$port"; fi
}

# client_jump mgr|ssh — the jump host for this client: -J, else KHAOS_JUMP, never in a
# controller (it reaches nodes and managers directly).
#   mgr: to reach node managers (-H). Not on a host: it goes through the tunnel.
#   ssh: the ProxyJump of --ssh-config entries. On a host too: your own ssh there
#        doesn't resolve khaos names, so it needs the bastion like any outside client.
client_jump() {
  if [[ -n $REMOTE_JUMP ]]; then echo "$REMOTE_JUMP"; return; fi
  [[ -n ${KHAOS_JUMP:-} && -z ${KHAOS_HOST:-} ]] || return 0
  if [[ $1 == mgr ]] && on_host; then return 0; fi
  echo "$KHAOS_JUMP"
}
valid_jump() {   # [user@]host[:port] — it ends up in ~/.ssh/config, so nothing else
  [[ $1 =~ ^([a-z_][a-z0-9_.-]{0,31}@)?[A-Za-z0-9]([A-Za-z0-9.-]{0,252})(:[0-9]{1,5})?$ ]] \
    || die "jump host must be [user@]host[:port], got '$1'"
}

cmd_info() {   # info NAME [--machine]   (--machine: key=value lines, for --ssh-config)
  local name=${1:-} machine=0; valid_name "$name"
  [[ ${2:-} == --machine ]] && machine=1
  docker container inspect "$name" >/dev/null 2>&1 || die "no container named $name"
  is_node "$name" || die "'$name' wasn't created by this script"

  local role user aliases net zone ip status pubport
  role=$(label "$name" khaos.node); user=$(label "$name" khaos.ssh-user); aliases=$(label "$name" khaos.dns)
  case $role in
    controller) net=$CTRL_NET  zone=h$HOST_ID ;;       # ctl.h<ID>
    manager)    net=$CTRL_NET  zone=ctl.h$HOST_ID ;;
    *)          net=$KHAOS_NET zone=h$HOST_ID ;;
  esac
  ip=$(docker inspect -f "{{with index .NetworkSettings.Networks \"$net\"}}{{.IPAddress}}{{end}}" "$name")
  [[ $role != controller ]] || ip=$(ctl_ip "$HOST_ID")   # fixed, also while it's stopped
  status=$(docker inspect -f '{{.State.Status}}' "$name")
  # SSH published on the host (a bastion): its first host port
  pubport=$(docker inspect -f '{{with index .HostConfig.PortBindings "22/tcp"}}{{range .}}{{.HostPort}} {{end}}{{end}}' "$name")
  pubport=${pubport%% *}

  local short=$name.$zone fqdn=$name.$zone.$DNS_DOMAIN a names=""
  for a in ${aliases//,/ }; do names+=" $a.$zone.$DNS_DOMAIN"; done
  local keyfile=$NODES_DIR/$name/authorized_keys/$user
  local pub=$NODES_DIR/$name/hostkeys/ssh_host_ed25519_key.pub
  local hostkey=""; [[ -f $pub ]] && hostkey=$(cut -d' ' -f1,2 "$pub")

  local ws vols mnts tmps tags creds trust
  IFS='|' read -r ws vols mnts tmps tags creds trust < <(docker inspect -f \
    '{{index .Config.Labels "khaos.workspace"}}|{{index .Config.Labels "khaos.volumes"}}|{{index .Config.Labels "khaos.mounts"}}|{{index .Config.Labels "khaos.tmpfs"}}|{{index .Config.Labels "khaos.tags"}}|{{index .Config.Labels "khaos.creds"}}|{{index .Config.Labels "khaos.trust-group"}}' "$name")
  [[ $role != khaos || -n $creds ]] || creds=all

  # the controller's address is fixed, so its entry needs no DNS (a host has none for khaos names)
  local hostname=$fqdn; [[ $role != controller ]] || hostname=$ip
  if [[ $machine == 1 ]]; then
    printf '%s\n' "node=$name" "host=$HOST_ID" "role=$role" "short=$short" "fqdn=$fqdn" "ip=$ip" \
      "hostname=$hostname" "user=$user" "hostkey=$hostkey" "pubport=$pubport" "status=$status" \
      "workspace=$ws" "volumes=$vols" "mounts=$mnts" "tmpfs=$tmps" "tags=$tags" "creds=$creds" \
      "trust_group=$trust"
    return
  fi

  echo "node:      $name ($role, host $HOST_ID, $status)"
  echo "ip:        ${ip:-?}"
  echo "dns:       $fqdn$names"
  echo "login:     $user  ($(key_count "$keyfile") key(s) in $keyfile)"
  if [[ $role == khaos && -d $NODES_DIR/$name/data ]]; then
    echo "data:      $NODES_DIR/$name/data  (home and /workspace, kept on --replace)"
  fi
  [[ -z $tags ]] || echo "tags:      ${tags//,/, }"
  [[ -z $creds ]] || echo "creds:     ${creds//,/, }  (credentials it gets: 'cred list')"
  if [[ -n $trust ]]; then
    local peers; peers=$(trust_members "${trust%%:*}" 2>/dev/null \
      | awk -F'|' -v me="$name|$HOST_ID|" 'index($0, me) != 1 {printf "%s%s.h%s%s", s, $1, $2, ($3 == "lead" ? " (lead)" : ""); s=", "}')
    echo "trust:     ${trust%%:*}, as $([[ $trust == *:lead ]] && echo its lead || echo a member) — with ${peers:-no others yet}  ('trust-group list')"
  fi
  [[ -z $ws ]] || echo "workspace: $ws  ($WS_DST, rw)"
  local e w=0 a b c
  for e in ${vols//,/ } ${mnts//,/ } ${tmps//,/ }; do
    IFS=: read -r a b c <<<"$e"
    [[ $b == /* ]] || b=$a          # tmpfs: DST:SIZE
    (( ${#b} <= w )) || w=${#b}
  done
  for e in ${vols//,/ }; do IFS=: read -r a b c <<<"$e"; printf 'mount:     %-*s  volume %s, %s\n' "$w" "$b" "$a" "$c"; done
  for e in ${mnts//,/ }; do IFS=: read -r a b c <<<"$e"; printf 'mount:     %-*s  host %s, %s\n' "$w" "$b" "$a" "$c"; done
  for e in ${tmps//,/ }; do IFS=: read -r a b <<<"$e"; printf 'mount:     %-*s  tmpfs %s\n' "$w" "$a" "$b"; done
  if [[ $(label "$name" khaos.tailscale) == 1 ]]; then
    local ts_ip ts_state
    ts_state=$(docker exec "$name" sh -c 'tailscale status --json 2>/dev/null | jq -r .BackendState' 2>/dev/null || true)
    ts_ip=$(docker exec "$name" tailscale ip -4 2>/dev/null || true)
    echo "tailscale: ${ts_state:-starting}${ts_ip:+, $ts_ip (machine $name-h$HOST_ID)}"
    [[ $ts_state == NeedsLogin ]] && echo "           log in via the URL in: docker logs $name"
  fi
  if [[ -n $hostkey ]]; then
    echo
    echo "# known_hosts:"
    echo "$short,$fqdn${ip:+,$ip} $hostkey"
  fi
  echo
  echo "# ~/.ssh/config  (--ssh-config on 'node add' writes both):"
  ssh_snippet "$role" "$short" "$hostname" "$user" "$(client_jump ssh)" "$pubport"
}

mounts_short() {   # mounts_short WS VOLS MNTS TMPS -> "ws:V +N", "+N" or "-"
  local n=0 e out=""
  for e in ${2//,/ } ${3//,/ } ${4//,/ }; do n=$((n + 1)); done
  [[ -z $1 ]] || out="ws:$1"
  (( n == 0 )) || out="${out:+$out }+$n"
  echo "${out:--}"
}

cmd_list() {
  local c name role ips user status ws vols mnts tmps tags
  printf '%-24s %-11s %-16s %-10s %-16s %-20s %s\n' NAME ROLE IP USER MOUNTS TAGS STATUS
  for c in $(docker ps -aq --filter label=khaos.node); do
    IFS='|' read -r name role ips user status ws vols mnts tmps tags < <(docker inspect -f \
      '{{.Name}}|{{index .Config.Labels "khaos.node"}}|{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}|{{index .Config.Labels "khaos.ssh-user"}}|{{.State.Status}}|{{index .Config.Labels "khaos.workspace"}}|{{index .Config.Labels "khaos.volumes"}}|{{index .Config.Labels "khaos.mounts"}}|{{index .Config.Labels "khaos.tmpfs"}}|{{index .Config.Labels "khaos.tags"}}' "$c")
    printf '%-24s %-11s %-16s %-10s %-16s %-20s %s\n' "${name#/}" "$role" "${ips% }" "$user" \
      "$(mounts_short "$ws" "$vols" "$mnts" "$tmps")" "${tags:--}" "$status"
  done
  local s; s=$(docker inspect -f '{{.State.Status}}' "$CTRL" 2>/dev/null || true)
  if [[ -z $s ]]; then
    warn "this host has no controller — on the host: khaos-nodes.sh controller start"
  elif [[ $s != running ]]; then
    warn "the controller $CTRL is $s — on the host: khaos-nodes.sh controller start"
  fi
}

# ---------------------------------------------------------------- manager --

# mount_roots_check — MOUNT_ROOTS from khaos.conf, on the host before the manager
# starts: real folders, nothing protected, Docker new enough. Sets ROOT_ARGS (mounted
# read-only at the same path into the manager, which checks --mount paths there).
ROOT_ARGS=()
mount_roots_check() {
  ROOT_ARGS=()
  (( ${#MOUNT_ROOTS[@]} )) || return 0
  local api ma mi r p hit listed=()
  api=$(docker version -f '{{.Server.APIVersion}}' 2>/dev/null || true)
  IFS=. read -r ma mi <<<"$api"
  [[ $ma =~ ^[0-9]+$ && $mi =~ ^[0-9]+$ ]] && (( ma > 1 || (ma == 1 && mi >= 44) )) \
    || die "MOUNT_ROOTS needs Docker Engine 25 or newer (API 1.44, for bind-recursive=disabled); this one has API ${api:-?} — empty MOUNT_ROOTS in $CONF, or update Docker (volumes and tmpfs work without it)"
  for r in "${MOUNT_ROOTS[@]}"; do
    [[ $r =~ ^/[A-Za-z0-9._/@+-]+$ && $r != *//* && $r != */ && /$r/ != */./* && /$r/ != */../* ]] \
      || die "MOUNT_ROOTS: bad path '$r' — absolute, A-Z a-z 0-9 . _ / @ + -, no . or .. or '//', no trailing /"
    [[ $(realpath -e -- "$r" 2>/dev/null || true) == "$r" ]] \
      || die "MOUNT_ROOTS: '$r' doesn't exist or has a symlink in its path — give the real path of a folder"
    [[ -d $r ]] || die "MOUNT_ROOTS: '$r' isn't a folder"
    if hit=$(deny_hit "$r"); then die "MOUNT_ROOTS: '$r' is, is under or contains $hit — never mounted"; fi
    [[ " ${listed[*]} " != *" $r "* ]] || die "MOUNT_ROOTS: '$r' is listed twice"
    listed+=("$r")
    # whoever can write in a root (or swap a folder above it) decides what nodes see
    p=$r
    while :; do
      if [[ $(stat -c %u "$p") != 0 ]] || (( 0$(stat -c %a "$p") & 022 )); then
        warn "MOUNT_ROOTS: $p is $(stat -c '%U:%G %a' "$p") — whoever can write there can change what '$r' gives nodes"
      fi
      [[ $p != / ]] || break
      p=$(dirname "$p")
    done
    ROOT_ARGS+=(--mount "type=bind,src=$r,dst=$r,readonly,bind-propagation=rprivate")
  done
  ROOT_ARGS+=(--label "khaos.mount-roots=$(IFS=,; echo "${MOUNT_ROOTS[*]}")")
}

# roots_current — before 'node add --mount' on the host: the manager must have the roots
# khaos.conf lists now (its own copy of the conf may be stale; its label is what's mounted)
roots_current() {
  local want have
  want=$(IFS=,; echo "${MOUNT_ROOTS[*]}")
  have=$(label "$MGR" khaos.mount-roots 2>/dev/null || true)
  [[ $want == "$have" ]] \
    || die "MOUNT_ROOTS changed — restart the node manager: khaos-nodes.sh manager start (it has: ${have:-none}; $CONF: ${want:-none})"
}

manager_start() {
  local ip image=$NODE_MGR_IMAGE from=""; ip=$(mgr_ip "$HOST_ID")
  while (( $# )); do
    case $1 in
      --key)      add_keys_from "${2:?--key needs a value}"; shift 2 ;;
      --key-file) [[ -r ${2:?} ]] || die "can't read $2"; add_keys_from "$(cat "$2")"; shift 2 ;;
      --github)   fetch_github_keys "${2:?}"; shift 2 ;;
      --from)     from=${2:?}; shift 2 ;;
      --image)    image=${2:?}; shift 2 ;;
      *)          die "unknown option '$1'" ;;
    esac
  done
  [[ -f $CONF ]] || die "the manager needs $CONF (it runs khaos-nodes.sh with this host's settings)"
  docker network inspect "$CTRL_NET" >/dev/null 2>&1 || die "network '$CTRL_NET' missing — run 'khaos-setup.sh up' first"
  docker image inspect "$image" >/dev/null 2>&1 \
    || die "image '$image' not found — build it: docker build -f images/nodemgr/Dockerfile -t $image ."
  mount_roots_check

  if docker container inspect "$MGR" >/dev/null 2>&1; then
    [[ $(label "$MGR" khaos.node) == manager ]] || die "a container named $MGR exists and isn't the manager"
    log "replacing existing $MGR"
    docker rm -f "$MGR" >/dev/null
  fi

  local akdir=$NODES_DIR/$MGR/authorized_keys
  if (( ${#KEYS[@]} )); then
    write_keys "$MGR" "$MGR" 0 "$from"
  elif [[ ! -s $akdir/$MGR ]]; then
    die "no SSH keys given — use --key, --key-file or --github (keys of the people/controllers allowed to manage nodes)"
  else
    log "keeping existing keys"
  fi
  mkdir -p "$NODES_DIR/$MGR/hostkeys"; chmod 700 "$NODES_DIR/$MGR/hostkeys"
  mkdir -p "$STATE_DIR/sync"; touch "$STATE_DIR/sync/authorized_keys"
  chmod 755 "$STATE_DIR/sync"; chmod 644 "$STATE_DIR/sync/authorized_keys"

  log "starting node manager at $ip"
  docker run -d --name "$MGR" --hostname "$MGR" --restart unless-stopped \
    --network "$CTRL_NET" --ip "$ip" --dns "$CTRL_PREFIX.$HOST_ID.2" \
    --dns-search "ctl.h$HOST_ID.$DNS_DOMAIN" --dns-search "h$HOST_ID.$DNS_DOMAIN" --dns-search "$DNS_DOMAIN" \
    --label khaos.node=manager --label "khaos.ssh-user=$MGR" --label "khaos.conf=$(readlink -f "$CONF")" \
    -e "SSH_USER=$MGR" -e SSH_SUDO=0 \
    -v /var/run/docker.sock:/var/run/docker.sock \
    -v "$STATE_DIR:$STATE_DIR" \
    -v "$(readlink -f "$CONF"):/opt/khaos/khaos.conf:ro" \
    -v "$NODES_DIR/$MGR/hostkeys:/etc/ssh/keys" \
    -v "$akdir:/etc/ssh/authorized_keys:ro" \
    -v "$STATE_DIR/sync:/etc/ssh/sync_keys:ro" \
    -e "SYNC_INTERVAL=$SYNC_INTERVAL" \
    "${ROOT_ARGS[@]}" \
    "$image" >/dev/null
  (( ${#MOUNT_ROOTS[@]} == 0 )) || log "host folders for --mount (read-only in the manager): ${MOUNT_ROOTS[*]}"

  local pub=$NODES_DIR/$MGR/hostkeys/ssh_host_ed25519_key.pub
  for _ in $(seq 1 30); do [[ -f $pub ]] && break; sleep 0.5; done
  refresh_dns "$MGR"
  echo
  cmd_info "$MGR"
  echo
  log "from any controller:  khaos-nodes.sh -H $HOST_ID node list"
}

cmd_manager() {
  local sub=${1:-}; (( $# )) && shift
  case $sub in
    start) manager_start "$@" ;;
    stop)
      if docker container inspect "$MGR" >/dev/null 2>&1; then
        [[ $(label "$MGR" khaos.node) == manager ]] || die "$MGR isn't the node manager"
        docker rm -f "$MGR" >/dev/null; log "node manager stopped (keys kept; 'manager start' brings it back)"
        refresh_dns
      else
        warn "node manager isn't running"
      fi ;;
    logs)  # the audit trail of remote commands ('docker logs nodemgr' also has sshd's)
      [[ -z ${1:-} || $1 =~ ^[0-9]{1,5}$ ]] || die "usage: $0 manager logs [N]"
      [[ -f $STATE_DIR/khaos-nodemgr.log ]] || die "no audit log yet ($STATE_DIR/khaos-nodemgr.log)"
      tail -n "${1:-50}" "$STATE_DIR/khaos-nodemgr.log" ;;
    status) manager_status "$@" ;;
    *) die "usage: $0 manager start [key options] [--image IMG]  |  $0 manager stop  |  $0 manager logs [N]  |  $0 manager status" ;;
  esac
}

# ------------------------------------------------------------------- status --
# controller status / manager status: on the host, straight from Docker (read-only), so
# they work while the node manager is down. node status: through the node manager, like
# node list (-H too). One line per check — ok, !! (works, but look at it) or xx (broken);
# the exit status is 1 if anything is broken.
ST_BAD=0
st() {   # st ok|warn|bad WHAT TEXT
  local m
  case $1 in
    ok)   m='ok' ;;
    warn) m='!!'; [[ ! -t 1 ]] || m='\e[1;33m!!\e[0m' ;;
    bad)  m='xx'; [[ ! -t 1 ]] || m='\e[1;31mxx\e[0m'; ST_BAD=1 ;;
  esac
  printf '  %b %-10s %s\n' "$m" "$2" "$3"
}
since() { date -d "$1" '+%Y-%m-%d %H:%M' 2>/dev/null || echo "$1"; }

st_container() {   # st_container NAME — state, health, uptime, restarts; 1 if not running
  local s h started rc ex more
  IFS='|' read -r s h started rc ex < <(docker inspect -f \
    '{{.State.Status}}|{{if .State.Health}}{{.State.Health.Status}}{{end}}|{{.State.StartedAt}}|{{.RestartCount}}|{{.State.ExitCode}}' "$1")
  more="restarts: $rc"
  case $s in
    running)
      case $h in
        unhealthy) st bad container "running since $(since "$started"), unhealthy, $more — docker inspect -f '{{json .State.Health}}' $1" ;;
        starting)  st ok  container "running since $(since "$started"), health check pending, $more" ;;
        *)         st ok  container "running since $(since "$started")${h:+, $h}, $more" ;;
      esac ;;
    exited) st bad container "exited (code $ex), $more — docker logs $1" ;;
    *)      st bad container "$s, $more — docker logs $1" ;;
  esac
  [[ $s == running ]]
}

st_image() {   # st_image NAME IMAGE HOW — does NAME run IMAGE's current build?
  local want have
  want=$(docker image inspect -f '{{.Id}}' "$2" 2>/dev/null || true)
  have=$(docker inspect -f '{{.Image}}' "$1")
  if [[ -z $want ]]; then st warn image "$2 isn't on this host any more (it runs ${have:7:12})"
  elif [[ $want == "$have" ]]; then st ok image "$2 (${have:7:12})"
  else st warn image "$2 was rebuilt since it started — $3 to update"; fi
}

manager_status() {   # on the host
  (( $# == 0 )) || die "usage: $0 manager status"
  ST_BAD=0
  echo "node manager $MGR (host $HOST_ID, $(mgr_ip "$HOST_ID"))"
  if ! docker container inspect "$MGR" >/dev/null 2>&1; then
    st bad container "none — khaos-nodes.sh manager start --key-file <admin key.pub>"; return 1
  fi
  [[ $(label "$MGR" khaos.node) == manager ]] || { st bad container "$MGR exists, but isn't the node manager"; return 1; }
  local up=0; if st_container "$MGR"; then up=1; fi
  st_image "$MGR" "$NODE_MGR_IMAGE" "khaos-nodes.sh manager start"
  if (( up )); then
    if mgr_script_current; then st ok scripts "the same khaos-nodes.sh / khaos-setup.sh as $SELF_DIR"
    else st bad scripts "not the khaos-nodes.sh / khaos-setup.sh in $SELF_DIR: node commands refused — make images (or docker build -f images/nodemgr/Dockerfile -t $NODE_MGR_IMAGE .), then manager start"; fi
  fi
  local c want have
  c=$(label "$MGR" khaos.conf)
  if [[ $c == "$(readlink -f "$CONF")" ]]; then st ok conf "$c"
  else st warn conf "started with ${c:-another khaos.conf}, not $(readlink -f "$CONF") — manager start"; fi
  want=$(IFS=,; echo "${MOUNT_ROOTS[*]}"); have=$(label "$MGR" khaos.mount-roots)
  if [[ $want != "$have" ]]; then st warn mounts "MOUNT_ROOTS changed (it has: ${have:-none}; khaos.conf: ${want:-none}) — manager start"
  elif [[ -n $want ]]; then st ok mounts "host folders for --mount: ${want//,/ }"; fi
  local n s; n=$(key_count "$NODES_DIR/$MGR/authorized_keys/$MGR"); s=$(key_count "$STATE_DIR/sync/authorized_keys")
  if (( n )); then st ok keys "$n admin key(s), $s sync key(s) (other hosts' managers)"
  else st warn keys "no admin keys: only this host can use it — manager start --key-file <admin key.pub>"; fi
  # the proxy-domain sync with the other hosts' managers (the .down-ID marks are its own)
  local ids id
  ids=$(peer_host_ids | sort -un | awk -v me="$HOST_ID" '$1 != me')
  if [[ -z $ids ]]; then
    st ok sync "no WireGuard peers: nothing to sync"
  elif [[ ! -f $STATE_DIR/sync_key ]]; then
    st bad sync "no sync key — khaos-setup.sh wg-keys, and exchange peer lines again"
  else
    for id in $ids; do
      if [[ $up == 0 ]]; then st bad sync "host $id: not syncing (the manager isn't running)"
      elif [[ -f $STATE_DIR/sync/.down-$id ]]; then
        st warn sync "host $id: its node manager unreachable since $(since "@$(stat -c %Y "$STATE_DIR/sync/.down-$id")") — is the tunnel up? its sync key exchanged?"
      else st ok sync "host $id: proxy domains in sync (every ${SYNC_INTERVAL}s)"; fi
    done
  fi
  local last=""
  [[ ! -f $STATE_DIR/khaos-nodemgr.log ]] || last=$(tail -n 1 "$STATE_DIR/khaos-nodemgr.log" | cut -d' ' -f1)
  st ok log "$STATE_DIR/khaos-nodemgr.log (last entry: $(if [[ -n $last ]]; then since "$last"; else echo none; fi)) — manager logs"
  return "$ST_BAD"
}

peer_gateways() {   # "ID 100.x" per WireGuard peer: its gateway's tailnet address (its endpoint)
  local s id key ep
  { for s in "${WG_PEERS[@]}"; do echo "$s"; done
    if [[ -f $STATE_DIR/peers ]]; then grep -v '^#' "$STATE_DIR/peers" || true; fi
  } | while IFS='|' read -r id key ep _; do
    [[ -n $id ]] && echo "$id ${ep%:*}"
  done | sort -un
}

# What tailscaled in ctl says, as lines for ts_report:
#   self|STATE|100.x|HOSTNAME|PRIMARY-ROUTES|AUTH-URL
#   peer|100.x|NAME|ONLINE|ACTIVE|CUR-ADDR|RELAY      (every peer; NAME: its MagicDNS name)
# shellcheck disable=SC2016  # jq, not shell
TS_JQ='"self|\(.BackendState // "")|\(.Self.TailscaleIPs[0] // "")|\(.Self.HostName // "")|\((.Self.PrimaryRoutes // []) | join(","))|\(.AuthURL // "")",
  (.Peer // {} | .[]
   | (((.DNSName // "") | split(".")[0]) // "") as $d
   | "peer|\(.TailscaleIPs[0] // "")|\(if $d != "" then $d else (.HostName // "") end)|\(.Online)|\(.Active)|\(.CurAddr // "")|\(.Relay // "")")'

# ts_report — TS_JQ's lines on stdin; the tailnet lines, and one per WireGuard peer's
# gateway, found by its tailnet address (the peer line's endpoint), not by its name
ts_report() {
  local kind a b c d e f self=0 gws id ip seen=" " who
  gws=$(peer_gateways | awk -v me="$HOST_ID" '$1 != me')
  while IFS='|' read -r kind a b c d e f; do
    case $kind in
      self)
        self=1
        case $a in
          Running)
            st ok tailscale "$b as $c"
            if [[ -n $d ]]; then st ok routes "${d//,/ } (approved)"
            else st warn routes "the controller subnet isn't approved yet: remote clients can't reach it — approve it in the Tailscale admin console"; fi ;;
          NeedsLogin) st bad tailscale "not logged in — ${e:-the login URL is in: docker logs $CTRL}" ;;
          *)          st bad tailscale "${a:-no answer from tailscaled} — docker logs $CTRL" ;;
        esac ;;
      peer)
        [[ -n $a ]] || continue
        id=$(awk -v ip="$a" '$2 == ip {print $1; exit}' <<<"$gws")
        [[ -n $id ]] || continue      # not a gateway of ours (a laptop, a remote client)
        seen+="$id "
        who=ctl-h$id; [[ $b == "$who" ]] || who+=" (named '$b' on the tailnet, not $who)"
        if [[ $c != true ]]; then st warn "host $id" "$who $a: offline (that host's controller is down or logged out)"
        elif [[ $e == "$CTRL_PREFIX".* ]]; then
          st bad "host $id" "$who $a: direct to $e — through the khaos tunnel, inside itself (a loop: tailscaled and WireGuard busy) — khaos-setup.sh apply on both hosts"
        elif [[ -n $e ]]; then st ok "host $id" "$who $a: online, direct to $e"
        elif [[ $d == true && -n $f ]]; then st warn "host $id" "$who $a: online, through Tailscale's relay ($f): works, but slower — no direct UDP path (tailscale netcheck on both hosts)"
        else st ok "host $id" "$who $a: online, idle"; fi ;;
    esac
  done
  [[ $self == 1 ]] || st bad tailscale "no answer from tailscaled — docker logs $CTRL"
  # every WireGuard peer's gateway must be on the tailnet: the tunnel runs through it
  while read -r id ip; do
    [[ -z $id || $seen == *" $id "* ]] \
      || st bad "host $id" "its gateway $ip (its peer line's endpoint) isn't on this tailnet — logged out? re-registered with a new address (then a new 'wg-keys' line)? ACLs?"
  done <<<"$gws"
}

st_lan() {   # ctl's Tailscale port on the host's LAN address, as it was started
  local ep pub
  ep=$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$CTRL" | sed -n 's/^TS_LAN_ENDPOINT=//p')
  [[ -n $ep ]] || return 0
  pub=$(docker port "$CTRL" "${ep##*:}/udp" 2>/dev/null | head -n1)
  if [[ $pub != "$ep" ]]; then
    st bad lan "$ep isn't forwarded to it (Docker publishes: ${pub:-nothing}) — controller start"
  elif ! iptables -S KHAOS-FWD 2>/dev/null | awk -v d="-d $(ctl_ip "$HOST_ID")/32 " -v p="--dport ${ep##*:} " \
         'index($0, d) && index($0, "-p udp ") && index($0, p) && index($0, "DNAT") && / -j ACCEPT$/ {f=1} END {exit !f}'; then
    st bad lan "the firewall doesn't let $ep in — khaos-setup.sh apply"
  else
    st ok lan "offers $ep to the tailnet: a direct path for gateways on the same LAN"
  fi
}

controller_status() {   # on the host
  (( $# == 0 )) || die "usage: $0 controller status"
  ST_BAD=0
  echo "controller $CTRL (host $HOST_ID, $(ctl_ip "$HOST_ID"))"
  if ! docker container inspect "$CTRL" >/dev/null 2>&1; then
    st bad container "none — khaos-nodes.sh controller start"; return 1
  fi
  [[ $(label "$CTRL" khaos.node) == controller ]] || { st bad container "$CTRL exists, but isn't the controller"; return 1; }
  local up=0; if st_container "$CTRL"; then up=1; fi
  # settings: what 'controller start' would make of khaos.conf now (as controller_host
  # and controller_start do), against what it was made from
  local out img ts=$CONTROLLER_TAILSCALE proxy=$NODE_PROXY has_key=0 ts_addr=""
  [[ -z $CONTROLLER_TS_PORT ]] || ts_addr=$(ts_lan_addr)
  if ! out=$(controller_check "$CONTROLLER_USER" "$CONTROLLER_SUDO" "$CONTROLLER_TAILSCALE" "$CONTROLLER_TS_SSH" \
               "$CONTROLLER_INTERNET" "$CONTROLLER_PUBLISH" "$CONTROLLER_TS_ROUTES" "$NODE_PROXY" "$WG_PORT" \
               "$CONTROLLER_TS_PORT" "$ts_addr" 2>&1); then
    st bad settings "khaos.conf: ${out#*$'\e[0m' }"
  elif ! img=$(docker image inspect -f '{{.Id}}' "$CONTROLLER_IMAGE" 2>/dev/null); then
    st warn settings "$CONTROLLER_IMAGE isn't on this host — 'controller start' needs it"
  else
    [[ ! ( $ts == 1 && $CONTROLLER_INTERNET == 1 ) ]] || proxy=""
    [[ $ts != 1 || ! ( -f $NODES_DIR/$CTRL/ts-authkey || -n $TS_AUTHKEY ) ]] || has_key=1
    if [[ $(ctl_config "$img" "$(ctl_ip "$HOST_ID")" "$CONTROLLER_USER" "$CONTROLLER_SUDO" "$ts" \
              "$CONTROLLER_TS_ROUTES" "$CONTROLLER_TS_SSH" "$TS_GATEWAY_DNS" "$has_key" "$CONTROLLER_INTERNET" \
              "$CONTROLLER_PUBLISH" "$proxy" "$WG_PORT" "$CONTROLLER_TS_PORT" "$ts_addr") == "$(label "$CTRL" khaos.ctl-config)" ]]; then
      st ok settings "as in khaos.conf, on the current $CONTROLLER_IMAGE"
    else
      st warn settings "khaos.conf (CONTROLLER_*, NODE_PROXY, WG_PORT), the host's LAN address or $CONTROLLER_IMAGE changed since it was made — controller start"
    fi
  fi
  local user pub n; user=$(label "$CTRL" khaos.ssh-user)
  n=$(key_count "$NODES_DIR/$CTRL/authorized_keys/$user")
  pub=$(docker inspect -f '{{with index .HostConfig.PortBindings "22/tcp"}}{{range .}}{{.HostPort}} {{end}}{{end}}' "$CTRL")
  pub=${pub%% *}
  if (( n )); then st ok ssh "$user, $n key(s)${pub:+; published on host port $pub}"
  else st warn ssh "no keys for $user: nobody can log in — controller start --key-file <key.pub>"; fi
  local peers; peers=$(peer_host_ids | sort -un | awk -v me="$HOST_ID" '$1 != me' | tr '\n' ' ')
  if [[ $(label "$CTRL" khaos.tailscale) != 1 ]]; then
    st ok tailscale "off (not a gateway)"
  elif [[ $up == 0 ]]; then
    st bad tailscale "down with the container"
  else
    ts_report < <(docker exec "$CTRL" tailscale status --json 2>/dev/null \
                    | docker exec -i "$CTRL" jq -r "$TS_JQ" 2>/dev/null || true)
    st_lan
    [[ -n $peers ]] || return "$ST_BAD"
    # the tunnel to the other hosts runs through it
    if docker exec "$CTRL" iptables -t nat -S KHAOS-TS-PRE 2>/dev/null \
         | grep -qF -- "--to-destination $CTRL_PREFIX.$HOST_ID.1:$WG_PORT"; then
      st ok relay "the tunnel (udp/$WG_PORT) to this host"
    else
      st bad relay "doesn't relay the tunnel (udp/$WG_PORT) — controller start (needs /dev/net/tun)"
    fi
  fi
  return "$ST_BAD"
}

cmd_status() {   # node status [NAME...] — in the node manager: khaos nodes
  local nodes=() n s h started rc ex img id want state image bad=0
  for n in "$@"; do
    valid_name "$n"
    docker container inspect "$n" >/dev/null 2>&1 || die "no container named $n"
    [[ $(label "$n" khaos.node) == khaos ]] || die "'$n' isn't a khaos node — on its host: khaos-nodes.sh controller status / manager status"
    nodes+=("$n")
  done
  (( $# )) || mapfile -t nodes < <(docker ps -a --filter label=khaos.node=khaos --format '{{.Names}}' | sort)
  (( ${#nodes[@]} )) || { echo "no khaos nodes on host $HOST_ID"; return 0; }
  printf '%-24s %-14s %-10s %-17s %-8s %s\n' NAME STATE HEALTH SINCE RESTARTS IMAGE
  for n in "${nodes[@]}"; do
    IFS='|' read -r s h started rc ex img id < <(docker inspect -f \
      '{{.State.Status}}|{{if .State.Health}}{{.State.Health.Status}}{{end}}|{{.State.StartedAt}}|{{.RestartCount}}|{{.State.ExitCode}}|{{.Config.Image}}|{{.Image}}' "$n")
    state=$s; [[ $s != exited ]] || state="exited ($ex)"
    [[ $s == running ]] || h=""   # a stopped container keeps its last health check's
    want=$(docker image inspect -f '{{.Id}}' "$img" 2>/dev/null || true)
    if [[ -z $want ]]; then image="$img (gone)"
    elif [[ $want == "$id" ]]; then image=$img
    else image="$img (rebuilt: node add $n --replace)"; fi
    [[ $s == running && $h != unhealthy ]] || bad=1
    printf '%-24s %-14s %-10s %-17s %-8s %s\n' "$n" "$state" "${h:--}" \
      "$(if [[ $s == running ]]; then since "$started"; else echo -; fi)" "$rc" "$image"
  done
  return "$bad"
}

usage() { awk 'NR>1 && /^#/ {sub(/^# ?/, ""); print; next} NR>1 {exit}' "$0"; exit 1; }

# cmd_help CMD — the parts of the help above that are about CMD: the paragraphs
# (separated by a bare '#') that start with one of its headings. Empty for an unknown CMD.
# No backslashes in the regexes: gawk unescapes -v values, mawk doesn't ([(] for '(').
cmd_help() {
  local re
  case $1 in
    node)        re="^(Commands:|Key options |Other node add options:|Mounts [(]node add)" ;;
    volume)      re="^Managed volumes " ;;
    cred)        re="^Credentials " ;;
    trust-group) re="^Trust groups " ;;
    controller)  re="^(The controller |The controller's settings |Key options )" ;;
    manager)     re="^(  manager start |Key options |Mount settings )" ;;
    proxy)       re="^Edge proxy " ;;
    *)           return 0 ;;
  esac
  awk -v re="$re" -v self="$(basename "$0")" '
    NR == 1 { next }
    !/^#/ { exit }
    { sub(/^# ?/, "") }
    $0 == "" { in_par = 0; next }
    !in_par { in_par = 1; on = ($0 ~ re); if (on && n++) print "" }
    on { print }
    END { if (n) printf "\nWhich host (-H, -i, -J, --via) and everything else: %s --help\n", self }
  ' "$0"
}

# -------------------------------------------------------------------- proxy --
# Allowed domains are a GLOBAL list, synced between all hosts, plus an optional
# LOCAL list per host. The global list is kept as a state file: one line per
# domain with its latest change —  domain <TAB> add|del <TAB> time(ns) <TAB> host-id.
# Merging two states keeps, per domain, the newest change (ties: higher host id),
# so every host ends up with the same list whatever order updates arrive in, and
# deletions stick. The node manager pulls the other hosts' states every
# SYNC_INTERVAL seconds ('proxy sync' does it now). Squid reads the effective list:
# global adds + local entries, minus entries covered by a broader .domain.

proxy_running() {
  [[ $(docker inspect -f '{{.State.Running}}' "$PROXY_CONTAINER" 2>/dev/null) == true ]]
}

proxy_reload() {   # apply the effective list to a running proxy
  proxy_running || { log "proxy not running on this host — the list is used when it starts"; return 0; }
  docker exec "$PROXY_CONTAINER" squid -k parse -f /etc/squid/squid.conf >/dev/null 2>&1 || return 1
  docker exec "$PROXY_CONTAINER" squid -k reconfigure -f /etc/squid/squid.conf
}

norm_domain() {   # "*.Example.COM." -> ".example.com"; validates
  local d=${1,,}
  d=${d%.}
  [[ $d == \*.* ]] && d=${d#\*}
  [[ $d =~ ^\.?([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$ ]] \
    || die "not a domain: '$1' (use example.com, or .example.com / *.example.com for subdomains too)"
  echo "$d"
}

covers() {   # covers ENTRY DOMAIN -> does allow-list ENTRY match DOMAIN?
  local e=$1 d=$2
  [[ $e == "$d" ]] && return 0
  [[ $e == .* ]] || return 1
  [[ ${d#.} == "${e#.}" || $d == *"$e" ]]
}

now_ts() { printf '%020d' "$(date +%s%N)"; }

state_merge() {   # merge state files/stdin -> newest change per domain, sorted
  awk -F'\t' '
    NF == 4 && $2 ~ /^(add|del)$/ && $3 ~ /^[0-9]{20}$/ && $4 ~ /^[0-9]+$/ {
      k = $1; t = $3 ""
      if (!(k in ts) || t > ts[k] || (t == ts[k] && $4 + 0 > org[k] + 0)) { ts[k] = t; op[k] = $2; org[k] = $4 }
    }
    END { for (k in ts) printf "%s\t%s\t%s\t%s\n", k, op[k], ts[k], org[k] }' "$@" | sort
}

global_domains() { state_merge "$STATE_FILE" | awk -F'\t' '$2 == "add" {print $1}'; }
local_domains()  { grep -v '^[[:space:]]*$' "$LOCAL_FILE" || true; }

minimal_cover() {   # stdin domains -> drop exact duplicates and entries covered by a broader one
  local all=() d e keep
  mapfile -t all < <(sort -u)
  for d in "${all[@]}"; do
    keep=1
    for e in "${all[@]}"; do
      [[ $e != "$d" ]] && covers "$e" "$d" && { keep=0; break; }
    done
    if [[ $keep == 1 ]]; then echo "$d"; fi
  done
}

proxy_files() {   # create the list files
  mkdir -p "$PROXY_DIR"; chmod 755 "$STATE_DIR" "$PROXY_DIR"
  touch "$PROXY_LIST" "$LOCAL_FILE" "$STATE_FILE"; chmod 644 "$PROXY_LIST" "$LOCAL_FILE" "$STATE_FILE"
}

apply_lists() {   # write the effective list and reload; on failure restore and die
  local backup_state=$1 backup_local=$2 tmp
  tmp=$(mktemp "$PROXY_DIR/.domains.XXXXXX")
  { global_domains; local_domains; } | minimal_cover >"$tmp"
  chmod 644 "$tmp"
  cmp -s "$tmp" "$PROXY_LIST" && { rm -f "$tmp"; return 0; }
  mv -f "$tmp" "$PROXY_LIST"
  if ! proxy_reload; then
    warn "proxy rejected the new list — restoring the previous one"
    cp -f "$backup_state" "$STATE_FILE"; cp -f "$backup_local" "$LOCAL_FILE"
    { global_domains; local_domains; } | minimal_cover >"$PROXY_LIST"
    proxy_reload || true
    die "list not changed"
  fi
}

lock_proxy() { exec 9>"$PROXY_DIR/.lock"; flock 9; }

cmd_proxy_domains() {
  local sub=${1:-list}; (( $# )) && shift
  local scope=global
  case $sub in
    list)
      proxy_files
      local mode="" d e by
      mode=$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$PROXY_CONTAINER" 2>/dev/null \
               | sed -n 's/^PROXY_MODE=//p' | head -1 || true)
      echo "# host $HOST_ID proxy: ${mode:-?} mode$(proxy_running || echo ', not running')"
      echo "# global = synced to all hosts, local = this host only"
      local eff=() all=()
      mapfile -t eff <"$PROXY_LIST"
      { global_domains | sed 's/$/\tglobal/'; local_domains | sed 's/$/\tlocal/'; } | sort -u |
      while IFS=$'\t' read -r d e; do
        by=""
        if [[ " ${eff[*]} " != *" $d "* ]]; then
          for x in "${eff[@]}"; do covers "$x" "$d" && { by=" (covered by $x)"; break; }; done
        fi
        printf '%-40s %-6s%s\n' "$d" "$e" "$by"
      done
      return ;;
    add|remove) ;;
    *) die "usage: proxy domains list | add [--local] DOMAIN... | remove [--local] DOMAIN..." ;;
  esac
  if [[ ${1:-} == --local ]]; then scope=local; shift; fi
  (( $# )) || die "usage: proxy domains $sub [--local] DOMAIN..."

  # validate everything first, so a typo changes nothing
  local norm=() raw d
  for raw in "$@"; do d=$(norm_domain "$raw") || exit 1; norm+=("$d"); done

  proxy_files; lock_proxy
  local bs bl; bs=$(mktemp); bl=$(mktemp)
  cp "$STATE_FILE" "$bs"; cp "$LOCAL_FILE" "$bl"
  local changed=0 ts; ts=$(now_ts)

  for d in "${norm[@]}"; do
    if [[ $scope == local ]]; then
      if [[ $sub == add ]]; then
        if grep -qxF "$d" "$LOCAL_FILE"; then log "$d is already in the local list"
        else echo "$d" >>"$LOCAL_FILE"; log "allowed on this host only: $d"; changed=1; fi
      else
        if grep -qxF "$d" "$LOCAL_FILE"; then
          grep -vxF "$d" "$LOCAL_FILE" >"$LOCAL_FILE.tmp" || true; mv -f "$LOCAL_FILE.tmp" "$LOCAL_FILE"
          log "removed from the local list: $d"; changed=1
        else warn "$d isn't in the local list"; fi
      fi
    else
      local cur; cur=$(state_merge "$STATE_FILE" | awk -F'\t' -v d="$d" '$1 == d {print $2}')
      if [[ $sub == add ]]; then
        if [[ $cur == add ]]; then log "$d is already in the global list"; continue; fi
        printf '%s\tadd\t%s\t%s\n' "$d" "$ts" "$HOST_ID" >>"$STATE_FILE"
        log "allowed on all hosts: $d"; changed=1
      else
        if [[ $cur != add ]]; then
          if grep -qxF "$d" "$LOCAL_FILE"; then warn "$d is in the local list — use: proxy domains remove --local $d"
          else warn "$d isn't in the global list"; fi
          continue
        fi
        printf '%s\tdel\t%s\t%s\n' "$d" "$ts" "$HOST_ID" >>"$STATE_FILE"
        log "removed from all hosts: $d"; changed=1
      fi
    fi
  done

  if [[ $changed == 1 ]]; then
    state_merge "$STATE_FILE" >"$STATE_FILE.tmp"; chmod 644 "$STATE_FILE.tmp"; mv -f "$STATE_FILE.tmp" "$STATE_FILE"
    apply_lists "$bs" "$bl"
    log "$(grep -c . "$PROXY_LIST" || true) domain(s) in effect on host $HOST_ID"
    [[ $scope == local ]] || log "other hosts pick this up within ${SYNC_INTERVAL}s (or now: proxy sync on them)"
  fi
  rm -f "$bs" "$bl"
}

cmd_proxy_state() {   # print the global state (read by other hosts' node managers)
  proxy_files
  state_merge "$STATE_FILE"
}

peer_host_ids() {   # HOST_IDs of the WireGuard peers (khaos.conf + peers file)
  local s
  for s in "${WG_PEERS[@]}"; do echo "${s%%|*}"; done
  if [[ -f $STATE_DIR/peers ]]; then { grep -v '^#' "$STATE_DIR/peers" || true; } | cut -d'|' -f1; fi
}

cmd_proxy_sync() {   # pull the other hosts' global lists, merge, apply
  local quiet=0
  [[ ${1:-} == --quiet ]] && quiet=1
  # runs in the node manager (its controller IP is what peers accept)
  local key=$STATE_DIR/sync_key kh=$STATE_DIR/sync/known_hosts
  [[ -f $key ]] || die "no sync key — run 'khaos-setup.sh wg-keys' on this host and re-exchange peer lines"
  mkdir -p "$STATE_DIR/sync"

  proxy_files; lock_proxy
  local bs bl incoming; bs=$(mktemp); bl=$(mktemp); incoming=$(mktemp)
  cp "$STATE_FILE" "$bs"; cp "$LOCAL_FILE" "$bl"
  local id ip out max ok=0 failed=0
  max=$(printf '%020d' "$(( $(date +%s) + 300 ))000000000")
  for id in $(peer_host_ids | sort -un); do
    [[ $id == "$HOST_ID" ]] && continue
    ip=$(mgr_ip "$id")
    if out=$(printf '%s\0' proxy state | timeout 20 ssh -T -i "$key" -o BatchMode=yes -o ConnectTimeout=5 \
               -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="$kh" \
               "nodemgr@$ip" nodemgr 2>/dev/null); then
      # accept only well-formed lines, and nothing dated more than 5 minutes ahead
      printf '%s\n' "$out" | awk -F'\t' -v max="$max" \
        'NF == 4 && $1 ~ /^\.?[a-z0-9.-]+$/ && $2 ~ /^(add|del)$/ && $3 ~ /^[0-9]{20}$/ && ($3 "") <= max && $4 ~ /^[0-9]+$/' >>"$incoming"
      ok=$((ok + 1)); rm -f "$STATE_DIR/sync/.down-$id"
    else
      failed=$((failed + 1))
      if [[ $quiet == 0 || ! -f $STATE_DIR/sync/.down-$id ]]; then
        warn "host $id: can't read its list (node manager at $ip down, or its sync key not exchanged)"
      fi
      touch "$STATE_DIR/sync/.down-$id"
    fi
  done

  local merged; merged=$(mktemp)
  state_merge "$STATE_FILE" "$incoming" >"$merged"
  if ! cmp -s "$merged" <(state_merge "$STATE_FILE"); then
    chmod 644 "$merged"; mv -f "$merged" "$STATE_FILE"
    apply_lists "$bs" "$bl"
    log "synced from $ok host(s): $(grep -c . "$PROXY_LIST" || true) domain(s) in effect"
  else
    rm -f "$merged"
    [[ $quiet == 1 ]] || log "in sync with $ok host(s)$( (( failed )) && echo ", $failed unreachable")"
  fi
  rm -f "$bs" "$bl" "$incoming"
}

proxy_start() {
  local ip=$PROXY_IP mode=$PROXY_MODE image=$PROXY_IMAGE update_nodes=0
  while (( $# )); do
    case $1 in
      --ip)    ip=${2:?}; shift 2 ;;
      --mode)  mode=${2:?}; shift 2 ;;
      --image) image=${2:?}; shift 2 ;;
      --update-nodes) update_nodes=1; shift ;;
      *)       die "unknown option '$1'" ;;
    esac
  done
  [[ $mode == allowlist || $mode == open ]] || die "--mode must be allowlist or open"
  [[ $ip == "${EDGE_SUBNET%.*}".* ]] || die "--ip must be in the edge subnet $EDGE_SUBNET"
  docker network inspect "$EDGE_NET" >/dev/null 2>&1 || die "network '$EDGE_NET' missing — run 'khaos-setup.sh up' first"
  docker image inspect "$image" >/dev/null 2>&1 || die "image '$image' not found — build it: docker build -t $image images/edge-proxy/"

  if docker container inspect "$PROXY_CONTAINER" >/dev/null 2>&1; then
    [[ $(label "$PROXY_CONTAINER" khaos.node) == proxy ]] || die "a container named $PROXY_CONTAINER exists and isn't the proxy"
    docker rm -f "$PROXY_CONTAINER" >/dev/null
  fi
  proxy_files
  { global_domains; local_domains; } | minimal_cover >"$PROXY_LIST"

  log "starting proxy at $ip:3128 (mode: $mode)"
  docker run -d --name "$PROXY_CONTAINER" --hostname "$PROXY_CONTAINER" --restart unless-stopped \
    --network "$EDGE_NET" --ip "$ip" \
    --label khaos.node=proxy \
    -e "PROXY_MODE=$mode" -e "PROXY_CLIENTS=$KHAOS_PREFIX.0.0/16 $CTRL_PREFIX.0.0/16" \
    -v "$PROXY_DIR:/etc/squid/allow:ro" \
    "$image" >/dev/null

  local r found=0
  for r in "${KHAOS_TO_EDGE[@]}"; do [[ $r == "tcp:$ip:3128" ]] && found=1; done
  if [[ $found == 0 ]]; then
    warn "khaos can't reach the proxy yet: add \"tcp:$ip:3128\" to KHAOS_TO_EDGE in $(conf_shown), then 'khaos-setup.sh apply'"
  fi
  [[ $mode == open ]] || [[ -s $PROXY_LIST ]] \
    || warn "allow-list is empty, so nothing gets through yet: khaos-nodes.sh proxy domains add <domain>"
  log "nodes use it with: --proxy http://$ip:3128 (or NODE_PROXY in $(conf_shown))"
  if [[ $update_nodes == 1 ]]; then proxy_update_nodes "http://$ip:3128"; fi
}

# Existing khaos nodes: a container's environment can't change, so the proxy settings go
# into /etc/profile.d (read by SSH logins; kept across restarts, separate from the
# entrypoint's container-env.sh). The node's own app gets them when it's recreated.
proxy_update_nodes() {   # proxy_update_nodes URL
  local url=$1 np c name cur f n=0 v
  np=$(node_no_proxy)
  f=$(mktemp); chmod 644 "$f"
  {
    echo "# the edge proxy — set by 'khaos-nodes.sh proxy start --update-nodes'"
    for v in HTTP_PROXY HTTPS_PROXY http_proxy https_proxy; do printf 'export %s=%q\n' "$v" "$url"; done
    for v in NO_PROXY no_proxy; do printf 'export %s=%q\n' "$v" "$np"; done
  } >"$f"
  for c in $(docker ps -aq --filter label=khaos.node=khaos); do
    name=$(docker inspect -f '{{.Name}}' "$c"); name=${name#/}
    cur=$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$c" | sed -n 's/^HTTPS_PROXY=//p' | head -1)
    if [[ $cur == "$url" ]]; then continue; fi
    if [[ -n $cur ]]; then warn "$name keeps its own proxy ($cur)"; continue; fi
    if docker cp "$f" "$c:/etc/profile.d/khaos-proxy.sh" >/dev/null 2>&1; then
      log "$name: proxy settings for new SSH sessions"; n=$((n + 1))
    else
      warn "$name: couldn't write /etc/profile.d/khaos-proxy.sh (image without /etc/profile.d?)"
    fi
  done
  rm -f "$f"
  if (( n )); then
    log "updated $n node(s). Running processes keep their environment: a node's app gets the proxy when recreated ('node add NAME --replace ...')"
  else
    log "no khaos nodes needed the proxy settings"
  fi
  [[ -n $NODE_PROXY ]] || warn "NODE_PROXY is empty in $(conf_shown): new nodes won't get the proxy unless you give --proxy"
}

cmd_proxy() {
  local sub=${1:-}; (( $# )) && shift
  case $sub in
    start)   proxy_start "$@" ;;
    stop)
      if docker container inspect "$PROXY_CONTAINER" >/dev/null 2>&1; then
        [[ $(label "$PROXY_CONTAINER" khaos.node) == proxy ]] || die "$PROXY_CONTAINER isn't the proxy"
        docker rm -f "$PROXY_CONTAINER" >/dev/null; log "proxy stopped — khaos has no way out now"
      else
        warn "proxy isn't running"
      fi ;;
    domains) cmd_proxy_domains "$@" ;;
    sync)    cmd_proxy_sync "$@" ;;
    state)   cmd_proxy_state ;;
    logs)    docker logs --tail "${1:-50}" "$PROXY_CONTAINER" ;;
    *) die "usage: proxy start [--mode allowlist|open] [--ip IP] | stop | domains list|add|remove ... | sync | logs [N]" ;;
  esac
}

# ------------------------------------------------------------------- remote --
# Send a command to the node manager of one or more hosts. Arguments travel
# NUL-separated on stdin, so nothing is ever re-parsed by a shell on the way.
CLIENT_ARGS=()
client_args() {   # resolve files and downloads on this side: the manager can't see them
  CLIENT_ARGS=()
  local keys
  while (( $# )); do
    case $1 in
      --)         CLIENT_ARGS+=("$@"); break ;;
      --key-file) [[ -r ${2:-} ]] || die "can't read ${2:-<missing>}"
                  CLIENT_ARGS+=(--key "$(<"$2")"); shift 2 ;;
      --ts-authkey-file)
                  [[ -r ${2:-} ]] || die "can't read ${2:-<missing>}"
                  CLIENT_ARGS+=(--ts-authkey "$(<"$2")"); shift 2 ;;
      --value-file)   # cred set: FILE, or - for stdin; trailing newlines and CRs dropped
                  if [[ ${2:-} == - ]]; then CLIENT_ARGS+=(--value "$(tr -d '\r')")
                  else [[ -r ${2:-} ]] || die "can't read ${2:-<missing>}"
                       CLIENT_ARGS+=(--value "$(tr -d '\r' <"$2")"); fi
                  shift 2 ;;
      --github)   command -v curl >/dev/null || die "curl is needed for --github"
                  keys=$(curl -fsSL "https://github.com/${2:?}.keys") \
                    || die "could not fetch keys for GitHub user '$2' (no internet here?)"
                  [[ -n $keys ]] || die "GitHub user '$2' has no public keys"
                  CLIENT_ARGS+=(--key "$keys"); shift 2 ;;
      *)          CLIENT_ARGS+=("$1"); shift ;;
    esac
  done
}

# On the host, too, nodes are managed only by the node manager: the command goes
# through the same gate (nodemgr-run) and audit log as remote ones — as the host's
# root it may also manage the controller and the proxy.
# the manager's copy of the scripts (baked into its image) is this one? A host script
# newer than its image would send it options it doesn't know
mgr_script_current() {
  local f mine theirs
  for f in khaos-nodes.sh khaos-setup.sh; do
    mine=$(sha256sum <"$SELF_DIR/$f")
    theirs=$(docker exec "$MGR" sh -c "sha256sum </opt/khaos/$f" 2>/dev/null || true)
    [[ $mine == "$theirs" ]] || return 1
  done
}

manager_ready() {   # dies unless the node manager runs, with this host's scripts
  if ! docker container inspect "$MGR" >/dev/null 2>&1 || [[ $(label "$MGR" khaos.node) != manager ]]; then
    die "the node manager isn't running, and all node changes go through it — start it: $0 manager start --key-file <admin key.pub>"
  fi
  [[ $(docker inspect -f '{{.State.Running}}' "$MGR") == true ]] || die "the node manager ($MGR) isn't running — 'docker logs $MGR', or '$0 manager start'"
  mgr_script_current && return 0
  local want; want=$(docker image inspect -f '{{.Id}}' "$NODE_MGR_IMAGE" 2>/dev/null || true)
  if [[ $want != "$(docker inspect -f '{{.Image}}' "$MGR")" ]]; then
    die "the node manager still runs an older image than $NODE_MGR_IMAGE, with other khaos-nodes.sh / khaos-setup.sh than $SELF_DIR's — recreate it: $0 manager start"
  fi
  die "$NODE_MGR_IMAGE was built from other khaos-nodes.sh / khaos-setup.sh than $SELF_DIR's — rebuild it there (cd $SELF_DIR && make images), then: $0 manager start"
}

manager_run() {
  manager_ready
  client_args "$@"
  local caller; caller=host:${SUDO_USER:-$(id -un)}
  printf '%s\0' "${CLIENT_ARGS[@]}" \
    | docker exec -i -e "KHAOS_CALLER=$caller" "$MGR" /usr/local/bin/nodemgr-run
}

# remote_send HOSTS ARGS... — like remote_run, but returns (non-zero if any host failed)
remote_send() {
  local hosts=$1; shift
  client_args "$@"
  local out=("${CLIENT_ARGS[@]}")

  local ssh_opts=(-T -o StrictHostKeyChecking=accept-new -o ConnectTimeout=10)
  [[ -n $REMOTE_ID ]]   && ssh_opts+=(-i "$REMOTE_ID")
  local jump; jump=$(client_jump mgr)
  [[ -n $jump ]] && ssh_opts+=(-J "$jump")

  local ids id target rc=0
  # sudo drops SSH_AUTH_SOCK, so ssh (as root) can't use the invoking user's agent and
  # fails with a bare "Permission denied". Root may have keys of its own: warn, don't stop.
  if [[ -n ${SUDO_USER:-} && -z ${SSH_AUTH_SOCK:-} && -z $REMOTE_ID ]]; then
    warn "running under sudo without your SSH agent — if the node manager says 'Permission denied',"
    warn "run: sudo --preserve-env=SSH_AUTH_SOCK $0 ...   (or give your key with -i)"
  fi
  IFS=, read -ra ids <<<"$hosts"
  [[ -z $VIA || ${#ids[@]} == 1 ]] || die "--via only works with a single -H"
  for id in "${ids[@]}"; do
    [[ $id =~ ^[0-9]+$ ]] || die "bad host id '$id'"
    # A host doesn't use CoreDNS, so it can't resolve the manager's name: it goes to the
    # manager's fixed address (khaos-setup.sh sends the host's own connections to other
    # hosts' controller networks from its controller gateway, so the tunnel carries them).
    if [[ -n $VIA ]]; then target=$VIA
    elif on_host; then target=$(mgr_ip "$id")
    else target=nodemgr.ctl.h$id.$DNS_DOMAIN; fi
    (( ${#ids[@]} > 1 )) && printf '\n### host %s\n' "$id"
    if ! printf '%s\0' "${out[@]}" | ssh "${ssh_opts[@]}" "nodemgr@$target" nodemgr; then
      rc=1
      (( ${#ids[@]} > 1 )) || return 1
    fi
  done
  return "$rc"
}
remote_run() { local rc=0; remote_send "$@" || rc=$?; exit "$rc"; }

# cred_login [--to ID[,ID]] [--tag T] [--nodes LIST] — on the host: the login
# container (created by the manager) on your terminal, then the token it showed, asked
# for here; stored and pushed here, then sent to the --to hosts' node managers.
cred_login() {
  local p=${1:-} to="" rest=() v rc=0; shift || true
  [[ $p == claude ]] || die "cred login: only claude — for the others: cred set PROVIDER (a key or token you paste)"
  while (( $# )); do
    case $1 in
      --to) to=${2:?--to needs ID[,ID...]}; shift 2 ;;
      --tag|--nodes) rest+=("$1" "${2?$1 needs a value}"); shift 2 ;;
      *) die "unknown option '$1'" ;;
    esac
  done
  [[ -z $to ]] || valid_to "$to"
  [[ -t 0 && -t 1 ]] || die "cred login needs a terminal (or: claude setup-token elsewhere, then cred set claude)"
  manager_run cred login-create claude >/dev/null || exit 1
  trap 'manager_run cred login-done >/dev/null 2>&1 || true' EXIT
  [[ $(label "$LOGIN" khaos.node) == login ]] || die "$LOGIN isn't the login container"
  log "Claude Code: sign in with the URL it shows (in a browser anywhere), then copy the token it prints"
  docker start -ai "$LOGIN" || true
  exec 3<>/dev/tty
  printf '\nThe token (sk-ant-oat01-..., not shown; empty: cancel): ' >&3
  IFS= read -rs v <&3 || true
  printf '\n' >&3; exec 3>&-
  v=$(tr -d '\r\n\t ' <<<"$v")
  [[ -n $v ]] || die "no token — nothing stored"
  manager_run cred set claude --value "$v" "${rest[@]}" || rc=1
  manager_run cred login-done >/dev/null; trap - EXIT
  if [[ -n $to ]]; then
    log "sending it to host(s) $to"
    remote_send "$to" cred set claude --value "$v" "${rest[@]}" || rc=1
  fi
  return "$rc"
}
valid_to() {   # valid_to ID[,ID...] — other hosts only
  local id ids
  [[ $1 =~ ^[0-9]+(,[0-9]+)*$ ]] || die "--to: host ids, e.g. 2,3 (got '$1')"
  IFS=, read -ra ids <<<"$1"
  for id in "${ids[@]}"; do [[ $id != "$HOST_ID" ]] || die "--to: $id is this host"; done
}
# cred_share PROVIDER --to ID[,ID] [--tag T] [--nodes LIST] — this host's stored
# value to other hosts' node managers (as 'cred set' there: their scope from these options)
cred_share() {
  local p=${1:-} to="" rest=() var val; shift || true
  valid_provider "$p"
  while (( $# )); do
    case $1 in
      --to) to=${2:?--to needs ID[,ID...]}; shift 2 ;;
      --tag|--nodes) rest+=("$1" "${2?$1 needs a value}"); shift 2 ;;
      *) die "unknown option '$1'" ;;
    esac
  done
  [[ -n $to ]] || die "cred share: --to ID[,ID...] — the hosts to send it to"
  valid_to "$to"
  [[ -f $CRED_DIR/$p && ! -L $CRED_DIR/$p ]] || die "no $p credentials stored on this host"
  IFS='=' read -r var val <"$CRED_DIR/$p"
  log "sending $p ($var, fingerprint $(fingerprint "$val")) to host(s) $to"
  remote_send "$to" cred set "$p" --value "$val" "${rest[@]}"
}

# host_send ID ARGS... — to host ID's node manager: this host's with docker exec, others
# (and from a controller or a remote client, every host) over SSH like -H
host_send() {
  local id=$1; shift
  if [[ $id == "$HOST_ID" ]] && on_host; then (manager_run "$@"); else remote_send "$id" "$@"; fi
}
# trust_link link|unlink G — on the client, with -H A,B[,...]: every pair of those hosts
# trusts (or no longer trusts) each other's members of G. Through each node manager with
# the caller's own access; the managers never talk to each other. Each
# side checks the other's members (and their credentials) before anything changes.
trust_link() {
  local op=$1 g=${2:-} ids id other out
  [[ $# == 2 ]] || die "usage: $0 -H A,B trust-group $op G"
  valid_group "$g"
  [[ -n $TARGET_HOSTS && $explicit == 1 ]] || die "trust-group $op: the hosts to link with -H A,B[,...]"
  [[ -z $VIA ]] || die "trust-group $op: no --via (several hosts)"
  IFS=, read -ra ids <<<"$TARGET_HOSTS"
  (( ${#ids[@]} >= 2 )) || die "trust-group $op: at least two hosts (-H A,B)"
  for id in "${ids[@]}"; do [[ $id =~ ^[0-9]+$ ]] || die "bad host id '$id'"; done
  [[ $(printf '%s\n' "${ids[@]}" | sort -u | wc -l) == "${#ids[@]}" ]] || die "trust-group $op: a host twice in -H"
  if [[ $op == unlink ]]; then
    for id in "${ids[@]}"; do
      for other in "${ids[@]}"; do
        [[ $other != "$id" ]] || continue
        host_send "$id" trust-group import "$g" --host "$other" || die "host $id: not unlinked from host $other"
      done
    done
    return
  fi
  local -A members=()
  for id in "${ids[@]}"; do
    out=$(host_send "$id" trust-group export "$g") || die "host $id: no export of trust group $g"
    [[ $(head -n1 <<<"$out") == "host $id" ]] || die "host $id answered for another host: '$(head -n1 <<<"$out")'"
    members[$id]=$(sed -n 's/^member //p' <<<"$out")
  done
  local pass args m
  for pass in --dry-run ""; do   # all checks first: nothing is linked half-way
    for id in "${ids[@]}"; do
      for other in "${ids[@]}"; do
        [[ $other != "$id" ]] || continue
        args=(trust-group import "$g" --host "$other")
        while IFS= read -r m; do [[ -z $m ]] || args+=(--member "$m"); done <<<"${members[$other]}"
        [[ -z $pass ]] || args+=("$pass")
        host_send "$id" "${args[@]}" >/dev/null || die "host $id refused host $other's members of $g — nothing linked"
        [[ -n $pass ]] || log "host $id trusts host $other's members of $g ($(grep -c . <<<"${members[$other]}" || true))"
      done
    done
  done
}

# cred_value_prompt ARGS... — 'cred set' without --value-file: ask for the value here
# (hidden), once, also for several hosts. Sets ARGS.
cred_value_prompt() {
  ARGS=("$@")
  if has_flag --value "$@"; then
    warn "--value on the command line ends up in your shell history and in 'ps' — use the prompt or --value-file"
    return 0
  fi
  if has_flag --value-file "$@"; then return 0; fi
  local v
  { : <>/dev/tty; } 2>/dev/null || die "cred set: no terminal for the prompt — use --value-file FILE (- for stdin)"
  exec 3<>/dev/tty
  printf '%s token or key (not shown): ' "${2:-?}" >&3
  IFS= read -rs v <&3 || true
  printf '\n' >&3; exec 3>&-
  ARGS+=(--value "$v")
}

on_host() {   # can this command run locally? (khaos host with Docker access)
  [[ -f $CONF && $EUID -eq 0 ]] && command -v docker >/dev/null \
    && docker network inspect "$KHAOS_NET" >/dev/null 2>&1
}

# ------------------------------------------------------------- --ssh-config --
# Client side: writes the node's entry into YOUR ~/.ssh/config (between marker lines)
# and its host key into ~/.ssh/known_hosts. Runs where you type it; the node's details
# come from its host (locally, or through the node manager with -H).
ssh_marker() { echo "# $1 khaos-nodes: $2 on host $3"; }

ssh_drop_block() {   # ssh_drop_block FILE NODE HOST — remove the block; print its known_hosts names
  local file=$1 begin end tmp
  begin=$(ssh_marker '>>>' "$2" "$3"); end=$(ssh_marker '<<<' "$2" "$3")
  if [[ ! -f $file ]] || ! grep -qxF "$begin" "$file"; then return 0; fi
  tmp=$(mktemp)
  awk -v b="$begin" -v e="$end" -v names="$tmp.names" '
    $0 == b {skip=1; next}
    skip && $0 == e {skip=0; next}
    skip && /^# known_hosts names: / {sub(/^# known_hosts names: /, ""); print > names; next}
    !skip' "$file" >"$tmp"
  cat "$tmp" >"$file"          # in place: keeps the file's owner, mode and any symlink
  if [[ -f $tmp.names ]]; then tr ',' '\n' <"$tmp.names"; fi
  rm -f "$tmp" "$tmp.names"
}

ends_nl() { [[ ! -s $1 || -z $(tail -c1 "$1") ]]; }   # empty, or ends with a newline

kh_forget() {   # kh_forget FILE NAME... — drop known_hosts entries (hashed ones too)
  local file=$1 n; shift
  [[ -f $file ]] || return 0
  for n in "$@"; do
    if [[ -n $n ]]; then ssh-keygen -R "$n" -f "$file" >/dev/null 2>&1 || true; fi
  done
  rm -f "$file.old"
}

ssh_config_update() {   # ssh_config_update add|remove NAME
  local action=$1 name=$2 jump="" jkey=""
  valid_name "$name"
  command -v ssh-keygen >/dev/null || die "ssh-keygen not found (install openssh-client)"

  # whose files: under sudo, the user who ran sudo — not root
  local owner home
  owner=${SUDO_USER:-$(id -un)}; home=$(getent passwd "$owner" | cut -d: -f6)
  [[ -n $home ]] || die "can't find the home directory of $owner"
  local cfg=$home/.ssh/config kh=$home/.ssh/known_hosts

  # which host: -H, else this host, else (in a controller) its own host
  local host=${TARGET_HOSTS:-$HOST_ID}
  [[ $host =~ ^[0-9]+$ ]] || die "--ssh-config needs one host: -H <id>"

  local -A f=()
  if [[ $action == add ]]; then
    local facts k v
    if [[ $remote == 1 ]]; then
      facts=$(remote_run "$host" node info "$name" --machine) || die "couldn't get $name's details from host $host"
    else
      on_host || die "not on a khaos host — use -H <host-id>"
      facts=$(manager_run node info "$name" --machine) || die "couldn't get $name's details from the node manager"
    fi
    while IFS='=' read -r k v; do [[ -n $k ]] && f[$k]=$v; done <<<"$facts"
    [[ -n ${f[fqdn]:-} ]] || die "no details for $name from host $host"
    [[ -n ${f[hostkey]:-} ]] || die "$name has no host key yet — check 'docker logs $name' on host $host"
    host=${f[host]}
    jump=$(client_jump ssh)
    if [[ -z $jump && -z ${KHAOS_HOST:-} && -z ${f[pubport]:-} ]]; then
      if on_host && [[ $name == "$CTRL" ]]; then
        :   # the controller itself: its entry uses its fixed address, the host reaches it directly
      elif on_host; then
        # no jump given: this host's controller (its key comes from here, so pin it)
        local hc st; hc=$(host_controller "$name")
        if [[ -n $hc ]]; then
          jump=${hc%% *}; hc=${hc#* }; st=${hc%% *}; jkey=${hc#* }
          log "jump host: $jump, this host's controller (-J or KHAOS_JUMP to pick another)"
          [[ $st == running ]] || warn "the controller $CTRL is $st — the jump works once it runs: khaos-nodes.sh controller start"
        else
          warn "no jump host: this host has no controller — khaos-nodes.sh controller start, or pass -J"
        fi
      elif [[ -n ${SUDO_USER:-} ]]; then
        # sudo resets the environment, so a KHAOS_JUMP from your shell profile is gone here
        warn "no jump host: sudo drops KHAOS_JUMP — run: sudo --preserve-env=KHAOS_JUMP $0 ...  (or pass -J)"
      fi
    fi
  fi

  local dir
  for dir in "$(dirname "$cfg")" "$(dirname "$kh")"; do
    # a new ~/.ssh must be private (only the last directory: its parents are left alone)
    # shellcheck disable=SC2174
    [[ -d $dir ]] || mkdir -p -m 700 "$dir"
  done
  local old new=()
  mapfile -t old < <(ssh_drop_block "$cfg" "$name" "$host")
  kh_forget "$kh" "${old[@]}"

  if [[ $action == add ]]; then
    local names="${f[short]},${f[fqdn]}${f[ip]:+,${f[ip]}}"
    IFS=, read -ra new <<<"$names"
    kh_forget "$kh" "${new[@]}"           # Docker reuses IPs: never keep a stale key for one
    ends_nl "$kh" || echo >>"$kh"
    echo "$names ${f[hostkey]}" >>"$kh"
    ends_nl "$cfg" || echo >>"$cfg"
    {
      ssh_marker '>>>' "$name" "$host"
      echo "# managed by khaos-nodes.sh --ssh-config — removing $name with --ssh-config removes it"
      echo "# known_hosts names: $names"
      ssh_snippet "${f[role]}" "${f[short]}" "${f[hostname]:-${f[fqdn]}}" "${f[user]}" "$jump" "${f[pubport]}"
      ssh_marker '<<<' "$name" "$host"
    } >>"$cfg"
    log "$cfg: added Host ${f[short]}${jump:+ (ProxyJump $jump)}"
    log "$kh: ${f[hostkey]%% *} key for $names"
    if [[ -n $jkey ]]; then
      kh_forget "$kh" "$(jump_name "$jump")"   # a recreated controller may have a new key
      echo "$(jump_name "$jump") $jkey" >>"$kh"
      log "$kh: ${jkey%% *} key for jump host $(jump_name "$jump")"
    fi
    # the bastion's key can't come from the target host (the bastion is usually on
    # another one): ssh asks for it on first use — which non-interactive tools can't answer
    if [[ -n $jump ]] && ! ssh-keygen -F "$(jump_name "$jump")" -f "$kh" >/dev/null 2>&1; then
      local hint="ssh $jump"
      [[ ${jump#*@} == *:* ]] && hint="ssh -p ${jump##*:} ${jump%:*}"
      warn "the key of jump host $jump isn't in $kh yet — connect once by hand ($hint) to accept it"
    fi
  else
    # names it might have without a block (e.g. pasted by hand)
    local d=${DNS_DOMAIN:-khaos.internal}
    kh_forget "$kh" "$name.h$host" "$name.h$host.$d" "$name.ctl.h$host" "$name.ctl.h$host.$d"
    if (( ${#old[@]} )); then log "removed $name (host $host) from $cfg and $kh"
    else log "no entry for $name (host $host) in $cfg; cleared any $kh keys for its names"; fi
  fi

  # files in the owner's home stay theirs, even when this ran under sudo
  local p
  if [[ $EUID -eq 0 && $owner != root ]]; then
    for p in "$home/.ssh" "$cfg" "$kh"; do
      [[ -e $p && $(readlink -f "$p") == "$home"/* ]] && chown "$owner": "$p"
    done
  fi
  chmod 600 "$cfg" 2>/dev/null || true
}

# ---------------------------------------------------- host-side add-ons --
# Done by the khaos-nodes.sh you run, never sent to the node manager: --ssh-config edits
# your own files; khaos.conf and the firewall are kept in line with what you start
# (the manager has neither: the conf is mounted read-only, iptables would only touch
# its own network namespace).
SSH_CFG=0 APPLY_NEEDED=0 ARGS=()
take_flag() {   # take_flag FLAG ARGS... -> ARGS without FLAG (before any --); 0 if it was there
  local flag=$1 seen=1 dd=0 a; shift
  ARGS=()
  for a in "$@"; do
    if [[ $dd == 0 && $a == "$flag" ]]; then seen=0; continue; fi
    [[ $a == -- ]] && dd=1
    ARGS+=("$a")
  done
  return "$seen"
}

has_flag() {   # has_flag FLAG ARGS... — is FLAG among ARGS (before any --)?
  local flag=$1 a; shift
  for a in "$@"; do
    [[ $a != -- ]] || return 1
    [[ $a != "$flag" ]] || return 0
  done
  return 1
}

rule_allows() {   # rule_allows PROTO IP PORT RULE... -> does a rule allow PROTO to IP:PORT?
  local want_p=$1 want_ip=$2 want_port=$3 r p ip port; shift 3
  for r in "$@"; do
    IFS=: read -r p ip port <<<"$r"
    [[ $p == "$want_p" || $p == all ]] || continue
    [[ -z $ip || $ip == "$want_ip" ]] || continue
    [[ -z $port || $port == "$want_port" ]] && return 0
  done
  return 1
}

# khaos.conf is written in place — the node manager has it bind-mounted, and a new file
# would leave it reading the old one. Root sources it: callers only pass checked values.
conf_append() {   # conf_append ARRAY VALUE WHY — ARRAY+=( "VALUE" ), after a comment
  ends_nl "$CONF" || echo >>"$CONF"
  printf '\n# added by khaos-nodes.sh (%s): %s\n%s+=( "%s" )\n' "$(date +%F)" "$3" "$1" "$2" >>"$CONF"
  log "$CONF: $1 += \"$2\" ($3)"
}
conf_set() {   # conf_set VAR VALUE WHY — VAR="VALUE" in place of the first VAR= line (later ones dropped)
  local var=$1 line tmp
  line="$var=\"$2\"   # set by khaos-nodes.sh: $3"
  tmp=$(mktemp)
  if grep -q "^$var=" "$CONF"; then
    awk -v v="$var=" -v l="$line" 'index($0, v) == 1 { if (!done) print l; done = 1; next } { print }' "$CONF" >"$tmp"
  else
    cat "$CONF" >"$tmp"; ends_nl "$tmp" || echo >>"$tmp"; printf '%s\n' "$line" >>"$tmp"
  fi
  cat "$tmp" >"$CONF"; rm -f "$tmp"
  log "$CONF: $var=\"$2\" ($3)"
}
conf_apply() {   # load changed firewall rules
  [[ $APPLY_NEEDED == 1 ]] || return 0
  CONF=$CONF "$KHAOS_SETUP" apply || die "'khaos-setup.sh apply' failed — the rules are in $CONF; fix and re-run it"
}

proxy_conf() {   # proxy_conf PROXY-START-ARGS... — before the proxy starts
  local ip=$PROXY_IP a prev=""
  for a in "$@"; do [[ $prev == --ip ]] && ip=$a; prev=$a; done
  [[ $ip =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ && $ip == "${EDGE_SUBNET%.*}".* ]] \
    || die "--ip must be an address in the edge subnet $EDGE_SUBNET"
  local rule="tcp:$ip:3128" url="http://$ip:3128" before=$APPLY_NEEDED
  if ! rule_allows tcp "$ip" 3128 "${KHAOS_TO_EDGE[@]}"; then
    conf_append KHAOS_TO_EDGE "$rule" "khaos -> the edge proxy"; APPLY_NEEDED=1
  fi
  if ! rule_allows tcp "$ip" 3128 "${CTRL_TO_EDGE[@]}"; then
    conf_append CTRL_TO_EDGE "$rule" "controllers -> the edge proxy"; APPLY_NEEDED=1
  fi
  if [[ $NODE_PROXY != "$url" ]]; then
    conf_set NODE_PROXY "$url" "proxy for new nodes (proxy start)"; NODE_PROXY=$url
  elif [[ $APPLY_NEEDED == "$before" ]]; then
    log "$CONF already matches the proxy at $ip"
  fi
  conf_apply
}

controller_rules() {   # the firewall follows CONTROLLER_INTERNET / _TS_PORT: re-apply it when they changed
  local stamp=$STATE_DIR/controller.rules
  local want="CONTROLLER_INTERNET=$CONTROLLER_INTERNET CONTROLLER_TS_PORT=$CONTROLLER_TS_PORT"
  if [[ -f $stamp && $(<"$stamp") == "$want" ]]; then return 0; fi
  log "the firewall isn't set up for $want yet — applying it"
  APPLY_NEEDED=1; conf_apply
}

# controller start|stop on the host: the settings come from khaos.conf (CONTROLLER_*),
# then it goes to the node manager like every node change
controller_host() {
  local sub=${1:-}; (( $# )) && shift
  case $sub in
    start)
      local pass=() ts_key=""
      while (( $# )); do
        case $1 in
          --key|--key-file|--github|--from) pass+=("$1" "${2:?$1 needs a value}"); shift 2 ;;
          --ts-authkey)      ts_key=${2:?}; shift 2
                             warn "--ts-authkey on the command line ends up in your shell history and in 'ps' — use --ts-authkey-file" ;;
          --ts-authkey-file) [[ -r ${2:?} ]] || die "can't read $2"; ts_key=$(<"$2"); shift 2 ;;
          --replace)         pass+=(--replace); shift ;;
          *) die "unknown option '$1' — the controller's settings are the CONTROLLER_* lines in $CONF" ;;
        esac
      done
      [[ -n $ts_key || $CONTROLLER_TAILSCALE != 1 ]] || ts_key=$TS_AUTHKEY
      local ts_addr=""
      if [[ -n $CONTROLLER_TS_PORT ]]; then
        ts_addr=$(ts_lan_addr)
        [[ -n $ts_addr ]] || die "CONTROLLER_TS_PORT: this host has no default route to take its LAN address from — set CONTROLLER_TS_ADDR in $CONF"
      fi
      controller_check "$CONTROLLER_USER" "$CONTROLLER_SUDO" "$CONTROLLER_TAILSCALE" "$CONTROLLER_TS_SSH" \
        "$CONTROLLER_INTERNET" "$CONTROLLER_PUBLISH" "$CONTROLLER_TS_ROUTES" "$NODE_PROXY" "$WG_PORT" \
        "$CONTROLLER_TS_PORT" "$ts_addr"
      if [[ -n $ts_addr && -z $CONTROLLER_TS_ADDR ]] && ! valid_lan_addr "$ts_addr"; then
        die "CONTROLLER_TS_PORT: the default route's address, $ts_addr, isn't one the other hosts can reach — set CONTROLLER_TS_ADDR in $CONF"
      fi
      if [[ -n $ts_addr ]] && ! ip -4 -o addr show | awk '{print $4}' | cut -d/ -f1 | grep -qxF "$ts_addr"; then
        die "CONTROLLER_TS_ADDR: $ts_addr isn't an address of this host"
      fi
      manager_ready   # before the firewall changes
      controller_rules
      local a=(controller start --user "$CONTROLLER_USER" --sudo "$CONTROLLER_SUDO"
               --tailscale "$CONTROLLER_TAILSCALE" --ts-routes "$CONTROLLER_TS_ROUTES"
               --ts-ssh "$CONTROLLER_TS_SSH" --ts-dns "$TS_GATEWAY_DNS" --wg-port "$WG_PORT"
               --ts-port "$CONTROLLER_TS_PORT" --ts-addr "$ts_addr"
               --internet "$CONTROLLER_INTERNET" --publish "$CONTROLLER_PUBLISH"
               --proxy "$NODE_PROXY" --image "$CONTROLLER_IMAGE")
      [[ -z $ts_key ]] || a+=(--ts-authkey "$ts_key")
      manager_run "${a[@]}" "${pass[@]}" ;;
    stop)
      manager_run controller stop "$@" ;;
    status)   # read-only, straight from Docker: works while the node manager is down
      controller_status "$@" ;;
    *) die "usage: $0 controller start [key options] [--ts-authkey KEY | --ts-authkey-file FILE] [--replace]  |  $0 controller stop [--purge]  |  $0 controller status" ;;
  esac
}

after_cmd() {   # after_cmd COMMAND — host-side work once the node manager is done
  local c=$1 name
  [[ $SSH_CFG == 1 ]] || return 0
  case $c in
    add|remove) name=${ARGS[0]:-} ;;
    manager)    name=$MGR ;;
    controller) name=$CTRL ;;
  esac
  if [[ $c == remove || ( $c == manager && ${ARGS[0]:-} == stop ) || ( $c == controller && ${ARGS[0]:-} == stop ) ]]; then
    ssh_config_update remove "$name"
  else
    ssh_config_update add "$name"
  fi
}

# --------------------------------------------------------------------- main --
TARGET_HOSTS=${KHAOS_HOST:-} VIA="" REMOTE_ID="" REMOTE_JUMP="" explicit=0
while (( $# )); do
  case $1 in
    -H|--host) TARGET_HOSTS=${2:?-H needs a host id}; explicit=1; shift 2 ;;
    --via)     VIA=${2:?}; shift 2 ;;
    -i)        REMOTE_ID=${2:?}; shift 2 ;;
    -J)        REMOTE_JUMP=${2:?}; shift 2 ;;
    -h|--help) usage ;;
    *)         break ;;
  esac
done
cmd=${1:-}; (( $# )) && shift
[[ -n $cmd ]] || usage
# a command on its own (e.g. 'node'): its help, exit 1; CMD -h|--help|help: exit 0.
# On this side only — never inside the node manager.
if [[ -z ${NODEMGR:-} && $cmd =~ ^(node|volume|cred|trust-group|controller|manager|proxy)$ ]]; then
  if (( $# == 0 )); then cmd_help "$cmd"; exit 1; fi
  if (( $# == 1 )) && [[ $1 =~ ^(-h|--help|help)$ ]]; then cmd_help "$cmd"; exit 0; fi
fi
[[ -z $REMOTE_JUMP ]] || valid_jump "$REMOTE_JUMP"
[[ -z ${KHAOS_JUMP:-} ]] || valid_jump "$KHAOS_JUMP"

# node commands: 'node SUB ...', also on the way to the node manager. From here on $cmd
# is SUB; the dispatch below never sees a bare 'add', 'list', ... from the command line.
case $cmd in
  node)
    [[ ${1:-} =~ ^(add|remove|keys|info|list|status)$ ]] \
      || die "usage: $0 node add|remove|keys|info|list|status ...  (see '$0 --help')"
    cmd=$1; shift ;;
  add|remove|keys|info|list|status) usage ;;
esac

# host-side options (never inside the node manager, never sent to it)
if [[ -z ${NODEMGR:-} ]]; then
  case $cmd in
    add|remove)
      if take_flag --ssh-config "$@"; then SSH_CFG=1; set -- "${ARGS[@]}"; fi ;;
    manager)
      if [[ ${1:-} =~ ^(start|stop)$ ]] && take_flag --ssh-config "$@"; then SSH_CFG=1; set -- "${ARGS[@]}"; fi ;;
    controller)
      if [[ ${1:-} =~ ^(start|stop)$ ]] && take_flag --ssh-config "$@"; then SSH_CFG=1; set -- "${ARGS[@]}"; fi ;;
    cred)
      if [[ ${1:-} == set ]]; then cred_value_prompt "$@"; set -- "${ARGS[@]}"; fi ;;
  esac
  ARGS=("$@")
  if [[ $SSH_CFG == 1 && $TARGET_HOSTS == *,* ]]; then die "--ssh-config needs a single host (-H <id>)"; fi
fi

# trust groups across hosts: on the client, through each host's node manager
if [[ $cmd == trust-group && ${1:-} =~ ^(link|unlink)$ && -z ${NODEMGR:-} ]]; then
  trust_link "$@"; exit
fi

# local unless another host was asked for (or this isn't a host at all)
remote=0
if [[ -n $TARGET_HOSTS ]]; then
  if [[ $TARGET_HOSTS == "$HOST_ID" && -z $VIA ]] && on_host; then
    remote=0
  elif [[ $explicit == 0 ]] && on_host; then
    remote=0      # KHAOS_HOST default, but we're on a host: stay local
  else
    remote=1
  fi
fi
if [[ $remote == 1 ]]; then
  # only for a clearer message: nodemgr-run and the manager refuse it anyway
  if [[ $cmd == add ]] && has_flag --mount "$@"; then
    die "--mount: a host folder only means something on its own host; run it there without -H"
  fi
  case $cmd in
    volume)
      [[ ${1:-} == list || $TARGET_HOSTS != *,* ]] || die "several hosts (-H $TARGET_HOSTS) only for 'volume list'"
      remote_run "$TARGET_HOSTS" volume "$@" ;;
    add|remove) (remote_run "$TARGET_HOSTS" node "$cmd" "$@") || exit; after_cmd "$cmd"; exit 0 ;;
    keys|info|list|status) remote_run "$TARGET_HOSTS" node "$cmd" "$@" ;;
    proxy)
      [[ ${1:-} =~ ^(domains|logs|sync)$ ]] \
        || die "'proxy ${1:-}' runs on the host itself (without -H); remotely: proxy domains ... / sync / logs"
      remote_run "$TARGET_HOSTS" "$cmd" "$@" ;;
    cred)
      [[ ${1:-} =~ ^(set|remove|list|push|clear)$ ]] \
        || die "'cred ${1:-}' runs on the host itself (without -H); remotely: cred set, remove, list, push, clear"
      remote_run "$TARGET_HOSTS" cred "$@" ;;
    trust-group)
      [[ ${1:-} =~ ^(list|apply|rekey|export|import)$ ]] \
        || die "usage: $0 [-H ID] trust-group list [G] | apply [G] | rekey NODE  |  $0 -H A,B trust-group link|unlink G"
      [[ ${1:-} == list || $TARGET_HOSTS != *,* ]] || die "several hosts (-H $TARGET_HOSTS) only for 'trust-group list' (and link/unlink)"
      remote_run "$TARGET_HOSTS" trust-group "$@" ;;
    manager|controller) die "'$cmd' runs on the host itself (without -H)" ;;
    *)       usage ;;
  esac
fi

if ! on_host; then
  if [[ ! -f $CONF ]]; then
    die "no $CONF here, so this isn't a khaos host — use -H <host-id> to go through a node manager"
  elif [[ $EUID -ne 0 ]]; then
    die "run as root — or use -H <host-id> to go through a node manager"
  else
    die "Docker or the '$KHAOS_NET' network isn't available — run 'khaos-setup.sh up' first (or use -H <host-id>)"
  fi
fi
[[ -n $HOST_ID ]] || die "HOST_ID isn't set in $(conf_shown) — run 'khaos-setup.sh up' first, it asks for one"

# outside the node manager, the only local commands are the manager's own
if [[ -z ${NODEMGR:-} ]]; then
  case $cmd in
    manager) need_root; need_docker; cmd_manager "$@"; after_cmd "$cmd"; exit 0 ;;
    controller) need_docker; controller_host "$@" || exit; after_cmd "$cmd"; exit 0 ;;
    proxy)
      need_docker
      if [[ ${1:-} == start ]]; then proxy_conf "${@:2}"; fi
      manager_run "$cmd" "$@"; exit ;;
    add|remove|keys|info|list|status)
      need_docker
      if [[ $cmd == add ]] && has_flag --mount "$@"; then roots_current; fi
      manager_run node "$cmd" "$@" || exit; after_cmd "$cmd"; exit 0 ;;
    volume) need_docker; manager_run volume "$@"; exit ;;
    trust-group) need_docker; manager_run trust-group "$@"; exit ;;
    cred)
      need_docker
      case ${1:-} in
        login) need_root; cred_login "${@:2}"; exit ;;
        share) need_root; cred_share "${@:2}"; exit ;;
      esac
      manager_run cred "$@"; exit ;;
    *) usage ;;
  esac
fi

case "$cmd" in
  add)    need_root; need_docker; cmd_add "$@" ;;
  remove) need_root; need_docker; cmd_remove "$@" ;;
  keys)   need_root; need_docker; cmd_keys "$@" ;;
  info)   need_root; need_docker; cmd_info "$@" ;;
  list)   need_docker; cmd_list ;;
  status) need_docker; cmd_status "$@" ;;
  manager) need_root; need_docker; cmd_manager "$@" ;;
  controller) need_root; need_docker; cmd_controller "$@" ;;
  proxy)   need_root; need_docker; cmd_proxy "$@" ;;
  volume)  need_root; need_docker; cmd_volume "$@" ;;
  cred)    need_root; need_docker; cmd_cred "$@" ;;
  trust-group) need_root; need_docker; cmd_trust "$@" ;;
  *)      usage ;;
esac
