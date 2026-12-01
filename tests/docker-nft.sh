#!/usr/bin/env bash
# tests/docker-nft.sh — .devcontainer/docker-nft.sh picks iptables-nft and (re)starts
# Docker. Runs in 'make lint': every command it uses is a stub, so it needs neither
# Docker nor root and changes nothing.
# shellcheck disable=SC2016   # the stubs are single-quoted on purpose
set -euo pipefail
cd "$(dirname "$0")/.."
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
mkdir "$T/bin"

# stubs: the state is files in $T (nft, up); commands that change something are logged
stub() { { echo '#!/usr/bin/env bash'; cat; } >"$T/bin/$1"; chmod +x "$T/bin/$1"; }
export T
stub sudo <<<'exec "$@"'
stub sleep <<<':'
# a Docker that's down comes up after $T/retries polls, if that file is there
stub docker <<'E2'
[[ -e $T/up ]] && exit 0
[[ -e $T/retries ]] || exit 1
n=$(<"$T/retries"); (( n > 0 )) || { touch "$T/up"; exit 0; }
echo $((n - 1)) >"$T/retries"; exit 1
E2
stub iptables <<<'[[ -e $T/nft ]] && echo "iptables v1.8.11 (nf_tables)" || echo "iptables v1.8.11 (legacy)"'
stub update-alternatives <<<'echo "alt $*" >>"$T/log"; touch "$T/nft"'
stub pkill <<<'echo "pkill $*" >>"$T/log"; rm -f "$T/up"'
stub iptables-legacy <<<'echo "legacy $*" >>"$T/log"'
stub ip6tables-legacy <<<'echo "legacy6 $*" >>"$T/log"'
stub init <<<'echo "init nft=$([[ -e $T/nft ]] && echo 1)" >>"$T/log"; [[ -e $T/broken ]] || touch "$T/up"'

# run STATE... — docker-nft.sh from a state with these files; sets out, rc, log
run() {
  rm -f "$T"/{nft,up,broken,retries,log}; touch "$T/log"
  local s; for s in "$@"; do touch "$T/$s"; done
  [[ -e $T/retries ]] && echo 3 >"$T/retries"
  rc=0; out=$(PATH="$T/bin:$PATH" DOCKER_INIT=init DOCKER_WAIT=5 .devcontainer/docker-nft.sh 2>&1) || rc=$?
  log=$(<"$T/log")
}
fail() { echo "FAIL: $*"; printf 'rc=%s\n%s\n%s\n' "$rc" "$out" "$log"; exit 1; }
alts='alt --set iptables /usr/sbin/iptables-nft
alt --set ip6tables /usr/sbin/ip6tables-nft'

run
[[ $rc == 0 && $log == "$alts"$'\ninit nft=1' ]] || fail "legacy, Docker down: switch, then start Docker"
run retries
[[ $rc == 0 && $log == "$alts" ]] || fail "legacy, Docker being retried: switch, leave the start to the retry"
run up
[[ $rc == 0 && $log == "$alts"$'\npkill -x dockerd\nlegacy -t raw -F'* ]] || fail "legacy, Docker up: switch, stop it"
for l in 'legacy -t nat -F' 'legacy -t filter -X' 'legacy -P FORWARD ACCEPT' 'legacy6 -t filter -F'; do
  grep -qxF -- "$l" <<<"$log" || fail "legacy, Docker up: old rules not cleared ($l)"
done
[[ $log == *$'\ninit nft=1' && $(grep -c '^init' <<<"$log") == 1 ]] || fail "legacy, Docker up: start it once, last"
run nft up
[[ $rc == 0 && -z $log && -z $out ]] || fail "nft, Docker up: nothing to do"
run nft
[[ $rc == 0 && $log == 'init nft=1' ]] || fail "nft, Docker down: only start it"
run broken
[[ $rc == 1 && $out == *"warning: Docker didn't start"* ]] || fail "Docker never starts: warn and fail"
echo "docker-nft: ok"
