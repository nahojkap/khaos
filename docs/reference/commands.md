# Command reference

Every khaos command, its options and examples: generated from khaos's command
table (`make docs`, which runs `khaos help --markdown`), so it says what `khaos help`
says. Don't edit it by hand. How `-H` and the rest choose a host:
[`khaos help hosts`](#which-host).

Usage: `khaos [-H ID[,ID]] [-i FILE] [-J JUMP] [--via ADDR] [--debug] COMMAND …`

| Option | |
|---|---|
| `-H ID[,ID]` | the hosts to run it on, through their node managers |
| `-i FILE` | SSH key for the node manager |
| `-J JUMP` | SSH jump host, [user@]host[:port] |
| `--via ADDR` | reach the node manager at ADDR |
| `--debug` | show the cause of an error (or KHAOS_DEBUG=1) |

## node

khaos nodes: add, remove, keys, info, list, status.

```text
Keys (node add, node keys, controller start, manager start); a new node needs one:
  --key "ssh-ed25519 AAAA... me"   a public key (repeatable)
  --key-file FILE                  one or more public keys from a file (repeatable)
  --github USER                    USER's public keys on github.com (repeatable)
  --from PATTERNS                  these keys only from these addresses (authorized_keys
                                   from=: CIDRs, addresses or names, with * ? !,
                                   comma-separated), e.g. 10.21.0.0/16: controllers only

A khaos node's home and /workspace are kept on its host, root-only, in
$STATE_DIR/nodes/NAME/data; interactive SSH sessions start in /workspace. --replace
recreates a node (after an image update): its host key, home and /workspace stay, and
its keys, tags, credentials, trust group and mounts unless new ones are given (or
cleared with --no-tags, --no-trust-group, --no-workspace, --no-volumes, --no-tmpfs,
--no-mounts).

Mounts (node add; at most 16 per node; targets only /mounts/<name>):
  --workspace V              managed volume V at /workspace/data, read-write (once)
  --volume V:DST[:ro|:rw]    managed volume V at DST (default rw), repeatable
  --tmpfs DST[:SIZE]         scratch space in RAM, e.g. /mounts/tmp:256m (default 64m,
                             at most TMPFS_MAX), repeatable
  --mount SRC:DST[:ro|:rw]   host folder SRC (under MOUNT_ROOTS) at DST (default ro),
                             repeatable; only on the host itself, never with -H
--purge never deletes volumes.

Tags (--tag, at most 16: lowercase letters, digits, '-') pick nodes: 'cred push --tag
dev'. --creds is what a node gets: all (the default), none, or providers.

Which host: khaos help hosts
```

### khaos node add

`khaos node add NAME [-- CMD...] [OPTIONS]`

Create a khaos node (or with --replace, recreate it); CMD is its app.

| Option | |
|---|---|
| `--key KEY` | a public key (one or more lines) |
| `--key-file FILE` | public keys from FILE |
| `--github USER` | USER's public keys on GitHub |
| `--from PATTERNS` | only from these addresses (authorized_keys from=) |
| `--user NAME` | its login user (default admin) |
| `--no-sudo` | no passwordless sudo for it |
| `--ip IP` | its address on khaos, .3 to .127 (default: Docker's) |
| `--alias NAMES` | more DNS names, comma-separated |
| `--proxy URL` | its HTTP(S) proxy (default NODE_PROXY) |
| `--env NAME=VALUE` | an environment variable |
| `--run-as USER` | the user CMD runs as (default root) |
| `--image IMAGE` | its image (default NODE_IMAGE) |
| `--replace` | recreate it: its host key, home, keys stay |
| `--tag T` | its tags, comma-separated; kept on --replace |
| `--no-tags` | with --replace: no tags |
| `--creds LIST` | the credentials it gets: all, none, or providers |
| `--trust-group G` | in trust group G (G:lead: as its lead) |
| `--no-trust-group` | with --replace: in no trust group |
| `--workspace V` | volume V at /workspace/data |
| `--no-workspace` | with --replace: no workspace volume |
| `--volume V:DST[:MODE]` | volume V at DST, /mounts/NAME (rw or ro) |
| `--no-volumes` | with --replace: no volumes |
| `--mount SRC:DST[:MODE]` | host folder SRC at DST (from the host only) |
| `--no-mounts` | with --replace: no host folders |
| `--tmpfs DST[:SIZE]` | scratch space in RAM at DST (default 64m) |
| `--no-tmpfs` | with --replace: no tmpfs |
| `--ssh-config` | also in your ~/.ssh/config and known_hosts |

```sh
khaos node add web1 --key-file ~/.ssh/id_ed25519.pub
khaos node add web1 --replace --workspace shared
khaos node add api --tag dev --creds claude -- my-app
```

### khaos node list

`khaos node list`

Every node khaos made on the host: role, address, user, mounts, tags, state.

```sh
khaos node list
khaos -H 2 node list
```

### khaos node info

`khaos node info NAME [OPTIONS]`

A node: address, names, login, mounts, trust group, and its SSH lines.

| Option | |
|---|---|
| `--machine` | key=value lines, for scripts |

```sh
khaos node info web1
khaos -H 2 node info web1 --machine
```

### khaos node status

`khaos node status [NAME]...`

How khaos nodes run: state, health, since, restarts, image; fails if one's down.

```sh
khaos node status
khaos node status web1 web2
```

### khaos node keys

`khaos node keys NAME [OPTIONS]`

Replace a node's login keys (or add to them, or clear them); live at once.

| Option | |
|---|---|
| `--key KEY` | a public key (one or more lines) |
| `--key-file FILE` | public keys from FILE |
| `--github USER` | USER's public keys on GitHub |
| `--from PATTERNS` | only from these addresses (authorized_keys from=) |
| `--append` | add them to the keys there |
| `--clear` | remove every key: nobody can log in |

```sh
khaos node keys web1 --key-file ~/.ssh/id_ed25519.pub
khaos node keys web1 --github alice --append
```

### khaos node remove

`khaos node remove NAME [OPTIONS]`

Remove a khaos node; its keys, home and /workspace stay for 'node add'.

| Option | |
|---|---|
| `--purge` | delete its keys, host key, home and /workspace too |
| `--ssh-config` | also in your ~/.ssh/config and known_hosts |

```sh
khaos node remove web1
khaos node remove web1 --purge
```

## volume

Managed volumes that nodes share.

```text
Managed volumes are folders in $STATE_DIR/volumes/V/data that nodes on the same host
share: 'node add --workspace V' or '--volume V:/mounts/x'. 'volume list' shows each
one's nodes ("a(ws)": a's workspace); 'volume remove' is refused while any node,
running or stopped, uses it.

Which host: khaos help hosts
```

### khaos volume create

`khaos volume create NAME [OPTIONS]`

Create a managed volume, a folder that nodes on its host can share.

| Option | |
|---|---|
| `--owner UID:GID` | its owner, numeric (default 1000:1000, the login user) |
| `--mode MODE` | its mode, octal (default 2770) |

```sh
khaos volume create shared
khaos volume create sets --mode 2750
```

### khaos volume list

`khaos volume list`

The managed volumes: owner, mode, size, and the nodes that use them.

```sh
khaos volume list
khaos -H 1,2 volume list
```

### khaos volume remove

`khaos volume remove NAME`

Delete a volume and its data; refused while a node uses it.

```sh
khaos volume remove shared
```

## cred

Credentials for the coding agents and gh.

```text
Credentials are long-lived tokens and API keys for the coding agents and gh, stored per
host (root-only, $STATE_DIR/creds) and copied into khaos nodes as
~/.config/khaos/creds.env, which login shells read. Providers: claude ('claude
setup-token''s token, or an API key), copilot (a fine-grained GitHub token), codex (an
OpenAI API key), gemini (a Gemini API key), github (a GitHub token for gh and git).

The value is asked for, without echo, unless --value-file gives it (- for stdin); it
never goes on a command line. --tag and --nodes (names or globs: web,dev-*; both:
both must match) limit which nodes get it, until it's set again.

On the host itself only (sending to other hosts takes your SSH access to their node
managers, as -H does): 'cred login claude' signs in with 'claude setup-token' in a
throwaway container (through the proxy: allow claude.ai platform.claude.com
api.anthropic.com) and stores the token it shows; 'cred share' sends this host's value
to other hosts, with its scope here (--tag or --nodes: only those instead).

Which host: khaos help hosts
```

### khaos cred set

`khaos cred set PROVIDER [OPTIONS]`

Store a credential on this host and give it to the nodes in its scope.

| Option | |
|---|---|
| `--value-file FILE` | read the value from FILE (- for stdin) instead of asking |
| `--tag T` | only the nodes with this tag |
| `--nodes LIST` | only these nodes: names or globs, comma-separated |

```sh
khaos cred set claude
khaos cred set github --nodes 'web*'
khaos -H 2,3 cred set claude
```

### khaos cred remove

`khaos cred remove PROVIDER`

Delete a credential from this host's store and from every node.

```sh
khaos cred remove codex
```

### khaos cred list

`khaos cred list`

What's stored (fingerprints, never values), and what each node has.

```sh
khaos cred list
khaos -H 2 cred list
```

### khaos cred push

`khaos cred push [OPTIONS]`

Give the nodes the credentials they should have now.

| Option | |
|---|---|
| `--tag T` | only the nodes with this tag |
| `--nodes LIST` | only these nodes: names or globs, comma-separated |

```sh
khaos cred push
khaos cred push --nodes web1
```

### khaos cred login

`khaos cred login claude [OPTIONS]`

Sign in with 'claude setup-token' in a throwaway container; store the token.

| Option | |
|---|---|
| `--to ID[,ID]` | other hosts to send it to, as 'cred set' there |
| `--tag T` | only the nodes with this tag |
| `--nodes LIST` | only these nodes: names or globs, comma-separated |

```sh
sudo khaos cred login claude
sudo khaos cred login claude --to 2,3
```

### khaos cred share

`khaos cred share PROVIDER [OPTIONS]`

Send this host's credential, and its scope, to other hosts ('cred set').

| Option | |
|---|---|
| `--to ID[,ID]` | other hosts to send it to, as 'cred set' there |
| `--tag T` | only the nodes with this tag |
| `--nodes LIST` | only these nodes: names or globs, comma-separated |

```sh
sudo khaos cred share github --to 2,3
sudo khaos cred share claude --to 2 --tag ai
```

### khaos cred login-create

`khaos cred login-create PROVIDER`

The login container, for the host's 'cred login' (claude only).

```sh
khaos cred login claude   (runs it)
```

### khaos cred login-done

`khaos cred login-done`

Remove the login container, after the host's 'cred login'.

```sh
khaos cred login claude   (runs it)
```

### khaos cred clear

`khaos cred clear [OPTIONS]`

Delete the credentials file from the nodes ('cred push' brings it back).

| Option | |
|---|---|
| `--tag T` | only the nodes with this tag |
| `--nodes LIST` | only these nodes: names or globs, comma-separated |

```sh
khaos cred clear --nodes web1
```

## trust-group

Nodes that may drive each other's terminals.

```text
Trust groups are khaos nodes that may drive each other's hc terminals (hc machine add,
hc run --on) over SSH. Off by default; 'node add --trust-group G' joins. Members reach
every other member; a lead (G:lead) reaches the members and is reached by nobody. A
group is one trust domain: its members must get the same credentials (a lead at least
theirs), or it's refused.

'khaos -H A,B trust-group link G' makes G on host A and G on host B one group: a
snapshot of each side (link again after members change there), through both node
managers with your own access to them.

Which host: khaos help hosts
```

### khaos trust-group list

`khaos trust-group list [G]`

The trust groups: members here and linked, keys, and whether all is current.

```sh
khaos trust-group list
khaos -H 1,2 trust-group list dev
```

### khaos trust-group apply

`khaos trust-group apply [G]`

Write the members' trust files again from the records.

```sh
khaos trust-group apply
khaos trust-group apply dev
```

### khaos trust-group rekey

`khaos trust-group rekey NODE`

Make a new trust key in the node; its group's members accept only that one.

```sh
khaos trust-group rekey web1
```

### khaos trust-group export

`khaos trust-group export G`

This host's members of G, for 'trust-group link': public keys only.

```sh
khaos -H 2 trust-group export dev
```

### khaos trust-group import

`khaos trust-group import G [OPTIONS]`

Trust another host's members of G, as its export has them (half of link).

| Option | |
|---|---|
| `--host ID` | the host whose members these are (a WireGuard peer) |
| `--member LINE` | one of them, as 'trust-group export' writes it |
| `--dry-run` | only check; change nothing |

```sh
khaos -H 1,2 trust-group link dev   (runs export and import)
```

### khaos trust-group link

`khaos trust-group link G`

Make G on the -H hosts one group: each trusts the others' members.

```sh
khaos -H 1,2 trust-group link dev
```

### khaos trust-group unlink

`khaos trust-group unlink G`

Undo link: the -H hosts no longer trust each other's members of G.

```sh
khaos -H 1,2 trust-group unlink dev
```

## proxy

The edge proxy and its allowed domains.

```text
The edge proxy is khaos's only way out; it does the DNS lookups, and never connects to
private or link-local addresses. 'proxy start' and 'stop' run on the host itself:
start keeps khaos.conf in line ("tcp:IP:3128" in KHAOS_TO_EDGE and CTRL_TO_EDGE, then
'khaos-setup.sh apply'; NODE_PROXY for new nodes). --update-nodes gives existing khaos
nodes the proxy settings (new SSH sessions; a node's app gets them when it's recreated).

Domains: 'proxy domains add example.com' (that host) or .example.com / *.example.com
(it and its subdomains). Global by default: synced to every host's proxy; --local: this
host only. Live, no restart. 'proxy domains', 'sync' and 'logs' also work with -H.

Which host: khaos help hosts
```

### khaos proxy domains list

`khaos proxy domains list`

The allowed domains: global (every host's) and local, and what's covered.

```sh
khaos proxy domains list
khaos -H 2 proxy domains list
```

### khaos proxy domains add

`khaos proxy domains add DOMAIN... [OPTIONS]`

Let khaos nodes reach these domains (.example.com: its subdomains too).

| Option | |
|---|---|
| `--local` | this host's list only, never synced to the others |

```sh
khaos proxy domains add github.com .githubusercontent.com
khaos proxy domains add --local example.org
```

### khaos proxy domains remove

`khaos proxy domains remove DOMAIN... [OPTIONS]`

Take domains off the list: the global one on every host, or --local.

| Option | |
|---|---|
| `--local` | this host's list only, never synced to the others |

```sh
khaos proxy domains remove github.com
```

### khaos proxy start

`khaos proxy start [OPTIONS]`

Start the edge proxy (again), with the allowed domains; on the host itself.

| Option | |
|---|---|
| `--ip IP` | its address in the edge subnet (default PROXY_IP, or .10) |
| `--mode MODE` | allowlist (the default, PROXY_MODE) or open |
| `--image IMAGE` | its image (default PROXY_IMAGE) |
| `--update-nodes` | khaos nodes without a proxy get it for new SSH sessions |

```sh
sudo khaos proxy start
sudo khaos proxy start --mode open --update-nodes
```

### khaos proxy stop

`khaos proxy stop`

Stop the edge proxy: khaos has no way out then. On the host itself.

```sh
sudo khaos proxy stop
```

### khaos proxy logs

`khaos proxy logs [N]`

The edge proxy's last N lines of log (default 50).

```sh
khaos proxy logs
khaos -H 2 proxy logs 200
```

### khaos proxy state

`khaos proxy state`

The global list's state, which the other hosts' node managers read.

```sh
khaos proxy state
```

### khaos proxy sync

`khaos proxy sync`

Merge the other hosts' global lists into this host's now.

```sh
khaos proxy sync
khaos -H 2 proxy sync
```

## controller

This host's controller, ctl.

```text
Each host has exactly one controller, ctl at 10.21.<ID>.3, made from the CONTROLLER_*
settings in khaos.conf; 'controller start' and 'stop' run on the host itself.

  CONTROLLER_USER=admin  CONTROLLER_SUDO=1
  CONTROLLER_TAILSCALE=1    also this host's Tailscale gateway (required on a host with
                            WireGuard peers): it advertises the controller subnet
                            (CONTROLLER_TS_ROUTES to list others) so remote clients
                            reach it; khaos is never advertised. Needs internet:
                            CONTROLLER_INTERNET=1 (direct), else NODE_PROXY (slower).
                            Auth key: --ts-authkey-file, else TS_AUTHKEY, else the login
                            URL in 'docker logs ctl'. CONTROLLER_TS_SSH=1: Tailscale SSH
                            too. It also carries the host's WireGuard tunnel to the
                            other hosts' gateways (udp/WG_PORT).
  CONTROLLER_TS_PORT=41641  hosts on the same LAN: tailscaled's UDP port, published on
                            the host's LAN address (CONTROLLER_TS_ADDR, default: the
                            default route's) and offered to the tailnet as a direct
                            path instead of a relay. Needs CONTROLLER_INTERNET=1
  CONTROLLER_PUBLISH=2222   its SSH on that host port (a bastion)
  CONTROLLER_INTERNET=1     direct internet for it ('controller start' applies the
                            firewall again when this or CONTROLLER_TS_PORT changed)

Keys: khaos help node
```

### khaos controller start

`khaos controller start [OPTIONS]`

Create the controller from khaos.conf (again if that or its image changed).

| Option | |
|---|---|
| `--key KEY` | a public key (one or more lines) |
| `--key-file FILE` | public keys from FILE |
| `--github USER` | USER's public keys on GitHub |
| `--from PATTERNS` | only from these addresses (authorized_keys from=) |
| `--ts-authkey-file FILE` | a Tailscale auth key to log in with (else TS_AUTHKEY) |
| `--replace` | recreate it, even if nothing changed |
| `--ssh-config` | also in your ~/.ssh/config and known_hosts |

```sh
sudo khaos controller start --key-file ~/.ssh/id_ed25519.pub
sudo khaos controller start --replace
```

### khaos controller stop

`khaos controller stop [OPTIONS]`

Remove the controller (only with no khaos nodes); its keys stay.

| Option | |
|---|---|
| `--purge` | delete its keys, host key and Tailscale state too |
| `--ssh-config` | also in your ~/.ssh/config and known_hosts |

```sh
sudo khaos controller stop
```

### khaos controller status

`khaos controller status`

Is it running, made from khaos.conf; its login, tailnet and tunnel.

```sh
sudo khaos controller status
```

## manager

This host's node manager.

```text
The node manager (nodemgr, at 10.21.<ID>.4) is how controllers anywhere manage this
host's khaos nodes: khaos -H <this ID> …. Its keys are those allowed to: add one
with 'node keys nodemgr --append --key-file …' (on the host); 'manager start --key-file
…' replaces them all. 'manager start|stop|logs|status' run on the host itself, as root.

  MOUNT_ROOTS=(/srv/share)  host folders 'node add --mount' may use (and their
                            subfolders); empty: none. Read by 'manager start' (restart
                            it after a change)
  TMPFS_MAX=1g              the largest --tmpfs SIZE

Keys: khaos help node
```

### khaos manager start

`khaos manager start [OPTIONS]`

Start the node manager (or recreate it), with the keys that may use it.

| Option | |
|---|---|
| `--key KEY` | a public key (one or more lines) |
| `--key-file FILE` | public keys from FILE |
| `--github USER` | USER's public keys on GitHub |
| `--from PATTERNS` | only from these addresses (authorized_keys from=) |
| `--image IMAGE` | its image (default NODE_MGR_IMAGE) |
| `--ssh-config` | also in your ~/.ssh/config and known_hosts |

```sh
sudo khaos manager start --key-file ~/.ssh/id_ed25519.pub
sudo khaos manager start
```

### khaos manager stop

`khaos manager stop [OPTIONS]`

Remove the node manager; its keys and host key stay.

| Option | |
|---|---|
| `--ssh-config` | also in your ~/.ssh/config and known_hosts |

```sh
sudo khaos manager stop
```

### khaos manager logs

`khaos manager logs [N]`

The last N lines (default 50) of its audit log: who ran what.

```sh
sudo khaos manager logs
sudo khaos manager logs 500
```

### khaos manager status

`khaos manager status [OPTIONS]`

Is it running and current; its keys, sync and log. Fails if broken.

| Option | |
|---|---|
| `--machine` | its host key and address, for 'khaos host import' |

```sh
sudo khaos manager status
sudo khaos manager status --machine | ssh laptop khaos host import -
```

## host

The node managers' host keys this client trusts.

### khaos host add

`khaos host add ID [OPTIONS]`

Fetch host ID's node manager key, show it, record it once you confirm.

| Option | |
|---|---|
| `--via ADDR` | reach the node manager at ADDR |
| `--fingerprint SHA256:…` | record it, if it has this one, without asking |
| `--replace` | in place of the key recorded (set up again) |

```sh
khaos host add 2
khaos -J admin@bastion host add 3 --fingerprint SHA256:…
```

### khaos host import

`khaos host import FILE|- [OPTIONS]`

Record what 'khaos manager status --machine' wrote on that host.

| Option | |
|---|---|
| `--replace` | in place of the key recorded (set up again) |

```sh
ssh host2 sudo khaos manager status --machine | khaos host import -
```

### khaos host list

`khaos host list`

The node managers' keys recorded here: their hosts and fingerprints.

```sh
khaos host list
```

### khaos host remove

`khaos host remove ID`

Forget host ID's node manager key: khaos won't reach it until 'host add'.

```sh
khaos host remove 2
```

## Other commands

### khaos sync

`khaos sync`

The node manager's main loop: syncs the proxy domains.

### khaos gate

`khaos gate`

The node manager's gate: what an SSH login to it runs.

### khaos version

`khaos version [OPTIONS]`

The version of this khaos.

| Option | |
|---|---|
| `--images` | the images it runs (a release's: by digest), NAME=REF lines |

```sh
khaos version
khaos version --images
```

### khaos help

`khaos help [COMMAND] [OPTIONS]`

This help, or a command's.

| Option | |
|---|---|
| `--markdown` | every command's help, as docs/reference/commands.md has it |

```sh
khaos help
khaos help node
```

## Which host

```
Which host runs a command — always through a node manager, never directly:

  (no -H)        this host: run as root on a khaos host; the command goes to this
                 host's node manager with 'docker exec' (it must be running: only
                 'manager start|stop|logs|status' and 'controller status' work without
                 it). In a controller, its own host (KHAOS_HOST).
  -H ID[,ID]     the hosts with these HOST_IDs, through their node managers
                 (nodemgr.ctl.h<ID>.khaos.internal) over SSH: from any controller, any
                 host, or a remote client through Tailscale. On a host (as root) it
                 goes to the manager's address, 10.21.<ID>.4: hosts don't resolve khaos
                 names. sudo drops your SSH agent: sudo --preserve-env=SSH_AUTH_SOCK, or
                 -i. -H with this host's own ID uses 'docker exec'. Several IDs: one
                 after the other (one at a time for what changes a single thing).
  -i FILE        SSH key for the node manager (default: ssh config, agent)
  -J JUMP        SSH jump host [user@]host[:port], e.g. a bastion controller: for the
                 node managers (-H) and the ProxyJump of --ssh-config entries.
                 Default: KHAOS_JUMP from the environment, never in a controller; on a
                 host only for --ssh-config (-H goes through the tunnel there). Set it
                 where you connect from (a laptop): every host is reached through that
                 one bastion. sudo drops it: sudo --preserve-env=KHAOS_JUMP, or -J. On a
                 host without either, --ssh-config jumps through its controller, ctl.
  --via ADDR     reach the node manager at ADDR instead of its DNS name (one -H only)

Over SSH, khaos reaches a node manager only with the host key recorded for it, never
the first one it's shown: 'khaos host add ID' shows its fingerprint (compare it with
'khaos manager status' on that host) and records it once you confirm, or with
--fingerprint; 'khaos manager status --machine' on that host, piped into
'khaos host import -' here, records it too. In ~/.config/khaos/known_hosts (under
sudo, the invoking user's); 'khaos host list' shows them. A host set up again: 'host add
ID --replace', which shows the old and new fingerprints.

Through a node manager only khaos nodes can be managed, not the controller or the node
manager. --key-file, --github, --value-file and --ts-authkey-file are read where khaos
runs, and sent as their contents.

--ssh-config (node add|remove, controller start|stop, manager start|stop): also put the
node in YOUR ~/.ssh/config and its host key in ~/.ssh/known_hosts, or take them out
again (replacing old entries for its names and address: Docker reuses addresses). Done
where you run khaos; under sudo, in the files of the user who ran it. Jump: -J or
KHAOS_JUMP, on a host too, else that host's controller (its key is pinned too); none in
a controller.
```
