#!/bin/sh
# install.sh — installs khaos, verified: the release's SHA256SUMS must carry a minisign
# signature by the key below, and the binary its checksum there. There is no unverified
# install: without minisign it stops and says how to get it.
#
#   curl -fsSL https://github.com/nahojkap/khaos/releases/latest/download/install.sh | sh
#   ... | sh -s -- --version v1.2.3 --prefix "$HOME/.local"
#
# This script itself isn't checked by that line; the binary it installs is. To check the
# script too: download it with SHA256SUMS and SHA256SUMS.minisig from the release, verify
# (minisign -Vm SHA256SUMS -P <the key below>; sha256sum -c --ignore-missing SHA256SUMS),
# read it, run it.
#
# It asks for sudo only to copy khaos into a folder you can't write (the default,
# /usr/local/bin), and says so first. It never touches a host's khaos state or a running
# node manager: upgrading those is 'khaos manager start'.
#
# Everything runs from main, called on the last line: a download cut short runs nothing.

KHAOS_REPO="nahojkap/khaos"
# the release key (release/minisign.pub)
KHAOS_PUBKEY="RWT48xTTBCbG9nyzfY2fLP080pjKu84QD/sj+PAfoPhV8iC6MxeQWBut"

say() { printf '==> %s\n' "$*" >&2; }
die() { printf 'khaos install: %s\n' "$*" >&2; exit 1; }

usage() {
  cat >&2 <<'EOF'
usage: install.sh [--version vX.Y.Z] [--prefix DIR]
  --version  the release to install (default: the latest)
  --prefix   install into DIR/bin (default: /usr/local)
EOF
  exit 2
}

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
  elif command -v shasum >/dev/null 2>&1; then shasum -a 256 "$1" | cut -d' ' -f1
  else die "no sha256sum or shasum here to check the download with"; fi
}

main() {
  version="" prefix=/usr/local
  while [ $# -gt 0 ]; do
    case $1 in
      --version) [ $# -ge 2 ] || usage; version=$2; shift 2 ;;
      --prefix)  [ $# -ge 2 ] || usage; prefix=$2; shift 2 ;;
      -h|--help) usage ;;
      *) printf 'khaos install: unknown option %s\n' "$1" >&2; usage ;;
    esac
  done
  case $version in
    "") ;;
    v[0-9]*.[0-9]*.[0-9]*) case $version in *[!v0-9.]*) die "--version: vX.Y.Z, not $version" ;; esac ;;
    *) die "--version: vX.Y.Z, not $version" ;;
  esac
  case $prefix in /*) ;; *) die "--prefix: an absolute path, not $prefix" ;; esac

  case $(uname -s) in
    Linux) os=linux ;; Darwin) os=darwin ;;
    *) die "no khaos build for $(uname -s) (linux and darwin only)" ;;
  esac
  case $(uname -m) in
    x86_64|amd64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;;
    *) die "no khaos build for $(uname -m) (amd64 and arm64 only)" ;;
  esac
  command -v curl >/dev/null 2>&1 || die "curl is needed"
  if ! command -v minisign >/dev/null 2>&1; then
    die "minisign is needed to verify the download — install it (apt install minisign, brew install minisign, or https://jedisct1.github.io/minisign/), then run this again"
  fi

  # KHAOS_INSTALL_BASE: where the release's files are (its tests use a local copy); the
  # signature check below is what makes any source trustworthy, or not
  if [ -n "${KHAOS_INSTALL_BASE:-}" ]; then base=$KHAOS_INSTALL_BASE
  elif [ -n "$version" ]; then base="https://github.com/$KHAOS_REPO/releases/download/$version"
  else base="https://github.com/$KHAOS_REPO/releases/latest/download"; fi

  tmp=$(mktemp -d) || die "can't make a temporary folder"
  trap 'rm -rf "$tmp"' EXIT INT TERM
  bin="khaos-$os-$arch"
  say "downloading $bin ${version:-(latest)}"
  for f in "$bin" SHA256SUMS SHA256SUMS.minisig; do
    curl -fsSL --retry 3 -o "$tmp/$f" "$base/$f" || die "can't download $base/$f"
  done

  minisign -Vq -P "$KHAOS_PUBKEY" -m "$tmp/SHA256SUMS" -x "$tmp/SHA256SUMS.minisig" >/dev/null 2>&1 \
    || die "SHA256SUMS isn't signed by khaos's release key — nothing installed"
  want=$(awk -v f="$bin" '$2 == f || $2 == "*" f {print $1}' "$tmp/SHA256SUMS")
  [ -n "$want" ] || die "SHA256SUMS has no $bin — nothing installed"
  [ "$(sha256 "$tmp/$bin")" = "$want" ] || die "$bin doesn't match its checksum in SHA256SUMS — nothing installed"
  say "verified: signed SHA256SUMS, $bin's checksum"

  dest="$prefix/bin"
  chmod 755 "$tmp/$bin"
  if mkdir -p "$dest" 2>/dev/null && [ -w "$dest" ]; then
    cp "$tmp/$bin" "$dest/khaos.new" && mv -f "$dest/khaos.new" "$dest/khaos" || die "can't write $dest/khaos"
  else
    say "$dest isn't yours to write: sudo copies khaos there (root-owned, 0755)"
    sudo install -d -m 755 "$dest" && sudo install -m 755 -o root "$tmp/$bin" "$dest/khaos" \
      || die "can't install into $dest"
  fi
  installed=$("$dest/khaos" version) || die "$dest/khaos doesn't run"
  say "installed $installed at $dest/khaos"
  case ":$PATH:" in *":$dest:"*) ;; *) say "$dest isn't on your PATH: add it, or run $dest/khaos" ;; esac
  cat >&2 <<'EOF'

Next:
  on a khaos host:   sudo khaos manager start --key-file ~/.ssh/id_ed25519.pub
  on a client:       khaos host add ID   (each host's node manager, its fingerprint compared)
EOF
}

main "$@"
