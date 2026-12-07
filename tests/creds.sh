#!/usr/bin/env bash
# tests/creds.sh — node tags and credentials
# (docs/specs/credentials.md: the tests of its §9, numbered as there).
#
# For the dev container's sandbox only (run by 'make demo' and 'make suite'): it
# restarts the node manager, applies the controller, adds and removes the nodes ta, tb,
# tc and td, and deletes $STATE_DIR/creds. Needs CONF (the dev conf) and KEY (a private
# SSH key with KEY.pub next to it). Every check fails loudly; "refused" means a non-zero
# exit with the expected message, and — where a node is named — that node unchanged.
# shellcheck disable=SC2016  # '...' code runs in an inner shell: its $1 and ${...} expand there
set -euo pipefail
cd "$(dirname "$0")/.."
: "${CONF:?CONF must point at the dev conf}" "${KEY:?KEY must be an SSH private key}"
STATE=$(bash -c '. "$1" && echo "$STATE_DIR"' _ "$CONF")
CREDS=$STATE/creds
NODES=(ta tb tc td te)
# fake credentials of the right shape (never sent anywhere)
CLAUDE=sk-ant-oat01-$(head -c 24 /dev/urandom | base64 | tr -dc A-Za-z0-9)
CLAUDE2=sk-ant-api03-$(head -c 24 /dev/urandom | base64 | tr -dc A-Za-z0-9)
COPILOT=github_pat_$(head -c 24 /dev/urandom | base64 | tr -dc A-Za-z0-9)
CODEX=sk-proj-$(head -c 24 /dev/urandom | base64 | tr -dc A-Za-z0-9)
GEMINI=AIza$(head -c 24 /dev/urandom | base64 | tr -dc A-Za-z0-9)
GITHUB=github_pat_$(head -c 24 /dev/urandom | base64 | tr -dc A-Za-z0-9)
GITHUB2=gho_$(head -c 24 /dev/urandom | base64 | tr -dc A-Za-z0-9)

# shellcheck source=tests/lib.sh
. tests/lib.sh
cleanup() {
  local n
  for n in "${NODES[@]}"; do kn node remove "$n" --purge >/dev/null 2>&1 || true; done
  sudo rm -rf "$CREDS"
}
kset()  { local v=$1; shift; printf '%s\n' "$v" | kn cred set "$@" --value-file -; }   # kset VALUE PROVIDER [opts]
ckset() { local v=$1; shift; printf '%s\n' "$v" | docker exec -i -u admin ctl khaos cred set "$@" --value-file -; }
envof() { docker exec -u admin "$1" bash -lc "printf %s \"\${$2:-}\""; }   # envof NODE VAR, in a login shell
codex_status() { docker exec -u admin "$1" sh -c 'umask 022; codex login status 2>&1' || true; }   # as in a login shell
has_file() { docker exec -u admin "$1" test -f /home/admin/.config/khaos/creds.env; }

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

