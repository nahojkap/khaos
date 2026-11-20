# khaos-proxy: the edge forward proxy — the only way out of khaos.
# Khaos and controller containers send HTTP(S) requests with the hostname
# (CONNECT example.com:443); the proxy, on edge, does the DNS lookup and connects.
#
#   - only ports 80 and 443 (CONNECT only to 443)
#   - never to private / loopback / link-local / CGNAT / multicast addresses,
#     checked after DNS (so DNS rebinding to internal IPs doesn't work)
#   - PROXY_MODE=allowlist (default): only allow-listed domains
#   - no caching, no Via / X-Forwarded-For headers, access log in 'docker logs'
#
# Build:  docker build -t khaos-proxy images/edge-proxy/
# Run:    sudo ./khaos-nodes.sh proxy start          (on each host)
# Domains (from any controller):  khaos-nodes -H <id> proxy domains add .github.com

FROM debian:trixie-slim

RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends squid tini \
 && rm -rf /var/lib/apt/lists/*

COPY entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod 755 /usr/local/bin/entrypoint.sh

EXPOSE 3128
HEALTHCHECK --interval=30s --timeout=5s CMD squid -k check -f /etc/squid/squid.conf || exit 1

ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/entrypoint.sh"]
