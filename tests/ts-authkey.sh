#!/usr/bin/env bash
# tests/ts-authkey.sh — a Tailscale auth key is never on a command line: not on
# khaos-nodes.sh's in the node manager (its gate moves --ts-authkey into
# KHAOS_TS_AUTHKEY), not on 'tailscale up''s in the controller image (file:PATH).
#
# For the dev container's sandbox only (run by 'make demo' and 'make suite'): starts the
# node manager and the controller (CONF: the dev conf, CONTROLLER_TAILSCALE=0); needs KEY.
# Starts and removes the container khaos-tstest.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${CONF:?CONF must point at the dev conf}" "${KEY:?KEY must be an SSH private key}"
STATE=$(bash -c '. "$1" && echo "$STATE_DIR"' _ "$CONF")
# shellcheck source=tests/lib.sh
. tests/lib.sh
TSKEY=tskey-auth-k$(head -c 18 /dev/urandom | base64 | tr -dc A-Za-z0-9)
KEYFILE=$STATE/nodes/ctl/ts-authkey
host_gate() {   # host_gate ARGS... — straight to the gate, as the host's khaos-nodes.sh calls it
  printf '%s\0' "$@" | docker exec -i -e KHAOS_CALLER=host:test nodemgr /usr/local/bin/khaos gate
}
cleanup() { docker rm -f khaos-tstest >/dev/null 2>&1 || true; sudo rm -f "$KEYFILE"; }
trap cleanup EXIT
cleanup

step "set-up: the node manager and the controller"
manager_and_ctl

step "1. controller start --ts-authkey-file: stored root-only, redacted in the audit log"
log0=$(log_lines)   # the audit log before this step: older lines can't pass it
f=$(mktemp); printf '%s\n' "$TSKEY" >"$f"
kn controller start --ts-authkey-file "$f" >/dev/null
rm -f "$f"
eq "$(sudo stat -c '%a %U' "$KEYFILE")" "600 root" "key file"
eq "$(sudo cat "$KEYFILE")" "$TSKEY" "key file content"
kn manager logs 99999 | tail -n +$((log0 + 1)) | matches -F -- '--ts-authkey <redacted>' \
  || fail "audit log: not redacted"
kn manager logs 99999 | matches -F "$TSKEY" && fail "the key is in the audit log"
docker inspect ctl nodemgr | matches -F "$TSKEY" && fail "the key is in docker inspect"

step "2. the gate takes it off the arguments; khaos-nodes.sh refuses it there"
refused "controller: --ts-authkey more than once" host_gate controller start --ts-authkey a --ts-authkey b
refused "controller: --ts-authkey needs a value" host_gate controller start --ts-authkey
refused "--ts-authkey is read by the node manager's gate" mgr_fn 'cmd_controller start --ts-authkey x'
out=$(kn controller start --ts-authkey "$TSKEY" 2>&1)
grep -q -- "--ts-authkey on the command line ends up in your shell history" <<<"$out" || { echo "$out"; fail "no warning"; }

step "3. the controller image: 'tailscale up' gets file:PATH, not the key; sshd's env has no TS_AUTHKEY"
docker run -d --name khaos-tstest --network none -e TS_MODE=remote -e TS_USERSPACE=1 \
  -e "TS_AUTHKEY=$TSKEY" khaos-controller >/dev/null
for _ in $(seq 1 40); do
  docker exec khaos-tstest pgrep -f 'tailscale .* up ' >/dev/null 2>&1 && break; sleep 0.5
done
args=$(docker exec khaos-tstest ps -eo args)
grep -q -- '--auth-key=file:/run/khaos-ts-authkey' <<<"$args" || { echo "$args"; fail "tailscale up: no file:"; }
grep -qF "$TSKEY" <<<"$args" && { echo "$args"; fail "the key is on a command line"; }
eq "$(docker exec khaos-tstest stat -c '%a %U' /run/khaos-ts-authkey)" "600 root" "the key's file"
docker exec khaos-tstest sh -c 'for p in $(pgrep sshd); do ! grep -qa TS_AUTHKEY /proc/$p/environ || exit 1; done' \
  || fail "TS_AUTHKEY in sshd's environment"

step "clean-up"
cleanup; trap - EXIT
echo "ts-authkey: all checks passed"
