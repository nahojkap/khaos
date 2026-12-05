#!/usr/bin/env bash
# tests/install.sh — install.sh against a fake release, signed with a key made here and
# served from files: it installs a good one; refuses (installing nothing) a SHA256SUMS
# signed by another key, a binary that isn't its checksum, and a host without minisign;
# and its usage errors. --host: khaos, khaos-setup.sh and khaos.conf in its folder, copied
# with sudo (a stand-in here, which logs what it runs), khaos.conf made once and kept; a
# folder that isn't root's, or a release without the host's files, refused. Runs install.sh with sh (dash on Debian): it's POSIX. Needs
# minisign; neither Docker nor root (CI's lint job runs it).
set -euo pipefail
cd "$(dirname "$0")/.."
# shellcheck source=tests/lib.sh
. tests/lib.sh

command -v minisign >/dev/null || fail "minisign is needed (apt install minisign)"
t=$(mktemp -d); trap 'rm -rf "$t"' EXIT
rel=$t/release
mkdir -p "$rel"

# the release: a stand-in khaos for this machine, SHA256SUMS, its signature
os=$(uname -s | tr '[:upper:]' '[:lower:]')
case $(uname -m) in x86_64|amd64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; esac
bin=khaos-$os-$arch
printf '#!/bin/sh\necho "khaos 9.9.9"\n' >"$rel/$bin"
printf 'another platform\n' >"$rel/khaos-other-arch"
printf '#!/usr/bin/env bash\necho setup\n' >"$rel/khaos-setup.sh"
printf 'HOST_ID=\nTS_AUTHKEY=""\n' >"$rel/khaos.conf.example"
sums() { (cd "$rel" && sha256sum "$bin" khaos-other-arch khaos-setup.sh khaos.conf.example >SHA256SUMS); }
sums
minisign -G -W -p "$t/key.pub" -s "$t/key.sec" >/dev/null
minisign -S -s "$t/key.sec" -m "$rel/SHA256SUMS" >/dev/null
minisign -G -W -p "$t/other.pub" -s "$t/other.sec" >/dev/null
# the script, with this key in place of khaos's (the real one has no way to change it)
key=$(tail -n1 "$t/key.pub")
real=$(sed -n 's/^KHAOS_PUBKEY="\(.*\)"$/\1/p' install.sh)
[[ $real == "$(tail -n1 release/minisign.pub)" ]] || fail "install.sh's key isn't release/minisign.pub's"
sed "s|^KHAOS_PUBKEY=.*|KHAOS_PUBKEY=\"$key\"|" install.sh >"$t/install.sh"

inst() { KHAOS_INSTALL_BASE=file://$rel sh "$t/install.sh" "$@"; }

step "a good release: verified, installed, run"
out=$(inst --prefix "$t/p" 2>&1) || { echo "$out"; fail "install failed"; }
eq "$("$t/p/bin/khaos" version)" "khaos 9.9.9" "the installed khaos"
eq "$(stat -c %a "$t/p/bin/khaos")" 755 "its mode"
for l in "verified: signed SHA256SUMS, the checksums of $bin" "installed khaos 9.9.9 at $t/p/bin/khaos" "isn't on your PATH" "khaos host add ID"; do
  grep -qF -- "$l" <<<"$out" || { echo "$out"; fail "no '$l'"; }
done

step "refused, nothing installed: another key's signature, a changed binary, no minisign"
cp "$rel/SHA256SUMS.minisig" "$t/good.minisig"
minisign -S -s "$t/other.sec" -m "$rel/SHA256SUMS" >/dev/null
refused "SHA256SUMS isn't signed by khaos's release key — nothing installed" inst --prefix "$t/q"
cp "$t/good.minisig" "$rel/SHA256SUMS.minisig"
cp "$rel/$bin" "$t/good.bin"; echo "# changed" >>"$rel/$bin"
refused "$bin doesn't match its checksum in SHA256SUMS — nothing installed" inst --prefix "$t/q"
cp "$t/good.bin" "$rel/$bin"
# a PATH with everything but minisign
mkdir "$t/nomini"
for d in /usr/local/bin /usr/bin /bin; do
  for f in "$d"/*; do
    n=${f##*/}; [[ $n == minisign || -e $t/nomini/$n ]] || ln -s "$f" "$t/nomini/$n"
  done
done
refused "minisign is needed to verify the download" env PATH="$t/nomini" sh "$t/install.sh" --prefix "$t/q"
[[ ! -e $t/q ]] || fail "a refused install left $t/q"
# a file the release doesn't have
mv "$rel/SHA256SUMS.minisig" "$t/sig"
refused "can't download file://$rel/SHA256SUMS.minisig" inst --prefix "$t/q"
mv "$t/sig" "$rel/SHA256SUMS.minisig"

step "usage errors"
refused "--version: vX.Y.Z, not 1.2.3" inst --version 1.2.3
refused "--version: vX.Y.Z, not v1.2.3;id" inst --version 'v1.2.3;id'
refused "--prefix: an absolute path, not rel" inst --prefix rel
refused "unknown option --bogus" inst --bogus
[[ ! -e $t/q ]] || fail "a refused install left $t/q"

step "again over an installed one: replaced"
printf '#!/bin/sh\necho "khaos 9.9.10"\n' >"$rel/$bin"
sums; minisign -S -s "$t/key.sec" -m "$rel/SHA256SUMS" >/dev/null
inst --prefix "$t/p" >/dev/null 2>&1 || fail "the second install"
eq "$("$t/p/bin/khaos" version)" "khaos 9.9.10" "after the second install"

