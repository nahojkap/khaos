#!/usr/bin/env bash
# tests/agents.sh — node tags and agent credentials (docs/adr/0005,
# docs/specs/agent-credentials.md: the tests of its §9, numbered as there).
#
# For the dev container's sandbox only (run by 'make demo' and 'make demo-agents'): it
# restarts the node manager, applies the controller, adds and removes the nodes ta, tb,
# tc and td, and deletes $STATE_DIR/agents. Needs CONF (the dev conf) and KEY (a private
# SSH key with KEY.pub next to it). Every check fails loudly; "refused" means a non-zero
# exit with the expected message, and — where a node is named — that node unchanged.
# shellcheck disable=SC2016  # '...' code runs in an inner shell: its $1 and ${...} expand there
set -euo pipefail
cd "$(dirname "$0")/.."
: "${CONF:?CONF must point at the dev conf}" "${KEY:?KEY must be an SSH private key}"
STATE=$(bash -c '. "$1" && echo "$STATE_DIR"' _ "$CONF")
AGENTS=$STATE/agents
NODES=(ta tb tc td te)
# fake credentials of the right shape (never sent anywhere)
CLAUDE=sk-ant-oat01-$(head -c 24 /dev/urandom | base64 | tr -dc A-Za-z0-9)
CLAUDE2=sk-ant-api03-$(head -c 24 /dev/urandom | base64 | tr -dc A-Za-z0-9)
COPILOT=github_pat_$(head -c 24 /dev/urandom | base64 | tr -dc A-Za-z0-9)
CODEX=sk-proj-$(head -c 24 /dev/urandom | base64 | tr -dc A-Za-z0-9)
GEMINI=AIza$(head -c 24 /dev/urandom | base64 | tr -dc A-Za-z0-9)

# shellcheck source=tests/lib.sh
. tests/lib.sh
cleanup() {
  local n
  for n in "${NODES[@]}"; do kn node remove "$n" --purge >/dev/null 2>&1 || true; done
  sudo rm -rf "$AGENTS"
}
kset()  { local v=$1; shift; printf '%s\n' "$v" | kn agent set "$@" --value-file -; }   # kset VALUE PROVIDER [opts]
ckset() { local v=$1; shift; printf '%s\n' "$v" | docker exec -i -u admin ctl khaos-nodes agent set "$@" --value-file -; }
envof() { docker exec -u admin "$1" bash -lc "printf %s \"\${$2:-}\""; }   # envof NODE VAR, in a login shell
codex_status() { docker exec -u admin "$1" sh -c 'umask 022; codex login status 2>&1' || true; }   # as in a login shell
has_file() { docker exec -u admin "$1" test -f /home/admin/.config/khaos/agents.env; }

step "set-up: a clean slate, the node manager and the controller"
cleanup
kn manager start --key-file "$KEY.pub" >/dev/null
kn controller start --key-file "$KEY.pub" >/dev/null
ctl_key
for _ in $(seq 1 20); do ckn node list >/dev/null 2>&1 && break; sleep 1; done

# --------------------------------------------------------------------- tags --
step "1. node add --tag: checked, sorted, no duplicates; in node info and node list"
add ta --tag web,db --tag web
eq "$(lbl ta khaos.tags)" "db,web" "label"
kn node info ta | matches -x 'tags:      db, web' || { kn node info ta; fail "node info: tags"; }
kn node info ta --machine | matches -x 'tags=db,web' || fail "node info --machine: tags"
kn node list | matches -E '^ta +khaos .* admin +- +db,web +running$' || { kn node list; fail "node list: tags"; }
add tb
eq "$(lbl tb khaos.tags)" "" "no tags: no label value"
kn node list | matches -E '^tb +khaos .* admin +- +- +running$' || { kn node list; fail "node list: no tags"; }
kn node info tb --machine | matches -x 'tags=' || fail "node info --machine: empty tags"

step "2. bad tags are refused before anything changes"
for t in Web a_b -a a- '' ',' 'a,' ',a' 'a,,b' 'a b' "$(printf 'a%.0s' {1..64})"; do
  unchanged ta "invalid tag" kn node add ta --replace --tag "$t"
done
many=$(seq -s, -f 't%g' 1 17)
unchanged ta "17 tags — at most 16 per node" kn node add ta --replace --tag "$many"
unchanged ta "--tag and --no-tags can't be used together" kn node add ta --replace --tag x --no-tags
unchanged ta "--tag and --no-tags can't be used together" kn node add ta --replace --no-tags --tag x
refused "--no-tags only with --replace" kn node add tc --key-file "$KEY.pub" --no-tags
gone tc

