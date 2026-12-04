// Package cli has the command table — every command declared once — and what reads it:
// argument parsing, help, and where a command runs.
//
// A command's Run runs where khaos does (on the host: manager, controller status; on the
// client: trust-group link). A Manager runs in the node manager, from its gate; from a
// command line, the client sends it there (client.go): this host's with docker exec,
// others' over SSH.
package cli
