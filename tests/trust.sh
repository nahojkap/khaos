#!/usr/bin/env bash
# tests/trust.sh — trust groups and the hc details they rely on.
#
# For the dev container's sandbox only (run by 'make demo' and 'make suite'): it
# restarts the node manager, applies the controller, adds and removes the nodes ua, ub,
# ul, un and ux, builds two throwaway images, deletes $STATE_DIR/creds and
# $STATE_DIR/trust, and briefly adds a key to $STATE_DIR/sync. Needs CONF (the dev conf)
# and KEY (a private SSH key with KEY.pub next to it). Every check fails loudly.
# Not tested here (one host): linking real hosts — import's checks are, driven directly.
# shellcheck disable=SC2016  # '...' code runs in an inner shell: its $1 and ${...} expand there
set -euo pipefail
cd "$(dirname "$0")/.."
: "${CONF:?CONF must point at the dev conf}" "${KEY:?KEY must be an SSH private key}"
STATE=$(bash -c '. "$1" && echo "$STATE_DIR"' _ "$CONF")
NODES=(ua ub ul un ux)
IMG_OLD=khaos-test-trust-old IMG_NOHC=khaos-test-trust-nohc
CLAUDE=sk-ant-oat01-$(head -c 24 /dev/urandom | base64 | tr -dc A-Za-z0-9)
COPILOT=github_pat_$(head -c 24 /dev/urandom | base64 | tr -dc A-Za-z0-9)

# shellcheck source=tests/lib.sh
. tests/lib.sh
sync_saved=""   # 'none' (there was no file) or a copy of $STATE/sync/authorized_keys
peers_saved=""  # the same for $STATE/peers
sync_restore() {
  case $sync_saved in
    "")   ;;
    none) sudo rm -f "$STATE/sync/authorized_keys" ;;
    *)    sudo install -m 644 "$sync_saved" "$STATE/sync/authorized_keys"; rm -f "$sync_saved" ;;
  esac
  sync_saved=""
}
peers_restore() {
  case $peers_saved in
    "")   ;;
    none) sudo rm -f "$STATE/peers" ;;
    *)    sudo install -m 644 "$peers_saved" "$STATE/peers"; rm -f "$peers_saved" ;;
  esac
  peers_saved=""
}
cleanup() {
  local n
  for n in "${NODES[@]}"; do kn node remove "$n" --purge >/dev/null 2>&1 || true; done
  sudo rm -rf "$STATE/creds" "$STATE/trust"
  docker image rm -f "$IMG_OLD" "$IMG_NOHC" >/dev/null 2>&1 || true
  sync_restore
  peers_restore
}
trap cleanup EXIT
kset() { local v=$1; shift; printf '%s\n' "$v" | kn cred set "$@" --value-file -; }   # kset VALUE PROVIDER [opts]
tfile() { sudo cat "$STATE/nodes/$1/trust/$2"; }                     # tfile NODE FILE
body()  { tfile "$@" | grep -v '^#' || true; }                        # ...without its header
machines() { run "$1" 'hc machine ls --json' | grep -o '"name":"[^"]*"' | cut -d'"' -f4 | sort | tr '\n' ' '; }
# wait_machines NODE "a.h1 b.h1 " — khaos-hc-peers makes them hc's machines (every 15s)
wait_machines() {
  for _ in $(seq 1 30); do [[ $(machines "$1") == "$2" ]] && return 0; sleep 2; done
  fail "$1: hc machines '$(machines "$1")', expected '$2'"
}
fp() { sudo ssh-keygen -lf "$STATE/nodes/$1/trust-key.pub" | awk '{print $2}'; }
store() { sudo sh -c "cd '$STATE/creds' && cat claude* copilot* 2>/dev/null; true" | sha256sum; }

step "set-up: a clean slate, the node manager and the controller"
cleanup
kn manager start --key-file "$KEY.pub" >/dev/null
kn controller start --key-file "$KEY.pub" >/dev/null
ctl_key
for _ in $(seq 1 20); do ckn node list >/dev/null 2>&1 && break; sleep 1; done

