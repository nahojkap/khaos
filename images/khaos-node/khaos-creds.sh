# shellcheck shell=sh
# khaos-node: the credentials the node manager gave this node ('khaos-nodes.sh
# cred push') — CLAUDE_CODE_OAUTH_TOKEN or ANTHROPIC_API_KEY,
# COPILOT_GITHUB_TOKEN, OPENAI_API_KEY, GEMINI_API_KEY, GH_TOKEN (gh, and git through
# gh's credential helper). Login shells only (like the proxy
# settings; new hc terminals are login shells): for 'ssh node cmd', use
# 'ssh node bash -lc cmd'.
if [ -r "$HOME/.config/khaos/creds.env" ]; then
  # shellcheck source=/dev/null
  . "$HOME/.config/khaos/creds.env"
fi
