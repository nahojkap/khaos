#!/usr/bin/env bash
# tests/volumes.sh — volumes, workspace volumes, tmpfs and host folders on khaos nodes:
# the tests of docs/specs/node-volumes.md §11 (numbered as there), plus a few more.
#
# For the dev container's sandbox only (run by 'make demo' and 'make demo-volumes'): it
# restarts the node manager, applies the controller, adds and removes the nodes va, vb,
# vc, vh, vi and vx, deletes $STATE_DIR/volumes and everything in /srv/khaos-test.
# Needs CONF (the dev conf, MOUNT_ROOTS=(/srv/khaos-test)) and KEY (a private SSH key
# with KEY.pub next to it). Every check fails loudly; "refused" means a non-zero exit
# with the expected message, and — where a node is named — that node unchanged.
# shellcheck disable=SC2016  # '...' code runs in an inner bash: its $1 and $@ expand there
set -euo pipefail
cd "$(dirname "$0")/.."
: "${CONF:?CONF must point at the dev conf}" "${KEY:?KEY must be an SSH private key}"
STATE=$(bash -c '. "$1" && echo "$STATE_DIR"' _ "$CONF")
VOLS=$STATE/volumes
ROOT=/srv/khaos-test
PUB=$(<"$KEY.pub")
NODES=(va vb vc vh vi vx)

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
cleanup() {
  local n
  for n in "${NODES[@]}"; do kn node remove "$n" --purge >/dev/null 2>&1 || true; done
  if mountpoint -q "$ROOT/ro/sub" 2>/dev/null; then sudo umount "$ROOT/ro/sub"; fi
  sudo rm -rf "$VOLS" "$STATE/nodes/guardtest"
  sudo find "$ROOT" -mindepth 1 -delete 2>/dev/null || true
}

step "set-up: a clean slate, the node manager (MOUNT_ROOTS=($ROOT)) and the controller"
sudo install -d -m 755 "$ROOT"
cleanup
kn manager start --key-file "$KEY.pub" >/dev/null
eq "$(lbl nodemgr khaos.mount-roots)" "$ROOT" "the manager's roots label"
docker inspect -f '{{range .Mounts}}{{.Source}}:{{.Destination}}:{{.RW}} {{end}}' nodemgr | matches "$ROOT:$ROOT:false" \
  || fail "the root isn't mounted read-only in the manager"
kn controller start --key-file "$KEY.pub" >/dev/null
docker exec -i ctl sh -c 'mkdir -p ~admin/.ssh && cat >~admin/.ssh/id_ed25519' <"$KEY"
docker exec -i ctl sh -c 'cat >~admin/.ssh/id_ed25519.pub' <"$KEY.pub"
docker exec ctl sh -c 'chown -R admin: ~admin/.ssh && chmod 700 ~admin/.ssh && chmod 600 ~admin/.ssh/id_ed25519'
for _ in $(seq 1 20); do ckn volume list >/dev/null 2>&1 && break; sleep 1; done

# ------------------------------------------------------------------ volumes --
step "1. volume create; list shows 1000:1000 2770; a second create is refused"
eq "$(kn volume list)" "$(printf '%-24s %-12s %-5s %-7s %s' NAME OWNER MODE SIZE USED-BY)" "empty list: just the header"
kn volume create shared >/dev/null
kn volume list | matches -E '^shared +1000:1000 +2770 +[0-9.]+[KMG]? +-$' || { kn volume list; fail "volume list"; }
eq "$(sudo stat -c '%a %u' "$VOLS" "$VOLS/shared" "$VOLS/shared/data" | tr '\n' ' ')" "700 0 700 0 2770 1000 " "layout"
refused "volume 'shared' exists" kn volume create shared

step "2. volume create: bad names, owner or mode are refused (and a failed create leaves nothing)"
refused "invalid volume name 'Bad'" kn volume create Bad
refused "invalid volume name 'a_b'" kn volume create a_b
refused "--owner: numeric UID:GID" kn volume create x --owner admin
refused "--mode: 3 or 4 octal digits" kn volume create x --mode 9777
refused "unknown option '--size'" kn volume create x --size 1g
refused "couldn't create volume 'big'" kn volume create big --owner 9999999999:0
sudo test ! -e "$VOLS/x" && sudo test ! -e "$VOLS/big" || fail "a refused create left a folder"

