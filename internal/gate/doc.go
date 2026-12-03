// Package gate is the node manager's gate, 'khaos gate': the only thing an SSH login to
// the node manager runs (sshd's ForceCommand, through sudo), and the way the host's own
// khaos reaches it (docker exec).
//
// It reads the command as NUL-separated arguments on stdin (never parsed by a shell),
// works out who called (caller.go), decides what that caller may run (rules.go), writes
// the audit log (audit.go), takes secrets out of the arguments, and hands the command on
// (gate.go): to the Go code of a ported group, in this process (Gate.Ported), or else to
// khaos-nodes.sh, exec'd with no shell in between and the secrets in its environment.
//
// Who called:
//   - the host: no SSH_CLIENT, and KHAOS_CALLER=host:USER (only the host's root can
//     docker exec into the node manager; over SSH, sudo drops KHAOS_CALLER and sshd
//     always sets SSH_CLIENT, so an SSH caller can't pose as the host);
//   - another host's node manager with its sync key: only 'proxy state';
//   - anyone else over SSH: only operations on khaos nodes, never the controller or the
//     node manager.
package gate