# ------------------------------------------------------------- cred: store --
step "5. cred set claude: stored root-only; every node gets it but the --creds none one"
log0=$(log_lines)   # the audit log before this step: older lines can't pass step 6
kn node remove tc --purge >/dev/null
add tc --creds none
add td --creds gemini,claude --tag web
eq "$(lbl td khaos.creds)" "claude,gemini" "--creds: sorted"
eq "$(lbl tb khaos.creds)" "all" "default: all"
kn node info tc | matches -x 'creds:     none  (credentials it gets: '"'cred list'"')' || { kn node info tc; fail "node info: creds"; }
kn node info td --machine | matches -x 'creds=claude,gemini' || fail "node info --machine: creds"
# td has claude settings of its own already: kept
docker exec -u admin td sh -c 'printf %s "{\"theme\":\"light\",\"numStartups\":3}" >/home/admin/.claude.json'
out=$(kset "$CLAUDE" claude 2>&1)
grep -qF "$CLAUDE" <<<"$out" && fail "cred set printed the value"
grep -q 'claude stored on host 1 (CLAUDE_CODE_OAUTH_TOKEN' <<<"$out" || { echo "$out"; fail "cred set: output"; }
eq "$(sudo stat -c '%a %U' "$CREDS" "$CREDS/claude" | tr '\n' ' ')" "700 root 600 root " "store layout"
eq "$(sudo cat "$CREDS/claude")" "CLAUDE_CODE_OAUTH_TOKEN=$CLAUDE" "store content"
for n in ta tb td; do eq "$(envof "$n" CLAUDE_CODE_OAUTH_TOKEN)" "$CLAUDE" "$n's login shell"; done
eq "$(envof tc CLAUDE_CODE_OAUTH_TOKEN)" "" "tc: --creds none"
has_file tc && fail "tc has an creds.env"
eq "$(docker exec ta stat -c '%a %U' /home/admin/.config/khaos/creds.env)" "600 admin" "the node's file"
eq "$(run ta 'printf %s "${CLAUDE_CODE_OAUTH_TOKEN:-}"')" "" "not in a non-login shell"
# claude's first start answered: onboarding, a theme, /workspace trusted; only where it gets claude
cj() { docker exec -u admin "$1" node -e 'const c = require("/home/admin/.claude.json"); console.log([c.hasCompletedOnboarding, c.theme, c.projects["/workspace"].hasTrustDialogAccepted, c.numStartups ?? "-"].join(" "))'; }
eq "$(cj ta)" "true dark true -" "ta: ~/.claude.json"
eq "$(cj td)" "true light true 3" "td: its own theme and settings kept"
eq "$(docker exec ta stat -c '%a %U' /home/admin/.claude.json)" "600 admin" "ta: ~/.claude.json's mode"
docker exec tc test -e /home/admin/.claude.json && fail "tc (--creds none) has a ~/.claude.json"

step "6. the value is never shown: not in docker inspect, the audit log or cred list"
for n in ta tb tc td nodemgr; do
  docker inspect "$n" | matches -F "$CLAUDE" && fail "$n: value in docker inspect"
done
kn manager logs 99999 | matches -F "$CLAUDE" && fail "value in the audit log"
kn manager logs 99999 | tail -n +$((log0 + 1)) | matches -F 'cred set claude --value <redacted>' \
  || fail "audit log: no redacted cred set"
list=$(kn cred list)
grep -qF "$CLAUDE" <<<"$list" && fail "cred list shows the value"
fp=$(printf %s "$CLAUDE" | sha256sum | cut -c1-12)
grep -Eq "^claude +CLAUDE_CODE_OAUTH_TOKEN +$fp +[0-9T:+-]+ +host:" <<<"$list" || { echo "$list"; fail "cred list: claude"; }
grep -Eq '^ta +all +claude$' <<<"$list" || { echo "$list"; fail "cred list: ta"; }
grep -Eq '^tc +none +-$' <<<"$list" || { echo "$list"; fail "cred list: tc"; }