step "3. va and vb with --volume shared:/mounts/s: a file from va is in vb, owned by the login user"
add va --volume shared:/mounts/s
add vb --volume shared:/mounts/s
run va 'echo hi >/mounts/s/from-a'
eq "$(run vb 'stat -c %U /mounts/s/from-a; cat /mounts/s/from-a' | tr '\n' ' ')" "admin hi "
eq "$(lbl va khaos.volumes)" "shared:/mounts/s:rw" "label, mode written out"
docker inspect -f '{{json .HostConfig.Mounts}}' va | matches '"Source":"'"$VOLS"'/shared/data","Target":"/mounts/s","BindOptions":{"Propagation":"rprivate"}' \
  || fail "volume mount options"

step "4. --volume shared:/mounts/s:ro: a write fails"
add vb --replace --volume shared:/mounts/s:ro
run vb 'cat /mounts/s/from-a >/dev/null && ! touch /mounts/s/x 2>/dev/null' || fail "ro volume writable"

step "5. --volume nope:/mounts/x is refused (new node, and --replace)"
refused "no volume 'nope'" kn node add vc --key-file "$KEY.pub" --volume nope:/mounts/x
gone vc
unchanged va "no volume 'nope'" kn node add va --replace --volume nope:/mounts/x
refused "invalid volume name 'Nope'" kn node add vc --key-file "$KEY.pub" --volume Nope:/mounts/x

# ------------------------------------------------------------------ targets --
step "6. bad targets, modes and duplicates are refused before anything changes"
for t in /etc /home/admin /workspace /mounts /mounts/ /mounts/a/b /mounts/.. /mounts/. /mounts/x,y mounts/a \
         "/mounts/$(printf 'a%.0s' {1..65})" '/mounts/a b' ''; do
  unchanged va "bad target" kn node add va --replace --volume "shared:$t"
done
unchanged va "is the workspace volume's — use --workspace" kn node add va --replace --volume shared:/workspace/data
unchanged va "bad mode 'b'" kn node add va --replace --volume shared:/mounts/a:b
unchanged va "bad mode 'RO'" kn node add va --replace --volume shared:/mounts/a:RO
unchanged va "V:DST or V:DST:ro|rw" kn node add va --replace --volume shared
unchanged va "V:DST or V:DST:ro|rw" kn node add va --replace --volume shared:/mounts/a:ro:x
unchanged va "target /mounts/d is used twice" kn node add va --replace --volume shared:/mounts/d --volume shared:/mounts/d
unchanged va "target /mounts/d is used twice" kn node add va --replace --volume shared:/mounts/d --tmpfs /mounts/d
unchanged va "target /mounts/d is used twice" kn node add va --replace --tmpfs /mounts/d --mount "$ROOT:/mounts/d"
unchanged va "bad target" kn node add va --replace --tmpfs /etc
unchanged va "bad target" kn node add va --replace --mount "$ROOT:/home/admin"
many=(); for i in $(seq 1 17); do many+=(--tmpfs "/mounts/t$i:1m"); done
unchanged va "17 mounts — at most 16 per node" kn node add va --replace --no-volumes "${many[@]}"

# ---------------------------------------------------------------- workspace --
step "7. va and vb with --workspace shared: each other's files at /workspace/data; /workspace stays per node"
run va 'mkdir -p /workspace/data && echo own >/workspace/data/own && echo mine >/workspace/x'
add va --replace --workspace shared
add vb --replace --workspace shared
eq "$(lbl va khaos.workspace) $(lbl va khaos.volumes)" "shared shared:/mounts/s:rw" "va keeps its --volume"
run va 'echo a >/workspace/data/by-a'
run vb 'echo b >/workspace/data/by-b'
eq "$(run vb 'cat /workspace/data/by-a') $(run va 'cat /workspace/data/by-b')" "a b"
run vb '! test -e /workspace/x' || fail "va's own /workspace is visible in vb"
run va '! test -e /workspace/data/own' || fail "va's own /workspace/data isn't hidden by the volume"
eq "$(run va 'stat -c %U /workspace/data/by-a /workspace/data/by-b' | tr '\n' ' ')" "admin admin "
docker inspect -f '{{json .HostConfig.Mounts}}' va | matches '"Target":"/workspace/data","BindOptions":{"Propagation":"rprivate"}' \
  || fail "workspace mount options (rw, rprivate)"

