# Custom node images

Running khaos nodes from your own image: what it must be built from, and how to use it.

## Build it FROM khaos-node

khaos relies on things inside a node: its entrypoint (the login user, the host key, the
authorized keys, sudo, the proxy variables), sshd and `/etc/ssh/trust/%u`, the
credentials file and its login hook, hc, and `/workspace`. That's the **node interface**,
and `khaos-node` (and `khaos-base`) carry its version as a label, `khaos.node-interface`.
An image built `FROM` either inherits it:

```dockerfile
# or a dated release, e.g. :2026.12.04
FROM ghcr.io/nahojkap/khaos-node:latest
RUN apt-get update && apt-get install -y --no-install-recommends postgresql-client \
 && rm -rf /var/lib/apt/lists/*
# the node's app; without one, just sshd
CMD ["my-app"]
# run it as the login user instead of root
ENV RUN_AS=admin
```

```sh
docker build -t my-node:1 .
sudo khaos node add web --image my-node:1 --key-file ~/.ssh/id_ed25519.pub
```

Or make it every new node's: `NODE_IMAGE=my-node:1` in `khaos.conf`.

## What's refused

`node add` takes only images whose `khaos.node-interface` is one this khaos runs, and
says why when it isn't:

- an image not built from khaos-node or khaos-base (no label): rebuild it `FROM` one;
- an image of another interface version: rebuild it `FROM` a current khaos-node, or update
  khaos;
- the controller's or the node manager's image, never on khaos: any tag or digest of theirs
  (refused before a pull), and the image `ctl` or the node manager runs, under any name.

## Updating

khaos never changes a running node's image. A node image from a registry tagged
`latest` (a release's default, `ghcr.io/nahojkap/khaos-node:latest`) is pulled again on
every `node add`, so a new node gets the newest; if the pull fails, the copy here is used.
Any other tag is pulled only when it isn't here, and a local image never. To update a
node, get the newer khaos-node (a dated release, or `docker pull` your own image's base),
rebuild yours `FROM` it if you have one, then
`sudo khaos node add NAME --replace`: the node keeps its home, `/workspace`, host key and keys
([managing nodes](nodes.md)).

A planned `--dockerfile` option, building such an image for you, is
[ADR 0001](../adr/0001-custom-node-images-via-dockerfile.md).
