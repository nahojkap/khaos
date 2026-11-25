# khaos-node: base image for containers on the "khaos" and "khaos-controller" networks.
#   - sshd on port 22: key-only, no root login, persistent host key
#   - non-root login user (default "admin") with optional passwordless sudo
#   - runs your app (CMD) alongside sshd; with no CMD it just runs sshd
#   - herdr-core ('hc'), pinned below; removed again in the controller and node manager images
#   - coding agent CLIs, khaos nodes only (last stage): Claude Code ('claude'), GitHub
#     Copilot CLI ('copilot'), OpenAI Codex CLI ('codex') and Gemini CLI ('gemini', with
#     Debian's Node.js), pinned below
#   - khaos nodes only (last stage): interactive logins start in /workspace; /mounts for
#     volumes, tmpfs and host folders (khaos-nodes.sh node add --volume/--tmpfs/--mount)
#
# Two stages: 'base' (everything but the agent CLIs) is what the controller and node
# manager images are built from (as khaos-base), so they don't carry the CLIs (and
# Node.js); the last stage is khaos-node itself.
#
# Build:   docker build --target base -t khaos-base .   &&   docker build -t khaos-node .
# Extend:  FROM khaos-node  ...  CMD ["your-app"]   (ENV RUN_AS=<user> to drop root for the app)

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
# build time. To update: take version and sha256s from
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

# ---------------------------------------------------------------- khaos-node --
FROM base

# Claude Code and GitHub Copilot CLI: standalone binaries (no Node.js needed), pinned,
# with the checksums kept here. Both reach the internet only through the edge proxy
# (HTTPS_PROXY in SSH sessions; see "Coding agents" in the README for the domains).
# They live in /usr/local/bin and their self-updates are off (/etc/profile.d below):
# update by rebuilding the image. To update:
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
# To update:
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

# /workspace: where interactive logins start. khaos-nodes.sh mounts it (and the login
# user's home) from the host, so both survive re-creation; without that mount it's an
# ordinary folder in the container.
COPY workspace.sh /etc/profile.d/khaos-workspace.sh
# agent credentials from the node manager ('khaos-nodes.sh agent push'), in login shells
COPY khaos-agents.sh /etc/profile.d/khaos-agents.sh
# trust groups (docs/adr/0010), khaos nodes only: a member's sshd also takes the other
# members' trust keys from /etc/ssh/trust/<user> (root-owned, mounted read-only by
# khaos-nodes.sh), and its ssh their Host entries (pinned host keys); missing on nodes
# outside a group. khaos-hc-peers keeps hc's machine list in step with them.
COPY khaos-hc-peers.sh /usr/local/bin/khaos-hc-peers
RUN sed -i 's|^AuthorizedKeysFile .*|AuthorizedKeysFile /etc/ssh/authorized_keys/%u /etc/ssh/trust/%u .ssh/authorized_keys|' /etc/ssh/sshd_config \
 && grep -qx 'AuthorizedKeysFile /etc/ssh/authorized_keys/%u /etc/ssh/trust/%u .ssh/authorized_keys' /etc/ssh/sshd_config \
 && printf '%s\n' '# khaos trust group: the other members (docs/adr/0010); missing outside a group' \
      'Include /etc/ssh/trust/ssh_config' >/etc/ssh/ssh_config.d/khaos-trust.conf \
 && chmod 644 /etc/ssh/ssh_config.d/khaos-trust.conf \
 && chmod 755 /usr/local/bin/khaos-hc-peers
RUN install -d -o "$SSH_USER" -g "$SSH_USER" /workspace \
 # /mounts/<name>: where 'node add --volume/--tmpfs/--mount' put their mounts (docs/adr/0004)
 && install -d -m 755 /mounts
