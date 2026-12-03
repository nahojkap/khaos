// Package grant is which credentials a node gets: the host's credential store, the
// scopes in it, and the check that no node gains credentials through trust
// (docs/specs/credentials.md). The cred group uses it, and so will trust-group and node
// add, which also need to know what a node gets; none of them imports another.
//
// Layout, in the node manager (khaos-nodes.sh uses the same files and locks):
//
//	$STATE_DIR/creds/              root, 0700, never a symlink
//	$STATE_DIR/creds/.lock         flock(2): every change and push
//	$STATE_DIR/creds/P             "VAR=value\n", 0600
//	$STATE_DIR/creds/P.meta        set=, by=, and P's scope: tag=, nodes=
//	$STATE_DIR/creds/nodes/NODE    "P fingerprint" lines: what NODE was last given
//	$STATE_DIR/trust/.lock         taken before creds/.lock, never after
//
// A node gets P when P is stored, the node's khaos.creds wants it, and the node is in P's
// scope.
//
// Invariants:
//   - Secrets are never in an argv, a log or output: a value is a model.Secret from the
//     moment it's read, and only its fingerprint is shown.
//   - A scope that can't be read (a P.meta that's missing, damaged, or from an older
//     khaos) gives P to no node, never to every node.
//   - No node may gain credentials through trust: a member of a trust group must get
//     every credential the members it reaches get (Violations).
package grant
