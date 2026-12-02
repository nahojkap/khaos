package ui

import (
	"bytes"
	"os"
	"testing"
)

func TestOutput(t *testing.T) {
	var out, err bytes.Buffer
	u := &Term{Out: &out, Err: &err}
	u.Logf("did %s", "it")
	u.Warnf("but")
	u.Printf("res %d\n", 1)
	if e := u.Table([]string{"NAME", "IP"}, [][]string{{"longer", "x"}, {"a", "y"}}); e != nil {
		t.Fatal(e)
	}
	if e := u.JSON(map[string]int{"a": 1}); e != nil {
		t.Fatal(e)
	}
	if got, want := out.String(), "res 1\nNAME    IP\nlonger  x\na       y\n{\n  \"a\": 1\n}\n"; got != want {
		t.Errorf("out %q, want %q", got, want)
	}
	if got, want := err.String(), "==> did it\n!! but\n"; got != want {
		t.Errorf("err %q, want %q", got, want)
	}
	err.Reset()
	u.Color = true
	u.Warnf("x")
	if got, want := err.String(), "\x1b[1;33m!!\x1b[0m x\n"; got != want {
		t.Errorf("colour %q, want %q", got, want)
	}
}

func TestNoColorOnAFile(t *testing.T) {
	f, err := os.Create(t.TempDir() + "/f")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if New(f, f).Color {
		t.Error("colour on a file")
	}
}
