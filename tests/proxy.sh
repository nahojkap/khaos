#!/usr/bin/env bash
# tests/proxy.sh — the proxy's allowed domains: the global and local lists, what the
# proxy reads, the state other hosts read, sync, and 'khaos sync' (docs/specs/proxy-domains.md).
#
# For the dev container's sandbox only (run by 'make demo' and 'make suite'): it
# restarts the node manager, starts the controller and the proxy, and changes the
# domain lists in $STATE_DIR/proxy (put back as they were at the end). For a while it
# adds a peer to $STATE_DIR/peers, a key to $STATE_DIR/sync, and (if there's none) a
# throwaway $STATE_DIR/sync_key. Needs CONF (the dev
# conf) and KEY (a private SSH key with KEY.pub next to it). Every check fails loudly.
# Not tested here (one host): a sync that reads another host's list — the merge is
# unit-tested (internal/proxy).
set -euo pipefail
cd "$(dirname "$0")/.."
: "${CONF:?CONF must point at the dev conf}" "${KEY:?KEY must be an SSH private key}"
STATE=$(bash -c '. "$1" && echo "$STATE_DIR"' _ "$CONF")
P=$STATE/proxy
SAVED=$(mktemp -d)

# shellcheck source=tests/lib.sh
. tests/lib.sh
saved_peers="" saved_sync=""   # 'none' (there was no file), or a copy
made_key=0                      # 1: $STATE_DIR/sync_key is this suite's
put_back() {   # put_back FILE SAVED
  case $2 in
    "")   ;;
    none) sudo rm -f "$1" ;;
    *)    sudo install -m 644 "$2" "$1"; rm -f "$2" ;;
  esac
}
keep() {   # keep FILE -> 'none' or a copy of it
  if sudo test -f "$1"; then local c; c=$(mktemp); sudo cat "$1" >"$c"; echo "$c"; else echo none; fi
}
cleanup() {
  put_back "$STATE/peers" "$saved_peers"; saved_peers=""
  put_back "$STATE/sync/authorized_keys" "$saved_sync"; saved_sync=""
  sudo rm -f "$STATE/sync/.down-7"
  if (( made_key )); then sudo rm -f "$STATE/sync_key" "$STATE/sync_key.pub"; made_key=0; fi
  local f
  for f in domains.state local-domains allowed-domains; do
    if [[ -f $SAVED/$f ]]; then sudo install -m 644 "$SAVED/$f" "$P/$f"; else sudo rm -f "$P/$f"; fi
  done
  rm -rf "$SAVED"
  docker exec ctl rm -f /tmp/sk /tmp/sk.pub >/dev/null 2>&1 || true
}
trap cleanup EXIT
files() { sudo cat "$P/allowed-domains"; }
listed() { kn proxy domains list 2>/dev/null; }
sums() { sudo sh -c "cat '$P/domains.state' '$P/local-domains' '$P/allowed-domains'" | sha256sum; }

step "set-up: the node manager, the controller and the proxy; empty lists (the old ones kept)"
for f in domains.state local-domains allowed-domains; do
  if sudo test -f "$P/$f"; then sudo cat "$P/$f" >"$SAVED/$f"; fi
done
kn manager start --key-file "$KEY.pub" >/dev/null
kn controller start --key-file "$KEY.pub" >/dev/null
ctl_key
kn proxy start >/dev/null 2>&1
sudo sh -c "rm -f '$P/domains.state' '$P/local-domains'"
kn proxy domains add --local placeholder.example >/dev/null 2>&1
kn proxy domains remove --local placeholder.example >/dev/null 2>&1
eq "$(files)" "" "an empty list"

step "1. 'khaos sync' is the node manager's main process; the audit log is linked"
docker exec nodemgr ps -eo args | matches -x '/usr/local/bin/khaos sync' || { docker exec nodemgr ps -eo args; fail "no khaos sync"; }
! docker exec nodemgr test -e /usr/local/bin/nodemgr-sync || fail "nodemgr-sync is still there"
eq "$(docker exec nodemgr readlink /var/log/khaos-nodemgr.log)" "$STATE/khaos-nodemgr.log" "the log's link"
docker logs nodemgr 2>&1 | matches -F "khaos sync: the audit log of the node manager's commands is $STATE/khaos-nodemgr.log" \
  || fail "khaos sync didn't say where the log is"