step "3. --replace keeps the tags unless given; --tag replaces them; --no-tags clears them"
add ta --replace
eq "$(lbl ta khaos.tags)" "db,web" "kept"
add ta --replace --tag api
eq "$(lbl ta khaos.tags)" "api" "replaced"
add ta --replace --no-tags
eq "$(lbl ta khaos.tags)" "" "cleared"
add ta --replace --tag web,db

step "4. tags from a remote caller (ctl, through the node manager)"
ckn node add tc --key-file /home/admin/.ssh/id_ed25519.pub --tag web >/dev/null
eq "$(lbl tc khaos.tags)" "web" "remote --tag"
ckn node add tc --replace --no-tags >/dev/null
eq "$(lbl tc khaos.tags)" "" "remote --no-tags"

# ------------------------------------------------------------ agent: store --
step "5. agent set claude: stored root-only; every node gets it but the --agents none one"
kn node remove tc --purge >/dev/null
add tc --agents none
add td --agents gemini,claude --tag web
eq "$(lbl td khaos.agents)" "claude,gemini" "--agents: sorted"
eq "$(lbl tb khaos.agents)" "all" "default: all"
kn node info tc | matches -x 'agents:    none  (agent credentials it gets: '"'agent list'"')' || { kn node info tc; fail "node info: agents"; }
kn node info td --machine | matches -x 'agents=claude,gemini' || fail "node info --machine: agents"
out=$(kset "$CLAUDE" claude)
grep -qF "$CLAUDE" <<<"$out" && fail "agent set printed the value"
grep -q 'claude stored on host 1 (CLAUDE_CODE_OAUTH_TOKEN' <<<"$out" || { echo "$out"; fail "agent set: output"; }
eq "$(sudo stat -c '%a %U' "$AGENTS" "$AGENTS/claude" | tr '\n' ' ')" "700 root 600 root " "store layout"
eq "$(sudo cat "$AGENTS/claude")" "CLAUDE_CODE_OAUTH_TOKEN=$CLAUDE" "store content"
for n in ta tb td; do eq "$(envof "$n" CLAUDE_CODE_OAUTH_TOKEN)" "$CLAUDE" "$n's login shell"; done
eq "$(envof tc CLAUDE_CODE_OAUTH_TOKEN)" "" "tc: --agents none"
has_file tc && fail "tc has an agents.env"
eq "$(docker exec ta stat -c '%a %U' /home/admin/.config/khaos/agents.env)" "600 admin" "the node's file"
eq "$(run ta 'printf %s "${CLAUDE_CODE_OAUTH_TOKEN:-}"')" "" "not in a non-login shell"

step "6. the value is never shown: not in docker inspect, the audit log or agent list"
for n in ta tb tc td nodemgr; do
  docker inspect "$n" | matches -F "$CLAUDE" && fail "$n: value in docker inspect"
done
kn manager logs 99999 | matches -F "$CLAUDE" && fail "value in the audit log"
kn manager logs 99999 | matches -F 'agent set claude --value \<redacted\>' || fail "audit log: no redacted agent set"
list=$(kn agent list)
grep -qF "$CLAUDE" <<<"$list" && fail "agent list shows the value"
fp=$(printf %s "$CLAUDE" | sha256sum | cut -c1-12)
grep -Eq "^claude +CLAUDE_CODE_OAUTH_TOKEN +$fp +[0-9T:+-]+ +host:" <<<"$list" || { echo "$list"; fail "agent list: claude"; }
grep -Eq '^ta +all +claude$' <<<"$list" || { echo "$list"; fail "agent list: ta"; }
grep -Eq '^tc +none +-$' <<<"$list" || { echo "$list"; fail "agent list: tc"; }

