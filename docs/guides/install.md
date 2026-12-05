# Installing and verifying

How to install a khaos release, check what you installed, and set it up on a host.

## The line

```sh
curl -fsSL https://github.com/nahojkap/khaos/releases/latest/download/install.sh | sh             # a client
curl -fsSL https://github.com/nahojkap/khaos/releases/latest/download/install.sh | sh -s -- --host # a khaos host
```

Options go after `sh -s --`:

- `--host`: a khaos host (Linux); see [below](#a-client-a-host).
- `--version vX.Y.Z`: the release (default: the latest).
- `--prefix DIR`: a client's khaos goes into `DIR/bin` (default `/usr/local`), with `sudo`
  if you can't write there (it says so first); a host's files go into `DIR` (default
  `/opt/khaos`).

It needs `minisign` (`apt install minisign`, `brew install minisign`). `install.sh`
downloads the release's `SHA256SUMS` and its `SHA256SUMS.minisig` and checks the
signature against the release key it carries, then the binary for this machine (and with
`--host`, `khaos-setup.sh` and `khaos.conf.example`) against its checksum there, and
installs nothing if any check fails. The key, also in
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
- **A host** runs `khaos-setup.sh` and has its settings in `khaos.conf`, both next to
  khaos's `bin/`, where khaos finds them. `--host` installs them into `/opt/khaos`:

  | file | |
  |---|---|
  | `/opt/khaos/bin/khaos` | khaos; `/usr/local/bin/khaos` is a link to it |
  | `/opt/khaos/khaos-setup.sh` | networks, firewall, DNS, WireGuard peers |
  | `/opt/khaos/khaos.conf.example` | every setting, with its default |
  | `/opt/khaos/khaos.conf` | the host's settings: made from the example (root-only, it may hold `TS_AUTHKEY`) only if there is none, never changed by an install after that |

  Root runs `khaos-setup.sh` (at boot too, with `install-service`) and reads `khaos.conf`,
  so they're root's: the installer copies them with `sudo` unless you are root, and
  refuses a folder that's already there and isn't root's.

  Then, on the host:

  ```sh
  sudoedit /opt/khaos/khaos.conf      # allow-lists etc.; up asks for the HOST_ID
  sudo /opt/khaos/khaos-setup.sh up
  sudo khaos manager start --key-file ~/.ssh/id_ed25519.pub --ssh-config
  ```

  and the rest of the [quick start](../../README.md#quick-start-one-host): the proxy, the
  controller, a node. A release runs its own infrastructure images, by digest, and pulls
  them when it needs them: no `make images`.

- **Upgrading a host:** the same line again replaces khaos and `khaos-setup.sh` and keeps
  `khaos.conf`; then `sudo khaos manager start` runs the new release's node manager (and
  `controller status` says whether the controller wants `controller start`). New settings
  are in `khaos.conf.example`.

`khaos version` says which release you have; `khaos version --images`, the images it runs.
