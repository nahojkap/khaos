# ADR 0005: `khaos controller init FILE`, a guided setup of the controller's settings

- **Status:** Proposed — open questions below
- **Date:** 2026-12-04
- **Depends on:** [ADR 0002](0002-port-khaos-nodes-to-go.md) (the command table, its
  Standards); the `controller` group is already ported

## Context

A host's controller, `ctl`, is made by `khaos controller start` from nine `CONTROLLER_*`
settings in `khaos.conf` (and `NODE_PROXY`, `WG_PORT`, `TS_GATEWAY_DNS`,
`CONTROLLER_IMAGE`). Choosing them well means knowing rules that are spread over
`khaos.conf.example`, the README and `khaos help controller`:

- a host with WireGuard peers must have `ctl` as its Tailscale gateway;
- a gateway needs internet: `CONTROLLER_INTERNET=1`, or the edge proxy (`NODE_PROXY`);
- `CONTROLLER_TS_ROUTES` and `CONTROLLER_TS_SSH` need `CONTROLLER_TAILSCALE=1`;
- `CONTROLLER_TS_PORT` needs the gateway and `CONTROLLER_INTERNET=1`, and isn't `WG_PORT`;
- `CONTROLLER_TS_ADDR` needs `CONTROLLER_TS_PORT`, and must be one of the host's LAN
  addresses (default: the default route's source).

Today you find out by running `controller start`: `controller.Network.Check` refuses a
bad combination one setting at a time, after you've edited `khaos.conf` as root.

The owner asked for a `controller init` command that runs a setup flow, asks the
questions needed for a suitable configuration, and writes the result to a file given
as its parameter.

## Decision (proposed)

### The command

```
Usage: khaos controller init FILE [--force] [--defaults]

Ask how the controller should be set up; write its settings to FILE.

Options:
  --force      replace FILE if it's there
  --defaults   ask nothing: take the defaults (khaos.conf's, else the example's)

Examples:
  khaos controller init ctl.conf
  khaos controller init - --defaults

More: khaos help controller
```

- **One row in the command table** (`internal/cli/table.go`): `Path: "controller init"`,
  `Args: "FILE"`, `MinArgs: 1`, `MaxArgs: 1`, `Run: runControllerInit`, `Topic:
  "controller"`. Help, usage errors and the README reference come from it.
- **`Run` only, no `Manager`.** It changes nothing on the host, so it doesn't go through
  the node manager. The gate has nothing to run for it; `rules_test.go` gets a row that
  a host caller's `controller init` is refused there. It isn't `Hosts`, so `-H` is a
  usage error.
- **No root, no Docker, no node manager.** It reads files and asks questions. It runs
  anywhere `bin/khaos` does, but refuses in the node manager (`NODEMGR` set), as
  `a.host` does.
- **FILE** is where the result goes:
  - an existing FILE is refused unless `--force` (exit 1, the fix names `--force`);
  - FILE that is the `khaos.conf` in use (`CONF`, or the checkout's; compared after
    `filepath.EvalSymlinks`) is refused even with `--force`: init never edits
    `khaos.conf`;
  - `-` is stdout. The questions and the log go to the terminal (`/dev/tty`, stderr),
    so `khaos controller init - > x` works.
- **`--defaults`** asks nothing and takes each question's default (below). It needs no
  terminal, so scripts and the sandbox suites can use it. The result is still checked.

### What it reads (read-only, never required)

- **The host's `khaos.conf`** (`CONF`, else the checkout's), with `internal/conf`, never
  a shell. If it's there, its current `CONTROLLER_*` values are the defaults, so running
  init again is a review of what you have. It also gives `KHAOS_PREFIX`, `CTRL_PREFIX`,
  `EDGE_SUBNET`, `WG_PORT`, `NODE_PROXY` and `WG_PEERS` for the check. If it isn't
  there, the defaults are the example's and the network is khaos's defaults (10.20,
  10.21, no peers); the output says so.