# --------------------------------------------------------------- the image --
step "1. the image: khaos-node's sshd reads /etc/ssh/trust/%u, its ssh includes the Host entries; not ctl's"
docker run --rm --entrypoint /bin/sh khaos-node -c 'k=$(mktemp -u); ssh-keygen -q -t ed25519 -N "" -f $k; /usr/sbin/sshd -T -h $k 2>/dev/null' \
  | matches -ix 'authorizedkeysfile /etc/ssh/authorized_keys/%u /etc/ssh/trust/%u .ssh/authorized_keys' || fail "khaos-node: sshd"
docker run --rm --entrypoint cat khaos-node /etc/ssh/ssh_config.d/khaos-trust.conf | matches -x 'Include /etc/ssh/trust/ssh_config' \
  || fail "khaos-node: ssh_config.d"
docker exec ctl sh -c 'k=$(mktemp -u); ssh-keygen -q -t ed25519 -N "" -f $k; /usr/sbin/sshd -T -h $k 2>/dev/null' \
  | matches -ix 'authorizedkeysfile /etc/ssh/authorized_keys/%u .ssh/authorized_keys' || fail "ctl reads trust keys"
docker exec ctl sh -c '! test -e /etc/ssh/ssh_config.d/khaos-trust.conf && ! test -e /usr/local/bin/khaos-hc-peers' \
  || fail "ctl has the trust files"

# ------------------------------------------------------------------- joining --
step "2. bad --trust-group options are refused before anything changes"
add un
for g in Dev -a a- 'a b' a_b "$(printf 'a%.0s' {1..33})" 'dev:boss' 'dev:' ':lead'; do
  unchanged un "trust group" kn node add un --replace --trust-group "$g"
done
unchanged un "--trust-group given twice" kn node add un --replace --trust-group a --trust-group b
unchanged un "can't be used together" kn node add un --replace --trust-group a --no-trust-group
unchanged un "can't be used together" kn node add un --replace --no-trust-group --trust-group a
refused "--no-trust-group only with --replace" kn node add uz --key-file "$KEY.pub" --no-trust-group
gone uz

step "3. images that can't be members: refused (old sshd_config); without hc: a warning"
printf 'FROM khaos-node\nRUN sed -i "s|^AuthorizedKeysFile .*|AuthorizedKeysFile /etc/ssh/authorized_keys/%%u .ssh/authorized_keys|" /etc/ssh/sshd_config\n' \
  | docker build -q -t "$IMG_OLD" - >/dev/null
printf 'FROM khaos-node\nRUN rm /usr/local/bin/hc /usr/local/bin/herdr-core\n' | docker build -q -t "$IMG_NOHC" - >/dev/null
unchanged un "can't be in a trust group" kn node add un --replace --image "$IMG_OLD" --trust-group dev
out=$(kn node add ux --key-file "$KEY.pub" --image "$IMG_NOHC" --trust-group dev 2>&1) || { echo "$out"; fail "no hc: refused"; }
grep -qF "has no hc" <<<"$out" || { echo "$out"; fail "no hc: no warning"; }
kn node remove ux --purge >/dev/null

step "4. join: the label, the mount, a key made in the node (only its public half outside)"
add ua --trust-group dev
add ub --trust-group dev
add ul --trust-group dev:lead
eq "$(lbl ua khaos.trust-group)" dev "ua's label"
eq "$(lbl ul khaos.trust-group)" dev:lead "ul's label"
eq "$(lbl un khaos.trust-group)" "" "un: not in a group"
docker inspect -f '{{range .Mounts}}{{.Destination}} {{.RW}}{{println}}{{end}}' ua | matches -x '/etc/ssh/trust false' || fail "ua: no read-only trust mount"
! docker inspect -f '{{range .Mounts}}{{println .Destination}}{{end}}' un | matches -x /etc/ssh/trust || fail "un has a trust mount"
for n in ua ub ul; do
  eq "$(sudo cat "$STATE/nodes/$n/trust-key.pub")" "$(run "$n" 'cut -d" " -f1,2 ~/.ssh/khaos_trust_ed25519.pub')" "$n: its record is its key"
  eq "$(run "$n" 'stat -c "%a %U" ~/.ssh ~/.ssh/khaos_trust_ed25519' | tr '\n' ' ')" "700 admin 600 admin " "$n: key modes"
  eq "$(sudo stat -c '%a %U' "$STATE/nodes/$n/trust" "$STATE/nodes/$n/trust/admin" "$STATE/nodes/$n/trust/peers" | tr '\n' ' ')" \
    "755 root 644 root 644 root " "$n: file modes"
  # (its home is kept on the host, in data/: the private key is there, and nowhere else)
  ! sudo find "$STATE/nodes/$n" -path "$STATE/nodes/$n/data" -prune -o -name 'khaos_trust_ed25519*' -print | matches . \
    || fail "$n: its trust key outside the node's own home"