step "7. cred set --tag/--nodes: the provider's scope, kept — every push follows it"
kset "$COPILOT" copilot --tag web >/dev/null
eq "$(envof ta COPILOT_GITHUB_TOKEN)" "$COPILOT" "ta: tagged web"
eq "$(envof tb COPILOT_GITHUB_TOKEN)" "" "tb: not tagged web"
eq "$(envof td COPILOT_GITHUB_TOKEN)" "" "td: --creds claude,gemini"
kset "$CODEX" codex --nodes tb,tc >/dev/null
eq "$(envof tb OPENAI_API_KEY)" "$CODEX" "tb: matches"
eq "$(docker exec tb sh -c 'find /home/admin/.codex ! -type l -perm /go+w | wc -l')" 0 "tb: nothing in ~/.codex writable by others"
codex_status tb | matches 'API key configured' || fail "tb: codex isn't logged in"
codex_status ta | matches 'Not logged in' || fail "ta: codex logged in"
eq "$(envof ta OPENAI_API_KEY)" "" "ta: doesn't match"
has_file tc && fail "tc (--creds none) got a file"
kset "$GEMINI" gemini --tag web --nodes td,tb >/dev/null
eq "$(envof td GEMINI_API_KEY)" "$GEMINI" "td: tagged web and matches"
eq "$(envof ta GEMINI_API_KEY)" "" "ta: tagged web, doesn't match"
eq "$(envof tb GEMINI_API_KEY)" "" "tb: matches, not tagged web"
kn cred push >/dev/null
eq "$(envof tb COPILOT_GITHUB_TOKEN)$(envof ta OPENAI_API_KEY)$(envof ta GEMINI_API_KEY)" "" "push keeps to the scopes"
list=$(kn cred list)
grep -Eq '^copilot .* nodes tagged web$' <<<"$list" || { echo "$list"; fail "cred list: copilot's scope"; }
grep -Eq '^codex .* nodes named tb or tc$' <<<"$list" || { echo "$list"; fail "cred list: codex's scope"; }
grep -Eq '^gemini .* nodes tagged web and named td or tb$' <<<"$list" || { echo "$list"; fail "cred list: gemini's scope"; }
grep -Eq '^claude .* every node$' <<<"$list" || { echo "$list"; fail "cred list: claude's scope"; }
for l in 'ta +all +claude copilot' 'tb +all +claude codex' 'tc +none +-' 'td +claude,gemini +claude gemini'; do
  grep -Eq "^$l\$" <<<"$list" || { echo "$list"; fail "cred list: no line '$l'"; }
done
kn cred push --nodes t | matches -x '  (no khaos nodes named t)' || fail "push: a whole name, and said so"
eq "$(kn cred push --nodes 't?' | sed -n 's/^  \([a-z0-9-]*\):.*/\1/p' | paste -sd,)" "ta,tb,tc,td" "push --nodes 't?': a glob"
eq "$(kn cred push --nodes 'x*,tb,*c' | sed -n 's/^  \([a-z0-9-]*\):.*/\1/p' | paste -sd,)" "tb,tc" "push --nodes: any of a list of names and globs"
for v in 'a(' 'A' 'a_b' 't[a]' 'a b' '' ',' 'a,' ',a' 'a,,b' "$(printf 'a%.0s' {1..64})"; do
  refused "--nodes: node names or globs" kn cred push --nodes "$v"
done
refused "--nodes: at most 32" kn cred push --nodes "$(seq -s, -f 'n%g' 1 33)"
refused "--nodes given twice" kn cred push --nodes ta --nodes tb
refused "--nodes: node names or globs" kset "$CODEX" codex --nodes '('
refused "unknown option '--applies-to'" kn cred push --applies-to ta
refused "invalid tag 'Web'" kn cred push --tag Web
refused "--tag given twice" kn cred push --tag a --tag b
refused "unknown option '--all'" kn cred push --all

step "8. cred set again: a new scope (no options: every node) — nodes out of it lose it"
kset "$COPILOT" copilot >/dev/null
eq "$(envof tb COPILOT_GITHUB_TOKEN)" "$COPILOT" "tb: every node now"
kset "$COPILOT" copilot --nodes ta >/dev/null
eq "$(envof tb COPILOT_GITHUB_TOKEN)" "" "tb: out of the scope again"
eq "$(envof ta COPILOT_GITHUB_TOKEN)" "$COPILOT" "ta"

