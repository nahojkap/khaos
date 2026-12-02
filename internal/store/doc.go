// Package store reads and writes the files under the state directory.
//
// During the port khaos-nodes.sh uses the same files and the same flock(2) locks, so
// either can run any command. A write replaces the whole file at once, and a reader never
// follows a symlink.
package store
