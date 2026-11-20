FROM mcr.microsoft.com/devcontainers/base:debian

# Everything khaos-setup.sh, khaos-nodes.sh and their tests use, plus lint tools
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      iptables iproute2 wireguard-tools \
      openssh-client bind9-dnsutils netcat-openbsd iputils-ping \
      jq shellcheck make curl ca-certificates \
 && rm -rf /var/lib/apt/lists/*

# persistent shell history (volume mounted at /commandhistory)
RUN mkdir -p /commandhistory && chown vscode:vscode /commandhistory \
 && echo 'export HISTFILE=/commandhistory/.bash_history PROMPT_COMMAND="history -a;${PROMPT_COMMAND:-}"' \
      >>/home/vscode/.bashrc