step "7. agent set --tag/--applies-to: the provider's scope, kept — every push follows it"
kset "$COPILOT" copilot --tag web >/dev/null
eq "$(envof ta COPILOT_GITHUB_TOKEN)" "$COPILOT" "ta: tagged web"
eq "$(envof tb COPILOT_GITHUB_TOKEN)" "" "tb: not tagged web"
eq "$(envof td COPILOT_GITHUB_TOKEN)" "" "td: --agents claude,gemini"
kset "$CODEX" codex --applies-to 't[bc]' >/dev/null
eq "$(envof tb OPENAI_API_KEY)" "$CODEX" "tb: matches"
eq "$(docker exec tb sh -c 'find /home/admin/.codex ! -type l -perm /go+w | wc -l')" 0 "tb: nothing in ~/.codex writable by others"
codex_status tb | matches 'API key configured' || fail "tb: codex isn't logged in"
codex_status ta | matches 'Not logged in' || fail "ta: codex logged in"
eq "$(envof ta OPENAI_API_KEY)" "" "ta: doesn't match"
has_file tc && fail "tc (--agents none) got a file"
kset "$GEMINI" gemini --tag web --applies-to 'td|tb' >/dev/null
eq "$(envof td GEMINI_API_KEY)" "$GEMINI" "td: tagged web and matches"
eq "$(envof ta GEMINI_API_KEY)" "" "ta: tagged web, doesn't match"
eq "$(envof tb GEMINI_API_KEY)" "" "tb: matches, not tagged web"
kn agent push >/dev/null
eq "$(envof tb COPILOT_GITHUB_TOKEN)$(envof ta OPENAI_API_KEY)$(envof ta GEMINI_API_KEY)" "" "push keeps to the scopes"
list=$(kn agent list)
grep -Eq '^copilot .* nodes tagged web$' <<<"$list" || { echo "$list"; fail "agent list: copilot's scope"; }
grep -Eq '^codex .* nodes matching "t\[bc\]"$' <<<"$list" || { echo "$list"; fail "agent list: codex's scope"; }
grep -Eq '^gemini .* nodes tagged web and matching "td\|tb"$' <<<"$list" || { echo "$list"; fail "agent list: gemini's scope"; }
grep -Eq '^claude .* every node$' <<<"$list" || { echo "$list"; fail "agent list: claude's scope"; }
for l in 'ta +all +claude copilot' 'tb +all +claude codex' 'tc +none +-' 'td +claude,gemini +claude gemini'; do
  grep -Eq "^$l\$" <<<"$list" || { echo "$list"; fail "agent list: no line '$l'"; }
done
kn agent push --applies-to 't' | matches -x '  (no khaos nodes matching "t")' || fail "push: a full match, and said so"
refused "not a valid regular expression" kn agent push --applies-to 'a('
refused "a regular expression of 1-256 characters" kn agent push --applies-to "$(printf 'a%.0s' {1..257})"
refused "not a valid regular expression" kset "$CODEX" codex --applies-to '('
refused "invalid tag 'Web'" kn agent push --tag Web
refused "--tag: once" kn agent push --tag a --tag b
refused "unknown option '--all'" kn agent push --all

step "8. agent set again: a new scope (no options: every node) — nodes out of it lose it"
kset "$COPILOT" copilot >/dev/null
eq "$(envof tb COPILOT_GITHUB_TOKEN)" "$COPILOT" "tb: every node now"
kset "$COPILOT" copilot --applies-to ta >/dev/null
eq "$(envof tb COPILOT_GITHUB_TOKEN)" "" "tb: out of the scope again"
eq "$(envof ta COPILOT_GITHUB_TOKEN)" "$COPILOT" "ta"

step "9. bad values and providers are refused, and the store is unchanged"
before=$(sudo sha256sum "$AGENTS"/claude "$AGENTS"/copilot)
refused "claude: not a token from 'claude setup-token'" kset "nope-1234567890" claude
refused "that doesn't look like a token or key" kset "sk-ant-oat01 with spaces" claude
refused "that doesn't look like a token or key" kset "short" claude
refused "that doesn't look like a token or key" kset "sk-ant-oat01-a'b" claude
refused "classic tokens (ghp_...) don't work" kset "ghp_abcdefghijklmnop" copilot
refused "codex: an OpenAI API key has only letters, digits, - and _" kset "sk-proj.abcdefghij" codex
refused "unknown provider 'openai'" kset "$CODEX" openai
refused "no value" kset "" claude
refused "can't read /nonexistent" kn agent set claude --value-file /nonexistent
refused "no terminal for the prompt" sh -c 'sudo env CONF="$1" setsid ./khaos-nodes.sh agent set claude </dev/null' _ "$CONF"
eq "$(sudo sha256sum "$AGENTS"/claude "$AGENTS"/copilot)" "$before" "store unchanged"
out=$(kn agent set claude --value "$CLAUDE" 2>&1 || true)
grep -q -- "--value on the command line ends up in your shell history" <<<"$out" || { echo "$out"; fail "no --value warning"; }

