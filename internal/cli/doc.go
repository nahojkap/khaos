// Package cli has the command table — every command declared once — and what reads it:
// argument parsing, help, and the choice between a command's Go code and the fallback.
//
// During the port a group that isn't ported yet is run by khaos-nodes.sh with the same
// arguments and environment. The table decides which: a group is ported when it has a Run.
package cli
