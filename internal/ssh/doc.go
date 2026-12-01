// Package ssh runs the system's ssh, so the user's keys, agent, ~/.ssh/config and jump
// hosts work, and turns ssh's own failures into errors with a reason and a fix.
//
// Invariant: arguments for the node manager are never parsed by a shell. They go NUL
// separated on stdin; the remote command is always the one word "nodemgr".
package ssh