step "9. bad values and providers are refused, and the store is unchanged"
before=$(sudo sha256sum "$CREDS"/claude "$CREDS"/copilot)
refused "claude: not a token from 'claude setup-token'" kset "nope-1234567890" claude
refused "that doesn't look like a token or key: it has a character that isn't allowed" kset 'sk-ant-oat01-a$b' claude
refused "that doesn't look like a token or key: 5 characters" kset "short" claude
refused "claude: that's the sign-in code from the browser (CODE#STATE), not the token" kset "wTgXZRGbAENVqXQL#QqwYkm0-CHqG6il" claude
refused "that doesn't look like a token or key: it has a character that isn't allowed" kset "sk-ant-oat01-a'b" claude
refused "classic tokens (ghp_...) don't work" kset "ghp_abcdefghijklmnop" copilot
refused "codex: an OpenAI API key has only letters, digits, - and _" kset "sk-proj.abcdefghij" codex
refused "unknown provider 'openai'" kset "$CODEX" openai
refused "no value" kset "" claude
refused "can't read /nonexistent" kn cred set claude --value-file /nonexistent
refused "cred set: no terminal to ask on" sh -c 'sudo env CONF="$1" setsid ./bin/khaos cred set claude </dev/null' _ "$CONF"
refused "cred set: unknown option '--value'" kn cred set claude --value "$CLAUDE"   # never on a command line
eq "$(sudo sha256sum "$CREDS"/claude "$CREDS"/copilot)" "$before" "store unchanged"

step "9b. a token as copied (wrapped over lines, padded with spaces, in paste markers): stored whole"
kset $'\e[200~'"${CLAUDE:0:20}   "$'\r\n'"   ${CLAUDE:20}"$'\e[201~' claude >/dev/null
eq "$(envof ta CLAUDE_CODE_OAUTH_TOKEN)" "$CLAUDE" "ta: the token, joined"
eq "$(envof tb CLAUDE_CODE_OAUTH_TOKEN)" "$CLAUDE" "tb: the token, joined"

step "10. a stopped node is skipped (said so, non-zero): it keeps its last file until a push"
docker stop tb >/dev/null
out=$(kset "$CLAUDE2" claude 2>&1) && fail "cred set with a stopped node: exit 0"
grep -qx '  tb: not running — skipped' <<<"$out" || { echo "$out"; fail "set: tb skipped"; }
grep -q 'claude stored on host 1 (ANTHROPIC_API_KEY' <<<"$out" || { echo "$out"; fail "an API key goes to ANTHROPIC_API_KEY"; }
kn cred list | matches -E '^tb +all +claude\(old\) codex$' || { kn cred list; fail "cred list: tb (old)"; }
docker start tb >/dev/null
eq "$(envof tb CLAUDE_CODE_OAUTH_TOKEN)" "$CLAUDE" "tb kept its file"
eq "$(envof ta ANTHROPIC_API_KEY)$(envof ta CLAUDE_CODE_OAUTH_TOKEN)" "$CLAUDE2" "ta: the key, not the old token"
kn cred push --nodes tb >/dev/null
eq "$(envof tb ANTHROPIC_API_KEY)$(envof tb CLAUDE_CODE_OAUTH_TOKEN)" "$CLAUDE2" "tb after push"
kn cred list | matches -E '^tb +all +claude codex$' || { kn cred list; fail "cred list: tb up to date"; }

step "11. node add: a new node gets them at once; --replace keeps --creds; --creds none removes them"
out=$(kn node add te --key-file "$KEY.pub" --tag web)
grep -qx '  te: claude' <<<"$out" || { echo "$out"; fail "node add: te"; }
eq "$(envof te ANTHROPIC_API_KEY)" "$CLAUDE2" "te"
add td --replace
eq "$(lbl td khaos.creds)" "claude,gemini" "kept"
eq "$(envof td COPILOT_GITHUB_TOKEN)" "" "td still without copilot"
add te --replace --creds none
eq "$(lbl te khaos.creds)" "none" "--creds none"
has_file te && fail "te: --creds none kept the file"
add te --replace --creds all
eq "$(envof te ANTHROPIC_API_KEY)" "$CLAUDE2" "te: all again"
kn node add te --replace --no-tags | matches -x '  te: claude' || fail "te: no tags"
for a in '' bogus all,claude 'claude,' ',claude' none,claude; do
  unchanged te "--creds" kn node add te --replace --creds "$a"
done

