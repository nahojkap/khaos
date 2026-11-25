#!/bin/sh
# khaos-hc-peers — keep hc's machine list in step with this node's trust group
# (docs/adr/0010). Runs as the login user, started by the entrypoint, in a loop.
#
# /etc/ssh/trust/peers (read-only, written by the node manager) lists the members this
# node may reach, as '<name>.h<ID>'; /etc/ssh/trust/ssh_config has their Host entries
# (pinned host key, the trust key). Every INTERVAL seconds:
#   - each peer that isn't one of hc's machines yet: 'hc machine add P --name P' (a peer
#     that's down fails at once and is tried again next time);
#   - each machine this script added before that is no longer a peer: 'hc machine rm'.
# Machines the user added are never touched: only names recorded in STATE are removed.
# Without /etc/ssh/trust (not in a trust group): one pass to remove what it added, then
# it stops.
#
#   khaos-hc-peers [--once]
set -u
PEERS=/etc/ssh/trust/peers
STATE=${XDG_STATE_HOME:-$HOME/.local/state}/khaos/hc-peers
INTERVAL=${KHAOS_HC_PEERS_INTERVAL:-15}
NAME_RE='^[a-z0-9][a-z0-9-]*\.h[0-9][0-9]*$'

machines() {   # hc's machine names, one per line (no jq in the image); fails if hc does
  out=$(hc machine ls --json 2>/dev/null) || return 1
  printf '%s\n' "$out" | grep -o '"name":"[^"]*"' | cut -d'"' -f4
}
listed() { printf '%s\n' "$2" | grep -qxF "$1"; }   # listed NAME LIST

pass() {
  want=""
  if [ -r "$PEERS" ]; then want=$(grep -E "$NAME_RE" "$PEERS" || true); fi
  have=$(machines) || return 0
  for p in $want; do
    listed "$p" "$have" || hc machine add "$p" --name "$p" >/dev/null 2>&1 || true
  done
  if [ -r "$STATE" ]; then
    while IFS= read -r p; do
      [ -n "$p" ] || continue
      if ! listed "$p" "$want" && listed "$p" "$have"; then
        hc machine rm "$p" >/dev/null 2>&1 || true
      fi
    done <"$STATE"
  fi
  # what it added and is still there: the peers that are machines now, and former peers
  # whose removal failed (tried again next time)
  old=""; [ ! -r "$STATE" ] || old=$(cat "$STATE")
  have=$(machines) || return 0
  kept=""
  for p in $want $old; do
    if listed "$p" "$have" && ! listed "$p" "$kept"; then kept="$kept$p
"; fi
  done
  mkdir -p "${STATE%/*}" && printf '%s' "$kept" >"$STATE.new" && mv -f "$STATE.new" "$STATE"
}

umask 077
pass
[ "${1:-}" != --once ] || exit 0
while [ -d /etc/ssh/trust ]; do
  sleep "$INTERVAL"
  pass
done