done
kn node info ua | matches -x 'trust:     dev, as a member — with ub.h1, ul.h1 (lead)  ('"'"'trust-group list'"'"')' \
  || { kn node info ua; fail "node info ua"; }
kn node info ul --machine | matches -x 'trust_group=dev:lead' || fail "node info --machine ul"
kn node info un --machine | matches -x 'trust_group=' || fail "node info --machine un"

step "5. the files: members accept members and the lead (from the host's khaos /24, hc only); a lead accepts nobody"
for n in ua ub; do
  o=ua; [[ $n == ua ]] && o=ub
  eq "$(body "$n" admin | sed 's/ ssh-ed25519 [^ ]* / KEY /')" \
    "$(printf 'from="10.20.1.0/24",restrict,command="herdr-core connect" KEY khaos-trust:%s.h1\nfrom="10.20.1.0/24",restrict,command="herdr-core connect" KEY khaos-trust:ul.h1' "$o")" "$n accepts"
  eq "$(body "$n" peers)" "$o.h1" "$n's peers"
  eq "$(body "$n" known_hosts)" "$o.h1.khaos.internal $(sudo cut -d' ' -f1,2 "$STATE/nodes/$o/hostkeys/ssh_host_ed25519_key.pub")" "$n's known_hosts"
done
eq "$(body ul admin)" "" "the lead accepts nobody"
eq "$(body ul peers | tr '\n' ' ')" "ua.h1 ub.h1 " "the lead's peers"
body ua ssh_config | matches -x '  StrictHostKeyChecking yes' || fail "ssh_config: strict"
body ua ssh_config | matches -x '  UserKnownHostsFile /dev/null' || fail "ssh_config: no user known_hosts"
grep -qF "$(sudo cat "$STATE/nodes/ua/trust-key.pub")" <(body ub admin) || fail "ub doesn't accept ua's key"

step "6. hc: the members' machines appear by themselves (both ways; the lead to both; nobody to the lead)"
wait_machines ua "ub.h1 "
wait_machines ub "ua.h1 "
wait_machines ul "ua.h1 ub.h1 "
eq "$(run ua 'hc exec --on ub.h1 hostname')" ub "hc exec from ua on ub"
eq "$(run ul 'hc exec --on ua.h1 hostname')" ua "hc exec from the lead on ua"
run ua 'hc run --on ub.h1 --bg --name from-ua >/dev/null'
run ub 'hc ls' | matches '"name":"from-ua"' || fail "ub doesn't list ua's terminal"
run ub 'hc kill from-ua >/dev/null; hc rm from-ua >/dev/null' || true
eq "$(machines un)" "" "un (not a member) has no machines"