step "10. a stopped node is skipped (said so, non-zero): it keeps its last file until a push"
docker stop tb >/dev/null
out=$(kset "$CLAUDE2" claude 2>&1) && fail "agent set with a stopped node: exit 0"
grep -qx '  tb: not running — skipped' <<<"$out" || { echo "$out"; fail "set: tb skipped"; }
grep -q 'claude stored on host 1 (ANTHROPIC_API_KEY' <<<"$out" || { echo "$out"; fail "an API key goes to ANTHROPIC_API_KEY"; }
kn agent list | matches -E '^tb +all +claude\(old\) codex$' || { kn agent list; fail "agent list: tb (old)"; }
docker start tb >/dev/null
eq "$(envof tb CLAUDE_CODE_OAUTH_TOKEN)" "$CLAUDE" "tb kept its file"
eq "$(envof ta ANTHROPIC_API_KEY)$(envof ta CLAUDE_CODE_OAUTH_TOKEN)" "$CLAUDE2" "ta: the key, not the old token"
kn agent push --applies-to tb >/dev/null
eq "$(envof tb ANTHROPIC_API_KEY)$(envof tb CLAUDE_CODE_OAUTH_TOKEN)" "$CLAUDE2" "tb after push"
kn agent list | matches -E '^tb +all +claude codex$' || { kn agent list; fail "agent list: tb up to date"; }

step "11. node add: a new node gets them at once; --replace keeps --agents; --agents none removes them"
out=$(kn node add te --key-file "$KEY.pub" --tag web)
grep -qx '  te: claude' <<<"$out" || { echo "$out"; fail "node add: te"; }
eq "$(envof te ANTHROPIC_API_KEY)" "$CLAUDE2" "te"
add td --replace
eq "$(lbl td khaos.agents)" "claude,gemini" "kept"
eq "$(envof td COPILOT_GITHUB_TOKEN)" "" "td still without copilot"
add te --replace --agents none
eq "$(lbl te khaos.agents)" "none" "--agents none"
has_file te && fail "te: --agents none kept the file"
add te --replace --agents all
eq "$(envof te ANTHROPIC_API_KEY)" "$CLAUDE2" "te: all again"
kn node add te --replace --no-tags | matches -x '  te: claude' || fail "te: no tags"
for a in '' bogus all,claude 'claude,' ',claude' none,claude; do
  unchanged te "--agents" kn node add te --replace --agents "$a"
done

step "12. agent remove: gone from the store and from every node"
kn agent remove codex >/dev/null
sudo test ! -e "$AGENTS/codex" || fail "codex still stored"
for n in ta tb td te; do eq "$(envof "$n" OPENAI_API_KEY)" "" "$n: codex removed"; done
codex_status tb | matches 'Not logged in' || fail "tb: codex still logged in"
refused "no codex credentials stored" kn agent remove codex
refused "unknown option '--tag'" kn agent remove claude --tag web
refused "unknown provider 'x'" kn agent remove x

step "13. agent clear: the file goes from the picked nodes (the store stays)"
kn agent clear --applies-to ta >/dev/null
has_file ta && fail "ta: still has its file"
has_file tb || fail "tb: lost its file"
kn agent list | matches -E '^ta +all +claude\(missing\) copilot\(missing\)$' || { kn agent list; fail "agent list: ta cleared"; }
sudo test -f "$AGENTS/claude" || fail "clear changed the store"

step "14. remote (ctl, through the node manager): set, list, push; the gate's limits"
ckset "$GEMINI" gemini --applies-to 'ta|td' >/dev/null
eq "$(envof ta GEMINI_API_KEY)" "$GEMINI" "remote set"
eq "$(envof td GEMINI_API_KEY)" "$GEMINI" "remote set: td"
kn agent list | matches -E '^gemini +GEMINI_API_KEY +[0-9a-f]{12} +[^ ]+ +10\.21\.1\.3 SHA256:' \
  || { kn agent list; fail "by: ctl's address and key"; }
ckn agent list | matches -E '^ta ' || fail "remote list"
ckn agent push --tag web >/dev/null
kn manager logs 99999 | matches -F "$GEMINI" && fail "value in the audit log (remote)"
refused "--value-file must be resolved on the client" raw agent set gemini --value-file /etc/passwd
refused "agent: --value more than once" raw agent set gemini --value "$GEMINI" --value "$GEMINI"
refused "agent: set, remove, list, push or clear" raw agent share gemini --to 2
refused "agent set: missing provider" raw agent set --value "$GEMINI"
refused "agent list takes no arguments" raw agent list x
refused "--value is read by the node manager's gate" mgr_fn 'cmd_agent set gemini --value x'
refused "'agent login' runs on the host itself" ckn agent login claude

