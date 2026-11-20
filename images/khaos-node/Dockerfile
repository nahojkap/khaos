# khaos-node: base image for containers on the "khaos" and "khaos-controller" networks.
#   - sshd on port 22: key-only, no root login, persistent host key
#   - non-root login user (default "admin") with optional passwordless sudo
#   - runs your app (CMD) alongside sshd; with no CMD it just runs sshd
#   - herdr-core ('hc'), pinned below; removed again in the controller and node manager images
#
# Build:   docker build -t khaos-node .
# Extend:  FROM khaos-node  ...  CMD ["your-app"]   (ENV RUN_AS=<user> to drop root for the app)

FROM debian:trixie-slim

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
