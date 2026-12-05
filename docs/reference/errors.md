# Errors and exit codes

What khaos's errors look like, what its exit codes mean, and what to do about the
common ones.

## The shape of an error

Every error says what failed, why, and what to do:

```
khaos: can't reach the node manager of host 2 (nodemgr@10.21.2.4)
  why: it refused your SSH key
  fix: give the key: khaos -H 2 -i KEY …
   or: add your key, on that host: sudo khaos node keys nodemgr --append --key-file KEY.pub
```

A usage error shows the command's usage line instead of a fix. `--debug` (or
`KHAOS_DEBUG=1`) adds the cause underneath: what ssh or Docker said. Secrets never
appear in an error, with or without it.

When a node manager refuses or fails a command, its own message is what you see: khaos
adds nothing to it.

## Exit codes

| Code | Means |
|---|---|
| 0 | done |
| 1 | failed (the message says why) |
| 2 | a usage error: a bad option, argument or command, or a refused one |
| 3 | partly done: e.g. `cred push` stored the credential, but a node was stopped |

## Reaching another host's node manager

ssh's own failures (exit 255) are explained, not passed through:

| ssh says | Why, for you | What to do |
|---|---|---|
| `REMOTE HOST IDENTIFICATION HAS CHANGED` | its host key isn't the recorded one: a new node manager, a new host, or someone in between | compare the fingerprints (`khaos manager status` on that host); if it was set up again: `khaos host add ID --replace` |
| no key known for it | khaos doesn't know this node manager's host key yet | `khaos host add ID` |
| `Host key verification failed` | its host key couldn't be verified | as for a changed key |
| `stdio forwarding failed`, `channel 0: open failed` | the jump host can't reach the node manager | the jump host and its route (`-J`, `KHAOS_JUMP`) |
| `Permission denied (publickey…)` | it refused your SSH key | `-i KEY`, or add your key on that host (`sudo khaos node keys nodemgr --append --key-file KEY.pub`; `manager start --key-file` replaces them all); under sudo, keep your agent: `sudo --preserve-env=SSH_AUTH_SOCK` |
| `Could not resolve hostname` | its name doesn't resolve here | run it from a khaos host or its controller, or `--via ADDR` |
| `Connection refused` | nothing listens there: the node manager isn't running | on that host: `khaos manager start` |
| `Connection timed out`, `No route to host` | the host is unreachable: the tunnel, the tailnet or the host is down | `khaos-setup.sh status` on this host |
| anything else | ssh's last line, as it is | `--debug` for the whole of it |

A node manager also refuses a khaos of another release line (`… can't use this node
manager's khaos …: they must be the same X.Y`): update the older one.

## A jump host's key

**`Host key verification failed` on a jump.** The controller you jump through was
recreated with a new host key (`controller stop --purge`, then `start`) and
`~/.ssh/known_hosts` still has the old one. The jump runs as its own ssh, so `-o`
options on your command line don't reach it. Re-run `--ssh-config` on the host (it pins
the controller's current key), or drop the old key: `ssh-keygen -R 10.21.<ID>.3` /
`ssh-keygen -R ctl.h<ID>.khaos.internal`, or `ssh-keygen -R '[host]:2222'` for a
published port, then connect to it once by hand. `controller start` and
`node add --replace` keep the host key.