step "15. node remove --purge drops the node's record"
sudo test -f "$AGENTS/nodes/tb" || fail "no record for tb"
kn node remove tb --purge >/dev/null
sudo test ! -e "$AGENTS/nodes/tb" || fail "record kept after --purge"

step "16. agent login: refused without a terminal, for other providers, for this host, remotely"
refused "agent login: only claude" kn agent login copilot
refused "agent login needs a terminal" kn agent login claude </dev/null
refused "--to: 1 is this host" kn agent login claude --to 1
refused "--to: host ids" kn agent login claude --to 2,x
refused "unknown option '--value'" kn agent login claude --value "$CLAUDE"
refused "agent: set, remove, list, push or clear" raw agent login-create claude
refused "agent: set, remove, list, push or clear" raw agent login-done
refused "agent login: only on the host itself" mgr_fn 'cmd_agent login-create claude'
refused "'agent share' runs on the host itself" ckn agent share claude --to 2
refused "agent share: --to ID" kn agent share claude
refused "--to: 1 is this host" kn agent share claude --to 1
refused "no codex credentials stored on this host" kn agent share codex --to 2

step "17. the login container: khaos-node's claude, on khaos with the proxy; no mounts, read-only, no capabilities"
kn agent login-create claude >/dev/null
eq "$(docker inspect -f '{{.Config.User}}|{{json .Config.Entrypoint}}|{{json .Config.Cmd}}|{{.HostConfig.ReadonlyRootfs}}|{{json .HostConfig.CapDrop}}|{{json .HostConfig.SecurityOpt}}|{{.Config.Tty}}|{{.Config.OpenStdin}}|{{index .Config.Labels "khaos.node"}}|{{.HostConfig.Privileged}}' khaos-agent-login)" \
  '1000:1000|["/usr/local/bin/claude"]|["setup-token"]|true|["ALL"]|["no-new-privileges"]|true|true|login|false' "its settings"
eq "$(docker inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}|{{json .HostConfig.Binds}}|{{range .Mounts}}{{.Type}}:{{.Destination}} {{end}}' khaos-agent-login)" \
  'khaos |null|volume:/etc/ssh/keys ' "network and mounts (only the image's own anonymous volume)"
docker inspect -f '{{json .Config.Env}}' khaos-agent-login | matches -F '"HTTPS_PROXY=http://10.20.0.10:3128"' || fail "no proxy"
kn agent login-done
gone khaos-agent-login
docker run -d --name khaos-agent-login alpine:3 sleep 60 >/dev/null
refused "isn't the login container; not touching it" kn agent login-create claude
docker rm -f khaos-agent-login >/dev/null

step "18. agent login on a terminal (a stand-in claude that prints a token): stored, pushed, container gone"
# the stand-in is khaos-node:latest for a moment (the manager's NODE_IMAGE); the real one
# waits under another tag (an untagged image may be gone at once)
docker tag khaos-node:latest khaos-node:agents-test-orig
restore() { docker tag khaos-node:agents-test-orig khaos-node:latest && docker rmi khaos-node:agents-test-orig >/dev/null; }
trap restore EXIT
printf '%s\n' 'FROM khaos-node:latest' \
  "RUN printf '#!/bin/sh\\necho \"args: \$*\"; echo \"uid: \$(id -u)\"; echo \"proxy: \$HTTPS_PROXY\"; echo token follows\\n' >/usr/local/bin/claude" \
  | docker build -q -t khaos-node:latest - >/dev/null
out=$( (sleep 8; printf '%s\n' "$CLAUDE") | script -qec "sudo env CONF=$CONF ./khaos-nodes.sh agent login claude --applies-to ta" /dev/null | tr -d '\r')
restore; trap - EXIT
for l in 'args: setup-token' 'uid: 1000' 'proxy: http://10.20.0.10:3128' "claude stored on host 1 (CLAUDE_CODE_OAUTH_TOKEN" '  ta: claude'; do
  grep -qF -- "$l" <<<"$out" || { echo "$out"; fail "agent login: no '$l'"; }
done
grep -qF -- "$CLAUDE" <<<"$out" && { echo "$out"; fail "the token was echoed"; }
gone khaos-agent-login
eq "$(envof ta CLAUDE_CODE_OAUTH_TOKEN)" "$CLAUDE" "ta got the token"
kn agent list | matches -E '^claude .* nodes matching "ta"$' || { kn agent list; fail "scope from agent login"; }

step "clean-up"
cleanup
echo "agents: all checks passed"
