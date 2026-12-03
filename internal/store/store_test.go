package store

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestWriteRead(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	for _, data := range []string{"one\n", "two\n"} {
		if err := Write(p, []byte(data), 0o640); err != nil {
			t.Fatal(err)
		}
		got, err := Read(p)
		if err != nil || string(got) != data {
			t.Fatalf("%q, %v", got, err)
		}
	}
	st, err := os.Stat(p)
	if err != nil || st.Mode() != 0o640 {
		t.Errorf("mode %v, %v", st.Mode(), err)
	}
	if err := Write(filepath.Join(p, "sub"), nil, 0o600); err == nil {
		t.Error("wrote under a file")
	}
	left, err := os.ReadDir(filepath.Dir(p))
	if err != nil || len(left) != 1 {
		t.Errorf("left over: %v, %v", left, err)
	}
}

func TestWriteReplacesALinkNotItsTarget(t *testing.T) {
	d := t.TempDir()
	target, link := filepath.Join(d, "target"), filepath.Join(d, "link")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(link); err == nil {
		t.Error("read through a symlink")
	}
	if err := Write(link, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "keep" {
		t.Errorf("wrote through the link: %q", got)
	}
}

func TestReadRefuses(t *testing.T) {
	d := t.TempDir()
	if _, err := Read(d); err == nil {
		t.Error("read a directory")
	}
	big := filepath.Join(d, "big")
	if err := os.WriteFile(big, bytes.Repeat([]byte("x"), maxFile+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(big); err == nil {
		t.Error("read a file over the limit")
	}
	if _, err := Read(filepath.Join(d, "none")); !os.IsNotExist(err) {
		t.Errorf("missing: %v", err)
	}
}

func TestCheckPrivate(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "f")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	me := uint32(os.Getuid())
	if err := CheckPrivate(p, me); err != nil {
		t.Error(err)
	}
	if CheckPrivate(p, me+1) == nil {
		t.Error("another owner")
	}
	for _, m := range []os.FileMode{0o640, 0o604, 0o620} {
		if err := os.Chmod(p, m); err != nil {
			t.Fatal(err)
		}
		if CheckPrivate(p, me) == nil {
			t.Errorf("mode %o", m)
		}
	}
	l := filepath.Join(d, "l")
	if err := os.Symlink(p, l); err != nil {
		t.Fatal(err)
	}
	if CheckPrivate(l, me) == nil {
		t.Error("a symlink")
	}
	if CheckPrivate(filepath.Join(d, "none"), me) == nil {
		t.Error("missing")
	}
}

// The lock must be the one flock(1) takes: khaos-nodes.sh uses that.
func TestLockExcludesFlock(t *testing.T) {
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("no flock(1)")
	}
	p := filepath.Join(t.TempDir(), ".lock")
	l, err := Acquire(p)
	if err != nil {
		t.Fatal(err)
	}
	if exec.Command("flock", "-n", p, "true").Run() == nil {
		t.Error("flock(1) got a held lock")
	}
	got := make(chan error, 1)
	go func() {
		l2, err := Acquire(p)
		if err == nil {
			err = l2.Release()
		}
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatal("a second Acquire didn't wait:", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if err := <-got; err != nil {
		t.Error(err)
	}
	if err := exec.Command("flock", "-n", p, "true").Run(); err != nil {
		t.Error("a released lock is still held:", err)
	}
}

func TestPrivateDir(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "d")
	for range 2 { // made, then kept
		if err := PrivateDir(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := PrivateDir(p); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(p); err != nil || st.Mode() != fs.ModeDir|0o700 {
		t.Errorf("%v %v", st.Mode(), err)
	}
	link, file := filepath.Join(dir, "link"), filepath.Join(dir, "file")
	if err := os.Symlink(p, link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{link, file, filepath.Join(dir, "missing", "d")} {
		if err := PrivateDir(bad); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
	if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("the link's target changed: %v %v", st.Mode(), err)
	}
}
