// Package volume is the managed volumes of a host: folders under $STATE_DIR/volumes that
// khaos nodes on that host can share (docs/specs/node-volumes.md).
//
// It runs in the node manager only, from its gate: the host's own calls and remote ones
// alike come through there.
//
// Layout:
//
//	$STATE_DIR/volumes/            root, 0700
//	$STATE_DIR/volumes/.lock       flock(2): create, remove, and node add while it checks
//	$STATE_DIR/volumes/NAME/       root, 0700
//	$STATE_DIR/volumes/NAME/data/  --owner, --mode: the only thing ever mounted
//
// Invariants:
//   - The nodes' labels (khaos.workspace, khaos.volumes) are the only record of which
//     node uses which volume: there's no counter to drift.
//   - A volume is never removed while a node uses it, running or stopped; node commands
//     never delete one (--purge neither).
//   - Nothing here follows a symlink to reach, create or delete a volume.
//   - The lock is the one khaos-nodes.sh's node add takes ('flock 8' on the same file), so
//     no remove can slip in between its checks and docker run.
package volume
