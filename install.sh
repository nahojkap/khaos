#!/bin/sh
# install.sh — installs khaos, verified: the release's SHA256SUMS must carry a minisign
# signature by the key below, and every file its checksum there. There is no unverified
# install: without minisign it stops and says how to get it.
#
#   curl -fsSL https://github.com/nahojkap/khaos/releases/latest/download/install.sh | sh
#   ... | sh -s -- --host                     # a khaos host: into /opt/khaos
#   ... | sh -s -- --version v1.2.3 --prefix "$HOME/.local"
#
# A client (a laptop, a remote client) needs khaos only: PREFIX/bin/khaos. A host (Linux)
# also runs khaos-setup.sh and has its khaos.conf, next to khaos's bin/ (khaos finds them
# there): --host installs PREFIX/bin/khaos, PREFIX/khaos-setup.sh,
# PREFIX/khaos.conf.example, and PREFIX/khaos.conf from the example only if there is none
# (never changed after); PREFIX is /opt/khaos then, and /usr/local/bin/khaos a link to its
# khaos. Root runs khaos-setup.sh, so a host's files are root's: copied with sudo unless
# you are root, and an existing PREFIX that isn't root's is refused.
#
# This script itself isn't checked by that line; the files it installs are. To check the
# script too: download it with SHA256SUMS and SHA256SUMS.minisig from the release, verify
# (minisign -Vm SHA256SUMS -P <the key below>; sha256sum -c --ignore-missing SHA256SUMS),
# read it, run it.
#
# A client install asks for sudo only to copy khaos into a folder you can't write (the
# default, /usr/local/bin), and says so first. It never touches a host's khaos state, its
# khaos.conf or a running node manager: upgrading those is 'khaos manager start'.
#
# Everything runs from main, called on the last line: a download cut short runs nothing.

KHAOS_REPO="nahojkap/khaos"
# the release key (release/minisign.pub)
KHAOS_PUBKEY="RWT48xTTBCbG9nyzfY2fLP080pjKu84QD/sj+PAfoPhV8iC6MxeQWBut"

say() { printf '==> %s\n' "$*" >&2; }
die() { printf 'khaos install: %s\n' "$*" >&2; exit 1; }

usage() {
  cat >&2 <<'EOT'
usage: install.sh [--host] [--version vX.Y.Z] [--prefix DIR]
  --host     a khaos host (Linux): khaos, khaos-setup.sh and khaos.conf into DIR,
             root's, and the khaos command a link to DIR/bin/khaos
  --version  the release to install (default: the latest)
  --prefix   install into DIR/bin (default: /usr/local); with --host, DIR (default:
             /opt/khaos)
EOT
  exit 2
}

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
  elif command -v shasum >/dev/null 2>&1; then shasum -a 256 "$1" | cut -d' ' -f1
  else die "no sha256sum or shasum here to check the download with"; fi
}

# checked FILE — FILE (downloaded into $tmp) is the one SHA256SUMS names
checked() {
  want=$(awk -v f="$1" '$2 == f || $2 == "*" f {print $1}' "$tmp/SHA256SUMS")
  if [ -z "$want" ]; then
    case $1 in khaos-setup.sh|khaos.conf.example) die "SHA256SUMS has no $1: this release has no host install (--host needs a newer one) — nothing installed" ;; esac
    die "SHA256SUMS has no $1 — nothing installed"
  fi
  [ "$(sha256 "$tmp/$1")" = "$want" ] || die "$1 doesn't match its checksum in SHA256SUMS — nothing installed"
}

# install_client — khaos into $prefix/bin, with sudo only if that isn't yours to write
install_client() {
  dest="$prefix/bin"
  if mkdir -p "$dest" 2>/dev/null && [ -w "$dest" ]; then
    cp "$tmp/$bin" "$dest/khaos.new" && mv -f "$dest/khaos.new" "$dest/khaos" || die "can't write $dest/khaos"
  else
    say "$dest isn't yours to write: sudo copies khaos there (root-owned, 0755)"
    sudo install -d -m 755 "$dest" && sudo install -m 755 -o root "$tmp/$bin" "$dest/khaos" \
      || die "can't install into $dest"
  fi
  cmd="$dest/khaos"
}

