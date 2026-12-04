#!/usr/bin/env bash
# tests/install.sh — install.sh against a fake release, signed with a key made here and
# served from files: it installs a good one; refuses (installing nothing) a SHA256SUMS
# signed by another key, a binary that isn't its checksum, and a host without minisign;
# and its usage errors. Runs install.sh with sh (dash on Debian): it's POSIX. Needs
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
(cd "$rel" && sha256sum "$bin" khaos-other-arch >SHA256SUMS)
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
for l in "verified: signed SHA256SUMS, $bin's checksum" "installed khaos 9.9.9 at $t/p/bin/khaos" "isn't on your PATH" "khaos host add ID"; do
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
(cd "$rel" && sha256sum "$bin" khaos-other-arch >SHA256SUMS)
minisign -S -s "$t/key.sec" -m "$rel/SHA256SUMS" >/dev/null
inst --prefix "$t/p" >/dev/null 2>&1 || fail "the second install"
eq "$("$t/p/bin/khaos" version)" "khaos 9.9.10" "after the second install"
echo "install: ok"
