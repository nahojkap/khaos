package tty

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// pty is a new pseudo terminal: its master end, and Path set to its other end.
func pty(t *testing.T) *os.File {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skip("no pseudo terminals here:", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := unix.IoctlSetPointerInt(int(m.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(int(m.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	old := Path
	Path = fmt.Sprintf("/dev/pts/%d", n)
	t.Cleanup(func() { Path = old })
	return m
}

// screen is what the terminal shows: what the master end reads, until quiet.
func screen(t *testing.T, m *os.File) string {
	t.Helper()
	var b bytes.Buffer
	buf := make([]byte, 4096)
	for {
		_ = m.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		n, err := m.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			return b.String()
		}
	}
}

func TestSecret(t *testing.T) {
	m := pty(t)
	go func() {
		time.Sleep(100 * time.Millisecond)
		_, _ = m.WriteString("tok-MARKER\n")
	}()
	got, err := Secret("token (not shown): ")
	if err != nil || got != "tok-MARKER" {
		t.Fatalf("%q, %v", got, err)
	}
	if s := screen(t, m); !strings.HasPrefix(s, "token (not shown): ") || strings.Contains(s, "MARKER") {
		t.Errorf("the terminal showed %q", s)
	}
	// the echo is back on afterwards
	f, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if tio, err := unix.IoctlGetTermios(int(f.Fd()), getTermios); err != nil || tio.Lflag&unix.ECHO == 0 {
		t.Errorf("echo still off: %v", err)
	}
	if !Have() || !IsTerminal(f) {
		t.Error("Have, IsTerminal")
	}
}

func TestSecretPaste(t *testing.T) {
	// a token pasted over two lines (wrapped where it was copied): all of it
	m := pty(t)
	go func() {
		time.Sleep(100 * time.Millisecond)
		_, _ = m.WriteString("sk-ant-oat01-AAA   \n  BBB\n")
	}()
	if got, err := Secret("token: "); err != nil || got != "sk-ant-oat01-AAA   \n  BBB" {
		t.Fatalf("a paste: %q, %v", got, err)
	}
	// a line typed afterwards isn't part of it
	m = pty(t)
	go func() {
		time.Sleep(100 * time.Millisecond)
		_, _ = m.WriteString("first\n")
		time.Sleep(5 * pasteWait)
		_, _ = m.WriteString("later\n")
	}()
	if got, err := Secret("token: "); err != nil || got != "first" {
		t.Fatalf("typed later: %q, %v", got, err)
	}
}

func TestRawAndSize(t *testing.T) {
	m := pty(t)
	if err := unix.IoctlSetWinsize(int(m.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: 132}); err != nil {
		t.Fatal(err)
	}
	f, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if r, c := Size(f); r != 40 || c != 132 {
		t.Errorf("size %d x %d", r, c)
	}
	restore, err := Raw(f)
	if err != nil {
		t.Fatal(err)
	}
	tio, _ := unix.IoctlGetTermios(int(f.Fd()), getTermios)
	if tio.Lflag&(unix.ECHO|unix.ICANON|unix.ISIG) != 0 || tio.Oflag&unix.OPOST != 0 {
		t.Errorf("not raw: %+v", tio)
	}
	restore()
	tio, _ = unix.IoctlGetTermios(int(f.Fd()), getTermios)
	if tio.Lflag&unix.ECHO == 0 || tio.Lflag&unix.ICANON == 0 {
		t.Errorf("not restored: %+v", tio)
	}
	// a Read waiting on it ends when it's closed
	done := make(chan error)
	go func() {
		_, err := f.Read(make([]byte, 1))
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	_ = f.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Error("the Read read something")
		}
	case <-time.After(2 * time.Second):
		t.Error("the Read didn't end with Close")
	}
}

func TestLine(t *testing.T) {
	m := pty(t)
	go func() {
		time.Sleep(100 * time.Millisecond)
		_, _ = m.WriteString("yes\n")
	}()
	got, err := Line("record it? [y/N] ")
	if err != nil || got != "yes" {
		t.Fatalf("%q, %v", got, err)
	}
	if s := screen(t, m); !strings.HasPrefix(s, "record it? [y/N] ") || !strings.Contains(s, "yes") {
		t.Errorf("the terminal showed %q", s)
	}
}
