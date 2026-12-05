#!/usr/bin/env bash
# tests/nodes.sh — node keys, info, list and remove: what logs in after a change, what
# stays after a remove, and what a remote caller may do.
#
# For the dev container's sandbox only (run by 'make demo' and 'make suite'): it
# restarts the node manager, starts the controller, adds and removes the nodes ka, kb
# and kc. Needs CONF (the dev conf) and KEY (a private SSH key with KEY.pub next to it).
# Every check fails loudly.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${CONF:?CONF must point at the dev conf}" "${KEY:?KEY must be an SSH private key}"
STATE=$(bash -c '. "$1" && echo "$STATE_DIR"' _ "$CONF")
NODES=(ka kb kc)

# shellcheck source=tests/lib.sh
. tests/lib.sh
cleanup() {
  local n
  for n in "${NODES[@]}"; do kn node remove "$n" --purge >/dev/null 2>&1 || true; done
  docker exec ctl rm -f /tmp/k2 /tmp/k2.pub >/dev/null 2>&1 || true
  docker rmi khaos-test-ctl:x khaos-test-iface:9 khaos-test-iface:none >/dev/null 2>&1 || true
}
trap cleanup EXIT
# login NODE [KEY-IN-CTL] — log in from ctl as admin, with ctl's key or the one given
login() {
  docker exec -u admin ctl ssh -o BatchMode=yes -o ConnectTimeout=5 -o StrictHostKeyChecking=no \
    -o UserKnownHostsFile=/dev/null ${2:+-i "$2" -o IdentitiesOnly=yes} "$1.h1" true >/dev/null 2>&1
}
keyfile() { sudo cat "$STATE/nodes/$1/authorized_keys/admin"; }

step "set-up: the node manager, the controller, ka; a second key in ctl"
cleanup
kn manager start --key-file "$KEY.pub" >/dev/null
kn controller start --key-file "$KEY.pub" >/dev/null
ctl_key
for _ in $(seq 1 20); do ckn node list >/dev/null 2>&1 && break; sleep 1; done
add ka
docker exec -u admin ctl sh -c 'ssh-keygen -q -t ed25519 -N "" -C k2 -f /tmp/k2'
K2=$(docker exec ctl cat /tmp/k2.pub)
for _ in $(seq 1 20); do login ka && break; sleep 1; done
login ka || fail "ka: can't log in with the key it was added with"

step "1. keys --append: both log in; replace: only the new one; live, no restart"
id=$(docker inspect -f '{{.Id}} {{.State.StartedAt}}' ka)
kn node keys ka --key "$K2" --append 2>&1 | matches -F "ka: 2 key(s) for admin (active immediately)" || fail "append: message"
login ka || fail "the first key after --append"
login ka /tmp/k2 || fail "the second key after --append"
kn node keys ka --key "$K2" >/dev/null 2>&1
! login ka || fail "the replaced key still logs in"
login ka /tmp/k2 || fail "the new key"
eq "$(docker inspect -f '{{.Id}} {{.State.StartedAt}}' ka)" "$id" "ka restarted"
eq "$(sudo stat -c '%a %U' "$STATE/nodes/ka/authorized_keys/admin")" "644 root" "the key file's mode"

step "2. --from: written as from=\"...\"; quotes and spaces refused, nothing changed"
kn node keys ka --key-file "$KEY.pub" --from 10.99.0.0/16 >/dev/null 2>&1
keyfile ka | matches -x "from=\"10.99.0.0/16\" $(cat "$KEY.pub")" || { keyfile ka; fail "from= line"; }
! login ka || fail "a key with from= another network logs in from ctl"
before=$(keyfile ka)
refused "--from: 'x\",command=\"sh'" kn node keys ka --key-file "$KEY.pub" --from 'x",command="sh'
refused "--from: '10.0.0.0/8 x'" kn node keys ka --key-file "$KEY.pub" --from '10.0.0.0/8 x'
refused "not a public key" kn node keys ka --key 'command="sh" ssh-ed25519 AAAA'
eq "$(keyfile ka)" "$before" "the key file after refusals"
kn node keys ka --key-file "$KEY.pub" >/dev/null 2>&1
login ka || fail "back to ctl's key"

step "3. --clear: nobody logs in; it can't come with keys"
refused "--clear can't be combined with new keys" kn node keys ka --clear --key-file "$KEY.pub"
kn node keys ka --clear 2>&1 | matches -F "ka: all keys removed for admin — nobody can log in" || fail "clear: message"
eq "$(keyfile ka)" "" "the key file after --clear"
! login ka || fail "a login after --clear"
kn node keys ka --key-file "$KEY.pub" >/dev/null 2>&1

step "4. remote, from ctl: keys (the client reads --key-file); never ctl's or nodemgr's; --github only on the client"
ckn node keys ka --key-file /home/admin/.ssh/id_ed25519.pub --append >/dev/null 2>&1 || fail "ckn node keys"
refused "ctl is the host's controller" raw node keys ctl --key "$K2"
refused "the node manager can only be changed on its host" raw node keys nodemgr --key "$K2"
refused "--github must be resolved on the client" raw node keys ka --github someone
refused "--key-file must be resolved on the client" raw node keys ka --key-file /etc/passwd

