#!/usr/bin/env bash
# tests/agents.sh — node tags and agent credentials (docs/adr/0005,
# docs/specs/agent-credentials.md: the tests of its §9, numbered as there).
#
# For the dev container's sandbox only (run by 'make demo' and 'make demo-agents'): it
# restarts the node manager, applies the controller, adds and removes the nodes ta, tb,
# tc and td, and deletes $STATE_DIR/agents. Needs CONF (the dev conf) and KEY (a private
# SSH key with KEY.pub next to it). Every check fails loudly; "refused" means a non-zero
# exit with the expected message, and — where a node is named — that node unchanged.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${CONF:?CONF must point at the dev conf}" "${KEY:?KEY must be an SSH private key}"
NODES=(ta tb tc td)

# shellcheck source=tests/lib.sh
. tests/lib.sh
cleanup() {
  local n
  for n in "${NODES[@]}"; do kn node remove "$n" --purge >/dev/null 2>&1 || true; done
}

step "set-up: a clean slate, the node manager and the controller"
cleanup
kn manager start --key-file "$KEY.pub" >/dev/null
kn controller start --key-file "$KEY.pub" >/dev/null
ctl_key
for _ in $(seq 1 20); do ckn node list >/dev/null 2>&1 && break; sleep 1; done

# --------------------------------------------------------------------- tags --
step "1. node add --tag: checked, sorted, no duplicates; in node info and node list"
add ta --tag web,db --tag web
eq "$(lbl ta khaos.tags)" "db,web" "label"
kn node info ta | matches -x 'tags:      db, web' || { kn node info ta; fail "node info: tags"; }
kn node info ta --machine | matches -x 'tags=db,web' || fail "node info --machine: tags"
kn node list | matches -E '^ta +khaos .* admin +- +db,web +running$' || { kn node list; fail "node list: tags"; }
add tb
eq "$(lbl tb khaos.tags)" "" "no tags: no label value"
kn node list | matches -E '^tb +khaos .* admin +- +- +running$' || { kn node list; fail "node list: no tags"; }
kn node info tb --machine | matches -x 'tags=' || fail "node info --machine: empty tags"

step "2. bad tags are refused before anything changes"
for t in Web a_b -a a- '' ',' 'a,' ',a' 'a,,b' 'a b' "$(printf 'a%.0s' {1..64})"; do
  unchanged ta "invalid tag" kn node add ta --replace --tag "$t"
done
many=$(seq -s, -f 't%g' 1 17)
unchanged ta "17 tags — at most 16 per node" kn node add ta --replace --tag "$many"
unchanged ta "--tag and --no-tags can't be used together" kn node add ta --replace --tag x --no-tags
unchanged ta "--tag and --no-tags can't be used together" kn node add ta --replace --no-tags --tag x
refused "--no-tags only with --replace" kn node add tc --key-file "$KEY.pub" --no-tags
gone tc

step "3. --replace keeps the tags unless given; --tag replaces them; --no-tags clears them"
add ta --replace
eq "$(lbl ta khaos.tags)" "db,web" "kept"
add ta --replace --tag api
eq "$(lbl ta khaos.tags)" "api" "replaced"
add ta --replace --no-tags
eq "$(lbl ta khaos.tags)" "" "cleared"
add ta --replace --tag web,db

step "4. tags from a remote caller (ctl, through the node manager)"
ckn node add tc --key-file /home/admin/.ssh/id_ed25519.pub --tag web >/dev/null
eq "$(lbl tc khaos.tags)" "web" "remote --tag"
ckn node add tc --replace --no-tags >/dev/null
eq "$(lbl tc khaos.tags)" "" "remote --no-tags"

step "clean-up"
cleanup
echo "agents: all checks passed"
