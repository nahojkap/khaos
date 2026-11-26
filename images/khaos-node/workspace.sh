# shellcheck shell=sh
# khaos-node: interactive logins start in /workspace (kept on the host, like the home).
# Only the first interactive login shell, and only when it starts in the home folder:
# 'ssh node cmd', scp and sftp stay in ~ (where ~/workspace links to /workspace).
# Coding agents remember folder trust per folder, but never for the home folder itself.
# New hc terminals are interactive login shells too (the entrypoint's hc config).
case $- in
  *i*)
    if [ -d /workspace ] && [ "$PWD" = "$HOME" ] && [ -z "${KHAOS_IN_WORKSPACE:-}" ]; then
      export KHAOS_IN_WORKSPACE=1
      cd /workspace || true
    fi ;;
esac