step "4b. the host adds a key to the node manager (--append): it's let in, and the others still are"
kn node keys nodemgr --key "$K2" --append 2>&1 | matches -F "nodemgr: 2 key(s) for nodemgr (active immediately)" || fail "nodemgr append: message"
docker exec -u admin ctl bash -c 'printf "%s\0" --khaos-version "$(khaos version | cut -d" " -f2)" node list \
  | ssh -T -o BatchMode=yes -o StrictHostKeyChecking=accept-new -i /tmp/k2 -o IdentitiesOnly=yes nodemgr@nodemgr nodemgr' >/dev/null \
  || fail "the appended key isn't let in"
ckn node list >/dev/null || fail "ctl's key isn't let in after --append"

step "5. info: khaos node, controller, node manager; list; refusals"
kn node info ka | matches -x 'login:     admin  (1 key(s) in '"$STATE"'/nodes/ka/authorized_keys/admin)' || { kn node info ka; fail "info: login"; }
kn node info ctl --machine | matches -x 'ip=10.21.1.3' || fail "info ctl"
kn node info nodemgr --machine | matches -x 'short=nodemgr.ctl.h1' || fail "info nodemgr"
ckn node info ka --machine | matches -x 'role=khaos' || fail "remote info"
refused "no container named nope" kn node info nope
refused "invalid node name" kn node info 'a b'
kn node list | matches -E '^ka +khaos +10\.20\.1\.[0-9]+ +admin +- +- +running$' || { kn node list; fail "list: ka"; }

step "6. remove: the container and its DNS name go; keys and data stay; node add keeps them; --purge"
add kb
docker exec ctl getent hosts kb.h1.khaos.internal >/dev/null || fail "kb doesn't resolve"
kn node remove kb 2>&1 | matches -F "kept $STATE/nodes/kb/data (home and /workspace; --purge deletes it)" || fail "remove: kept"
gone kb
for _ in $(seq 1 30); do docker exec ctl getent hosts kb.h1.khaos.internal >/dev/null || break; sleep 0.5; done
! docker exec ctl getent hosts kb.h1.khaos.internal >/dev/null || fail "kb still resolves (CoreDNS reloads within ~5s)"
sudo test -f "$STATE/nodes/kb/authorized_keys/admin" || fail "kb's keys went"
kn node keys kb --key "$K2" >/dev/null 2>&1 || fail "keys for a removed node (its key file names the user)"
kn node add kb >/dev/null 2>&1 || fail "node add with the keys kept"
for _ in $(seq 1 20); do login kb /tmp/k2 && break; sleep 1; done
login kb /tmp/k2 || fail "kb: the key set while it was gone"
kn node remove kb --purge >/dev/null 2>&1
sudo test ! -e "$STATE/nodes/kb" || fail "--purge kept kb's folder"
kn node remove kb 2>&1 | matches -F "no container named kb" || fail "remove again: no warning"
refused "the node manager is stopped with 'khaos manager stop'" kn node remove nodemgr
refused "ctl is the host's controller" raw node remove ctl

step "7. add: its address, names, app and its user; refusals before anything changes"
kn node add kc --key-file "$KEY.pub" --ip 10.20.1.77 --alias kc-www --run-as admin -- sleep 4242 >/dev/null
eq "$(docker inspect -f '{{(index .NetworkSettings.Networks "khaos").IPAddress}}' kc)" 10.20.1.77 "--ip"
docker exec ctl getent hosts kc-www.h1.khaos.internal | matches '^10\.20\.1\.77 ' || fail "--alias doesn't resolve"
# shellcheck disable=SC2016 # expanded in the node
eq "$(docker exec kc bash -c 'for p in /proc/[0-9]*; do [[ $(tr "\0" " " <"$p/cmdline" 2>/dev/null) == "sleep 4242 " ]] && stat -c %U "$p"; done')" \
   admin "the app's user (--run-as)"
for _ in $(seq 1 20); do login kc && break; sleep 1; done
login kc || fail "kc: sshd alongside the app"
refused "--ip must be 10.20.1.3 - 10.20.1.127" kn node add kd --key-file "$KEY.pub" --ip 10.20.1.200
refused "--env: SSH_USER is set by khaos — use --user" kn node add kd --key-file "$KEY.pub" --env SSH_USER=root
refused "--env: 'X' — NAME=VALUE" kn node add kd --key-file "$KEY.pub" --env X
docker tag khaos-controller:latest khaos-test-ctl:x
refused "khaos-test-ctl:x is for the controller or the node manager only" kn node add kd --key-file "$KEY.pub" --image khaos-test-ctl:x
refused "image 'khaos-none:x' not found" kn node add kd --key-file "$KEY.pub" --image khaos-none:x
# not node images this khaos runs: another node interface, or none (built here, nothing pulled)
printf 'FROM khaos-node:latest\nLABEL khaos.node-interface=9\n' | docker build -q -t khaos-test-iface:9 - >/dev/null
printf 'FROM khaos-node:latest\nLABEL khaos.node-interface=""\n' | docker build -q -t khaos-test-iface:none - >/dev/null
refused "its node interface is 9; this khaos runs 1" kn node add kd --key-file "$KEY.pub" --image khaos-test-iface:9
refused "it has no khaos.node-interface label" kn node add kd --key-file "$KEY.pub" --image khaos-test-iface:none
refused "container 'kc' exists — use --replace to recreate it" kn node add kc --key-file "$KEY.pub"
gone kd
sudo test ! -e "$STATE/nodes/kd" || fail "a refused add left kd's folder"

echo "nodes: all checks passed"