step "8. own_tree doesn't re-own a volume: --owner 2000:2000 stays 2000:2000 on a fresh node"
kn volume create owned --owner 2000:2000 >/dev/null
add vc --workspace owned
eq "$(docker exec vc stat -c '%U %u:%g' /workspace /workspace/data | tr '\n' ' ')" "admin 1000:1000 UNKNOWN 2000:2000 " "own_tree ran on /workspace, not on the volume"
kn node remove vc --purge >/dev/null
kn volume remove owned >/dev/null

step "9. refused: --workspace twice, --workspace nope, with --no-workspace"
unchanged va "--workspace: at most once" kn node add va --replace --workspace shared --workspace shared
unchanged va "no volume 'nope'" kn node add va --replace --workspace nope
unchanged va "--workspace and --no-workspace can't be used together" kn node add va --replace --workspace shared --no-workspace
unchanged va "--workspace and --no-workspace can't be used together" kn node add va --replace --no-workspace --workspace shared

step "10. --replace --no-workspace unmounts it; the volume's data stays; va's own /workspace/data is back"
add va --replace --no-workspace
eq "$(lbl va khaos.workspace)|$(lbl va khaos.volumes)" "|shared:/mounts/s:rw" "only the workspace volume is gone"
eq "$(run va 'cat /workspace/data/own')" own
run va '! test -e /workspace/data/by-a' || fail "the volume is still at /workspace/data"
sudo test -f "$VOLS/shared/data/by-a" || fail "the volume's data is gone"

step "11. a symlink (or a file) at va's /workspace/data: --replace --workspace is refused, va keeps running"
run va 'rm -rf /workspace/data && ln -s /etc /workspace/data'
unchanged va "is a symlink or not a folder" kn node add va --replace --workspace shared
run va 'rm /workspace/data && touch /workspace/data'
unchanged va "is a symlink or not a folder" kn node add va --replace --workspace shared
run va 'rm /workspace/data'
eq "$(docker inspect -f '{{.State.Running}}' va)" true

step "12. the guard after the old node is gone: a symlink is moved aside with a warning, nothing deleted"
g=$STATE/nodes/guardtest/data
sudo mkdir -p "$g/workspace"
sudo ln -s /etc "$g/workspace/data"
out=$(mgr_fn 'ws_guard "$1" move' "$g" 2>&1) || fail "ws_guard move failed: $out"
grep -q "moved it to $g/workspace/data.moved-" <<<"$out" || fail "no warning: $out"
sudo test ! -e "$g/workspace/data" -a ! -L "$g/workspace/data" || fail "still there"
eq "$(sudo find "$g/workspace" -maxdepth 1 -name 'data.moved-*' -type l | wc -l)" 1 "moved aside, not deleted"
sudo ln -s /etc "$g/workspace/data"
refused "is a symlink or not a folder" mgr_fn 'ws_guard "$1" die' "$g"
sudo rm "$g/workspace/data"; sudo mkdir "$g/workspace/data"
mgr_fn 'ws_guard "$1" move && ws_guard "$1" die' "$g" || fail "a real folder isn't fine"
sudo test -d "$g/workspace/data" || fail "a real folder was moved"
sudo rm -rf "$STATE/nodes/guardtest"

# ----------------------------------------------------------------- --replace --
step "15. --replace keeps the mounts; new --volume replaces them; --no-volumes clears them"
before=$(lbl vb khaos.workspace)/$(lbl vb khaos.volumes)
add vb --replace
eq "$(lbl vb khaos.workspace)/$(lbl vb khaos.volumes)" "$before" "kept"
eq "$before" "shared/shared:/mounts/s:ro"
run vb 'test -e /workspace/data/by-a && ! touch /mounts/s/x 2>/dev/null' || fail "kept mounts don't work"
add va --replace --volume shared:/mounts/r:ro
eq "$(lbl va khaos.volumes)" "shared:/mounts/r:ro" "replaced"
run va '! test -e /mounts/s && test -e /mounts/r/from-a' || fail "replaced mounts"
add va --replace --no-volumes
eq "$(lbl va khaos.volumes)" "" "cleared"
run va '! test -e /mounts/r' || fail "cleared mount still there"
unchanged va "--volume and --no-volumes can't be used together" kn node add va --replace --no-volumes --volume shared:/mounts/s
unchanged va "--tmpfs and --no-tmpfs can't be used together" kn node add va --replace --tmpfs /mounts/t --no-tmpfs
unchanged va "--mount and --no-mounts can't be used together" kn node add va --replace --no-mounts --mount "$ROOT:/mounts/h"
for o in --no-volumes --no-workspace --no-tmpfs --no-mounts; do
  refused "$o only with --replace" kn node add vc --key-file "$KEY.pub" "$o"
