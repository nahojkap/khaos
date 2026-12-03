// Package trust is the trust-group command group in the node manager: list, apply,
// rekey, export and import (docs/specs/trust-groups.md). 'trust-group link' and
// 'unlink' are the client's: they run export and import through both hosts' gates.
// What a member gets of the host's credentials is package grant's.
//
// Members of a trust group may drive each other's hc terminals over SSH. Each member
// has a key of its own, made in the node as its login user; only the public key leaves
// it. Per member this package renders $NODES_DIR/<n>/trust/, which the node has
// read-only at /etc/ssh/trust:
//
//	<user>       the trust keys it accepts: from= its host's khaos /24, restrict,
//	             command="herdr-core connect"
//	known_hosts  the host keys of the members it reaches (pinned: no trust on first use)
//	ssh_config   their Host entries, <name>.h<ID>, with the trust key
//	peers        their names (khaos-hc-peers in the node makes them hc machines)
//
// Layout, in the node manager (khaos-nodes.sh's node add and remove use the same files
// and lock until they're ported):
//
//	$STATE_DIR/trust/              root, 0700, never a symlink
//	$STATE_DIR/trust/.lock         flock(2): every change; taken before creds/.lock
//	$STATE_DIR/trust/G/hID         host ID's members of G, a snapshot from 'link'
//	$NODES_DIR/N/trust-key.pub     N's public trust key
//	$NODES_DIR/N/trust/            N's rendered files, 0755 and 0644
//
// Invariants:
//   - A node is in at most one group; its label khaos.trust-group=G[:lead] is the only
//     record of that. Members reach members; a lead reaches the members, and nobody
//     reaches a lead.
//   - Other nodes' keys go only into the rendered files, never a user's ~/.ssh, each
//     with from=, restrict and the forced command; host keys are pinned.
//   - No node may gain credentials through trust: a link whose members would get other
//     credentials is refused.
//   - Members on other hosts come only from snapshots a client made through both node
//     managers ('link'); everything in one is checked here, never trusted.
//   - What a member's labels or a snapshot's line don't say clearly is left out: it
//     reaches nobody and nobody reaches it.
package trust
