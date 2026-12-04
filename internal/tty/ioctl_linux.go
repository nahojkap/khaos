package tty

import "golang.org/x/sys/unix"

// the termios ioctls, by their Linux names
const (
	getTermios = unix.TCGETS
	setTermios = unix.TCSETS
)