step "12. cred remove: gone from the store and from every node"
kn cred remove codex >/dev/null
sudo test ! -e "$CREDS/codex" || fail "codex still stored"
for n in ta tb td te; do eq "$(envof "$n" OPENAI_API_KEY)" "" "$n: codex removed"; done
codex_status tb | matches 'Not logged in' || fail "tb: codex still logged in"
refused "no codex credentials stored" kn cred remove codex
refused "unknown option '--tag'" kn cred remove claude --tag web
refused "unknown provider 'x'" kn cred remove x

step "13. cred clear: the file goes from the picked nodes (the store stays)"
kn cred clear --nodes ta >/dev/null
has_file ta && fail "ta: still has its file"
has_file tb || fail "tb: lost its file"
kn cred list | matches -E '^ta +all +claude\(missing\) copilot\(missing\)$' || { kn cred list; fail "cred list: ta cleared"; }
sudo test -f "$CREDS/claude" || fail "clear changed the store"

step "14. remote (ctl, through the node manager): set, list, push; the gate's limits"
ckset "$GEMINI" gemini --nodes ta,td >/dev/null
eq "$(envof ta GEMINI_API_KEY)" "$GEMINI" "remote set"
eq "$(envof td GEMINI_API_KEY)" "$GEMINI" "remote set: td"
kn cred list | matches -E '^gemini +GEMINI_API_KEY +[0-9a-f]{12} +[^ ]+ +10\.21\.1\.3 SHA256:' \
  || { kn cred list; fail "by: ctl's address and key"; }
ckn cred list | matches -E '^ta ' || fail "remote list"
ckn cred push --tag web >/dev/null
kn manager logs 99999 | matches -F "$GEMINI" && fail "value in the audit log (remote)"
refused "--value-file must be resolved on the client" raw cred set gemini --value-file /etc/passwd
refused "cred: --value more than once" raw cred set gemini --value "$GEMINI" --value "$GEMINI"
refused "cred: set, remove, list, push or clear" raw cred share gemini --to 2
refused "cred set: missing provider" raw cred set --value "$GEMINI"
refused "cred list takes no arguments" raw cred list x
refused "'cred login' runs on the host itself" ckn cred login claude

step "15. node remove --purge drops the node's record"
sudo test -f "$CREDS/nodes/tb" || fail "no record for tb"
kn node remove tb --purge >/dev/null
sudo test ! -e "$CREDS/nodes/tb" || fail "record kept after --purge"

step "16. cred login: refused without a terminal, for other providers, for this host, remotely"
refused "cred login: only claude" kn cred login copilot
refused "cred login needs a terminal" kn cred login claude </dev/null
refused "--to: 1 is this host" kn cred login claude --to 1
refused "--to: host ids" kn cred login claude --to 2,x
refused "unknown option '--value'" kn cred login claude --value "$CLAUDE"
refused "cred: set, remove, list, push or clear" raw cred login-create claude
refused "cred: set, remove, list, push or clear" raw cred login-done
refused "'cred share' runs on the host itself" ckn cred share claude --to 2
refused "cred share: --to ID" kn cred share claude
refused "--to: 1 is this host" kn cred share claude --to 1
refused "no codex credentials stored on this host" kn cred share codex --to 2

step "17. the login container: khaos-node's claude, on khaos with the proxy; no mounts, read-only, no capabilities"
kn cred login-create claude >/dev/null
eq "$(docker inspect -f '{{.Config.User}}|{{json .Config.Entrypoint}}|{{json .Config.Cmd}}|{{.HostConfig.ReadonlyRootfs}}|{{json .HostConfig.CapDrop}}|{{json .HostConfig.SecurityOpt}}|{{.Config.Tty}}|{{.Config.OpenStdin}}|{{index .Config.Labels "khaos.node"}}|{{.HostConfig.Privileged}}' khaos-cred-login)" \
  '1000:1000|["/usr/local/bin/claude"]|["setup-token"]|true|["ALL"]|["no-new-privileges"]|true|true|login|false' "its settings"
