# khaos-node: base image for containers on the "khaos" and "khaos-controller" networks.
#   - sshd on port 22: key-only, no root login, persistent host key
#   - non-root login user (default "admin") with optional passwordless sudo
#   - runs your app (CMD) alongside sshd; with no CMD it just runs sshd
#   - herdr-core ('hc'), pinned below; removed again in the controller and node manager images
#   - coding agent CLIs, khaos nodes only (last stage): Claude Code ('claude'), GitHub
#     Copilot CLI ('copilot'), OpenAI Codex CLI ('codex') and Gemini CLI ('gemini', with
#     Debian's Node.js), pinned below
#   - GitHub CLI ('gh', with git) and AWS CLI v2 ('aws'), khaos nodes only (last stage),
#     pinned below
#   - khaos nodes only (last stage): interactive logins start in /workspace; /mounts for
#     volumes, tmpfs and host folders (khaos node add --volume/--tmpfs/--mount)
#
# Two stages: 'base' (everything but the agent CLIs) is what the controller and node
# manager images are built from (as khaos-base), so they don't carry the CLIs (and
# Node.js); the last stage is khaos-node itself.
#
# Build:   docker build --target base -t khaos-base .   &&   docker build -t khaos-node .
# Extend:  FROM khaos-node  ...  CMD ["your-app"]   (ENV RUN_AS=<user> to drop root for the app)

# What khaos-node is built FROM: the base stage below by default; a khaos-node release
# passes a released khaos-base instead (ghcr.io/<owner>/khaos-base@sha256:…), the one the
# newest khaos release runs and supports.
ARG NODE_BASE=base

FROM debian:trixie-slim AS base

ARG SSH_USER=admin
ARG SSH_UID=1000
ARG SUDO=1

RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      openssh-server tini ca-certificates sudo \
      iproute2 iputils-ping netcat-openbsd bind9-dnsutils curl procps less \
 && rm -rf /var/lib/apt/lists/* /etc/ssh/ssh_host_* \
 && useradd -m -u "$SSH_UID" -s /bin/bash "$SSH_USER" \
 # no password, but not "locked" (sshd refuses locked accounts even for key logins)
 && usermod -p '*' "$SSH_USER" \
 && if [ "$SUDO" = 1 ]; then \
      echo "$SSH_USER ALL=(ALL) NOPASSWD:ALL" >"/etc/sudoers.d/$SSH_USER"; \
      chmod 440 "/etc/sudoers.d/$SSH_USER"; \
    fi

# herdr-core (hc): terminal runtime for coding agents (https://herdr.dev/core/, Apache-2.0).
# Its server starts with the node (entrypoint.sh), new terminals are login shells.
# Pinned, with the checksums kept here rather than trusting the release manifest at
# build time. To update (or: images/khaos-node/pins.sh update, every week in CI): take
# version and sha256s from
# https://releases.herdr.dev/core/<version>/manifest.json (targets linux-x86_64 / linux-aarch64).
# The binary is static. It lives in /usr/local/bin, so 'hc update' (as the login user)
# can't replace it: update by rebuilding the image.
ARG HC_VERSION=0.1.21
ARG HC_SHA256_X86_64=78424755c10a40dde38a0bdb55c20ac19706e9ae05ed68fc2acf1fcff0d941c1
ARG HC_SHA256_AARCH64=e844a2bfab48a226097679d076bc83042fe57fccef5387ef802e5b24e78b529a
RUN case "$(dpkg --print-architecture)" in \
      amd64) arch=x86_64;  sum=$HC_SHA256_X86_64 ;; \
      arm64) arch=aarch64; sum=$HC_SHA256_AARCH64 ;; \
      *) echo "herdr-core: no build for $(dpkg --print-architecture)" >&2; exit 1 ;; \
    esac \
 && tmp=$(mktemp -d) \
 && curl -fsSL -o "$tmp/hc.tar.gz" \
      "https://releases.herdr.dev/core/$HC_VERSION/herdr-core-linux-$arch.tar.gz" \
 && printf '%s  %s\n' "$sum" "$tmp/hc.tar.gz" >"$tmp/sum" \
 && sha256sum -c --quiet "$tmp/sum" \
 && tar -xzf "$tmp/hc.tar.gz" -C "$tmp" \
 && install -m 755 "$tmp/herdr-core" /usr/local/bin/herdr-core \
 && ln -s herdr-core /usr/local/bin/hc \
 && install -D -m 644 -t /usr/share/doc/herdr-core "$tmp/LICENSE" "$tmp/THIRD-PARTY-NOTICES" \
 && rm -rf "$tmp"

COPY sshd_config /etc/ssh/sshd_config

COPY entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod 755 /usr/local/bin/entrypoint.sh

ENV SSH_USER=${SSH_USER} \
    SSH_SUDO="" \
    RUN_AS=""

# keep the host key across container re-creation (mount a named volume here)
VOLUME /etc/ssh/keys
EXPOSE 22
HEALTHCHECK --interval=30s --timeout=3s CMD pgrep -x sshd >/dev/null || exit 1

ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/entrypoint.sh"]
CMD []

# The node interface: what khaos relies on in a node (the entrypoint's environment and
# labels, sshd and /etc/ssh/trust/%u, ~/.config/khaos/creds.env and its profile.d hook,
# hc, /workspace). Images built FROM khaos-node or khaos-base inherit it; it changes only
# on an incompatible change (docs/adr/0002, "A compatibility contract").
LABEL khaos.node-interface="1" \
      khaos.tool.hc="${HC_VERSION}"

# ---------------------------------------------------------------- khaos-node --
FROM ${NODE_BASE}

# Claude Code and GitHub Copilot CLI: standalone binaries (no Node.js needed), pinned,
# with the checksums kept here. Both reach the internet only through the edge proxy
# (HTTPS_PROXY in SSH sessions; see "Coding agents" in the README for the domains).
# They live in /usr/local/bin and their self-updates are off (/etc/profile.d below):
# update by rebuilding the image. To update (or: pins.sh update):
#   Claude Code: version from https://downloads.claude.ai/claude-code-releases/stable,
#     sha256s from .../<version>/manifest.json (platforms linux-x64 / linux-arm64)
#   Copilot CLI: version from https://github.com/github/copilot-cli/releases/latest,
#     sha256s from .../download/v<version>/SHA256SUMS.txt (copilot-linux-x64/-arm64.tar.gz)
ARG CLAUDE_VERSION=2.1.311
ARG CLAUDE_SHA256_X64=86dc1fcc69498159eaf15f446613e847010f9036bfbbdffd4c49350be8489ada
ARG CLAUDE_SHA256_ARM64=2e2496c9a8065df93acb0fca2d341f59a6b8777649b2e025ab8c9bcd5eef61f3
ARG COPILOT_VERSION=1.0.114
ARG COPILOT_SHA256_X64=b91a96f2257297cfb67ed6784a2a658609a6b8c2ee2ded18af9c9abe8cc790ae
ARG COPILOT_SHA256_ARM64=a204154d4522a7c3aa73a65ba598e432f6aafe37d5fa31cf853163a27d98018e
RUN case "$(dpkg --print-architecture)" in \
      amd64) arch=x64;   claude_sum=$CLAUDE_SHA256_X64;   copilot_sum=$COPILOT_SHA256_X64 ;; \
      arm64) arch=arm64; claude_sum=$CLAUDE_SHA256_ARM64; copilot_sum=$COPILOT_SHA256_ARM64 ;; \
      *) echo "agent CLIs: no build for $(dpkg --print-architecture)" >&2; exit 1 ;; \
    esac \
 && tmp=$(mktemp -d) \
 && curl -fsSL -o "$tmp/claude" \
      "https://downloads.claude.ai/claude-code-releases/$CLAUDE_VERSION/linux-$arch/claude" \
 && curl -fsSL -o "$tmp/copilot.tar.gz" \
      "https://github.com/github/copilot-cli/releases/download/v$COPILOT_VERSION/copilot-linux-$arch.tar.gz" \
 && printf '%s  %s\n' "$claude_sum" "$tmp/claude" "$copilot_sum" "$tmp/copilot.tar.gz" >"$tmp/sums" \
 && sha256sum -c --quiet "$tmp/sums" \
 && tar -xzf "$tmp/copilot.tar.gz" -C "$tmp" copilot \
 && install -m 755 "$tmp/claude" "$tmp/copilot" /usr/local/bin/ \
 && rm -rf "$tmp" \
 && printf '%s\n' \
      '# khaos-node: the agent CLIs are updated by rebuilding the image' \
      'export DISABLE_AUTOUPDATER=1 COPILOT_AUTO_UPDATE=false' >/etc/profile.d/agent-clis.sh

# OpenAI Codex CLI: a static binary, and Gemini CLI: one npm package without required
# dependencies (its optional node-pty is left out: Gemini falls back to plain child
# processes), run by Debian's Node.js. Pinned, checksums kept here; both reach the
# internet only through the edge proxy. Neither can update itself (root-owned, outside
# the login user's reach), and Gemini's update checks are off (/etc/gemini-cli below).
# To update (or: pins.sh update):
#   Codex: tag rust-v<version> from https://github.com/openai/codex/releases/latest; the
#     sha256s are the release assets' digests (codex-<arch>-unknown-linux-musl.tar.gz)
#   Gemini: version from https://registry.npmjs.org/@google/gemini-cli/latest, its
#     dist.integrity (sha512, base64) from https://registry.npmjs.org/@google/gemini-cli/<version>
ARG CODEX_VERSION=0.171.0
ARG CODEX_SHA256_X64=01baa2e47809f8597be5b2f8abd4e4dfe3fb5bcb6e504c2fbaaad97056c15e8d
ARG CODEX_SHA256_ARM64=bcf50b836385e51bd2976ab2bbe92b1b08a1cbe37712eb8dbe378aa78d24871c
ARG GEMINI_VERSION=0.70.0
ARG GEMINI_SHA512=5gilVH8BI2bjSCf+X6zgGpT75bLWzK9UoZS1akjaaBwgWhm1durzKkNC1M3FamcW40YoqV0PDi4hRCIsY3f9Sg==
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends nodejs \
 && rm -rf /var/lib/apt/lists/* \
 && case "$(dpkg --print-architecture)" in \
      amd64) arch=x86_64;  codex_sum=$CODEX_SHA256_X64 ;; \
      arm64) arch=aarch64; codex_sum=$CODEX_SHA256_ARM64 ;; \
      *) echo "codex: no build for $(dpkg --print-architecture)" >&2; exit 1 ;; \
    esac \
 && tmp=$(mktemp -d) \
 && curl -fsSL -o "$tmp/codex.tar.gz" \
      "https://github.com/openai/codex/releases/download/rust-v$CODEX_VERSION/codex-$arch-unknown-linux-musl.tar.gz" \
 && printf '%s  %s\n' "$codex_sum" "$tmp/codex.tar.gz" >"$tmp/sum" \
 && sha256sum -c --quiet "$tmp/sum" \
 && tar -xzf "$tmp/codex.tar.gz" -C "$tmp" "codex-$arch-unknown-linux-musl" \
 && install -m 755 "$tmp/codex-$arch-unknown-linux-musl" /usr/local/bin/codex \
 && curl -fsSL -o "$tmp/gemini.tgz" \
      "https://registry.npmjs.org/@google/gemini-cli/-/gemini-cli-$GEMINI_VERSION.tgz" \
 && openssl dgst -sha512 -binary -out "$tmp/gemini.sha512" "$tmp/gemini.tgz" \
 && [ "$(base64 -w0 "$tmp/gemini.sha512")" = "$GEMINI_SHA512" ] \
 && mkdir -p /opt/gemini-cli \
 && tar -xzf "$tmp/gemini.tgz" -C /opt/gemini-cli --strip-components=1 --no-same-owner \
 && chmod -R a+rX,go-w /opt/gemini-cli \
 && ln -s /opt/gemini-cli/bundle/gemini.js /usr/local/bin/gemini \
 && rm -rf "$tmp" \
 && install -d /etc/gemini-cli \
 && printf '%s\n' '{"general": {"enableAutoUpdate": false, "enableAutoUpdateNotification": false}}' \
      >/etc/gemini-cli/settings.json

# GitHub CLI ('gh', with Debian's git, which it runs for clone, checkout, push) and
# AWS CLI v2 ('aws'). Pinned, checksums kept here; both reach the internet only through
# the edge proxy. Neither can update itself (root-owned), and gh's update notices are
# off (/etc/profile.d below). git over HTTPS to GitHub asks gh for the password (the
# system gitconfig): GH_TOKEN ('cred set github') or a 'gh auth login'. To update (or:
# pins.sh update):
#   gh: version from https://github.com/cli/cli/releases/latest, sha256s from
#     .../download/v<version>/gh_<version>_checksums.txt (gh_<version>_linux_amd64/arm64.tar.gz)
#   AWS CLI: version from https://github.com/aws/aws-cli/tags (2.x); fetch
#     https://awscli.amazonaws.com/awscli-exe-linux-<x86_64|aarch64>-<version>.zip and its
#     .sig, check the signature against the AWS CLI key from the AWS CLI install guide
#     (fingerprint FB5D B77F D5C1 18B8 0511  ADA8 A631 0ACC 4672 475C), then take the sha256s
ARG GH_VERSION=2.106.0
ARG GH_SHA256_AMD64=a476449fa9625413c54a3734eded62e9e480e49f421ff08e7f3b3879c059a033
ARG GH_SHA256_ARM64=5e8a0c51e1a8345f36bd0b8bb88604b6a5388df16f3ab3e3b9b6d794fa223a67
ARG AWSCLI_VERSION=2.42.4
ARG AWSCLI_SHA256_X86_64=8998885d7fc32370c50efc2e44746c34b222a03d70015113a5554f98be79165c
ARG AWSCLI_SHA256_AARCH64=d0203a83caa162118c128ad16bc6c11835e998bd23763a3b195aeb323c78d010
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends git unzip \
 && case "$(dpkg --print-architecture)" in \
      amd64) gh_arch=amd64; aws_arch=x86_64;  gh_sum=$GH_SHA256_AMD64; aws_sum=$AWSCLI_SHA256_X86_64 ;; \
      arm64) gh_arch=arm64; aws_arch=aarch64; gh_sum=$GH_SHA256_ARM64; aws_sum=$AWSCLI_SHA256_AARCH64 ;; \
      *) echo "gh, aws: no build for $(dpkg --print-architecture)" >&2; exit 1 ;; \
    esac \
 && tmp=$(mktemp -d) \
 && curl -fsSL -o "$tmp/gh.tar.gz" \
      "https://github.com/cli/cli/releases/download/v$GH_VERSION/gh_${GH_VERSION}_linux_$gh_arch.tar.gz" \
 && curl -fsSL -o "$tmp/aws.zip" \
      "https://awscli.amazonaws.com/awscli-exe-linux-$aws_arch-$AWSCLI_VERSION.zip" \
 && printf '%s  %s\n' "$gh_sum" "$tmp/gh.tar.gz" "$aws_sum" "$tmp/aws.zip" >"$tmp/sums" \
 && sha256sum -c --quiet "$tmp/sums" \
 && tar -xzf "$tmp/gh.tar.gz" -C "$tmp" "gh_${GH_VERSION}_linux_$gh_arch/bin/gh" \
 && install -m 755 "$tmp/gh_${GH_VERSION}_linux_$gh_arch/bin/gh" /usr/local/bin/gh \
 && unzip -q "$tmp/aws.zip" -d "$tmp" \
 && "$tmp/aws/install" --install-dir /usr/local/aws-cli --bin-dir /usr/local/bin \
 && apt-get purge -y --auto-remove unzip \
 && rm -rf /var/lib/apt/lists/* "$tmp" \
 && for h in github.com gist.github.com; do \
      git config --system "credential.https://$h.helper" '!/usr/local/bin/gh auth git-credential'; \
    done \
 && printf '%s\n' \
      '# khaos-node: gh is updated by rebuilding the image' \
      'export GH_NO_UPDATE_NOTIFIER=1' >/etc/profile.d/gh.sh

# /workspace: where interactive logins start. khaos mounts it (and the login
# user's home) from the host, so both survive re-creation; without that mount it's an
# ordinary folder in the container.
COPY workspace.sh /etc/profile.d/khaos-workspace.sh
# credentials from the node manager ('khaos cred push'), in login shells
COPY khaos-creds.sh /etc/profile.d/khaos-creds.sh
# trust groups, khaos nodes only: a member's sshd also takes the other
# members' trust keys from /etc/ssh/trust/<user> (root-owned, mounted read-only by
# khaos), and its ssh their Host entries (pinned host keys); missing on nodes
# outside a group. khaos-hc-peers keeps hc's machine list in step with them.
COPY khaos-hc-peers.sh /usr/local/bin/khaos-hc-peers
RUN sed -i 's|^AuthorizedKeysFile .*|AuthorizedKeysFile /etc/ssh/authorized_keys/%u /etc/ssh/trust/%u .ssh/authorized_keys|' /etc/ssh/sshd_config \
 && grep -qx 'AuthorizedKeysFile /etc/ssh/authorized_keys/%u /etc/ssh/trust/%u .ssh/authorized_keys' /etc/ssh/sshd_config \
 && printf '%s\n' '# khaos trust group: the other members; missing outside a group' \
      'Include /etc/ssh/trust/ssh_config' >/etc/ssh/ssh_config.d/khaos-trust.conf \
 && chmod 644 /etc/ssh/ssh_config.d/khaos-trust.conf \
 && chmod 755 /usr/local/bin/khaos-hc-peers
RUN install -d -o "$SSH_USER" -g "$SSH_USER" /workspace \
 # /mounts/<name>: where 'node add --volume/--tmpfs/--mount' put their mounts
 && install -d -m 755 /mounts

# what's in it, for 'docker inspect' and the release notes
LABEL khaos.tool.claude="${CLAUDE_VERSION}" \
      khaos.tool.copilot="${COPILOT_VERSION}" \
      khaos.tool.codex="${CODEX_VERSION}" \
      khaos.tool.gemini="${GEMINI_VERSION}" \
      khaos.tool.gh="${GH_VERSION}" \
      khaos.tool.aws="${AWSCLI_VERSION}"
