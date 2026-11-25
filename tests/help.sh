#!/usr/bin/env bash
# tests/help.sh — 'khaos-nodes.sh COMMAND' on its own (or COMMAND --help|-h|help) prints
# that command's part of the help.
#
# Needs neither Docker, root nor a khaos.conf (the help comes before all of that), so it
# runs anywhere; in 'make demo' it also checks the copy in the controller (ctl).
set -euo pipefail
cd "$(dirname "$0")/.."
# shellcheck source=tests/lib.sh
. tests/lib.sh
export CONF=/nonexistent/khaos.conf   # not a khaos host: nothing but the help may work
out="" rc=0

# hc_run OUT-VAR RC-VAR ARGS... — run khaos-nodes.sh ARGS
hc_run() { local o r=0; o=$(./khaos-nodes.sh "${@:3}" 2>&1) || r=$?; printf -v "$1" '%s' "$o"; printf -v "$2" '%s' "$r"; }
has()   { grep -qE -- "$2" <<<"$1" || { printf '%s\n' "$1"; fail "no line matching: $2"; }; }
hasnt() { ! grep -qE -- "$2" <<<"$1" || { printf '%s\n' "$1"; fail "a line matches: $2"; }; }

# COMMAND  a line that must be there  a line that must not (another command's)
cases=(
  "node|^  node add NAME|^  volume create"
  "volume|^  volume create V|^  node add "
  "agent|^  agent set PROVIDER|^  trust-group list"
  "trust-group|^  trust-group list|^  agent set"
  "controller|^  controller start|^  manager start"
  "manager|^  manager start|^  controller start"
  "proxy|^  proxy domains add|^  node add "
)
# the sections each command's help is made of (the headings in khaos-nodes.sh)
sections=(
  "node|^Commands:|^Key options |^Other node add options:|^Mounts \(node add"
  "controller|^The controller |^Key options |^The controller's settings "
  "manager|^Key options |^Mount settings "
)

checks() {   # the checks below, with whichever awk is first in PATH
  step "a command on its own: its help (exit 1), and only its"
  for c in "${cases[@]}"; do
    IFS='|' read -r cmd want other <<<"$c"
    hc_run out rc "$cmd"
    eq "$rc" 1 "khaos-nodes.sh $cmd"
    has "$out" "$want"
    hasnt "$out" "$other"
    has "$out" "^Which host \(-H, -i, -J, --via\) and everything else: khaos-nodes.sh --help$"
    hasnt "$out" "^Usage:"                  # not the whole help
    hasnt "$out" "xx|isn't a khaos host"    # no error, no attempt to reach a host
  done
  for s in "${sections[@]}"; do
    cmd=${s%%|*}
    IFS='|' read -ra res <<<"${s#*|}"
    out=$(./khaos-nodes.sh "$cmd" 2>&1) || true
    for re in "${res[@]}"; do has "$out" "$re"; done
  done

  step "COMMAND --help, -h, help: the same, exit 0; also with -H (still on this side)"
  for cmd in node volume agent trust-group controller manager proxy; do
    bare=$(./khaos-nodes.sh "$cmd" 2>&1) || true
    for h in --help -h help; do
      hc_run out rc "$cmd" "$h"
      eq "$rc" 0 "khaos-nodes.sh $cmd $h"
      eq "$out" "$bare" "khaos-nodes.sh $cmd $h"
    done
    hc_run out rc -H 7 "$cmd"
    eq "$rc" 1 "khaos-nodes.sh -H 7 $cmd"
    eq "$out" "$bare" "khaos-nodes.sh -H 7 $cmd"
  done

  step "not help: a subcommand, or more after --help, still goes on as before"
  hc_run out rc node list
  eq "$rc" 1; has "$out" "isn't a khaos host"
  hc_run out rc volume --help extra
  eq "$rc" 1; has "$out" "isn't a khaos host"
  hc_run out rc node bogus
  eq "$rc" 1; has "$out" "usage: .*node add[|]remove"
  hc_run out rc
  eq "$rc" 1; has "$out" "^Usage:  khaos-nodes.sh "
  hc_run out rc --help
  eq "$rc" 1; has "$out" "^Usage:  khaos-nodes.sh "

  step "a normal command doesn't run the help at all (no awk warnings or errors)"
  hc_run out rc node list
  hasnt "$out" "awk"
}

# with every awk here, as 'awk': gawk unescapes 'awk -v' values, mawk doesn't
shims=$(mktemp -d); trap 'rm -rf "$shims"' EXIT
seen=" "
for a in awk gawk mawk; do
  p=$(command -v "$a") || continue
  p=$(readlink -f "$p")
  [[ $seen != *" $p "* ]] || continue
  seen+="$p "
  mkdir "$shims/${p##*/}"; ln -s "$p" "$shims/${p##*/}/awk"
  step "with ${p##*/} as awk"
  PATH="$shims/${p##*/}:$PATH" checks
done

if docker container inspect ctl >/dev/null 2>&1 && [[ $(docker inspect -f '{{.State.Running}}' ctl) == true ]]; then
  step "in the controller: khaos-nodes node prints the node help"
  out=$(docker exec -u admin ctl khaos-nodes node 2>&1) && fail "exit 0 for a bare 'node' in ctl"
  has "$out" "^  node add NAME"
  has "$out" "everything else: khaos-nodes --help$"
fi
echo "help: ok"