eq "$(docker inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}|{{json .HostConfig.Binds}}' khaos-cred-login)" \
  'khaos |null' "network, no binds"
eq "$(docker inspect -f '{{range .Mounts}}{{.Type}}:{{.Destination}}{{"\n"}}{{end}}' khaos-cred-login | grep . | sort | tr '\n' ' ')" \
  'tmpfs:/tmp volume:/etc/ssh/keys ' "mounts (a tmpfs, and the image's own anonymous volume; in any order)"
docker inspect -f '{{json .Config.Env}}' khaos-cred-login | matches -F '"HTTPS_PROXY=http://10.20.0.10:3128"' || fail "no proxy"
eq "$(docker inspect -f '{{.Config.WorkingDir}}|{{.HostConfig.PidsLimit}}|{{(index .HostConfig.Mounts 0).TmpfsOptions.SizeBytes}}|{{.State.Status}}' khaos-cred-login)" \
   '/tmp|256|67108864|created' "its working folder, its limits, not started"
kn cred login-done
gone khaos-cred-login
docker run -d --name khaos-cred-login alpine:3 sleep 60 >/dev/null
refused "isn't the login container; not touching it" kn cred login-create claude
docker rm -f khaos-cred-login >/dev/null

step "18. cred login on a terminal (a stand-in claude that prints a token): stored, pushed, container gone"
# the stand-in is khaos-node:latest for a moment (the manager's NODE_IMAGE); the real one
# waits under another tag (an untagged image may be gone at once)
docker tag khaos-node:latest khaos-node:creds-test-orig
restore() { docker tag khaos-node:creds-test-orig khaos-node:latest && docker rmi khaos-node:creds-test-orig >/dev/null; }
trap restore EXIT
printf '%s\n' 'FROM khaos-node:latest' \
  "RUN printf '#!/bin/sh\\necho \"args: \$*\"; echo \"uid: \$(id -u)\"; echo \"proxy: \$HTTPS_PROXY\"; echo token follows\\n' >/usr/local/bin/claude" \
  | docker build -q -t khaos-node:latest - >/dev/null
out=$( (sleep 8; printf '%s\n' "$CLAUDE") | script -qec "sudo env CONF=$CONF ./bin/khaos cred login claude --nodes ta" /dev/null | tr -d '\r')
restore; trap - EXIT
for l in 'args: setup-token' 'uid: 1000' 'proxy: http://10.20.0.10:3128' "claude stored on host 1 (CLAUDE_CODE_OAUTH_TOKEN" '  ta: claude'; do
  grep -qF -- "$l" <<<"$out" || { echo "$out"; fail "cred login: no '$l'"; }
done
grep -qF -- "$CLAUDE" <<<"$out" && { echo "$out"; fail "the token was echoed"; }
gone khaos-cred-login
eq "$(envof ta CLAUDE_CODE_OAUTH_TOKEN)" "$CLAUDE" "ta got the token"
kn cred list | matches -E '^claude .* nodes named ta$' || { kn cred list; fail "scope from cred login"; }

step "19. github: GH_TOKEN for gh, and git over HTTPS through gh's credential helper"
gitpw() {   # gitpw NODE HOST -> the password git's credential helpers give for https://HOST
  docker exec -u admin "$1" bash -lc 'printf "protocol=https\nhost=%s\n\n" "$1" \
    | GIT_TERMINAL_PROMPT=0 git credential fill 2>/dev/null | sed -n "s/^password=//p"' _ "$2" || true
}
before=$(sudo sha256sum "$CREDS"/claude)
for v in "ghu_abcdefghijklmnop" "ghs_abcdefghijklmnop" "ghr_abcdefghijklmnop" "abcdefghijklmnop"; do
  refused "github: not a personal access token" kset "$v" github
