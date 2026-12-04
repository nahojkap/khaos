# Trust groups: nodes that drive each other's terminals

Trust groups: khaos nodes that may drive each other's terminals.

A khaos node is not trusted by other nodes — unless they are in the same **trust
group**. Members can drive each other's [hc](https://herdr.dev/core/) terminals: list
them, read them, type into them, start new ones (`hc run --on`, `hc exec --on`), for
example a lead agent handing work to others. Off by default.

```bash
sudo khaos node add a --key-file id.pub --trust-group dev        # a member
sudo khaos node add b --key-file id.pub --trust-group dev        # a <-> b
sudo khaos node add o --key-file id.pub --trust-group dev:lead   # o -> a, b
sudo khaos trust-group list                      # members, keys, state
sudo khaos node add b --replace --no-trust-group # b leaves
khaos -H 1,2 trust-group link dev                     # from ctl: dev on hosts 1 and 2
```

```bash
# on a: the others are hc machines already, named <name>.h<ID>
hc ls                                    # a's terminals, and b.h1/t1 ...
hc run --on b.h1 --bg claude             # an agent on b
hc exec --on b.h1 'git -C /workspace/repo status'
```

- **Roles:** members reach every other member; a lead (`G:lead`) reaches the members
  and nobody reaches it. A node is in at most one group; `--replace` keeps it (leave
  with `--no-trust-group`). Joining or leaving recreates that node only.
- **One trust domain:** whoever is in a node can be its login user in every node it
  reaches — the workspace, the home, the credentials, and root with sudo. So
  members must get the **same credentials**, a lead at least theirs: `node add`
  (`--creds`, `--tag`) and `cred set` (scopes) refuse anything else. Put only nodes
  that work on the same thing in one group; `--no-sudo` keeps it to the login user.
- **Only hc:** each node gets a key of its own (made in it, `~/.ssh/khaos_trust_ed25519`;
  only the public half leaves it). The others accept it from that node's host's khaos
  subnet, for `herdr-core connect` only — no shell, scp/sftp, git over SSH or
  forwarding. Host keys are pinned (`/etc/ssh/trust/known_hosts`), so nothing prompts.
  Nothing lands in your own `~/.ssh`.
- **hc's machines follow by themselves:** within ~15 s of a change, each member adds
  the nodes it may reach as hc machines and removes the ones that left (machines you
  add yourself are left alone). A member that's down is added when it comes up.
- **Across hosts:** `-H A,B trust-group link G` (from a controller, a remote client or a
  host) joins G on host A and G on host B, for every pair of the hosts given, through
  both node managers with your access to them; each side checks the other's members and
  their credentials first. It's a snapshot: link again after members change or
  `rekey` on either side. `unlink` undoes it.
- **Keys:** `trust-group rekey NODE` makes a new one; `node remove` (and leaving) drops
  the node from every member at once; a node added later under that name isn't a member
  without `--trust-group`. `trust-group apply` writes all files again (it's run after
  every change anyway); `list` says `stale` if one was edited.
- **Images:** `--trust-group` needs an image built from khaos-node (its sshd reads
  `/etc/ssh/trust/<user>`); older or other images are refused.
