# shellcheck shell=bash
# tests/lib.sh — helpers for the sandbox tests (tests/volumes.sh, tests/agents.sh).
# Sourced from the repository's root, with CONF (the dev conf) and KEY (a private SSH
# key with KEY.pub next to it) set.
# shellcheck disable=SC2016  # '...' code runs in an inner bash: its $1 and $@ expand there

step() { printf '\e[1;36m--- %s\e[0m\n' "$*"; }
fail() { printf '\e[1;31mFAIL\e[0m %s\n' "$*" >&2; exit 1; }
kn()   { sudo env CONF="$CONF" ./khaos-nodes.sh "$@"; }
ckn()  { docker exec -u admin ctl khaos-nodes "$@"; }       # from the controller (remote)
add()  { kn node add "$@" --key-file "$KEY.pub" >/dev/null; }
run()  { local n=$1; shift; docker exec -u admin "$n" bash -c "$*"; }   # as the login user
lbl()  { docker inspect -f "{{index .Config.Labels \"$2\"}}" "$1"; }
state() { docker inspect -f '{{.Id}} {{json .Config.Labels}} {{.State.Status}}' "$1"; }
gone() { ! docker container inspect "$1" >/dev/null 2>&1 || fail "$1 exists"; }
eq()   { [[ $1 == "$2" ]] || fail "expected '$2', got '$1'${3:+ ($3)}"; }
log_lines() { kn manager logs 99999 | wc -l; }
# matches GREP-ARGS... — like 'grep -q', but reads all its input: with pipefail, an early
# exit would fail the pipeline (SIGPIPE) even on a match
matches() { grep "$@" >/dev/null; }

# refused MSG CMD... — CMD fails, and its output says MSG
refused() {
  local msg=$1 out; shift
  if out=$("$@" 2>&1); then printf '%s\n' "$out"; fail "not refused: $*"; fi
  grep -qF -- "$msg" <<<"$out" || { printf '%s\n' "$out"; fail "refused, but not with '$msg': $*"; }
}
# unchanged NODE MSG CMD... — refused, and NODE (container, labels, status) is as before
unchanged() {
  local node=$1 before; shift
  before=$(state "$node")
  refused "$@"
  [[ $(state "$node") == "$before" ]] || fail "$node changed: ${*:2}"
}
# raw ARGS... — straight from ctl to the node manager over SSH, past the client's checks
raw() {
  docker exec -u admin ctl bash -c 'printf "%s\0" "$@" | ssh -T -o BatchMode=yes -o StrictHostKeyChecking=accept-new nodemgr@nodemgr nodemgr' _ "$@"
}
# mgr_fn CODE ARGS... — run CODE with khaos-nodes.sh's functions (everything before main)
# loaded, in the node manager, as the manager runs them
mgr_fn() {
  docker exec -e CONF=/opt/khaos/khaos.conf -e NODEMGR=1 nodemgr bash -c \
    'set -euo pipefail; eval "$(sed "/^# -* main --\$/,\$d" /opt/khaos/khaos-nodes.sh)"; '"$1" _ "${@:2}"
}
conf_with() {   # conf_with LINE — a copy of the dev conf in /tmp, with LINE added (path on stdout)
  local t; t=$(mktemp /tmp/khaos-conf.XXXXXX)
  { cat "$CONF"; echo "$1"; } >"$t"
  echo "$t"
}
# ctl_key — the test key as ctl's admin key, so 'ckn' reaches the node manager
ctl_key() {
  docker exec -i ctl sh -c 'mkdir -p ~admin/.ssh && cat >~admin/.ssh/id_ed25519' <"$KEY"
  docker exec -i ctl sh -c 'cat >~admin/.ssh/id_ed25519.pub' <"$KEY.pub"
  docker exec ctl sh -c 'chown -R admin: ~admin/.ssh && chmod 700 ~admin/.ssh && chmod 600 ~admin/.ssh/id_ed25519'
}