step "7. what the trust key can't do: a shell, forwarding, sftp, the lead, a non-member, from ctl"
ssh_t() { run "$1" "timeout 10 ssh $2 ${*:3} </dev/null 2>&1" || true; }   # ssh_t NODE TARGET [COMMAND...]
ssh_o() { run "$1" "timeout 10 ssh ${*:3} $2 </dev/null 2>&1" || true; }   # ssh_o NODE TARGET [OPTION...]
out=$(ssh_t ua ub.h1 id)
! grep -q 'uid=' <<<"$out" || fail "the trust key ran a command: $out"
! grep -qi 'denied\|verification' <<<"$out" || fail "the trust key didn't log in: $out"
ssh_o ua ub.h1 -W 127.0.0.1:22 | matches 'administratively prohibited' || fail "forwarding (-W, -J) allowed"
ssh_o ua ub.h1 -tt | matches 'PTY allocation request failed' || fail "a pty allowed"
# sftp gets hc's protocol instead of its subsystem: no listing, it fails (or times out)
out=$(run ua 'echo ls | timeout 10 sftp -b - ub.h1 2>&1') && fail "sftp worked: $out"
! grep -q '^sftp>' <<<"$out" || fail "sftp got a session: $out"
for t in ul.h1.khaos.internal un.h1.khaos.internal; do
  ! run ua "timeout 10 ssh -i ~/.ssh/khaos_trust_ed25519 -o IdentitiesOnly=yes -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null $t true" >/dev/null 2>&1 \
    || fail "ua's trust key logs in to $t"
done
! run un 'timeout 10 ssh -o BatchMode=yes ua.h1 true' >/dev/null 2>&1 || fail "un logs in to ua"
docker exec -i ctl sh -c 'cat >/tmp/tk && chmod 600 /tmp/tk && chown admin /tmp/tk' < <(docker exec ua cat /home/admin/.ssh/khaos_trust_ed25519)
! docker exec -u admin ctl timeout 10 ssh -i /tmp/tk -o IdentitiesOnly=yes -o BatchMode=yes -o StrictHostKeyChecking=no ub.h1 true >/dev/null 2>&1 \
  || fail "ua's trust key works from ctl (from=)"
docker exec ctl rm -f /tmp/tk

step "8. host keys are pinned: a changed one fails, it never prompts"
pub=$STATE/nodes/ub/hostkeys/ssh_host_ed25519_key.pub
saved=$(sudo cat "$pub")
sudo sh -c "printf '%s\n' 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHuSxV8AcTMrMOV/nrHf2E3AN8c1+0ePRQqnS7l0mfwB other' >'$pub'"
kn trust-group apply dev >/dev/null
ssh_t ua ub.h1 true | matches 'Host key verification failed' || fail "a changed host key didn't fail"
sudo sh -c "printf '%s\n' '$saved' >'$pub'"
kn trust-group apply dev >/dev/null
eq "$(run ua 'hc exec --on ub.h1 hostname')" ub "back with the right host key"

step "9. apply: idempotent; a hand-edited file is 'stale' and restored"
sums() { sudo sh -c "cat $STATE/nodes/u[abl]/trust/*" | sha256sum; }
before=$(sums); kn trust-group apply >/dev/null; eq "$(sums)" "$before" "apply twice"
kn trust-group list dev | matches -E '^  ua +1 +member +admin +SHA256:[^ ]+ +ok$' || { kn trust-group list dev; fail "list: ua ok"; }
sudo sh -c "echo 'ssh-ed25519 AAAA planted' >>$STATE/nodes/ua/trust/admin; touch $STATE/nodes/ua/trust/extra"
kn trust-group list dev | matches -E '^  ua +1 +member .* stale$' || { kn trust-group list dev; fail "list: stale"; }
kn trust-group apply dev >/dev/null
eq "$(sums)" "$before" "apply restores"
sudo test ! -e "$STATE/nodes/ua/trust/extra" || fail "apply left a stray file"
kn trust-group list | matches -x 'trust group dev: 3 member(s); credentials: ok' || { kn trust-group list; fail "list: header"; }

step "10. --replace keeps the group and the key; the others' files don't change"
f=$(fp ub); before=$(sums)
kn node add ub --replace >/dev/null
eq "$(lbl ub khaos.trust-group)" dev "kept on --replace"
eq "$(fp ub)" "$f" "same key"
eq "$(sums)" "$before" "files unchanged"

