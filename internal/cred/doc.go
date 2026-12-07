// Package cred is the cred command group in the node manager: set, remove, list, push and
// clear the host's credentials (docs/specs/credentials.md). Which node gets what is
// package grant's; this package changes the store and copies it into the nodes.
//
// It runs in the node manager only, from its gate: the host's own calls and remote ones
// alike come through there. 'cred login' and 'cred share' are the host's khaos's;
// the login container they use is made and removed here (login-create, login-done).
//
// A node gets its credentials as ~/.config/khaos/creds.env (export lines, read by login
// shells), written as its login user with 'docker exec' from stdin, and codex's key
// through 'codex login --with-api-key', also from stdin. With claude, Claude Code's
// first-start questions are answered in ~/.claude.json (no secret in it).
//
// Invariants:
//   - Secrets are never in an argv, a log or output: a value reaches a node only on a
//     stdin, never in a command line or a container's environment, and only its
//     fingerprint is ever printed.
//   - Credentials are never mounted into a node, nor written into its home from the
//     host: only the node's own user writes them there.
//   - No node may gain credentials through trust: 'cred set' is refused if the new
//     value or scope would give members of a trust group different credentials.
package cred
