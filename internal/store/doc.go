// Package store reads and writes the files under the state directory.
//
// A write replaces the whole file at once, a reader never follows a symlink, and a lock
// is a flock(2) lock, the one flock(1) takes, so a script can take it too.
package store
