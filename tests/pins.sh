#!/usr/bin/env bash
# tests/pins.sh — images/khaos-node/pins.sh against made-up releases of every tool, served
# from files (no network): 'update' sets each version and its checksums, and nothing else;
# again, nothing; what it refuses (a signature by another key, a value of the wrong form)
# leaves the Dockerfile as it was. Needs neither Docker nor root: runs in lint's CI job.
set -euo pipefail
cd "$(dirname "$0")/.."
# shellcheck source=tests/lib.sh
. tests/lib.sh

t=$(mktemp -d); trap 'rm -rf "$t"' EXIT
f=$t/files
df=$t/Dockerfile
cp images/khaos-node/Dockerfile "$df"
before=$(cat "$df")

# the made-up releases
sha() { printf '%064d' "$1"; }   # a well-formed sha256
mkdir -p "$f"/herdr/0.2.0 "$f"/claude/2.5.0 "$f"/api/repos/github/copilot-cli/releases \
  "$f"/gh/github/copilot-cli/releases/download/v1.5.0 "$f"/api/repos/openai/codex/releases \
  "$f"/npm/@google/gemini-cli "$f"/api/repos/cli/cli/releases "$f"/gh/cli/cli/releases/download/v2.300.0 \
  "$f"/api/repos/aws/aws-cli "$f"/aws
echo '{"version": "0.2.0"}' >"$f/herdr/latest.json"
printf '{"version": "0.2.0", "targets": {"linux-x86_64": {"sha256": "%s"}, "linux-aarch64": {"sha256": "%s"}}}\n' \
  "$(sha 11)" "$(sha 12)" >"$f/herdr/0.2.0/manifest.json"
echo 2.5.0 >"$f/claude/stable"
printf '{"version": "2.5.0", "platforms": {"linux-x64": {"checksum": "%s"}, "linux-arm64": {"checksum": "%s"}}}\n' \
  "$(sha 21)" "$(sha 22)" >"$f/claude/2.5.0/manifest.json"
echo '{"tag_name": "v1.5.0"}' >"$f/api/repos/github/copilot-cli/releases/latest"
printf '%s  copilot-linux-arm64.tar.gz\n%s  copilot-linux-x64.tar.gz\n%s  copilot-linuxmusl-x64.tar.gz\n' \
  "$(sha 32)" "$(sha 31)" "$(sha 39)" >"$f/gh/github/copilot-cli/releases/download/v1.5.0/SHA256SUMS.txt"
printf '{"tag_name": "rust-v0.200.0", "assets": [{"name": "codex-x86_64-unknown-linux-musl.tar.gz", "digest": "sha256:%s"},
  {"name": "codex-aarch64-unknown-linux-musl.tar.gz", "digest": "sha256:%s"},
  {"name": "codex-app-server-x86_64-unknown-linux-musl.tar.gz", "digest": "sha256:%s"}]}\n' \
  "$(sha 41)" "$(sha 42)" "$(sha 49)" >"$f/api/repos/openai/codex/releases/latest"
gem=$(head -c 64 /dev/zero | base64 -w0)
echo '{"version": "0.90.0"}' >"$f/npm/@google/gemini-cli/latest"
printf '{"dist": {"integrity": "sha512-%s"}}\n' "$gem" >"$f/npm/@google/gemini-cli/0.90.0"
echo '{"tag_name": "v2.300.0"}' >"$f/api/repos/cli/cli/releases/latest"
printf '%s  gh_2.300.0_linux_amd64.tar.gz\n%s  gh_2.300.0_linux_arm64.tar.gz\n%s  gh_2.300.0_macOS_arm64.zip\n' \
  "$(sha 51)" "$(sha 52)" "$(sha 59)" >"$f/gh/cli/cli/releases/download/v2.300.0/gh_2.300.0_checksums.txt"
# the newest plain 2.x.y, not a preview (and 2.9.9 < 2.50.1)
echo '[{"name": "2.50.2-preview"}, {"name": "2.50.1"}, {"name": "2.9.9"}, {"name": "1.99.0"}]' >"$f/api/repos/aws/aws-cli/tags"
# the AWS CLI's zips, signed by a key made here (pins.sh is told its fingerprint)
export GNUPGHOME=$t/gnupg; mkdir -m 700 "$GNUPGHOME"
gpg -q --batch --passphrase '' --quick-gen-key 'test aws <aws@example.test>' ed25519 sign 1d 2>/dev/null
fpr=$(gpg --with-colons --list-keys 2>/dev/null | awk -F: '$1 == "fpr" {print $10; exit}')
gpg -q --armor --export "$fpr" >"$t/aws.asc"
for a in x86_64 aarch64; do
  echo "aws cli $a" >"$f/aws/awscli-exe-linux-$a-2.50.1.zip"
  gpg -q --batch --detach-sign -o "$f/aws/awscli-exe-linux-$a-2.50.1.zip.sig" "$f/aws/awscli-exe-linux-$a-2.50.1.zip"
