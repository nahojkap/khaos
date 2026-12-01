// Package docker is the small part of the Docker Engine that khaos uses, behind an
// interface (Engine), so commands are tested with dockertest's fake. It grows with each
// command group that's ported.
//
// Invariant: exec takes an argv, never a shell string; secrets go on its stdin.
package docker
