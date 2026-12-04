# shellcheck shell=bash
# tests/lib.sh — helpers for the sandbox tests (tests/volumes.sh, tests/creds.sh).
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
# ctl_gate OPTION VALUE... — 'controller start' straight to the node manager's gate, as the
# host's khaos-nodes.sh sends it: the dev conf's settings, with these instead. For refusals:
# one that passes recreates the controller.
ctl_gate() {
  local -A opts=([--user]=admin [--sudo]=1 [--tailscale]=0 [--ts-routes]="" [--ts-ssh]=0
              [--ts-dns]="1.1.1.1 9.9.9.9" [--wg-port]=51820 [--ts-port]="" [--ts-addr]=""
              [--internet]=0 [--publish]="" [--proxy]="" [--image]=khaos-controller:latest)
  while (( $# )); do opts[$1]=$2; shift 2; done
  local a=(controller start) k
  for k in "${!opts[@]}"; do a+=("$k" "${opts[$k]}"); done
  printf '%s\0' "${a[@]}" | docker exec -i -e KHAOS_CALLER=host:test nodemgr /usr/local/bin/khaos gate
}
# mgr_script ARGS... — khaos-nodes.sh itself in the node manager, as the gate falls back to it
mgr_script() { docker exec nodemgr /opt/khaos/khaos-nodes.sh "$@"; }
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
# manager_and_ctl — the node manager and the controller up (as the dev conf has them), ctl
# with the test key: the start of every suite that needs them, so each runs on its own
manager_and_ctl() {
  kn manager start --key-file "$KEY.pub" >/dev/null
  kn controller start --key-file "$KEY.pub" >/dev/null
  ctl_key
}
# host_keys — the host's WireGuard key and proxy-domain sync key, as 'khaos-setup.sh
# wg-keys' makes them (it makes both first, then refuses the rest: ctl isn't a gateway
# here). A fresh host has neither. MADE_KEYS: the files made now, for drop_made_keys.
MADE_KEYS=()
host_keys() {
  local st f
  st=$(bash -c '. "$1" && echo "$STATE_DIR"' _ "$CONF")
  MADE_KEYS=()
  for f in wg.key sync_key; do
    sudo test -f "$st/$f" || MADE_KEYS+=("$st/$f" "$st/$f.pub")
  done
  sudo env CONF="$CONF" ./khaos-setup.sh wg-keys >/dev/null 2>&1 || true
  for f in wg.key sync_key; do sudo test -f "$st/$f" || fail "'wg-keys' made no $st/$f"; done
}
# drop_made_keys — remove the keys host_keys made, so the host is left as it was found
drop_made_keys() {
  if ((${#MADE_KEYS[@]})); then sudo rm -f "${MADE_KEYS[@]}"; fi
  MADE_KEYS=()
}
