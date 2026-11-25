#!/usr/bin/env bash
# khaos-node entrypoint: set up sshd, then run CMD (if any) as the main process.
#
# Env:
#   SSH_USER             login user; created at start if the image doesn't have it
#   SSH_SUDO             1 = passwordless sudo for SSH_USER, 0 = none, unset = image default
#   SSH_AUTHORIZED_KEYS  public key(s) for $SSH_USER (or mount /etc/ssh/authorized_keys/
#                        read-only with a file named after the user — then keys can be
#                        changed on the host while the container runs)
#   RUN_AS               user to run CMD as (default: root)
#   SSH_EXPORT_ENV       extra variable names to make visible in SSH sessions
#                        (proxy variables and TZ are passed through automatically)
set -euo pipefail

warn() { printf '!! %s\n' "$*" >&2; }

KEYS_DIR=/etc/ssh/keys
AK_DIR=/etc/ssh/authorized_keys
mkdir -p "$KEYS_DIR" "$AK_DIR" /run/sshd
# login records: without utmp, sshd logs "syslogin_perform_logout: logout() returned an
# error" at the end of every terminal session (e.g. each 'hc' terminal)
if [[ ! -e /var/run/utmp ]]; then
  install -m 664 -o root -g utmp /dev/null /var/run/utmp
fi
chmod 700 "$KEYS_DIR"
if [[ -w $AK_DIR ]]; then chmod 755 "$AK_DIR"; fi

# login user (may differ from the one baked into the image)
if ! id "$SSH_USER" >/dev/null 2>&1; then
  useradd -m -s /bin/bash "$SSH_USER"
  usermod -p '*' "$SSH_USER"     # no password, but not "locked"
fi