done
gone vc
refused "container 'va' exists — use --replace" kn node add va --key-file "$KEY.pub" --no-volumes

step "16. --replace with a volume whose folder is gone fails; the old node keeps running"
kn volume create gone >/dev/null
add va --replace --volume gone:/mounts/g
sudo rm -rf "$VOLS/gone"
unchanged va "no volume 'gone'" kn node add va --replace
add va --replace --no-volumes

# -------------------------------------------------------------------- tmpfs --
step "17. --tmpfs /mounts/t:8m: 8M, writable by the login user; the default is 64m"
add va --replace --tmpfs /mounts/t:8m --tmpfs /mounts/u
eq "$(run va 'df -k --output=size /mounts/t /mounts/u | tail -n +2' | tr -d ' ' | tr '\n' ' ')" "8192 65536 " "tmpfs sizes"
run va 'touch /mounts/t/x && test -O /mounts/t/x' || fail "tmpfs not writable by the login user"
eq "$(lbl va khaos.tmpfs)" "/mounts/t:8m,/mounts/u:64m"

step "18. --tmpfs above TMPFS_MAX (1g) or a bad size is refused; tmpfs is kept on --replace"
unchanged va "--tmpfs: 2g is more than TMPFS_MAX (1g)" kn node add va --replace --tmpfs /mounts/t:2g
unchanged va "--tmpfs: bad size '8x'" kn node add va --replace --tmpfs /mounts/t:8x
unchanged va "--tmpfs: bad size '0m'" kn node add va --replace --tmpfs /mounts/t:0m
unchanged va "--tmpfs: bad size '1000000m'" kn node add va --replace --tmpfs /mounts/t:1000000m
unchanged va "DST or DST:SIZE" kn node add va --replace --tmpfs /mounts/t:8m:x
refused "TMPFS_MAX: bad size 'lots'" mgr_fn 'TMPFS_MAX=lots; M_TMPS=(/mounts/t); M_SET_TMPS=1; mount_plan va 0 0'
add va --replace
eq "$(lbl va khaos.tmpfs)" "/mounts/t:8m,/mounts/u:64m" "kept"
add va --replace --no-tmpfs
eq "$(lbl va khaos.tmpfs)" "" "cleared"

# ------------------------------------------------------------------- remote --
step "19. from ctl (remote): volume create, list, remove — in the manager's log"
n=$(log_lines)
ckn volume create rv >/dev/null
ckn volume list | matches '^rv ' || fail "remote volume list"
ckn volume remove rv >/dev/null
new=$(kn manager logs 99999 | tail -n +$((n + 1)))
for c in 'volume create rv' 'volume list' 'volume remove rv'; do grep -q "$c" <<<"$new" || fail "not logged: $c"; done
eq "$(ckn -H 1,1 volume list | grep -c '^### host 1')" 2 "volume list on several hosts"
refused "several hosts (-H 1,1) only for 'volume list'" ckn -H 1,1 volume create x
refused "volume: create, list or remove" raw volume rename a b
refused "volume list takes no arguments" raw volume list x
refused "volume create: missing volume name" raw volume create --owner 0:0

step "20. node add --mount over SSH (past the client): DENIED in the log; --env -- --mount: refused by the manager"
sudo install -d -m 755 "$ROOT/ro"
n=$(log_lines)
refused "--mount (host folders) only from the host itself" raw node add vx --key "$PUB" --mount "$ROOT/ro:/mounts/ro"
kn manager logs 99999 | tail -n +$((n + 1)) | matches 'DENIED: --mount (host folders) only from the host itself' || fail "no DENIED line"
refused "--mount (host folders) only from the host itself" raw node add vx --key "$PUB" --env -- --mount "$ROOT/ro:/mounts/ro"
gone vx

step "    KHAOS_TRUST: set by nodemgr-run whatever the caller's environment says; anything but 'host' is remote"
refused "--mount (host folders) only from the host itself" bash -c \
  'printf "%s\0" node add vx --key "$1" --env -- --mount "$2" | docker exec -i -e KHAOS_TRUST=host -e "SSH_CLIENT=10.21.1.3 5555 22" nodemgr /usr/local/bin/nodemgr-run' \
  _ "$PUB" "$ROOT/ro:/mounts/ro"
