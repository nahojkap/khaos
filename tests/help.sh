#!/usr/bin/env bash
# tests/help.sh — a command group on its own ('khaos node'), with --help or -h, or as
# 'khaos help GROUP', prints that group's help: its commands, then its topic.
#
# Needs bin/khaos ('make bin'), but neither root nor a khaos.conf (the help comes before
# all of that), so it runs anywhere; in 'make demo' it also checks khaos in the
# controller (ctl). Through khaos-nodes.sh, which runs bin/khaos.
set -euo pipefail
cd "$(dirname "$0")/.."
# shellcheck source=tests/lib.sh
. tests/lib.sh
export CONF=/nonexistent/khaos.conf   # not a khaos host: nothing but the help may work
out="" rc=0

# k OUT-VAR RC-VAR ARGS... — run khaos ARGS
k() { local o r=0; o=$(./khaos-nodes.sh "${@:3}" 2>&1) || r=$?; printf -v "$1" '%s' "$o"; printf -v "$2" '%s' "$r"; }
has()   { grep -qE -- "$2" <<<"$1" || { printf '%s\n' "$1"; fail "no line matching: $2"; }; }
hasnt() { ! grep -qE -- "$2" <<<"$1" || { printf '%s\n' "$1"; fail "a line matches: $2"; }; }

# GROUP  a line that must be there  a line that must not (another group's)
cases=(
  "node|^  add +Create a khaos node|^  create "
  "volume|^  create +Create a managed volume|^  add "
  "cred|^  set +Store a credential|^  rekey "
  "trust-group|^  link +Make G on the -H hosts one group|^  set "
  "controller|^  start +Create the controller from khaos.conf|^  logs "
  "manager|^  start +Start the node manager|^  domains add "
  "proxy|^  domains add +Let khaos nodes reach|^  rekey "
)
# each group's topic: the prose under its commands
topics=(
  "node|^Mounts \(node add;|^Keys \(node add, node keys"
  "controller|^  CONTROLLER_TAILSCALE=1 |^  CONTROLLER_TS_PORT=41641 "
  "manager|^  MOUNT_ROOTS=\(/srv/share\) |^  TMPFS_MAX=1g "
  "cred|^Credentials are long-lived tokens"
  "proxy|^The edge proxy is khaos's only way out"
)

step "a group on its own: its help on stdout (exit 2), only its commands, then its topic"
for c in "${cases[@]}"; do
  IFS='|' read -r g want other <<<"$c"
  k out rc "$g"
  eq "$rc" 2 "khaos $g"
  has "$out" "^Usage: khaos $g "
  has "$out" "$want"
  hasnt "$out" "$other"
  has "$out" "^More: khaos help $g COMMAND$"
  hasnt "$out" "^khaos: |isn't a khaos host"   # no error, no attempt to reach a host
done
for t in "${topics[@]}"; do
  g=${t%%|*}
  IFS='|' read -ra res <<<"${t#*|}"
  out=$(./khaos-nodes.sh "$g" 2>&1) || true
  for re in "${res[@]}"; do has "$out" "$re"; done
done

step "GROUP --help, -h, help GROUP: the same, exit 0; with -H still here, nothing reached"
for g in node volume cred trust-group controller manager proxy; do
  bare=$(./khaos-nodes.sh "$g" 2>&1) || true
  for args in "$g --help" "$g -h" "help $g"; do
    # shellcheck disable=SC2086  # the words of args
    k out rc $args
    eq "$rc" 0 "khaos $args"
    eq "$out" "$bare" "khaos $args"
  done
  k out rc -H 7 "$g"
  eq "$rc" 2 "khaos -H 7 $g"
  eq "$out" "$bare" "khaos -H 7 $g"
done

step "a command's help: its usage, options and examples"
k out rc node add --help
eq "$rc" 0 "node add --help"
has "$out" "^Usage: khaos node add NAME "
has "$out" "^  --ssh-config +also in your ~/.ssh/config and known_hosts$"
has "$out" "^More: khaos help node$"
k out rc help hosts
eq "$rc" 0 "help hosts"
has "$out" "^  -H ID\[,ID\] +the hosts with these HOST_IDs"

step "not help: a command, or an unknown one, goes on as before"
k out rc node list
eq "$rc" 1; has "$out" "isn't a khaos host"
k out rc volume --help extra
eq "$rc" 0; has "$out" "^Usage: khaos volume "   # --help anywhere before --
k out rc node bogus
eq "$rc" 2; has "$out" "^khaos: node: no command 'bogus' \(see khaos help node\)$"
k out rc
eq "$rc" 2; has "$out" "^khaos: no command \(see khaos help\)$"
k out rc --help
eq "$rc" 0; has "$out" "^Usage: khaos \[OPTIONS\] COMMAND"
has "$out" "^More: khaos help COMMAND; which host: khaos help hosts$"

if docker container inspect ctl >/dev/null 2>&1 && [[ $(docker inspect -f '{{.State.Running}}' ctl) == true ]]; then
  step "in the controller: khaos node prints the node help"
  out=$(docker exec -u admin ctl khaos-nodes node 2>&1) && fail "exit 0 for a bare 'node' in ctl"
  has "$out" "^  add +Create a khaos node"
  has "$out" "^More: khaos help node COMMAND$"
fi
echo "help: ok"
