// Package node is the node command group in the node manager: 'node list', 'info',
// 'status', 'keys' and 'remove' (and, ported next, 'add'). A node is a container khaos
// made, labelled khaos.node=ROLE: khaos (a khaos node), controller (ctl), manager
// (nodemgr) or proxy; most commands are for khaos nodes, 'info' and 'keys' for all.
//
// Layout, in the node manager ($STATE_DIR is mounted at its own path):
//
//	$STATE_DIR/nodes/N/authorized_keys/USER   N's login keys (0644; read-only in N)
//	$STATE_DIR/nodes/N/hostkeys/              N's SSH host keys
//	$STATE_DIR/nodes/N/data/                  N's home and /workspace (root, 0700)
//	$STATE_DIR/nodes/N/trust*                 its trust group's (package trust)
//
// Invariants:
//   - The labels on a node are the only record of its role, user, mounts, tags,
//     credentials and trust group; khaos-nodes.sh writes them the same way.
//   - A key line is a key, never options: --from is checked, and quoted by khaos.
//   - Removing a node takes it out of its trust group, under the groups' lock.
package node