for t in "" yes HOST; do
  refused "--mount (host folders) only from the host itself" \
    docker exec -e "KHAOS_TRUST=$t" nodemgr /opt/khaos/khaos-nodes.sh node add vx --key "$PUB" --mount "$ROOT/ro:/mounts/ro"
done
gone vx

step "21. --mount with -H is refused on the client, before connecting (in ctl, and from outside)"
n=$(log_lines)
refused "a host folder only means something on its own host" \
  ckn node add vx --key-file /home/admin/.ssh/id_ed25519.pub --mount "$ROOT/ro:/mounts/ro"
refused "a host folder only means something on its own host" \
  ./khaos-nodes.sh -H 1 --via 10.21.1.4 node add vx --key-file "$KEY.pub" --mount "$ROOT/ro:/mounts/ro"
eq "$(log_lines)" "$n" "nothing reached the manager"
gone vx

step "22. a remote --replace keeps a host mount; --no-mounts clears it"
add vh --mount "$ROOT/ro:/mounts/ro"
ckn node add vh --replace >/dev/null
eq "$(lbl vh khaos.mounts)" "$ROOT/ro:/mounts/ro:ro" "kept by a remote --replace"
ckn node add vh --replace --no-mounts >/dev/null
eq "$(lbl vh khaos.mounts)" "" "cleared by a remote --replace"

# -------------------------------------------------------------- host folders --
step "23. host folders: read-only by default, :rw works; bind-recursive=disabled, rprivate"
sudo install -d -m 755 -o 1000 -g 1000 "$ROOT/rw"
echo r | sudo tee "$ROOT/ro/file" >/dev/null
add vh --replace --mount "$ROOT/ro:/mounts/ro" --mount "$ROOT/rw:/mounts/rw:rw"
run vh 'cat /mounts/ro/file >/dev/null && ! touch /mounts/ro/x 2>/dev/null' || fail "ro host folder"
run vh 'touch /mounts/rw/x' && sudo test -f "$ROOT/rw/x" || fail "rw host folder"
eq "$(lbl vh khaos.mounts)" "$ROOT/ro:/mounts/ro:ro,$ROOT/rw:/mounts/rw:rw"
docker inspect -f '{{json .HostConfig.Mounts}}' vh \
  | matches '"Source":"'"$ROOT"'/ro","Target":"/mounts/ro","ReadOnly":true,"BindOptions":{"Propagation":"rprivate","NonRecursive":true}' \
  || fail "host folder mount options"
sudo install -d -m 755 "$ROOT/ro/sub"
if sudo mount -t tmpfs -o size=1m khaos-test "$ROOT/ro/sub" 2>/dev/null; then
  echo s | sudo tee "$ROOT/ro/sub/in-submount" >/dev/null
  add vh --replace
  run vh '! test -e /mounts/ro/sub/in-submount' || fail "a submount under a host folder is visible"
  sudo umount "$ROOT/ro/sub"
else
  echo "    (can't mount here: the submount check is skipped)"
fi

step "24. refused host folders (from the host): docker.sock, /etc, the state dir, .., symlinks, files, FIFOs, outside the roots"
sudo ln -sfn /etc "$ROOT/link"
sudo touch "$ROOT/file"
sudo mkfifo "$ROOT/fifo"
unchanged vh "doesn't exist, or there's a symlink in its path" kn node add vh --replace --mount /var/run/docker.sock:/mounts/x
unchanged vh "isn't under MOUNT_ROOTS" kn node add vh --replace --mount /etc:/mounts/x
unchanged vh "isn't under MOUNT_ROOTS" kn node add vh --replace --mount "$STATE/nodes/ctl:/mounts/x"
unchanged vh "no . or .. in it" kn node add vh --replace --mount "$ROOT/../../etc:/mounts/x"
unchanged vh "no . or .. in it" kn node add vh --replace --mount "$ROOT/./ro:/mounts/x"
unchanged vh "doesn't exist, or there's a symlink in its path" kn node add vh --replace --mount "$ROOT/link:/mounts/x"
unchanged vh "doesn't exist, or there's a symlink in its path" kn node add vh --replace --mount "$ROOT/link/passwd:/mounts/x"
unchanged vh "isn't a folder" kn node add vh --replace --mount "$ROOT/file:/mounts/x"
unchanged vh "isn't a folder" kn node add vh --replace --mount "$ROOT/fifo:/mounts/x"
unchanged vh "isn't under MOUNT_ROOTS" kn node add vh --replace --mount /srv:/mounts/x
unchanged vh "doesn't exist" kn node add vh --replace --mount /srv/khaos-tes:/mounts/x
for s in / "$ROOT/" "$ROOT//ro" relative "$ROOT/a b" "$ROOT/x,y"; do
  unchanged vh "bad host folder" kn node add vh --replace --mount "$s:/mounts/x"
