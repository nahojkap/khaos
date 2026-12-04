# The controller

The controller, ctl: each host's one way in, and what it may reach.

Each host has **exactly one controller: `ctl` at `10.21.<HOST_ID>.3`**, named
`ctl.h<HOST_ID>.khaos.internal`.
It's the admin's way in (SSH bastion and tools, `khaos`), and optionally the
host's Tailscale gateway.

- **Created from `khaos.conf`:** `sudo khaos controller start --key-file
  ~/.ssh/id_ed25519.pub` makes it from the `CONTROLLER_*` settings (user, Tailscale
  gateway, published SSH port, direct internet), through the node manager. Run it again
  after changing them: it recreates `ctl` only when its settings or image changed
  (`--replace` always), keeps its host key and keys, and starts it if it's stopped. When
  `CONTROLLER_INTERNET` changed, it re-applies the firewall too.
- **Never more:** the name `ctl` and the address `.3` are fixed, and `controller start`
  refuses while anything else is on the controller network. There's no other way to make
  a controller.
- **Never none:** a khaos node can't be added while the host has no `ctl`, and
  `controller stop` is refused while khaos nodes exist. `ctl` runs with
  `--restart always`; `node list` warns and `khaos-setup.sh test` fails if it's missing
  or stopped.
- **Only `ctl` has the controller rights:** `CTRL_TO_KHAOS`, `CTRL_TO_EDGE` and
  `CTRL_TO_HOST` apply to its address (and to each other host's `.3` over the tunnel),
  not to the node manager or anything else on the controller network.
- **Nothing remote touches it:** the node manager refuses `controller …` from anyone but
  the host, and the name `ctl` in any node command, whether or not its container exists.

**Coming from several controllers per host** (no automatic migration): rebuild the
images; in `khaos.conf` replace `CTRL_INTERNET`, `CTRL_INTERNET_IPS`, `PUBLISHED_TO_CTRL`
and `NODE_CTRL_IMAGE` with the `CONTROLLER_*` settings (see `khaos.conf.example`); remove
the old controllers and gateways (`docker rm -f <name>`, their data in
`/etc/khaos/nodes/<name>/` with it) and anything else attached to `khaos-controller`;
`khaos-setup.sh apply`; `manager start` again; `controller start --key-file …`; then
re-run `--ssh-config` where you use it and point `KHAOS_JUMP` at
`admin@ctl.h<ID>.khaos.internal`.