step "2. add: normalized, the global list, what the proxy reads; squid takes it"
out=$(kn proxy domains add '*.Example.COM.' github.com a.example.com 2>&1) || { echo "$out"; fail "add"; }
grep -qF "allowed on all hosts: .example.com" <<<"$out" || { echo "$out"; fail "add: message"; }
grep -qF "other hosts pick this up within 30s" <<<"$out" || { echo "$out"; fail "add: the sync's interval"; }
eq "$(files | tr '\n' ' ')" ".example.com github.com " "the effective list"
eq "$(docker exec edge-proxy cat /etc/squid/allow/allowed-domains | tr '\n' ' ')" ".example.com github.com " "what the proxy has"
sudo awk -F'\t' 'NF != 4 || $2 != "add" || $3 !~ /^[0-9]{20}$/ || $4 != 1 {exit 1}' "$P/domains.state" || { sudo cat "$P/domains.state"; fail "the state's lines"; }
eq "$(sudo stat -c '%a %U' "$P" "$P/domains.state" "$P/local-domains" "$P/allowed-domains" | tr '\n' ' ')" "755 root 644 root 644 root 644 root " "modes"
listed | matches -x '# host 1 proxy: allowlist mode' || { listed; fail "list: header"; }
listed | matches -x 'a.example.com +global \(covered by .example.com\)' -E || { listed; fail "list: covered"; }
kn proxy domains add github.com 2>&1 | matches -F "github.com is already in the global list" || fail "added twice"

step "3. local: this host's only; never in the state; a global remove points at --local"
s=$(sudo cat "$P/domains.state")
kn proxy domains add --local local.example.org >/dev/null 2>&1
eq "$(sudo cat "$P/local-domains")" "local.example.org" "the local list"
eq "$(sudo cat "$P/domains.state")" "$s" "the state"
files | matches -x local.example.org || fail "not in effect"
kn proxy state | matches -F local.example.org && fail "a local domain in the state"
kn proxy domains remove local.example.org 2>&1 | matches -F "local.example.org is in the local list — use: proxy domains remove --local local.example.org" \
  || fail "remove: no pointer to --local"
kn proxy domains remove --local local.example.org >/dev/null 2>&1
! files | matches -x local.example.org || fail "still in effect"

step "4. refused: a bad domain changes nothing, even after good ones; no subcommand"
s=$(sums)
for bad in nope 'exa mple.com' 'a-.com' 'a..com' '.com' 'ex/ample.com'; do
  refused "not a domain: '$bad'" kn proxy domains add ok.example.net "$bad"
done
refused "--global" kn proxy domains add --global x.com
refused "proxy domains: which command? (list, add, remove)" kn proxy domains
eq "$(sums)" "$s" "the lists"

step "5. remote, from ctl: list, add, remove, state, sync; never start or stop"
ckn proxy domains add remote.example.net >/dev/null 2>&1
files | matches -x remote.example.net || fail "remote add"
ckn proxy domains list | matches -E '^remote.example.net +global$' || fail "remote list"
ckn proxy domains remove remote.example.net >/dev/null 2>&1
! files | matches -x remote.example.net || fail "remote remove"
eq "$(raw proxy state)" "$(kn proxy state)" "remote state (the client doesn't send it; the gate takes it)"
ckn proxy sync >/dev/null 2>&1 || fail "remote sync"
refused "runs on the host itself" ckn proxy start
refused "not allowed remotely" raw proxy stop

step "6. a sync key: 'proxy state', and only that"
saved_sync=$(keep "$STATE/sync/authorized_keys")
docker exec -u admin ctl sh -c 'rm -f /tmp/sk /tmp/sk.pub; ssh-keygen -q -t ed25519 -N "" -f /tmp/sk'
docker exec ctl cat /tmp/sk.pub | sed 's/^/restrict /' | sudo tee -a "$STATE/sync/authorized_keys" >/dev/null
sudo chmod 644 "$STATE/sync/authorized_keys"
sk() { docker exec -u admin ctl bash -c 'printf "%s\0" --khaos-version "$(khaos version | cut -d" " -f2)" "$@" | ssh -T -i /tmp/sk -o IdentitiesOnly=yes -o BatchMode=yes nodemgr@nodemgr nodemgr' _ "$@"; }
eq "$(sk proxy state)" "$(kn proxy state)" "the state, read with a sync key"
out=$(sk proxy domains list 2>&1) && { echo "$out"; fail "a sync key listed the domains"; }
grep -qF "sync keys may only read the proxy domain list" <<<"$out" || { echo "$out"; fail "sync key: wrong refusal"; }
put_back "$STATE/sync/authorized_keys" "$saved_sync"; saved_sync=""

