// Package tty is the user's terminal, /dev/tty: a line read without echo (a secret), and
// raw mode for a container's terminal ('cred login').
package tty

import (
	"bufio"
	"errors"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Path is the terminal's; a variable for tests.
var Path = "/dev/tty"

// Open is the terminal. Closing it ends a Read that waits on it: it's polled, not read
// in a blocking system call.
func Open() (*os.File, error) {
	return os.OpenFile(Path, os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0) // #nosec G304 -- the terminal
}

// Have says whether there is a terminal to ask on.
func Have() bool {
	f, err := Open()
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

// IsTerminal says whether f is a terminal.
func IsTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), getTermios) // #nosec G115 -- a file descriptor
	return err == nil
}

// Secret asks on the terminal and reads one line without echoing it; the line's end
// isn't part of it. A paste over several lines (a long token, wrapped where it was
// copied) is all of it: the lines that come right after the first, joined with "\n".
func Secret(prompt string) (string, error) {
	f, err := Open()
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	fd := int(f.Fd()) // #nosec G115 -- a file descriptor
	was, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		return "", err
	}
	quiet := *was
	quiet.Lflag &^= unix.ECHO
	quiet.Lflag |= unix.ICANON | unix.ECHONL
	if err := unix.IoctlSetTermios(fd, setTermios, &quiet); err != nil {
		return "", err
	}
	defer func() { _ = unix.IoctlSetTermios(fd, setTermios, was) }()
	if _, err := f.WriteString(prompt); err != nil {
		return "", err
	}
	r := bufio.NewReader(f)
	line, err := r.ReadString('\n')
	if errors.Is(err, os.ErrClosed) || err != nil && line == "" {
		return "", err
	}
	// the rest of a paste arrives at once; anything typed comes later
	for err == nil {
		_ = f.SetReadDeadline(time.Now().Add(pasteWait))
		var more string
		more, err = r.ReadString('\n')
		line += more
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// pasteWait is how long Secret waits for more of a paste after a line.
const pasteWait = 100 * time.Millisecond

// Line asks on the terminal and reads one line, echoed; the line's end isn't part of it.
func Line(prompt string) (string, error) {
	f, err := Open()
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(prompt); err != nil {
		return "", err
	}
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// Raw puts the terminal f in raw mode, as a container's terminal wants it; restore puts
// it back.
func Raw(f *os.File) (restore func(), err error) {
	fd := int(f.Fd()) // #nosec G115 -- a file descriptor
	was, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		return nil, err
	}
	raw := *was // cfmakeraw
	raw.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	raw.Oflag &^= unix.OPOST
	raw.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	raw.Cflag &^= unix.CSIZE | unix.PARENB
	raw.Cflag |= unix.CS8
	raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(fd, setTermios, &raw); err != nil {
		return nil, err
	}
	return func() { _ = unix.IoctlSetTermios(fd, setTermios, was) }, nil
}

// Size is the terminal's rows and columns; zeros if it can't tell.
func Size(f *os.File) (rows, cols uint) {
	ws, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ) // #nosec G115 -- a file descriptor
	if err != nil {
		return 0, 0
	}
	return uint(ws.Row), uint(ws.Col)
}