step "11. rekey: a new key in the node, the others accept it, not the old one"
old=$(sudo cat "$STATE/nodes/ub/trust-key.pub")
kn trust-group rekey ub >/dev/null
[[ $(fp ub) != "$f" ]] || fail "rekey: same key"
! body ua admin | matches -F "$old" || fail "ua still accepts ub's old key"
body ua admin | matches -F "$(sudo cat "$STATE/nodes/ub/trust-key.pub")" || fail "ua doesn't accept ub's new key"
eq "$(run ub 'hc exec --on ua.h1 hostname')" ua "ub with its new key"
refused "isn't in a trust group" kn trust-group rekey un

step "12. leave and come back: live for the others, hc too; the leaver forgets"
kn node add ub --replace --no-trust-group >/dev/null
eq "$(lbl ub khaos.trust-group)" "" "ub left"
sudo test ! -e "$STATE/nodes/ub/trust" -a ! -e "$STATE/nodes/ub/trust-key.pub" || fail "ub's trust records stayed"
! body ua admin | matches 'khaos-trust:ub.h1' || fail "ua still accepts ub"
eq "$(body ua peers)" "" "ua's peers without ub"
wait_machines ua ""
wait_machines ul "ua.h1 "
wait_machines ub ""
kn node add ub --replace --trust-group dev >/dev/null
wait_machines ua "ub.h1 "

step "13. two groups don't mix"
add ux --trust-group ops
eq "$(body ux peers)" "" "ux alone in ops"
! sudo grep -r 'ux.h1' "$STATE/nodes/ua/trust" "$STATE/nodes/ub/trust" "$STATE/nodes/ul/trust" >/dev/null || fail "dev knows ux"
! body ux admin | matches . || fail "ux accepts someone"

step "14. remove: dropped live; the name added again isn't a member; --purge deletes the key"
kn node remove ux >/dev/null
sudo test ! -e "$STATE/nodes/ux/trust-key.pub" || fail "ux's record stayed after remove"
add ux
eq "$(lbl ux khaos.trust-group)" "" "re-added without --trust-group"
sudo test -e "$STATE/nodes/ux/data/home/.ssh/khaos_trust_ed25519" || fail "the private key went without --purge"
kn node remove ux --purge >/dev/null
sudo test ! -e "$STATE/nodes/ux" || fail "--purge kept ux's data"

# --------------------------------------------------------- credentials --
step "15. credentials: members the same, a lead at least theirs — refused otherwise, nothing changed"
kset "$CLAUDE" claude >/dev/null
unchanged ub "can't be in trust group dev" kn node add ub --replace --creds none
unchanged ub "can't be in trust group dev" kn node add ub --replace --creds codex
s=$(store)
refused "copilot not stored" kset "$COPILOT" copilot --nodes ua
refused "reaches ua.h1, which gets credentials it does not: copilot" kset "$COPILOT" copilot --nodes ua
eq "$(store)" "$s" "the store after a refused 'cred set'"
kset "$COPILOT" copilot --nodes ul >/dev/null   # the lead only: fine
unchanged ul "ul.h1 (lead) reaches ua.h1, which gets credentials it does not: claude" kn node add ul --replace --creds copilot
kset "$COPILOT" copilot >/dev/null                    # everyone: fine
unchanged ua "can't be in trust group dev" kn node add ua --replace --tag x --creds claude
kn cred remove copilot >/dev/null
unchanged un "un can't be in trust group dev" kn node add un --replace --creds none --trust-group dev
kn trust-group list dev | matches -x 'trust group dev: 3 member(s); credentials: ok' || fail "list: credentials"

# ------------------------------------------------------------------- remote --
step "16. from ctl (-H): join, leave, list, rekey; never ctl or the node manager; link only on the client"
ckn node add uz --key-file /home/admin/.ssh/id_ed25519.pub --trust-group dev >/dev/null
eq "$(lbl uz khaos.trust-group)" dev "uz joined from ctl"
ckn trust-group list dev | matches -E '^  uz +1 +member' || fail "list from ctl"
ckn trust-group rekey uz >/dev/null
ckn node remove uz --purge >/dev/null
for n in ctl nodemgr; do refused "trust-group rekey: $n is not a khaos node" raw trust-group rekey "$n"; done
refused "link/unlink run on the client" raw trust-group link dev
refused "trust-group: list, apply, rekey, export or import" raw trust-group foo
refused "at least two hosts" ckn -H 1 trust-group link dev
refused "-H: host 1 twice" ckn -H 1,1 trust-group link dev