done
unchanged vh "bad mode 'rx'" kn node add vh --replace --mount "$ROOT/ro:/mounts/x:rx"
step "    the path checks themselves, in the manager: by component, the denylist"
docker exec nodemgr mkdir -p /srv/khaos-tes
refused "isn't under MOUNT_ROOTS" mgr_fn 'host_folder_ok vx /srv/khaos-tes ro ""'
docker exec nodemgr rmdir /srv/khaos-tes
eq "$(mgr_fn 'for p in "$@"; do deny_hit "$p" || echo "-"; done' / /etc /etc/x /var/run /run/docker.sock \
       /var/lib/docker/volumes "$STATE" "$STATE/nodes/ctl" /workspaces /workspaces/khaos/.devcontainer/x \
       /srv /srv/khaos-test /usr2 | tr '\n' ' ')" \
   "/ /etc /etc /var/run /run /var/lib/docker /etc /etc /workspaces/khaos/.devcontainer /workspaces/khaos/.devcontainer - - - " \
   "deny_hit"
eq "$(mgr_fn 'STATE_DIR=/data/khaos; for p in "$@"; do deny_hit "$p" || echo "-"; done' /data /data/khaos/n /data/other | tr '\n' ' ')" \
   "/data/khaos /data/khaos - " "deny_hit: \$STATE_DIR, under and containing"

step "25. nesting: nothing in or above another node's rw host folder; ro next to ro is fine (stopped nodes count)"
add vh --replace --mount "$ROOT:/mounts/all:rw"
refused "nests with vh's host folder $ROOT (rw)" kn node add vi --key-file "$KEY.pub" --mount "$ROOT/ro:/mounts/ro"
gone vi
add vh --replace --mount "$ROOT/ro:/mounts/ro"
refused "nests with vh's host folder $ROOT/ro (ro)" kn node add vi --key-file "$KEY.pub" --mount "$ROOT:/mounts/all:rw"
refused "nests with vh's host folder $ROOT/ro (ro)" kn node add vi --key-file "$KEY.pub" --mount "$ROOT/ro:/mounts/ro:rw"
gone vi
add vi --mount "$ROOT/ro:/mounts/ro"
docker stop vi >/dev/null
unchanged vh "nests with vi's host folder $ROOT/ro (ro)" kn node add vh --replace --mount "$ROOT/ro:/mounts/ro:rw"
add vh --replace --mount "$ROOT/rw:/mounts/rw:rw"     # beside it, not nested: fine
kn node remove vi --purge >/dev/null

step "26. manager start refuses MOUNT_ROOTS that are, contain or are under protected paths, or aren't real folders"
# (/tmp: it holds the khaos.conf used here, and khaos.conf's folder is protected)
mgr=$(state nodemgr)
for r in "$STATE" / /etc /tmp "$ROOT/link" "$ROOT/missing" "$ROOT/file" "$ROOT/../khaos-test" "$ROOT/"; do
  t=$(conf_with "MOUNT_ROOTS=( $r )")
  if out=$(sudo env CONF="$t" ./khaos-nodes.sh manager start 2>&1); then rm -f "$t"; fail "manager start with MOUNT_ROOTS=($r)"; fi
  rm -f "$t"
  grep -q 'MOUNT_ROOTS' <<<"$out" || { echo "$out"; fail "MOUNT_ROOTS=($r): no reason given"; }
done
t=$(conf_with "MOUNT_ROOTS=( $ROOT $ROOT )")
refused "is listed twice" sudo env CONF="$t" ./khaos-nodes.sh manager start; rm -f "$t"
eq "$(state nodemgr)" "$mgr" "the running manager is untouched"