# install_host — a host's files into $prefix, root's: root runs its khaos-setup.sh (at
# boot too) and reads its khaos.conf, so no one else may change them. The khaos command
# ($KHAOS_INSTALL_LINK, /usr/local/bin by default; its tests use another) is a link to
# $prefix/bin/khaos: khaos finds khaos.conf and khaos-setup.sh through it.
install_host() {
  link=${KHAOS_INSTALL_LINK:-/usr/local/bin}
  case $link in /*) ;; *) die "KHAOS_INSTALL_LINK: an absolute path, not $link" ;; esac
  if [ "$(id -u)" = 0 ]; then as=""
  else
    as=sudo
    say "a host's files are root's: sudo copies them into $prefix and links $link/khaos to its khaos"
  fi
  root=$($as id -u) || die "can't run as root here (sudo)"
  # what's there already must be root's too: an install doesn't make someone else's root's
  for p in "$prefix" "$prefix/bin" "$prefix/khaos.conf" "$prefix/khaos-setup.sh"; do
    [ -e "$p" ] || [ -L "$p" ] || continue
    [ ! -L "$p" ] || die "$p is a link — nothing installed"
    [ "$(stat -c %u "$p")" = "$root" ] \
      || die "$p isn't root's, and root runs what's in $prefix — make it root's (sudo chown root: $p) or choose another --prefix; nothing installed"
  done
  [ ! -e "$prefix" ] || [ -d "$prefix" ] || die "$prefix isn't a folder — nothing installed"
  $as install -d -m 755 "$prefix" "$prefix/bin" "$link" || die "can't make $prefix"
  for f in "$bin:bin/khaos:755" "khaos-setup.sh:khaos-setup.sh:755" "khaos.conf.example:khaos.conf.example:644"; do
    src=${f%%:*} rest=${f#*:}; to=$prefix/${rest%:*}
    $as install -m "${rest##*:}" "$tmp/$src" "$to.new" && $as mv -f "$to.new" "$to" || die "can't write $to"
  done
  if [ -e "$prefix/khaos.conf" ]; then
    say "kept $prefix/khaos.conf (this release's settings and their defaults: $prefix/khaos.conf.example)"
    say "an upgrade: sudo khaos manager start runs this release's node manager"
  else
    # root-only: it may hold a Tailscale auth key (TS_AUTHKEY)
    $as install -m 600 "$tmp/khaos.conf.example" "$prefix/khaos.conf" || die "can't write $prefix/khaos.conf"
    say "made $prefix/khaos.conf from khaos.conf.example (root-only)"
  fi
  if [ -e "$link/khaos" ] && [ ! -L "$link/khaos" ]; then say "$link/khaos was a khaos of its own: now a link to $prefix/bin/khaos"; fi
  $as ln -sfn "$prefix/bin/khaos" "$link/khaos" || die "can't link $link/khaos"
  cmd="$link/khaos"
}

main() {
  version="" prefix="" host=0
  while [ $# -gt 0 ]; do
    case $1 in
      --host)    host=1; shift ;;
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
  if [ -z "$prefix" ]; then
    if [ $host = 1 ]; then prefix=/opt/khaos; else prefix=/usr/local; fi
  fi
  case $prefix in /*) ;; *) die "--prefix: an absolute path, not $prefix" ;; esac

  case $(uname -s) in
    Linux) os=linux ;; Darwin) os=darwin ;;
    *) die "no khaos build for $(uname -s) (linux and darwin only)" ;;
  esac
  [ $host = 0 ] || [ $os = linux ] || die "--host: a khaos host runs Linux, not $(uname -s) (a client needs no --host)"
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
  files=$bin
  [ $host = 0 ] || files="$bin khaos-setup.sh khaos.conf.example"
  say "downloading $files ${version:-(latest)}"
  curl -fsSL --retry 3 -o "$tmp/SHA256SUMS" "$base/SHA256SUMS" || die "can't download $base/SHA256SUMS"
  curl -fsSL --retry 3 -o "$tmp/SHA256SUMS.minisig" "$base/SHA256SUMS.minisig" || die "can't download $base/SHA256SUMS.minisig"
  minisign -Vq -P "$KHAOS_PUBKEY" -m "$tmp/SHA256SUMS" -x "$tmp/SHA256SUMS.minisig" >/dev/null 2>&1 \
    || die "SHA256SUMS isn't signed by khaos's release key — nothing installed"
  for f in $files; do
    curl -fsSL --retry 3 -o "$tmp/$f" "$base/$f" || die "can't download $base/$f"
    checked "$f"
  done
  say "verified: signed SHA256SUMS, the checksums of $files"

  chmod 755 "$tmp/$bin"
  if [ $host = 1 ]; then install_host; else install_client; fi
  installed=$("$cmd" version) || die "$cmd doesn't run"
  say "installed $installed at $cmd"
  dir=${cmd%/khaos}
  case ":$PATH:" in *":$dir:"*) ;; *) say "$dir isn't on your PATH: add it, or run $cmd" ;; esac
  if [ $host = 1 ]; then
    cat >&2 <<EOT

Next, on this host (the whole walk-through: https://github.com/$KHAOS_REPO/blob/main/docs/guides/install.md):
  sudo $prefix/khaos-setup.sh up        networks, firewall, DNS; asks for HOST_ID (settings: $prefix/khaos.conf)
  sudo $prefix/khaos-setup.sh install-service
  sudo khaos manager start --key-file ~/.ssh/id_ed25519.pub --ssh-config
  sudo khaos proxy start
  sudo khaos controller start --key-file ~/.ssh/id_ed25519.pub --ssh-config
  sudo khaos node add NAME --key-file ~/.ssh/id_ed25519.pub --ssh-config
EOT
  else
    cat >&2 <<'EOT'

Next:
  on a client:     khaos host add ID   (each host's node manager, its fingerprint compared)
  on a khaos host: install with --host instead (khaos, khaos-setup.sh and khaos.conf into /opt/khaos)
EOT
  fi
}

main "$@"