done
sudo test -e "$CREDS"/github && fail "github stored after refusals"
eq "$(sudo sha256sum "$CREDS"/claude)" "$before" "store unchanged"
eq "$(gitpw ta github.com)" "" "ta: no token yet, git gets none"
kset "$GITHUB" github --nodes 'ta,t?d,td' >/dev/null
sudo cat "$CREDS"/github | matches -x "GH_TOKEN=$GITHUB" || fail "store: GH_TOKEN"
eq "$(envof ta GH_TOKEN)" "$GITHUB" "ta: in scope"
eq "$(envof td GH_TOKEN)" "" "td: --creds claude,gemini"
eq "$(envof te GH_TOKEN)" "" "te: out of scope"
eq "$(docker exec -u admin ta bash -lc 'gh auth token')" "$GITHUB" "ta: gh uses it"
eq "$(gitpw ta github.com)" "$GITHUB" "ta: git over HTTPS to github.com gets it"
eq "$(gitpw ta gist.github.com)" "$GITHUB" "ta: ...and to gist.github.com"
eq "$(gitpw ta example.com)" "" "ta: not for other hosts"
eq "$(gitpw te github.com)" "" "te: git gets none"
kn cred list | matches -E "^github +GH_TOKEN +$(printf %s "$GITHUB" | sha256sum | cut -c1-12) .* nodes named ta or t\\?d or td\$" \
  || { kn cred list; fail "cred list: github"; }
kn cred list | matches -E '^ta +all +.*github' || { kn cred list; fail "cred list: ta has github"; }
kset "$GITHUB2" github --nodes ta,ta >/dev/null
eq "$(envof ta GH_TOKEN)" "$GITHUB2" "a gh auth token (gho_) works too"
kn cred list | matches -E '^github .* nodes named ta$' || { kn cred list; fail "--nodes: duplicates dropped"; }

step "20. a scope that can't be read (here the old --applies-to's re=) matches no node — never every node"
sudo sh -c 'printf "re=ta\n" >>"$1"' _ "$CREDS/github.meta"
kn cred push >/dev/null
eq "$(envof ta GH_TOKEN)$(envof te GH_TOKEN)" "" "nobody has it"
kn cred list | matches -E "^github .* no node \\(its scope can't be read: set it again\\)\$" \
  || { kn cred list; fail "cred list: the stale scope"; }
kset "$GITHUB2" github --nodes ta >/dev/null
eq "$(envof ta GH_TOKEN)" "$GITHUB2" "set again: back"
sudo grep -qx 're=.*' "$CREDS/github.meta" && fail "re= still in the meta"
kn cred remove github >/dev/null
eq "$(envof ta GH_TOKEN)" "" "removed"
eq "$(gitpw ta github.com)" "" "git gets none after the remove"

step "21. a value ending in '=' arrives whole, through node add too; no meta: no node gets it"
GEMEQ=AIza$(head -c 24 /dev/urandom | base64 | tr -dc A-Za-z0-9)=
kset "$GEMEQ" gemini --nodes ta,te >/dev/null
eq "$(envof ta GEMINI_API_KEY)" "$GEMEQ" "ta: the whole value (cred set)"
add te --replace
eq "$(envof te GEMINI_API_KEY)" "$GEMEQ" "te: the whole value (node add)"
fp=$(printf %s "$GEMEQ" | sha256sum | cut -c1-12)
kn cred list | matches -E "^gemini +GEMINI_API_KEY +$fp " || { kn cred list; fail "cred list: the whole value's fingerprint"; }
kn cred list | matches -E '^te +all +.*gemini( |$)' || { kn cred list; fail "te: node add's record isn't the stored value's"; }
sudo rm "$CREDS/gemini.meta"
kn cred push >/dev/null
add te --replace
eq "$(envof ta GEMINI_API_KEY)$(envof te GEMINI_API_KEY)" "" "no meta: nobody has it (push, node add)"
kn cred list | matches -E "^gemini .* no node \\(its scope can't be read: set it again\\)\$" || { kn cred list; fail "cred list: no meta"; }
kn cred remove gemini >/dev/null

step "clean-up"
cleanup
echo "creds: all checks passed"