done
aws_x86=$(sha256sum "$f/aws/awscli-exe-linux-x86_64-2.50.1.zip" | cut -d' ' -f1)
aws_arm=$(sha256sum "$f/aws/awscli-exe-linux-aarch64-2.50.1.zip" | cut -d' ' -f1)
unset GNUPGHOME

pins() {
  PINS_DOCKERFILE=$df PINS_AWS_KEY=$t/aws.asc PINS_AWS_FPR=${want_fpr:-$fpr} \
    PINS_HERDR=file://$f/herdr PINS_CLAUDE=file://$f/claude PINS_GITHUB_API=file://$f/api \
    PINS_GITHUB=file://$f/gh PINS_NPM=file://$f/npm PINS_AWS=file://$f/aws \
    images/khaos-node/pins.sh "$@"
}
pin() { sed -n "s/^ARG $1=//p" "$df"; }

step "check: each tool, pinned and newest; nothing changed"
out=$(pins check)
grep -qE '^claude +2\.1\.[0-9]+ +2\.5\.0$' <<<"$out" || { echo "$out"; fail "check: claude"; }
grep -qE '^aws +2\.[0-9.]+ +2\.50\.1$' <<<"$out" || { echo "$out"; fail "check: aws"; }
eq "$(grep -c . <<<"$out")" 7 "check: one line per tool"
eq "$(cat "$df")" "$before" "the Dockerfile after check"

step "update: every version and checksum, and only the ARG lines"
out=$(pins update)
for l in "hc: .* → 0.2.0" "claude: .* → 2.5.0" "copilot: .* → 1.5.0" "codex: .* → 0.200.0" \
         "gemini: .* → 0.90.0" "gh: .* → 2.300.0" "aws: .* → 2.50.1"; do
  grep -qE "^- $l$" <<<"$out" || { echo "$out"; fail "update: no '$l'"; }
done
for kv in HC_VERSION=0.2.0 "HC_SHA256_X86_64=$(sha 11)" "HC_SHA256_AARCH64=$(sha 12)" \
          CLAUDE_VERSION=2.5.0 "CLAUDE_SHA256_X64=$(sha 21)" "CLAUDE_SHA256_ARM64=$(sha 22)" \
          COPILOT_VERSION=1.5.0 "COPILOT_SHA256_X64=$(sha 31)" "COPILOT_SHA256_ARM64=$(sha 32)" \
          CODEX_VERSION=0.200.0 "CODEX_SHA256_X64=$(sha 41)" "CODEX_SHA256_ARM64=$(sha 42)" \
          GEMINI_VERSION=0.90.0 "GEMINI_SHA512=$gem" \
          GH_VERSION=2.300.0 "GH_SHA256_AMD64=$(sha 51)" "GH_SHA256_ARM64=$(sha 52)" \
          AWSCLI_VERSION=2.50.1 "AWSCLI_SHA256_X86_64=$aws_x86" "AWSCLI_SHA256_AARCH64=$aws_arm"; do
  eq "$(pin "${kv%%=*}")" "${kv#*=}" "${kv%%=*}"
done
eq "$(diff <(cat <<<"$before") "$df" | grep -c '^>')" 20 "changed lines (7 versions, 13 checksums)"
diff <(cat <<<"$before") "$df" | grep '^[<>]' | grep -v '^[<>] ARG [A-Z0-9_]*=' && fail "a line that isn't a pin changed"

step "again: all current, nothing to say, nothing changed"
after=$(cat "$df")
eq "$(pins update)" "" "update with nothing newer"
eq "$(cat "$df")" "$after" "the Dockerfile"

step "refused, the Dockerfile as it was: a signature by another key, values of the wrong form"
cp images/khaos-node/Dockerfile "$df"
want_fpr=FB5DB77FD5C118B80511ADA8A6310ACC4672475C   # the real one: not what signed these
refused "the signature isn't the AWS CLI key's" pins update
want_fpr=""
eq "$(cat "$df")" "$before" "after a bad signature (the other tools were fine)"
good=$(cat "$f/claude/2.5.0/manifest.json")
sed -i 's/"checksum": "0*21"/"checksum": "nope"/' "$f/claude/2.5.0/manifest.json"
refused "claude: not a sha256: 'nope'" pins update
echo "$good" >"$f/claude/2.5.0/manifest.json"
echo '2.5.0; touch /tmp/pwned' >"$f/claude/stable"
refused "claude: not a version" pins update
eq "$(cat "$df")" "$before" "after refused values"
echo "pins: ok"
