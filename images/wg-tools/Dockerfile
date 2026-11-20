# khaos-wg: just the `wg` command, so hosts don't need wireguard-tools installed.
# khaos-setup.sh runs it only when `wg` isn't on the host, as
#   docker run --rm -i --network host --cap-add NET_ADMIN -v <key>:/etc/wireguard/khaos-wg.key:ro khaos-wg <wg args>
# The WireGuard kernel module (Linux 5.6+) is still needed on the host.
#
# Build:  docker build -t khaos-wg images/wg-tools/

FROM alpine:3.22

RUN apk add --no-cache wireguard-tools-wg

ENTRYPOINT ["wg"]
