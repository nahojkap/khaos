package conf

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	c, err := Parse(`# khaos.conf
HOST_ID=1
STATE_DIR=/etc/khaos-dev   # a comment
EMPTY=
EMPTY2=""   # empty too
Q="a b \"c\" \\ \$"
S='it''s'
H=a#b
KHAOS_TO_EDGE=( "tcp:10.20.0.10:3128" )   # the edge proxy
CTRL_TO_KHAOS=(
  "tcp::22"     # ssh
  'icmp::'
  plain
)
NONE=()
TWICE=1
TWICE=( x y )
`)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{
		"HOST_ID": "1", "STATE_DIR": "/etc/khaos-dev", "EMPTY": "", "EMPTY2": "", "Q": `a b "c" \ $`,
		"S": "its", "H": "a#b", "KHAOS_TO_EDGE": "tcp:10.20.0.10:3128", "NONE": "", "TWICE": "x",
	} {
		if got, ok := c.Scalar(k); !ok || got != want {
			t.Errorf("%s = %q, %v; want %q", k, got, ok, want)
		}
	}
	if got, _ := c.Array("CTRL_TO_KHAOS"); !reflect.DeepEqual(got, []string{"tcp::22", "icmp::", "plain"}) {
		t.Errorf("CTRL_TO_KHAOS = %q", got)
	}
	if got, _ := c.Array("HOST_ID"); !reflect.DeepEqual(got, []string{"1"}) {
		t.Errorf("HOST_ID as an array = %q", got)
	}
	if _, ok := c.Scalar("MISSING"); ok {
		t.Error("MISSING is set")
	}
}

// what bash would run, or what isn't an assignment, is refused with its line
func TestParseRefuses(t *testing.T) {
	for text, want := range map[string]string{
		"A=$HOME":               "line 1: $",
		"A=\"${X:-y}\"":         "line 1: $",
		"\nA=`id`":              "line 2: `",
		"A=$(id)":               "line 1: $",
		"A=1; rm -rf /":         "line 1: ;",
		"A=1 B=2":               "line 1: more than one",
		"A=1 cmd":               "line 1: more than one",
		"source /etc/x":         "line 1: not an assignment",
		"export A=1":            "line 1: not an assignment",
		"A+ =1":                 "line 1: not an assignment",
		"A++=1":                 "line 1: not an assignment",
		"1A=1":                  "line 1: not an assignment",
		"A=(\n x\n":             "isn't closed",
		"A='x":                  "isn't closed",
		"A=\"x":                 "isn't closed",
		"A=x\\\n":               `a \ at the end`,
		"A=( $(id) )":           "line 1: $",
		"A=x >/tmp/f":           "line 1: more than one",
		"A=x>/tmp/f":            "line 1: >",
		"A=(\n 'a'\n \"$x\"\n)": "line 3: $",
	} {
		_, err := Parse(text)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", text, err, want)
		}
	}
}

func TestStateDir(t *testing.T) {
	for text, want := range map[string]string{
		"": DefaultStateDir, "STATE_DIR=": DefaultStateDir, "STATE_DIR=/srv/k": "/srv/k",
	} {
		c, err := Parse(text)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := c.StateDir(); err != nil || got != want {
			t.Errorf("%q: %q, %v; want %q", text, got, err, want)
		}
	}
	c, _ := Parse("STATE_DIR=etc/khaos")
	if _, err := c.StateDir(); err == nil {
		t.Error("a relative STATE_DIR was taken")
	}
}

func TestLoad(t *testing.T) {
	d := t.TempDir()
	c, err := Load(filepath.Join(d, "none"))
	if err != nil {
		t.Fatal("a missing file:", err)
	}
	if s, _ := c.StateDir(); s != DefaultStateDir {
		t.Errorf("a missing file's STATE_DIR is %q", s)
	}
	p := filepath.Join(d, "khaos.conf")
	if err := os.WriteFile(p, []byte("STATE_DIR=/x\nA=$B\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), p+": line 2") {
		t.Errorf("bad file: %v", err)
	}
	if err := os.Symlink(p, filepath.Join(d, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(filepath.Join(d, "link")); err == nil {
		t.Error("a symlink was followed")
	}
}