- **The peers**: `WG_PEERS`, and `$STATE_DIR/peers` through `peerLines` (as `controller
  start`). Without root that file may be unreadable; then the peers question is asked
  instead of answered, and the output says why.
- **The LAN address**: `a.LANAddr` (the default route's source), shown as the default
  for `CONTROLLER_TS_ADDR`. `a.Addrs` checks a typed address, only when init runs on the
  host the conf belongs to (its conf was found).

### The questions

Asked with `a.Ask` (`tty.Line`, echoed). The default is shown in brackets; an empty
answer takes it. A question that doesn't apply is skipped and its settings written as
off, so merging the file turns off what was on.

| # | Question | Default | Sets | Asked when |
|---|---|---|---|---|
| 1 | Login user for `ctl` | `admin` | `CONTROLLER_USER` | always |
| 2 | Passwordless sudo for it? | yes | `CONTROLLER_SUDO` | always |
| 3 | Its SSH on a host port (a bastion)? Port, or empty for none | none | `CONTROLLER_PUBLISH` | always |
| 4 | Will this host have other khaos hosts as WireGuard peers? | no | — (decides 5) | no peers found (or unreadable) |
| 5 | Make `ctl` this host's Tailscale gateway (remote clients, the tunnel)? | no | `CONTROLLER_TAILSCALE` | 4 is no |
| 6 | Direct internet for `ctl` (else only through the edge proxy)? | yes if gateway, else no | `CONTROLLER_INTERNET` | always |
| 7 | Tailscale SSH as well? | no | `CONTROLLER_TS_SSH` | gateway |
| 8 | Advertise other hosts' controller subnets too (a fallback)? List, or empty | none | `CONTROLLER_TS_ROUTES` | gateway |
| 9 | Other khaos hosts on the same LAN (one public address)? | no | — (decides 10) | gateway and internet |
| 10 | tailscaled's UDP port on the LAN | `41641` | `CONTROLLER_TS_PORT` | 9 is yes |
| 11 | The LAN address to publish it on (empty: looked up at each start) | none; the detected one shown | `CONTROLLER_TS_ADDR` | 9 is yes |

- **Peers found** (or 4 answered yes): 5 isn't asked. init says why and sets
  `CONTROLLER_TAILSCALE=1`, as `Check` requires.
- **Gateway without internet** (6 is no): allowed only if `NODE_PROXY` is set. If it
  isn't, init says the gateway needs the proxy (`khaos proxy start`) or direct internet,
  and asks 6 again.
- **Each answer is checked when given**, with the validators `Check` uses, exported from
  `internal/controller` (the user name, a port, a controller subnet, `LANAddr`). Bad
  input is asked again with the reason, three times at most, then exit 1. No rule is
  written twice.
- **End of input** (Ctrl-D) or Ctrl-C: nothing is written, exit 1, `no file written`.

**The Tailscale auth key is not asked.** It's a secret, needed once, for the first
login, and the fragment would carry it into `khaos.conf` for good. The next steps say
`controller start --ts-authkey-file FILE` instead (or the login URL in `docker logs
ctl`). So init handles no secret: nothing to redact, hide or keep out of an argv.

### The check, before anything is written

The settings go through the same code `controller start` uses. Its host-side check (in
`runControllerHost`: `CONTROLLER_TS_ADDR` looked up, `ctlNetwork`, `Network.Check`, the
host-address check) moves into one function, `(a *App) ctlCheck`, called by both.
init calls it on the host's `khaos.conf` text with the generated lines appended,
parsed by `internal/conf`. That is exactly what `controller start` reads once the
lines are appended to `khaos.conf`. A refusal is shown as `controller start` would
show it; nothing is written, exit 1.

### The output

Plain `NAME="VALUE"` lines with comments, the same form `conf.Set` writes. A new
`conf.Fragment(lines)` renders them with the same `check` as `Set`: plain values, one-line
comments. All nine `CONTROLLER_*` settings are always written, even at their defaults,
so the file replaces whatever `khaos.conf` had.

```
# the controller's settings, by 'khaos controller init' (2026-12-04, khaos v0.9.0)
# from /opt/khaos/khaos.conf; this host has WireGuard peers (2, 3)
# Append to khaos.conf (the last setting wins), or replace its CONTROLLER_* lines.
CONTROLLER_USER="admin"           # login user
CONTROLLER_SUDO="1"               # passwordless sudo for it
CONTROLLER_PUBLISH=""             # no SSH port on the host
CONTROLLER_TAILSCALE="1"          # the Tailscale gateway: required with WireGuard peers
CONTROLLER_INTERNET="1"           # direct internet (Tailscale's direct connections)
CONTROLLER_TS_SSH="0"             # no Tailscale SSH
CONTROLLER_TS_ROUTES=""           # advertise this host's controller subnet only
CONTROLLER_TS_PORT="41641"        # hosts on the same LAN: tailscaled's UDP port
CONTROLLER_TS_ADDR=""             # its LAN address: the default route's, at each start
```

- **Written atomically** with `store.Write` (a temporary file in FILE's folder, then a
  rename; a symlink at FILE is replaced, not followed), mode 0644: it holds no secret.
- **Then the next steps**, on stderr:

  ```
  wrote ctl.conf (checked against /opt/khaos/khaos.conf)
  next: append it to khaos.conf (or replace the CONTROLLER_* lines there), then:
    sudo khaos controller start --ts-authkey-file tskey.txt
  then approve the route 10.21.1.0/24 in the Tailscale admin console
  ```

  The auth-key and route lines appear only for a gateway. `controller start` applies
  the firewall itself when `CONTROLLER_INTERNET` or `CONTROLLER_TS_PORT` changed.
- **It doesn't** edit `khaos.conf`, start or recreate `ctl`, apply the firewall or touch
  `$STATE_DIR`.

### An example session

```
$ khaos controller init ctl.conf
reading /opt/khaos/khaos.conf; this host has WireGuard peers (2, 3)
Login user for ctl [admin]:
Passwordless sudo for it? [Y/n]
Its SSH on a host port (a bastion)? Port, or empty for none []:
ctl will be this host's Tailscale gateway: a host with WireGuard peers needs one
Direct internet for ctl (else only through the edge proxy)? [Y/n]
Tailscale SSH as well? [y/N]
Advertise other hosts' controller subnets too? List, or empty []:
Other khaos hosts on the same LAN (one public address)? [y/N] y
tailscaled's UDP port on the LAN [41641]:
The LAN address to publish it on (empty: looked up at each start; now 192.168.1.20) []:
wrote ctl.conf (checked against /opt/khaos/khaos.conf)
next: …
```

### No terminal

Without a terminal and without `--defaults`, init refuses. The test is `/dev/tty`
(`tty.Have`), not `a.HaveTerminal` (stdin and stdout), so `-` to a pipe still works:

```
khaos: controller init needs a terminal to ask on
  fix: run it in one, or take the defaults: khaos controller init FILE --defaults
```

### Errors and exit codes

ADR 0002's Standards: what failed, why, the fix as a command; lower case; names the
file or setting. 0 written; 1 refused, cancelled, check failed or can't write; 2 usage
(no FILE, two FILEs, an unknown option, `-H`).

```
khaos: ctl.conf is already there
  fix: another name, or replace it: khaos controller init ctl.conf --force
khaos: controller init writes a new file, not khaos.conf (/opt/khaos/khaos.conf)
  fix: another name, then append it to khaos.conf yourself
```

## Tests

- **Unit, `internal/cli`** (the App's `Ask`, `HaveTerminal`, `LANAddr`, `Addrs`, `Now`
  faked; a temporary `CONF`):
  - one case per path through the table: no conf, conf without peers, with peers
    (`WG_PEERS`, and `$STATE_DIR/peers`), peers unreadable, gateway with and without
    `NODE_PROXY`, the LAN port; each with its answers, the prompts asked (in order) and
    the expected file;
  - re-asking: a bad user, port, subnet or address, three times, then exit 1;
  - EOF writes nothing; `--defaults` asks nothing; no terminal without `--defaults`;
  - FILE there (with and without `--force`), FILE is `khaos.conf` (and a symlink to
    it), `-`;
  - a check failure writes nothing; `Secret` is never called;
  - `ctlCheck`: `controller start`'s existing tests still pass through it.
- **Unit, `internal/conf`**: `Fragment` refuses what `Set` refuses. The output appended
  to `khaos.conf.example` and the dev conf passes `sameInBash` (`edit_test.go`): bash and
  Go read the same values, and the appended lines win.
- **Unit, `internal/controller`**: the exported validators, with `Check`'s cases.
- **Help**: the table's tests (summary, option descriptions, 80 columns), and a case in
  `tests/help.sh`.
- **Sandbox suite** `tests/ctl-init.sh` (in `SUITES` and the CI matrix): with the dev
  conf, `controller init --defaults`, appended to a copy of it; `controller start` with
  that copy; `controller status` says `ctl` is made from it. A refusal (FILE there, FILE
  is the conf) and `-`. One interactive run under `script` if the runner has it.
- **Not tested here:** real WireGuard peers and two hosts on one LAN; the flow's choices
  for them are covered by the unit cases only.

## Alternatives considered

- **Edit `khaos.conf` in place** (`conf.Set` per setting). Fewer steps, but `khaos.conf`
  is root's file, sourced by `khaos-setup.sh`, and khaos changes it only for what it
  starts (`proxy start`), one checked value at a time. A separate file can be read
  before it counts, and works without root. A later `--apply` stays possible.
- **Prompts in `khaos-setup.sh`**, like its `HOST_ID` question. The controller isn't
  `khaos-setup.sh`'s: it's khaos's, and its rules are in Go (`Network.Check`). The bash
  would duplicate them.
- **A TUI or web form.** A dependency and a server for eleven questions.
- **A template only** (a commented block to copy). That's `khaos.conf.example` today;
  it can't detect peers or the LAN address, or check the combination.
- **Ask for the auth key and write it, mode 0600.** One step less for a gateway, but
  the key would live in `khaos.conf` after its one use, and `-` would print it.

## Consequences

- **Invariants (CLAUDE.md), kept:**
  - only `controller start` creates `ctl`; init writes a file;
  - a host with WireGuard peers must have `ctl` as its Tailscale gateway: init sets it
    and the check refuses otherwise;
  - khaos is never advertised: `CONTROLLER_TS_ROUTES` passes the same controller-subnet
    check; `CONTROLLER_TS_PORT` is never `WG_PORT`;
  - secrets never in an argv, log or output: init handles none;
  - khaos.conf is read with `internal/conf`, never a shell.
- **Code:** `ctlCheck` shared by `controller start` and init; the validators exported
  from `internal/controller`; `conf.Fragment`; `runControllerInit` in
  `internal/cli/controller.go`.
- **Docs:** `khaos help controller` and the README's controller setup start with
  `controller init`; the generated command reference gets its row.

## Open questions

1. **Scope.** "A suitable configuration" may mean the whole host: `HOST_ID`, the
   `*_TO_*` rules, `MOUNT_ROOTS`, the proxy mode, written as a full `khaos.conf` for a
   new host (`khaos init FILE`?). That overlaps `khaos-setup.sh`'s `HOST_ID` prompt.
   Proposed: the controller only now; a host-wide init later reuses the prompter.
2. **The auth key.** Not asked (proposed), or asked hidden (`a.Secret`) and written to
   a separate 0600 file for `--ts-authkey-file`?
3. **Merging.** The user appends the file (proposed). Or `--apply`: init then sets the
   lines in `khaos.conf` with `conf.Set` (root, on the host), as `proxy start` does.
4. **The remote client.** `remote-client.compose.yaml` (`khaos-controller` image,
   `TS_MODE=remote`) is configured by environment variables, not `khaos.conf`. Is a
   guided setup for it wanted too? Not covered here.