# own_tree DIR — give DIR and everything below it to the login user, but not other
# mounts inside it (e.g. a volume under /workspace keeps its owner). Bind mounts from the
# same host filesystem share its device number, so -xdev isn't enough: prune every mount
# point below DIR instead.
own_tree() {
  local dir=$1 m prune=()
  while IFS= read -r m; do
    if [[ $m == "$dir"/* ]]; then
      (( ${#prune[@]} )) && prune+=(-o)
      prune+=(-path "$m")
    fi
  done < <(findmnt -rn -o TARGET)
  if (( ${#prune[@]} )); then
    find "$dir" \( "${prune[@]}" \) -prune -o -print0
  else
    find "$dir" -print0
  fi | xargs -0r chown -h "$SSH_USER:"
}

# home and /workspace: khaos-nodes.sh mounts them from the host, so they survive
# re-creation. A new (empty) home gets the skeleton files. Both belong to the login
# user: fixed only when the top folder doesn't (new, copied in, or --user changed).
home=$(getent passwd "$SSH_USER" | cut -d: -f6)
if [[ -d $home && -z $(ls -A "$home") ]]; then
  cp -a /etc/skel/. "$home"/
  chmod 700 "$home"
fi
for d in "$home" /workspace; do
  if [[ -d $d && $(stat -c %U "$d") != "$SSH_USER" ]]; then own_tree "$d"; fi
done
if [[ -d /workspace && -d $home && ! -e $home/workspace && ! -L $home/workspace ]]; then
  ln -s /workspace "$home/workspace"
  chown -h "$SSH_USER:" "$home/workspace"
fi

# herdr-core (hc): its new terminals are login shells, like an SSH session (/workspace,
# the proxy, the agent credentials), wherever its server was started ('ssh node hc
# connect' runs in ~, in a non-login shell). Without KHAOS_IN_WORKSPACE, which the
# server inherits from an SSH session that started it. Written once, as the login user
# (the home is theirs, links included): a config.toml already there is left alone.
if command -v herdr-core >/dev/null && [[ -d $home ]]; then
  # shellcheck disable=SC2016  # expanded by the login user's sh
  setpriv --reuid="$SSH_USER" --regid="$SSH_USER" --init-groups -- env HOME="$home" sh -c '
    c=$HOME/.config/herdr-core/config.toml
    [ -e "$c" ] || [ -L "$c" ] && exit 0
    mkdir -p "${c%/*}" && printf "%s\n" \
      "# khaos: new terminals are login shells, like an SSH session (see the khaos README)" \
      "shell = [\"env\", \"-u\", \"KHAOS_IN_WORKSPACE\", \"bash\", \"-l\"]" >"$c"
  ' || warn "could not write the hc config in $home/.config/herdr-core"
fi

case "${SSH_SUDO:-}" in
  1) echo "$SSH_USER ALL=(ALL) NOPASSWD:ALL" >"/etc/sudoers.d/$SSH_USER"
     chmod 440 "/etc/sudoers.d/$SSH_USER" ;;
  0) rm -f "/etc/sudoers.d/$SSH_USER" ;;
esac

# persistent host key
[[ -f $KEYS_DIR/ssh_host_ed25519_key ]] \
  || ssh-keygen -q -t ed25519 -N '' -C "$(hostname)" -f "$KEYS_DIR/ssh_host_ed25519_key"

# authorized keys (root-owned, so the login user can't change them)
if [[ -n ${SSH_AUTHORIZED_KEYS:-} ]]; then
  if [[ -w $AK_DIR ]]; then
    printf '%s\n' "$SSH_AUTHORIZED_KEYS" >"$AK_DIR/$SSH_USER"
  else
    warn "ignoring SSH_AUTHORIZED_KEYS: $AK_DIR is mounted read-only (keys are managed on the host)"
  fi
fi
if [[ -f $AK_DIR/$SSH_USER ]]; then
  if [[ -w $AK_DIR/$SSH_USER ]]; then
    chown root:root "$AK_DIR/$SSH_USER"; chmod 644 "$AK_DIR/$SSH_USER"
  fi
else
  warn "no SSH keys for $SSH_USER: set SSH_AUTHORIZED_KEYS or mount $AK_DIR/$SSH_USER"
fi

# SSH sessions don't inherit the container's environment; pass selected variables through
{
  for v in HTTP_PROXY HTTPS_PROXY NO_PROXY http_proxy https_proxy no_proxy TZ ${SSH_EXPORT_ENV:-}; do
    [[ -n ${!v:-} ]] && printf 'export %s=%q\n' "$v" "${!v}"
  done
} >/etc/profile.d/container-env.sh || true

# herdr-core (hc): its server runs from the start, as the login user, in /workspace, with
# a login shell's environment (the proxy, the agent credentials the node has now), so
# 'hc connect' over SSH (herdr-app, another machine's 'hc machine add') attaches to it
# instead of starting one that ends with that connection (no systemd here). It detaches;
# tini adopts it. A failure doesn't stop the node: 'hc' then starts one as before.
if command -v herdr-core >/dev/null && [[ -d $home ]]; then
  ws=$home; [[ -d /workspace ]] && ws=/workspace
  # shellcheck disable=SC2016  # expanded by the login user's bash
  setpriv --reuid="$SSH_USER" --regid="$SSH_USER" --init-groups -- \
    env -i HOME="$home" USER="$SSH_USER" LOGNAME="$SSH_USER" SHELL=/bin/bash \
      PATH=/usr/local/bin:/usr/bin:/bin KHAOS_WS="$ws" \
    bash -lc 'cd "$KHAOS_WS" && unset KHAOS_WS && exec hc server start' </dev/null >/dev/null 2>&1 \
    || warn "could not start the hc server (hc starts one when it's first used)"
  # trust groups (docs/adr/0010): the other members as hc machines, kept in step with
  # /etc/ssh/trust/peers; detached, so tini (not sshd or the app) adopts it. Without a
  # group it makes one pass (removing what it added) and ends.
  if [[ -x /usr/local/bin/khaos-hc-peers ]]; then
    # shellcheck disable=SC2016  # expanded by the login user's bash
    ( setpriv --reuid="$SSH_USER" --regid="$SSH_USER" --init-groups -- \
        env -i HOME="$home" USER="$SSH_USER" LOGNAME="$SSH_USER" SHELL=/bin/bash \
          PATH=/usr/local/bin:/usr/bin:/bin KHAOS_WS="$ws" \
        bash -lc 'cd "$KHAOS_WS" && unset KHAOS_WS && exec khaos-hc-peers' </dev/null >/dev/null 2>&1 & )
  fi
fi

/usr/sbin/sshd -t

if (( $# == 0 )); then
  exec /usr/sbin/sshd -D -e
fi

# sshd alongside the app; tini (PID 1) reaps it. The container lives as long as the app.
/usr/sbin/sshd -D -e &

if [[ -n $RUN_AS ]]; then
  HOME=$(getent passwd "$RUN_AS" | cut -d: -f6); export HOME
  exec setpriv --reuid="$RUN_AS" --regid="$RUN_AS" --init-groups -- "$@"
fi
exec "$@"