step "7. sync: no peers, in sync; a peer that can't be reached: said, and since when"
kn proxy sync 2>&1 | matches -F "in sync with 0 host(s)" || fail "sync without peers"
if ! sudo test -f "$STATE/sync_key"; then   # a throwaway one: the peer is never reached
  sudo ssh-keygen -q -t ed25519 -N "" -C khaos-test -f "$STATE/sync_key"; made_key=1
fi
saved_peers=$(keep "$STATE/peers")
printf '7|x|y|\n' | sudo tee -a "$STATE/peers" >/dev/null
out=$(kn proxy sync 2>&1) || { echo "$out"; fail "sync with an unreachable peer"; }
grep -qF "host 7: can't read its list (node manager at 10.21.7.4 down, or its sync key not exchanged)" <<<"$out" || { echo "$out"; fail "no warning"; }
grep -qF "in sync with 0 host(s), 1 unreachable" <<<"$out" || { echo "$out"; fail "no count"; }
sudo test -f "$STATE/sync/.down-7" || fail "no .down-7"
sudo touch -d '2026-01-02 03:04' "$STATE/sync/.down-7"
kn proxy sync >/dev/null 2>&1
eq "$(sudo stat -c %y "$STATE/sync/.down-7" | cut -c1-16)" "2026-01-02 03:04" "down since: kept"
put_back "$STATE/peers" "$saved_peers"; saved_peers=""
sudo rm -f "$STATE/sync/.down-7"
if (( made_key )); then sudo rm -f "$STATE/sync_key" "$STATE/sync_key.pub"; made_key=0; fi

step "8. the proxy stopped: lists still change; 'proxy start' writes the effective list; refusals; logs"
before=$(files)
kn proxy stop >/dev/null 2>&1
kn proxy domains add stopped.example.net 2>&1 | matches -F "proxy not running on this host — the list is used when it starts" \
  || fail "no 'not running'"
listed | matches -x '# host 1 proxy: \? mode, not running' -E || { listed; fail "list: not running"; }
kn proxy domains add --local zz.example.org >/dev/null 2>&1
go=$(files)
sudo sh -c "echo stale.example >'$P/allowed-domains'"
refused "--mode must be allowlist or open (got 'x')" kn proxy start --mode x
refused "image 'khaos-none:x' not found" kn proxy start --image khaos-none:x
docker run -d --name edge-proxy alpine:3 sleep 300 >/dev/null
refused "a container named edge-proxy exists and isn't the proxy; not touching it" kn proxy start
refused "edge-proxy isn't the proxy; not touching it" kn proxy stop
eq "$(docker inspect -f '{{.State.Running}}' edge-proxy)" true "the other container"
docker rm -f edge-proxy >/dev/null
eq "$(files)" stale.example "the list after refusals"
kn proxy start 2>&1 | matches -F "starting proxy at 10.20.0.10:3128 (mode: allowlist)" || fail "start: message"
eq "$(files)" "$go" "the effective list, written by start"
eq "$(docker exec edge-proxy cat /etc/squid/allow/allowed-domains)" "$go" "what the proxy has after start"
eq "$(lbl edge-proxy khaos.node)|$(docker inspect -f '{{.HostConfig.RestartPolicy.Name}}|{{(index .NetworkSettings.Networks "khaos-edge").IPAddress}}|{{range .Mounts}}{{.Source}}:{{.Destination}}:{{.RW}}:{{.Propagation}} {{end}}' edge-proxy)" \
   "proxy|unless-stopped|10.20.0.10|$P:/etc/squid/allow:false:rprivate " "the proxy's container"
[[ $go != "$before" ]] || fail "nothing changed"
for _ in $(seq 1 20); do [[ -n $(kn proxy logs 2>/dev/null) ]] && break; sleep 0.5; done
eq "$(kn proxy logs 2)" "$(docker logs --tail 2 edge-proxy 2>&1)" "proxy logs 2"
eq "$(ckn proxy logs 1)" "$(docker logs --tail 1 edge-proxy 2>&1)" "proxy logs, remotely"
refused "the number of lines, N, is 0-99999 (got 'x')" kn proxy logs x

echo "proxy: all checks passed"