# --host, as a user: a stand-in sudo that runs the command as this user and logs it
# (FAKE_UID: what 'id -u' says under it, i.e. who root is), and the khaos command's link
# in a folder of the test's
mkdir "$t/fake"
cat >"$t/fake/sudo" <<'EOT'
#!/bin/sh
echo "$*" >>"$SUDO_LOG"
if [ "$*" = "id -u" ] && [ -n "${FAKE_UID:-}" ]; then echo "$FAKE_UID"; exit 0; fi
exec "$@"
EOT
chmod +x "$t/fake/sudo"
export SUDO_LOG=$t/sudo.log
hinst() { PATH="$t/fake:$PATH" KHAOS_INSTALL_LINK=$t/link inst --host "$@"; }
h=$t/opt/khaos

step "--host: khaos, khaos-setup.sh, khaos.conf (root-only) in its folder, with sudo; the command a link"
out=$(hinst --prefix "$h" 2>&1) || { echo "$out"; fail "host install failed"; }
eq "$("$t/link/khaos" version)" "khaos 9.9.10" "the khaos command"
eq "$(readlink "$t/link/khaos")" "$h/bin/khaos" "the link"
eq "$(stat -c %a "$h/bin/khaos") $(stat -c %a "$h/khaos-setup.sh") $(stat -c %a "$h/khaos.conf.example") $(stat -c %a "$h/khaos.conf")" \
  "755 755 644 600" "the modes"
cmp -s "$h/khaos.conf" "$rel/khaos.conf.example" || fail "khaos.conf isn't the example"
cmp -s "$h/khaos-setup.sh" "$rel/khaos-setup.sh" || fail "khaos-setup.sh isn't the release's"
matches -x "install -m 755 .*/khaos-setup.sh $h/khaos-setup.sh.new" "$SUDO_LOG" || { cat "$SUDO_LOG"; fail "khaos-setup.sh not copied with sudo"; }
matches -x "ln -sfn $h/bin/khaos $t/link/khaos" "$SUDO_LOG" || { cat "$SUDO_LOG"; fail "not linked with sudo"; }
for l in "verified: signed SHA256SUMS, the checksums of $bin khaos-setup.sh khaos.conf.example" "sudo copies them into $h" \
         "made $h/khaos.conf from khaos.conf.example" "sudo $h/khaos-setup.sh up" "sudo khaos manager start" "sudo khaos node add"; do
  grep -qF -- "$l" <<<"$out" || { echo "$out"; fail "no '$l'"; }
done
! grep -qF "khaos host add" <<<"$out" || fail "a host's Next names the client's step"

step "--host again: khaos.conf kept, the rest replaced"
echo "HOST_ID=7" >"$h/khaos.conf"
printf '#!/usr/bin/env bash\necho setup 2\n' >"$rel/khaos-setup.sh"
sums; minisign -S -s "$t/key.sec" -m "$rel/SHA256SUMS" >/dev/null
out=$(hinst --prefix "$h" 2>&1) || { echo "$out"; fail "second host install failed"; }
eq "$(cat "$h/khaos.conf")" "HOST_ID=7" "khaos.conf after an upgrade"
cmp -s "$h/khaos-setup.sh" "$rel/khaos-setup.sh" || fail "khaos-setup.sh not replaced"
for l in "kept $h/khaos.conf" "sudo khaos manager start runs this release's node manager"; do
  grep -qF -- "$l" <<<"$out" || { echo "$out"; fail "no '$l'"; }
done

step "--host refused, nothing installed: not root's, a link, a changed khaos-setup.sh, a release without it, not Linux"
FAKE_UID=0 refused "$h isn't root's, and root runs what's in $h" hinst --prefix "$h"
mkdir -p "$t/l"; ln -s "$t/opt" "$t/l/khaos"
refused "$t/l/khaos is a link — nothing installed" hinst --prefix "$t/l/khaos"
echo "# changed" >>"$rel/khaos-setup.sh"
refused "khaos-setup.sh doesn't match its checksum in SHA256SUMS — nothing installed" hinst --prefix "$t/h2"
(cd "$rel" && sha256sum "$bin" >SHA256SUMS); minisign -S -s "$t/key.sec" -m "$rel/SHA256SUMS" >/dev/null
refused "SHA256SUMS has no khaos-setup.sh: this release has no host install (--host needs a newer one)" hinst --prefix "$t/h2"
[[ ! -e $t/h2 ]] || fail "a refused host install left $t/h2"
mkdir "$t/darwin"; real_uname=$(command -v uname)
# shellcheck disable=SC2016  # the stand-in's own $1 and $@
printf '#!/bin/sh\nif [ "$1" = -s ]; then echo Darwin; else exec %s "$@"; fi\n' "$real_uname" >"$t/darwin/uname"; chmod +x "$t/darwin/uname"
refused "--host: a khaos host runs Linux, not Darwin" env PATH="$t/darwin:$PATH" KHAOS_INSTALL_BASE="file://$rel" sh "$t/install.sh" --host --prefix "$t/h2"

step "a client's Next points a host at --host"
sums; minisign -S -s "$t/key.sec" -m "$rel/SHA256SUMS" >/dev/null
out=$(inst --prefix "$t/p" 2>&1) || { echo "$out"; fail "client install failed"; }
grep -qF "on a khaos host: install with --host instead" <<<"$out" || { echo "$out"; fail "no --host hint"; }
echo "install: ok"