step "17. a sync key can't run trust-group commands"
if sudo test -f "$STATE/sync/authorized_keys"; then
  sync_saved=$(mktemp); sudo cat "$STATE/sync/authorized_keys" | tee "$sync_saved" >/dev/null
else
  sync_saved=none
fi
docker exec -u admin ctl sh -c 'rm -f /tmp/sk /tmp/sk.pub; ssh-keygen -q -t ed25519 -N "" -f /tmp/sk'
docker exec ctl cat /tmp/sk.pub | sed 's/^/restrict /' | sudo tee -a "$STATE/sync/authorized_keys" >/dev/null
sudo chmod 644 "$STATE/sync/authorized_keys"
out=$(docker exec -u admin ctl bash -c 'printf "%s\0" --khaos-version "$(khaos version | cut -d" " -f2)" trust-group list | ssh -T -i /tmp/sk -o IdentitiesOnly=yes -o BatchMode=yes nodemgr@nodemgr nodemgr' 2>&1) \
  && { echo "$out"; fail "a sync key ran trust-group list"; }
grep -qF "sync keys may only read the proxy domain list" <<<"$out" || { echo "$out"; fail "sync key: wrong refusal"; }
sync_restore
docker exec ctl rm -f /tmp/sk /tmp/sk.pub

# --------------------------------------------------------------- across hosts --
step "18. import (half of 'link'): checked in the manager; a snapshot renders host 2's members"
refused "is this host" kn trust-group import dev --host 1
refused "isn't a WireGuard peer" kn trust-group import dev --host 2
refused "isn't a WireGuard peer" raw trust-group import dev --host 2
refused "--host: invalid host id" kn trust-group import dev --host 0
refused "--host: the host whose members" kn trust-group import dev
refused "invalid trust group" kn trust-group import Dev --host 2
# the rest as if host 2 were a peer: a line in $STATE/peers ('peer add' keeps them there)
if sudo test -f "$STATE/peers"; then
  peers_saved=$(mktemp); sudo cat "$STATE/peers" | tee "$peers_saved" >/dev/null
else
  peers_saved=none
fi
printf '# managed by: khaos-setup.sh peer add/remove   (id|pubkey|endpoint|synckey)\n2|x|y|\n' | sudo tee -a "$STATE/peers" >/dev/null
k2=$(docker exec ctl sh -c 'rm -f /tmp/k2*; ssh-keygen -q -t ed25519 -N "" -f /tmp/k2 && cut -d" " -f1,2 /tmp/k2.pub')
h2=$(docker exec ctl sh -c 'ssh-keygen -q -t ed25519 -N "" -f /tmp/k2h && cut -d" " -f1,2 /tmp/k2h.pub')
cl=$(sudo sh -c "cut -d= -f2- '$STATE/creds/claude'" | tr -d '\n' | sha256sum | cut -c1-12)
imp() { kn trust-group import dev --host 2 "$@"; }
for bad in "ctl member admin $k2 $h2 -" "c2 boss admin $k2 $h2 -" "c2 member Admin $k2 $h2 -" \
           "c2 member admin ssh-rsa AAAA $h2 -" "c2 member admin $k2 $h2 claude:xyz" "c2 member admin $k2 $h2" \
           "c2 member admin $k2 $h2 - extra" "c2 member admin $k2 $h2 openai:0123456789ab" \
           "c2 member admin $k2 $h2 -"$'\n'"c3 member admin $k2 $h2 -"; do
  refused "member" imp --member "$bad"
