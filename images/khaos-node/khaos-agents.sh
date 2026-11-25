# shellcheck shell=sh
# khaos-node: the agent credentials the node manager gave this node ('khaos-nodes.sh
# agent push', docs/adr/0005) — CLAUDE_CODE_OAUTH_TOKEN or ANTHROPIC_API_KEY,
# COPILOT_GITHUB_TOKEN, OPENAI_API_KEY, GEMINI_API_KEY. Login shells only (like the proxy
# settings; new hc terminals are login shells): for 'ssh node cmd', use
# 'ssh node bash -lc cmd'.
if [ -r "$HOME/.config/khaos/agents.env" ]; then
  # shellcheck source=/dev/null
  . "$HOME/.config/khaos/agents.env"
fi