step "27. MOUNT_ROOTS changed without restarting the manager: --mount is refused"
t=$(conf_with "MOUNT_ROOTS=( $ROOT/rw )")
unchanged vh "MOUNT_ROOTS changed — restart the node manager" sudo env CONF="$t" ./khaos-nodes.sh node add vh --replace --mount "$ROOT/rw:/mounts/rw"
step "    ...and after a restart with other roots, a kept host mount outside them can't be kept (even remotely)"
sudo install -d -m 777 "$ROOT/ww"
t2=$(conf_with "MOUNT_ROOTS=( $ROOT/ww )")
out=$(sudo env CONF="$t2" ./khaos-nodes.sh manager start --key-file "$KEY.pub" 2>&1) || { echo "$out"; fail "manager start"; }
grep -q "MOUNT_ROOTS: $ROOT/ww is root:root 777" <<<"$out" || { echo "$out"; fail "no warning for a world-writable root"; }
for _ in $(seq 1 20); do ckn volume list >/dev/null 2>&1 && break; sleep 1; done
unchanged vh "kept on --replace) doesn't pass the checks any more — --replace with --no-mounts" ckn node add vh --replace
unchanged vh "kept on --replace) doesn't pass the checks any more" kn node add vh --replace
kn manager start --key-file "$KEY.pub" >/dev/null       # back to the dev conf's roots
rm -f "$t" "$t2"
for _ in $(seq 1 20); do ckn volume list >/dev/null 2>&1 && break; sleep 1; done
add vh --replace

step "28. node info, --machine and node list show every kind"
add vh --replace --workspace shared --volume shared:/mounts/s:ro --tmpfs /mounts/t:8m
info=$(kn node info vh)
for l in "workspace: shared  (/workspace/data, rw)" "mount:     /mounts/s   volume shared, ro" \
         "mount:     /mounts/rw  host $ROOT/rw, rw" "mount:     /mounts/t   tmpfs 8m"; do
  grep -qxF "$l" <<<"$info" || { echo "$info"; fail "node info: no line '$l'"; }
done
m=$(kn node info vh --machine)
for l in workspace=shared volumes=shared:/mounts/s:ro "mounts=$ROOT/rw:/mounts/rw:rw" tmpfs=/mounts/t:8m; do
  grep -qxF "$l" <<<"$m" || { echo "$m"; fail "node info --machine: no line '$l'"; }
done
eq "$(kn node info va --machine | grep -E '^(workspace|volumes|mounts|tmpfs)=' | tr '\n' ' ')" "workspace= volumes= mounts= tmpfs= " "no mounts"
add vh --replace --no-tmpfs
list=$(kn node list)
grep -Eq '^vh +khaos .* admin +ws:shared \+2 +running$' <<<"$list" || { echo "$list"; fail "node list: vh"; }
grep -Eq '^va +khaos .* admin +- +running$' <<<"$list" || { echo "$list"; fail "node list: va"; }
grep -Eq '^ctl +controller .* - +running$' <<<"$list" || { echo "$list"; fail "node list: ctl"; }
eq "$(ckn node info vh --machine | grep '^workspace=')" workspace=shared "remote --machine"

step "    no mounts on the controller or the node manager"
refused "unknown option '--volume'" kn controller start --volume shared:/mounts/s
refused "unknown option '--mount'" kn manager start --mount "$ROOT:/mounts/x"
eq "$(docker inspect -f '{{range .Mounts}}{{.Destination}} {{end}}' ctl | grep -c /mounts || true)" 0

# ---------------------------------------------------------- in use / remove --
step "13. volume remove is refused while a node uses it, even stopped; it works once they're gone"
add vb --replace     # vb: shared as its workspace and at /mounts/s (ro)
docker stop vb >/dev/null
kn volume list | matches -E '^shared .* vb\(ws\),vh\(ws\)$' || { kn volume list; fail "USED-BY"; }
refused "volume 'shared' is used by vb(ws), vh(ws) (running or stopped)" kn volume remove shared
sudo test -f "$VOLS/shared/data/by-a" || fail "data deleted"

step "14. node remove --purge leaves the volume's data; then volume remove deletes it"
kn node remove vb --purge >/dev/null
kn node remove vh --purge >/dev/null
sudo test -f "$VOLS/shared/data/by-a" || fail "node remove --purge deleted volume data"
kn volume remove shared >/dev/null
sudo test ! -e "$VOLS/shared" || fail "volume remove left its folder"
refused "no volume 'shared'" kn volume remove shared

step "clean-up"
cleanup
echo "volumes: all checks passed"