done
refused "twice" imp --member "c2 member admin $k2 $h2 claude:$cl" --member "c2 member admin $k2 $h2 claude:$cl"
many=(); for i in $(seq 1 65); do many+=(--member "c$i member admin $k2 $h2 claude:$cl"); done
refused "at most 64" imp "${many[@]}"
refused "get other credentials" imp --member "c2 member admin $k2 $h2 -"
sudo test ! -e "$STATE/trust/dev/h2" || fail "a refused import wrote a snapshot"
eq "$(imp --member "c2 member admin $k2 $h2 claude:$cl" --dry-run)" "host 1: ok" "--dry-run"
eq "$(raw trust-group import dev --host 2 --member "c2 member admin $k2 $h2 claude:$cl" --dry-run)" "host 1: ok" "--dry-run, remote"
sudo test ! -e "$STATE/trust/dev/h2" || fail "--dry-run wrote a snapshot"
imp --member "c2 member admin $k2 $h2 claude:$cl" >/dev/null 2>&1
eq "$(sudo stat -c '%a %U' "$STATE/trust/dev" "$STATE/trust/dev/h2" | tr '\n' ' ')" "700 root 600 root " "the snapshot's modes"
body ua admin | matches -x "from=\"10.20.2.0/24\",restrict,command=\"herdr-core connect\" $k2 khaos-trust:c2.h2" || fail "ua doesn't accept c2.h2"
body ua known_hosts | matches -x "c2.h2.khaos.internal $h2" || fail "ua's known_hosts: c2.h2"
body ul peers | matches -x c2.h2 || fail "the lead's peers: c2.h2"
kn trust-group list dev | matches -E '^  c2 +2 +member +admin +SHA256:[^ ]+ +linked ' || { kn trust-group list dev; fail "list: linked"; }
kn trust-group list dev | matches -x 'trust group dev: 4 member(s); credentials: ok' || { kn trust-group list dev; fail "list: 4 members"; }
kn trust-group export dev | grep -F "member ua member admin $(sudo cat "$STATE/nodes/ua/trust-key.pub") ssh-ed25519 " \
  | matches -E " claude:$cl$" || { kn trust-group export dev; fail "export"; }
kn trust-group export dev | sed -n 1p | matches -x 'host 1' || fail "export: host line"
kn trust-group export dev 2>/dev/null | grep -c '^member ' | matches -x 3 || fail "export: not 3 members (c2 is host 2's)"
# a snapshot's line that doesn't read is left out, with a warning; the others stay
sudo sh -c "printf '%s\n' 'c3 member admin ssh-rsa AAAA $h2 -' >>'$STATE/trust/dev/h2'"
out=$(kn trust-group apply dev 2>&1) || { echo "$out"; fail "apply with a bad snapshot line"; }
grep -qF "$STATE/trust/dev/h2, line 2: c3: the trust key must be one ssh-ed25519 key — left out" <<<"$out" || { echo "$out"; fail "no warning for the bad line"; }
! body ua admin | matches c3.h2 || fail "ua accepts c3.h2"
body ua admin | matches c2.h2 || fail "ua no longer accepts c2.h2"
imp >/dev/null 2>&1   # no members: unlink
sudo test ! -e "$STATE/trust/dev" || fail "unlink kept the snapshot"
! body ua admin | matches c2.h2 || fail "ua still accepts c2.h2"
peers_restore
docker exec ctl rm -f /tmp/k2 /tmp/k2.pub /tmp/k2h /tmp/k2h.pub

# ----------------------------------------------------------------------- hc --
step "19. hc through the forced command: the line hc sends; 'hc machine update' can't put another hc there"
docker exec ua ps -eo args | matches -F "exec \"\$p\" connect" || fail "hc's remote line changed"
out=$(run ua 'timeout 60 hc machine update ub.h1' 2>&1) && fail "hc machine update went through: $out"
grep -qF '"kind":"install_failed"' <<<"$out" || fail "hc machine update: $out"
run ub 'test ! -e ~/.local/bin/herdr-core' || fail "an unpinned hc in ub's home"
eq "$(run ua 'hc exec --on ub.h1 hostname')" ub "still connected after the refused update"

step "20. leaving and removing everything: no trust files left, the group is gone"
for n in ua ub ul un; do kn node remove "$n" --purge >/dev/null; done
kn trust-group list | matches -x '(no trust groups on host 1)' || { kn trust-group list; fail "groups left"; }
echo "trust groups: all passed"
