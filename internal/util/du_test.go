package util

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

// up to 1.0G, what du -h --apparent-size (coreutils 9) printed for files of these sizes
func TestHumanSize(t *testing.T) {
	for n, want := range map[int64]string{
		-1: "0", 0: "0", 1: "1", 512: "512", 1023: "1023", 1024: "1.0K", 1025: "1.1K",
		10239: "10K", 10240: "10K", 10241: "11K", 1048575: "1.0M", 1048576: "1.0M",
		1572864: "1.5M", 1 << 30: "1.0G", 1<<40 - 1: "1.0T", 1 << 60: "1.0E",
		math.MaxInt64: "8.0E",
	} {
		if got := HumanSize(n); got != want {
			t.Errorf("%d: %s, want %s", n, got, want)
		}
	}
}

func TestDiskUsage(t *testing.T) {
	dir := t.TempDir()
	empty, err := DiskUsage(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "f"), make([]byte, 64<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	one, err := DiskUsage(dir)
	if err != nil || one < empty+64<<10 {
		t.Fatalf("with a 64K file: %d (empty: %d), %v", one, empty, err)
	}
	// a second link and a symlink to it add (almost) nothing
	if err := os.Link(filepath.Join(dir, "f"), filepath.Join(dir, "g")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "f"), filepath.Join(dir, "s")); err != nil {
		t.Fatal(err)
	}
	// a symlink to something big outside isn't followed
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "big"), make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}
	linked, err := DiskUsage(dir)
	if err != nil || linked >= one+64<<10 {
		t.Errorf("links counted twice or followed: %d, was %d, %v", linked, one, err)
	}
	if _, err := DiskUsage(filepath.Join(dir, "missing")); err == nil {
		t.Error("a missing root: no error")
	}
}
