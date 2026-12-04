#!/usr/bin/env bash
# pins.sh — the tools khaos-node's Dockerfile pins, against their newest releases.
#
#   pins.sh check     each tool: pinned and newest version (changes nothing)
#   pins.sh update    every tool with a newer release: its version and checksums in the
#                     Dockerfile set to that release's; what changed on stdout (a
#                     Markdown list, for the pull request); nothing if all are current
#
# The checksums come from where the Dockerfile's comments say to take them: herdr's and
# Claude Code's release manifests, Copilot's and gh's checksum files, Codex's release
# asset digests, npm's integrity for Gemini. The AWS CLI publishes none: its zips are
# downloaded, their signatures checked against the AWS CLI key kept here (aws-cli.asc,
# fingerprint below), and hashed. Every value is checked for its form before it's
# written. Run by .github/workflows/node-pins.yml every week; tests/pins.sh tests it.
#
# PINS_DOCKERFILE (default: the Dockerfile next to this) is the file; GH_TOKEN, if set,
# is used for GitHub's API (its rate limit).
set -euo pipefail

here=$(dirname "$(readlink -f "$0")")
DOCKERFILE=${PINS_DOCKERFILE:-$here/Dockerfile}
AWS_KEY=${PINS_AWS_KEY:-$here/aws-cli.asc}
AWS_FPR=${PINS_AWS_FPR:-FB5DB77FD5C118B80511ADA8A6310ACC4672475C}
# where each kind of release lives (tests point them at local files)
HERDR=${PINS_HERDR:-https://releases.herdr.dev/core}
CLAUDE=${PINS_CLAUDE:-https://downloads.claude.ai/claude-code-releases}
GITHUB_API=${PINS_GITHUB_API:-https://api.github.com}
GITHUB=${PINS_GITHUB:-https://github.com}
NPM=${PINS_NPM:-https://registry.npmjs.org}
AWS=${PINS_AWS:-https://awscli.amazonaws.com}

die() { echo "pins.sh: $*" >&2; exit 1; }

get() { curl -fsSL --retry 3 --max-time 300 "$@"; }
gh_api() {
  if [[ -n ${GH_TOKEN:-} ]]; then get -H "Authorization: Bearer $GH_TOKEN" "$GITHUB_API/$1"
  else get "$GITHUB_API/$1"; fi
}

# check FORM NAME VALUE — VALUE has the form (version, sha256, sha512), else stop
check() {
  local re
  case $1 in
    version) re='^[0-9]+(\.[0-9]+){1,3}$' ;;
    sha256)  re='^[0-9a-f]{64}$' ;;
    sha512)  re='^[A-Za-z0-9+/]{86}==$' ;;
  esac
  [[ $3 =~ $re ]] || die "$2: not a $1: '$3'"
}

pinned() { sed -n "s/^ARG $1=//p" "$DOCKERFILE"; }
# set NAME VALUE — the ARG line, in place
set_pin() {
  grep -q "^ARG $1=" "$DOCKERFILE" || die "no ARG $1 in $DOCKERFILE"
  sed -i "s|^ARG $1=.*|ARG $1=$2|" "$DOCKERFILE"
}

# newest_TOOL — sets NEW (the version) and SUMS (ARG=value for each checksum)
newest_hc() {
  local m; m=$(get "$HERDR/latest.json")
  NEW=$(jq -r .version <<<"$m"); check version hc "$NEW"
  m=$(get "$HERDR/$NEW/manifest.json")
  SUMS=("HC_SHA256_X86_64=$(jq -r '.targets["linux-x86_64"].sha256' <<<"$m")"
        "HC_SHA256_AARCH64=$(jq -r '.targets["linux-aarch64"].sha256' <<<"$m")")
}
newest_claude() {
  NEW=$(get "$CLAUDE/stable"); check version claude "$NEW"
  local m; m=$(get "$CLAUDE/$NEW/manifest.json")
  [[ $(jq -r .version <<<"$m") == "$NEW" ]] || die "claude: the manifest isn't $NEW's"
  SUMS=("CLAUDE_SHA256_X64=$(jq -r '.platforms["linux-x64"].checksum' <<<"$m")"
        "CLAUDE_SHA256_ARM64=$(jq -r '.platforms["linux-arm64"].checksum' <<<"$m")")
}
newest_copilot() {
  local tag sums
  tag=$(gh_api repos/github/copilot-cli/releases/latest | jq -r .tag_name)
  NEW=${tag#v}; check version copilot "$NEW"
  sums=$(get "$GITHUB/github/copilot-cli/releases/download/$tag/SHA256SUMS.txt")
  SUMS=("COPILOT_SHA256_X64=$(awk '$2 == "copilot-linux-x64.tar.gz" {print $1}' <<<"$sums")"
        "COPILOT_SHA256_ARM64=$(awk '$2 == "copilot-linux-arm64.tar.gz" {print $1}' <<<"$sums")")
}
newest_codex() {
  local r
  r=$(gh_api repos/openai/codex/releases/latest)
  NEW=$(jq -r .tag_name <<<"$r"); NEW=${NEW#rust-v}; check version codex "$NEW"
  asset() { jq -r --arg n "$1" '.assets[] | select(.name == $n) | .digest' <<<"$r" | sed 's/^sha256://'; }
  SUMS=("CODEX_SHA256_X64=$(asset codex-x86_64-unknown-linux-musl.tar.gz)"
        "CODEX_SHA256_ARM64=$(asset codex-aarch64-unknown-linux-musl.tar.gz)")
}
newest_gemini() {
  local m
  NEW=$(get "$NPM/@google/gemini-cli/latest" | jq -r .version); check version gemini "$NEW"
  m=$(get "$NPM/@google/gemini-cli/$NEW")
  SUMS=("GEMINI_SHA512=$(jq -r .dist.integrity <<<"$m" | sed 's/^sha512-//')")
}
newest_gh() {
  local tag sums
  tag=$(gh_api repos/cli/cli/releases/latest | jq -r .tag_name)
  NEW=${tag#v}; check version gh "$NEW"
  sums=$(get "$GITHUB/cli/cli/releases/download/$tag/gh_${NEW}_checksums.txt")
  SUMS=("GH_SHA256_AMD64=$(awk -v f="gh_${NEW}_linux_amd64.tar.gz" '$2 == f {print $1}' <<<"$sums")"
        "GH_SHA256_ARM64=$(awk -v f="gh_${NEW}_linux_arm64.tar.gz" '$2 == f {print $1}' <<<"$sums")")
}
# the newest 2.x.y tag (not a preview), its zips checked against the AWS CLI key
newest_aws() {
  NEW=$(gh_api 'repos/aws/aws-cli/tags?per_page=100' | jq -r '.[].name' \
    | grep -E '^2\.[0-9]+\.[0-9]+$' | sort -V | tail -n1)
  check version aws "$NEW"
  SUMS=()
  local a tmp; tmp=$(mktemp -d)
  # shellcheck disable=SC2064  # tmp now
  trap "rm -rf '$tmp'" RETURN
  # nothing to download: no newer one, or only checking
  if [[ $NEW == "$(pinned AWSCLI_VERSION)" || -n ${SKIP_DOWNLOADS:-} ]]; then return; fi
  export GNUPGHOME=$tmp/gnupg; mkdir -m 700 "$GNUPGHOME"
  gpg -q --batch --import "$AWS_KEY" 2>/dev/null || die "aws: can't read the key $AWS_KEY"
  for a in x86_64:X86_64 aarch64:AARCH64; do
    get -o "$tmp/z" "$AWS/awscli-exe-linux-${a%%:*}-$NEW.zip"
    get -o "$tmp/z.sig" "$AWS/awscli-exe-linux-${a%%:*}-$NEW.zip.sig"
    # a valid signature by that key (VALIDSIG's last field: its primary key); an expired
    # key's signature still counts, it was made while the key was valid
    gpg --batch --status-fd 1 --verify "$tmp/z.sig" "$tmp/z" 2>/dev/null \
      | awk -v f="$AWS_FPR" '$2 == "VALIDSIG" && $NF == f {ok=1} END {exit !ok}' \
      || die "aws $NEW, ${a%%:*}: the signature isn't the AWS CLI key's ($AWS_FPR)"
    SUMS+=("AWSCLI_SHA256_${a#*:}=$(sha256sum "$tmp/z" | cut -d' ' -f1)")
  done
}

# the tools: NAME VERSION-ARG
TOOLS=(hc:HC_VERSION claude:CLAUDE_VERSION copilot:COPILOT_VERSION codex:CODEX_VERSION
       gemini:GEMINI_VERSION gh:GH_VERSION aws:AWSCLI_VERSION)

main() {
  local cmd=${1:-} t name arg old s
  [[ $cmd == check || $cmd == update ]] || die "usage: pins.sh check|update"
  [[ -f $DOCKERFILE ]] || die "no $DOCKERFILE"
  # changed in a copy, written back (in place) only if every tool went through
  local orig=$DOCKERFILE work; work=$(mktemp)
  # shellcheck disable=SC2064  # work now
  trap "rm -f '$work'" EXIT
  cp "$orig" "$work"; DOCKERFILE=$work
  for t in "${TOOLS[@]}"; do
    name=${t%%:*} arg=${t#*:}
    old=$(pinned "$arg"); check version "$name (pinned)" "$old"
    NEW="" SUMS=()
    if [[ $cmd == check ]]; then
      SKIP_DOWNLOADS=1 "newest_$name"
      printf '%-8s %-10s %s\n' "$name" "$old" "$NEW"
      continue
    fi
    "newest_$name"
    [[ $NEW != "$old" ]] || continue
    for s in "${SUMS[@]}"; do
      case ${s%%=*} in
        GEMINI_SHA512) check sha512 "$name" "${s#*=}" ;;
        *)             check sha256 "$name" "${s#*=}" ;;
      esac
    done
    set_pin "$arg" "$NEW"
    for s in "${SUMS[@]}"; do set_pin "${s%%=*}" "${s#*=}"; done
    echo "- $name: $old → $NEW"
  done
  if [[ $cmd == update ]] && ! cmp -s "$work" "$orig"; then cat "$work" >"$orig"; fi
}

main "$@"
