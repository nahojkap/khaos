# Installing and verifying

How to install a khaos release, check what you installed, and set it up on a host.

## The line

```sh
curl -fsSL https://github.com/nahojkap/khaos/releases/latest/download/install.sh | sh
```

Options go after `sh -s --`: `--version vX.Y.Z` (default: the latest release) and
`--prefix DIR` (default `/usr/local`: khaos goes into `DIR/bin`, with `sudo` if you can't
write there; it says so first).

It needs `minisign` (`apt install minisign`, `brew install minisign`). `install.sh`
downloads the binary for this machine, the release's `SHA256SUMS` and its
`SHA256SUMS.minisig`, checks the signature against the release key it carries, then the
binary's checksum, and installs nothing if either fails. The key, also in
[release/minisign.pub](../../release/minisign.pub):

```
RWT48xTTBCbG9nyzfY2fLP080pjKu84QD/sj+PAfoPhV8iC6MxeQWBut
```

## Checking the script too

The line checks the binary, not `install.sh` itself. To check the script: download
`install.sh`, `SHA256SUMS` and `SHA256SUMS.minisig` from the release page, then

```sh
minisign -Vm SHA256SUMS -P RWT48xTTBCbG9nyzfY2fLP080pjKu84QD/sj+PAfoPhV8iC6MxeQWBut
sha256sum -c --ignore-missing SHA256SUMS
less install.sh
sh install.sh
```

## cosign

Every binary and image is also signed with cosign, keyless, by the release workflow:

```sh
cosign verify-blob khaos-linux-amd64 --bundle khaos-linux-amd64.sigstore.json \
  --certificate-identity-regexp '^https://github.com/nahojkap/khaos/.github/workflows/release.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
cosign verify ghcr.io/nahojkap/khaos-nodemgr:X.Y.Z \
  --certificate-identity-regexp '^https://github.com/nahojkap/khaos/.github/workflows/release.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## A client, a host

- **A client** (a laptop, a remote client): the line is all. Then record each host's node
  manager key: `khaos host add ID` ([several hosts](several-hosts.md)).
- **A host** also needs the repository's checkout, for `khaos-setup.sh` and `khaos.conf`.
  Install the release into it, so khaos finds them, then put it on your PATH:

  ```sh
  cd khaos   # the checkout
  curl -fsSL https://github.com/nahojkap/khaos/releases/latest/download/install.sh | sh -s -- --prefix "$PWD"
  sudo ln -sf "$PWD/bin/khaos" /usr/local/bin/khaos
  ```

  A release runs its own infrastructure images, by digest, and pulls them when it needs
  them: no `make images`. Continue with the [quick start](../../README.md#quick-start-one-host-from-the-checkout)
  from step 3.

`khaos version` says which release you have; `khaos version --images`, the images it runs.
