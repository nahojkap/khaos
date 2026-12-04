#!/usr/bin/env bash
# tests/status.sh — khaos-nodes.sh controller status, manager status and node status.
#
# For the dev container's sandbox only (run by 'make demo' and 'make suite'): needs CONF
# (the dev conf, no peers, CONTROLLER_TAILSCALE=0) and KEY. Restarts the node manager and
# the controller (stops each once), adds and removes the nodes sa, sb and sx, tags the
# images khaos-status-test:*, and moves $STATE_DIR/sync_key aside for a moment (made with
# 'wg-keys' if the host has none, and removed after, with its WireGuard key).
# The tailnet part of 'controller status' is checked with made-up tailscaled output: the
# sandbox has no tailnet.
# shellcheck disable=SC2016  # '...' code runs in an inner bash
set -euo pipefail
cd "$(dirname "$0")/.."
: "${CONF:?CONF must point at the dev conf}" "${KEY:?KEY must be an SSH private key}"
STATE=$(bash -c '. "$1" && echo "$STATE_DIR"' _ "$CONF")
# shellcheck source=tests/lib.sh
. tests/lib.sh
NODES=(sa sb sx)
tmps=() out="" rc=0
# host_fn CONF CODE — run CODE with khaos-nodes.sh's functions loaded, on the host, as root
host_fn() {
  sudo env CONF="$1" bash -c 'set -euo pipefail; eval "$(sed "/^# -* main --\$/,\$d" ./khaos-nodes.sh)"; '"$2"
}
# st_run OUT-VAR RC-VAR ARGS... — run khaos-nodes.sh ARGS (with $C as CONF)
st_run() { local o r=0; o=$(sudo env CONF="$C" ./khaos-nodes.sh "${@:3}" 2>&1) || r=$?; printf -v "$1" '%s' "$o"; printf -v "$2" '%s' "$r"; }
has() {   # has OUT LINE-REGEX — a line of OUT matches (ERE)
  grep -qE -- "$2" <<<"$1" || { printf '%s\n' "$1"; fail "no line matching: $2"; }
}
hasnt() { ! grep -qE -- "$2" <<<"$1" || { printf '%s\n' "$1"; fail "a line matches: $2"; }; }
# re TEXT — TEXT as an ERE that matches it
# shellcheck disable=SC2001  # a set of characters, not one
re() { sed 's/[][\.*^$+?(){}|]/\\&/g' <<<"$1"; }
cleanup() {
  local n
  for n in "${NODES[@]}"; do kn node remove "$n" --purge >/dev/null 2>&1 || true; done
  docker rm -f sx >/dev/null 2>&1 || true
  if sudo test -f "$STATE/sync_key.status-test"; then sudo mv -f "$STATE/sync_key.status-test" "$STATE/sync_key"; fi
  sudo rm -f "$STATE/sync/.down-7"
  docker image rm khaos-status-test:mgr khaos-status-test:node >/dev/null 2>&1 || true
  docker exec nodemgr sh -c '! test -e /usr/local/bin/khaos.real || mv -f /usr/local/bin/khaos.real /usr/local/bin/khaos' 2>/dev/null || true
  [[ ! -e bin/khaos.status-test ]] || mv -f bin/khaos.status-test bin/khaos
  rm -f "${tmps[@]}"
  # back to the dev conf's manager and controller
  docker start nodemgr ctl >/dev/null 2>&1 || true
  drop_made_keys
}
trap cleanup EXIT
cleanup
C=$CONF

step "set-up: the node manager and the controller, from the dev conf; the host's sync key"
manager_and_ctl
host_keys

step "1. manager status: all fine — ok lines, exit 0"
st_run out rc manager status
eq "$rc" 0 "exit status"
has "$out" '^node manager nodemgr \(host 1, 10\.21\.1\.4\)$'
has "$out" '^  ok container  running since [0-9-]+ [0-9:]+, (healthy|health check pending), restarts: 0$'
has "$out" '^  ok image      khaos-nodemgr:latest \([0-9a-f]{12}\)$'
has "$out" "^  ok conf       $(readlink -f "$CONF")$"
has "$out" '^  ok keys       1 admin key\(s\), [0-9]+ sync key\(s\)'
has "$out" '^  ok sync       no WireGuard peers: nothing to sync$'
has "$out" '^  ok log        .*khaos-nodemgr\.log \(last entry: [0-9-]+ [0-9:]+\)'
has "$out" "^  ok version    $(re "$("$PWD/bin/khaos" version)"), as this khaos$"
hasnt "$out" '^  (!!|xx) '

