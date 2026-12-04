package tty

import "golang.org/x/sys/unix"

// the termios ioctls, by their BSD (macOS) names
const (
	getTermios = unix.TIOCGETA
	setTermios = unix.TIOCSETA
)