rules() { sudo iptables-save | sed -e '/^#/d' -e 's/ \[[0-9]*:[0-9]*\]$//'; }   # without the counters
step "1b. the manager's khaos isn't this one's version: node commands refused, status says so"
# a wrapper in the manager: another version, the rest as before (khaos sync keeps running)
docker exec nodemgr sh -c 'mv /usr/local/bin/khaos /usr/local/bin/khaos.real &&
  printf "#!/bin/sh\n[ \"\$1\" = version ] && { echo khaos 9.9.9; exit 0; }\nexec /usr/local/bin/khaos.real \"\$@\"\n" >/usr/local/bin/khaos &&
  chmod 755 /usr/local/bin/khaos'
mine=$("$PWD/bin/khaos" version)
st_run out rc manager status
eq "$rc" 1 "exit status (another version)"
has "$out" "^  xx version    khaos 9\.9\.9, not this khaos's $(re "${mine#khaos }"): the host's commands are refused — make images, then manager start$"
refused "the node manager runs 9.9.9, not this $mine ($PWD/bin/khaos) — build both in one go: cd $PWD && make images, then: ./khaos-nodes.sh manager start" kn node list
# the image rebuilt, the manager not recreated yet
t=$(conf_with 'NODE_MGR_IMAGE=khaos-node:latest'); tmps+=("$t")
refused "the node manager runs 9.9.9, not this $mine ($PWD/bin/khaos), from an older image than khaos-node:latest — recreate it: ./khaos-nodes.sh manager start" \
  sudo env CONF="$t" ./khaos-nodes.sh node list
fw=$(rules)
refused "./khaos-nodes.sh manager start" kn controller start
eq "$(rules)" "$fw" "the firewall (untouched)"
docker exec nodemgr mv -f /usr/local/bin/khaos.real /usr/local/bin/khaos
st_run out rc manager status
eq "$rc" 0 "exit status (back)"
kn node list >/dev/null || fail "node list after the version is back"

step "1c. without bin/khaos, the host can't use the manager"
mv bin/khaos bin/khaos.status-test
st_run out rc manager status
mv bin/khaos.status-test bin/khaos
eq "$rc" 1 "exit status (no bin/khaos)"
has "$out" "no $PWD/bin/khaos — build it: cd $PWD && make images \(or make bin\)"

step "2. manager status: stale image, another khaos.conf, MOUNT_ROOTS changed — !!, still exit 0"
docker tag khaos-node:latest khaos-status-test:mgr
t=$(conf_with 'NODE_MGR_IMAGE=khaos-status-test:mgr
MOUNT_ROOTS=()'); tmps+=("$t"); C=$t
st_run out rc manager status
eq "$rc" 0 "exit status (warnings only)"
has "$out" '^  !! image      khaos-status-test:mgr was rebuilt since it started — khaos-nodes.sh manager start to update$'
has "$out" "^  !! conf       started with $(readlink -f "$CONF"), not $t — manager start$"
has "$out" '^  !! mounts     MOUNT_ROOTS changed \(it has: /srv/khaos-test; khaos.conf: none\) — manager start$'
docker image rm khaos-status-test:mgr >/dev/null
C=$(conf_with 'NODE_MGR_IMAGE=khaos-status-test:mgr'); tmps+=("$C")
st_run out rc manager status
has "$out" "^  !! image      khaos-status-test:mgr isn't on this host any more \(it runs [0-9a-f]{12}\)$"

step "3. manager status: the proxy-domain sync with a peer host"
C=$(conf_with 'WG_PEERS=("7|'"$(head -c 32 /dev/urandom | base64)"'|100.64.0.7:51820|")'); tmps+=("$C")
st_run out rc manager status
eq "$rc" 0 "exit status"
has "$out" '^  ok sync       host 7: proxy domains in sync \(every [0-9]+s\)$'
sudo touch -d '2026-01-02 03:04' "$STATE/sync/.down-7"
st_run out rc manager status
eq "$rc" 0 "exit status"
has "$out" '^  !! sync       host 7: its node manager unreachable since 2026-01-02 03:04 — '
sudo mv "$STATE/sync_key" "$STATE/sync_key.status-test"
st_run out rc manager status
eq "$rc" 1 "exit status (no sync key)"
has "$out" '^  xx sync       no sync key — khaos-setup.sh wg-keys'
sudo mv "$STATE/sync_key.status-test" "$STATE/sync_key"
sudo rm -f "$STATE/sync/.down-7"
C=$CONF

step "4. manager status: stopped, then gone — xx, exit 1"
docker stop nodemgr >/dev/null
st_run out rc manager status
eq "$rc" 1 "exit status (stopped)"
has "$out" '^  xx container  exited \(code [0-9]+\), restarts: 0 — docker logs nodemgr$'
C=$(conf_with 'WG_PEERS=("7|'"$(head -c 32 /dev/urandom | base64)"'|100.64.0.7:51820|")'); tmps+=("$C")
st_run out rc manager status
has "$out" "^  xx sync       host 7: not syncing \(the manager isn't running\)$"
C=$CONF
kn manager stop >/dev/null
st_run out rc manager status
eq "$rc" 1 "exit status (none)"
has "$out" '^  xx container  none — khaos-nodes.sh manager start'
kn manager start --key-file "$KEY.pub" >/dev/null
refused "'manager' runs on the host itself" docker exec -u admin ctl khaos-nodes manager status

step "5. controller status: all fine — ok lines, exit 0"
st_run out rc controller status
eq "$rc" 0 "exit status"
has "$out" '^controller ctl \(host 1, 10\.21\.1\.3\)$'
has "$out" '^  ok container  running since '
has "$out" '^  ok settings   as in khaos.conf, on the current khaos-controller:latest$'
has "$out" '^  ok ssh        admin, 1 key\(s\)$'
has "$out" '^  ok tailscale  off \(not a gateway\)$'
hasnt "$out" '^  (!!|xx) '
refused "'controller' runs on the host itself" docker exec -u admin ctl khaos-nodes controller status

step "6. controller status: khaos.conf changed — !!; khaos.conf wrong — xx"
C=$(conf_with 'CONTROLLER_PUBLISH=2222'); tmps+=("$C")
st_run out rc controller status
eq "$rc" 0 "exit status (warning only)"
has "$out" "^  !! settings   khaos.conf \(CONTROLLER_\*, NODE_PROXY, WG_PORT\), the host's LAN address or khaos-controller:latest changed since it was made — controller start$"
C=$(conf_with 'CONTROLLER_SUDO=yes'); tmps+=("$C")
st_run out rc controller status
eq "$rc" 1 "exit status (bad conf)"
has "$out" "^  xx settings   khaos.conf: CONTROLLER_SUDO must be 0 or 1, got 'yes'$"
# a host with peers needs a gateway
C=$(conf_with 'WG_PEERS=("7|'"$(head -c 32 /dev/urandom | base64)"'|100.64.0.7:51820|")'); tmps+=("$C")
st_run out rc controller status
eq "$rc" 1 "exit status (peers, no gateway)"
has "$out" '^  xx settings   khaos.conf: this host has WireGuard peers, so its controller must be a Tailscale gateway'
C=$CONF

step "7. controller status: stopped, or none (as if: 'controller stop' is refused while nodes exist) — xx, exit 1"
docker stop ctl >/dev/null
st_run out rc controller status
eq "$rc" 1 "exit status (stopped)"
has "$out" '^  xx container  exited \(code [0-9]+\), restarts: 0 — docker logs ctl$'
out=$(host_fn "$CONF" 'CTRL=khaos-status-none; controller_status || echo "rc=$?"')
has "$out" '^controller khaos-status-none \(host 1, 10\.21\.1\.3\)$'
has "$out" '^  xx container  none — khaos-nodes.sh controller start$'
has "$out" '^rc=1$'
kn controller start --key-file "$KEY.pub" | matches 'starting ctl' || fail "controller start after a stop"

step "8. the tailnet as ctl sees it (made-up tailscaled output): TS_JQ, through ctl's jq"
jqf=$(host_fn "$CONF" 'printf %s "$TS_JQ"')
json='{"BackendState":"Running","AuthURL":"",
 "Self":{"HostName":"ctl-h1","DNSName":"ctl-h1.tail1.ts.net.","TailscaleIPs":["100.64.0.1","fd7a::1"],"PrimaryRoutes":["10.21.1.0/24"]},
 "Peer":{
  "k2":{"HostName":"ctl","DNSName":"ctl-h2.tail1.ts.net.","TailscaleIPs":["100.64.0.2"],"Online":true,"Active":true,"CurAddr":"203.0.113.5:41641","Relay":"fra"},
  "k3":{"HostName":"ctl-h3","DNSName":"ctl-h3.tail1.ts.net.","TailscaleIPs":["100.64.0.3"],"Online":true,"Active":true,"CurAddr":"10.21.3.3:41641","Relay":"fra"},
  "k4":{"HostName":"ctl-h4","DNSName":"","TailscaleIPs":["100.64.0.4"],"Online":true,"Active":true,"CurAddr":"","Relay":"hel"},
  "k5":{"HostName":"laptop","DNSName":"laptop.tail1.ts.net.","TailscaleIPs":["100.64.0.99"],"Online":true,"Active":true,"CurAddr":"198.51.100.1:41641","Relay":""},
  "k6":{"HostName":"ctl","DNSName":"ctl-h6-1.tail1.ts.net.","TailscaleIPs":["100.64.0.6"],"Online":false,"Active":false},
  "k8":{"HostName":"x","TailscaleIPs":null}}}'
lines=$(docker exec -i ctl jq -r "$jqf" <<<"$json")
eq "$(LC_ALL=C sort <<<"$lines")" "peer|100.64.0.2|ctl-h2|true|true|203.0.113.5:41641|fra
peer|100.64.0.3|ctl-h3|true|true|10.21.3.3:41641|fra
peer|100.64.0.4|ctl-h4|true|true||hel
peer|100.64.0.6|ctl-h6-1|false|false||
peer|100.64.0.99|laptop|true|true|198.51.100.1:41641|
peer||x|null|null||
self|Running|100.64.0.1|ctl-h1|10.21.1.0/24|" "TS_JQ's lines"
eq "$(docker exec -i ctl jq -r "$jqf" <<<'{"BackendState":"NeedsLogin","AuthURL":"https://login.tailscale.com/a/x","Self":null}')" \
  "self|NeedsLogin||||https://login.tailscale.com/a/x" "TS_JQ, logged out"

step "9. ts_report: peers' gateways by tailnet address — direct, a loop, relayed, offline, renamed, idle, missing"
mk() { printf 'WG_PEERS=('; local i; for i in "$@"; do printf '"%s|%s|100.64.0.%s:51820|" ' "$i" "$(head -c 32 /dev/urandom | base64)" "$i"; done; echo ')'; }
t=$(conf_with "$(mk 2 3 4 5 6 7)"); tmps+=("$t")
report() { host_fn "$t" 'ts_report; echo "bad=$ST_BAD"' <<<"$1"; }
out=$(report "$lines
peer|100.64.0.7|ctl-h7|true|false||fra")
has "$out" '^  ok tailscale  100\.64\.0\.1 as ctl-h1$'
has "$out" '^  ok routes     10\.21\.1\.0/24 \(approved\)$'
has "$out" '^  ok host 2     ctl-h2 100\.64\.0\.2: online, direct to 203\.0\.113\.5:41641$'
has "$out" '^  xx host 3     ctl-h3 100\.64\.0\.3: direct to 10\.21\.3\.3:41641 — through the khaos tunnel, inside itself \(a loop'
has "$out" "^  !! host 4     ctl-h4 100\.64\.0\.4: online, through Tailscale's relay \(hel\): works, but slower"
has "$out" "^  xx host 5     its gateway 100\.64\.0\.5 \(its peer line's endpoint\) isn't on this tailnet"
has "$out" "^  !! host 6     ctl-h6 \(named 'ctl-h6-1' on the tailnet, not ctl-h6\) 100\.64\.0\.6: offline"
has "$out" '^  ok host 7     ctl-h7 100\.64\.0\.7: online, idle$'
hasnt "$out" 'laptop|100\.64\.0\.99'
has "$out" '^bad=1$'
out=$(report 'self|Running|100.64.0.1|ctl-h1||
peer|100.64.0.2|ctl-h2|true|true|203.0.113.5:41641|
peer|100.64.0.3|ctl-h3|true|false|||
peer|100.64.0.4|ctl-h4|true|true|||
peer|100.64.0.5|ctl-h5|false|false|||
peer|100.64.0.6|ctl-h6|true|false||fra
peer|100.64.0.7|ctl-h7|true|false||fra')
has "$out" "^  !! routes     the controller subnet isn't approved yet"
has "$out" '^bad=0$'
out=$(report 'self|NeedsLogin||||https://login.tailscale.com/a/x')
has "$out" '^  xx tailscale  not logged in — https://login\.tailscale\.com/a/x$'
out=$(report 'self|Starting|||||')
has "$out" '^  xx tailscale  Starting — docker logs ctl$'
out=$(report '')
has "$out" '^  xx tailscale  no answer from tailscaled — docker logs ctl$'
has "$out" '^bad=1$'
out=$(host_fn "$CONF" 'ts_report; echo "bad=$ST_BAD"' <<<'self|Running|100.64.0.1|ctl-h1|10.21.1.0/24|
peer|100.64.0.2|ctl-h2|true|true|203.0.113.5:41641|')
eq "$out" "  ok tailscale  100.64.0.1 as ctl-h1
  ok routes     10.21.1.0/24 (approved)
bad=0" "no peers: no gateway lines"

step "10. node status: running nodes, a rebuilt image — exit 0"
add sa
docker tag khaos-node:latest khaos-status-test:node
add sb --image khaos-status-test:node
st_run out rc node status
eq "$rc" 0 "exit status"
has "$out" '^NAME +STATE +HEALTH +SINCE +RESTARTS +IMAGE$'
has "$out" '^sa +running +(starting|healthy) +[0-9-]+ [0-9:]+ +0 +khaos-node:latest$'
has "$out" '^sb +running +(starting|healthy) +[0-9-]+ [0-9:]+ +0 +khaos-status-test:node$'
hasnt "$out" '^(ctl|nodemgr) '
printf 'FROM khaos-node:latest\nLABEL khaos.test=status\n' | docker build -q -t khaos-status-test:node - >/dev/null
st_run out rc node status sb
eq "$rc" 0 "exit status"
has "$out" '^sb +running .* khaos-status-test:node \(rebuilt: node add sb --replace\)$'
hasnt "$out" '^sa '

step "11. node status: a stopped node, an unhealthy one — exit 1"
docker stop sa >/dev/null
st_run out rc node status
eq "$rc" 1 "exit status (stopped)"
has "$out" '^sa +exited \([0-9]+\) +- +- +0 +khaos-node:latest$'
has "$out" '^khaos: not running, or unhealthy: sa$'
st_run out rc node status sb
eq "$rc" 0 "exit status (only sb)"
docker run -d --name sx --label khaos.node=khaos --health-cmd false --health-interval 1s --health-retries 1 \
  --entrypoint sleep khaos-node:latest 300 >/dev/null
timeout 20 sh -c 'until [ "$(docker inspect -f "{{.State.Health.Status}}" sx)" = unhealthy ]; do sleep 0.5; done'
st_run out rc node status sx
eq "$rc" 1 "exit status (unhealthy)"
has "$out" '^sx +running +unhealthy '
has "$out" '^khaos: not running, or unhealthy: sx$'
out=$(host_fn "$CONF" 'st_container sx || true; echo "bad=$ST_BAD"')
has "$out" "^  xx container  running since .*, unhealthy, restarts: 0 — docker inspect -f '\{\{json .State.Health\}\}' sx$"
has "$out" '^bad=1$'
docker rm -f sx >/dev/null

step "12. node status: refusals — not a khaos node, no such node, bad names"
refused "'ctl' isn't a khaos node" kn node status ctl
refused "'nodemgr' isn't a khaos node" kn node status nodemgr
refused "no container named nope" kn node status nope
refused "invalid" kn node status 'a b'

step "13. node status from the controller (through the node manager over SSH)"
out=$(ckn node status sb 2>&1) || { echo "$out"; fail "ckn node status sb"; }
has "$out" '^sb +running '
if out=$(ckn node status 2>&1); then echo "$out"; fail "ckn node status: exit 0 with sa stopped"; fi
has "$out" '^sa +exited '
refused "node status is for khaos nodes" raw node status ctl
refused "node status is for khaos nodes" raw node status nodemgr
refused "node status takes node names, no options" raw node status --all
docker start sa >/dev/null
out=$(ckn node status 2>&1) || { echo "$out"; fail "ckn node status, all running"; }
kn manager logs 5 | matches 'node status' || fail "node status not in the audit log"

step "clean-up"
cleanup; trap - EXIT
echo "status: all checks passed"
