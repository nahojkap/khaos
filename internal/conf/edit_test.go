package conf

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const sample = `# khaos.conf
HOST_ID=1
STATE_DIR=/etc/khaos-dev   # a comment
NODE_PROXY=""
KHAOS_TO_EDGE=( "tcp:10.20.0.53:53" )
CTRL_TO_EDGE=()
Q="a b \"c\" \\ \$"
S='it''s'
LIST=(
  "tcp::22"     # ssh
  'icmp::'
)
NODE_PROXY="http://old:3128"
NO_NEWLINE=x`

func write(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "khaos.conf")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEdit(t *testing.T) {
	p := write(t, sample)
	before, _ := os.Stat(p)
	day := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	if err := Append(p, "KHAOS_TO_EDGE", "tcp:10.20.0.10:3128", "khaos -> the edge proxy", day); err != nil {
		t.Fatal(err)
	}
	if err := Append(p, "CTRL_TO_EDGE", "tcp:10.20.0.10:3128", "controllers -> the edge proxy", day); err != nil {
		t.Fatal(err)
	}
	if err := Set(p, "NODE_PROXY", "http://10.20.0.10:3128", "proxy for new nodes (proxy start)"); err != nil {
		t.Fatal(err)
	}
	if err := Set(p, "NEW", "1", "a new one"); err != nil {
		t.Fatal(err)
	}
	got := read(t, p)
	want := strings.Replace(sample, "NODE_PROXY=\"\"\n", "NODE_PROXY=\"http://10.20.0.10:3128\"   # set by khaos: proxy for new nodes (proxy start)\n", 1)
	want = strings.Replace(want, "NODE_PROXY=\"http://old:3128\"\n", "", 1) + "\n" +
		"\n# added by khaos (2026-12-04): khaos -> the edge proxy\nKHAOS_TO_EDGE+=( \"tcp:10.20.0.10:3128\" )\n" +
		"\n# added by khaos (2026-12-04): controllers -> the edge proxy\nCTRL_TO_EDGE+=( \"tcp:10.20.0.10:3128\" )\n" +
		"NEW=\"1\"   # set by khaos: a new one\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	// in place: the same file, as the node manager's bind mount has it
	after, _ := os.Stat(p)
	if !os.SameFile(before, after) || after.Mode().Perm() != 0o600 {
		t.Error("not changed in place")
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if a, _ := c.Array("KHAOS_TO_EDGE"); !reflect.DeepEqual(a, []string{"tcp:10.20.0.53:53", "tcp:10.20.0.10:3128"}) {
		t.Errorf("KHAOS_TO_EDGE %q", a)
	}
	sameInBash(t, p, c)
}

func TestEditRefuses(t *testing.T) {
	p := write(t, sample)
	day := time.Now()
	for name, err := range map[string]error{
		"quote":      Set(p, "NODE_PROXY", `x"; rm -rf /; "`, "why"),
		"expansion":  Set(p, "NODE_PROXY", "$(id)", "why"),
		"space":      Append(p, "KHAOS_TO_EDGE", "a b", "why", day),
		"bad name":   Set(p, "A;B", "x", "why"),
		"newline":    Set(p, "NODE_PROXY", "x", "why\nrm -rf /"),
		"array":      Set(p, "LIST", "x", "why"),
		"not parsed": Set(write(t, "A=$B\n"), "C", "x", "why"),
	} {
		if err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	if read(t, p) != sample {
		t.Error("a refused change changed the file")
	}
	d := t.TempDir()
	if err := os.Symlink(p, filepath.Join(d, "link")); err != nil {
		t.Fatal(err)
	}
	if err := Set(filepath.Join(d, "link"), "NEW", "1", "why"); err == nil {
		t.Error("a symlink was followed")
	}
}

func TestAppendParse(t *testing.T) {
	c, err := Parse("A=( a )\nA+=( b c )\nS=x\nS+=y\nT=x\nT+=( y )\nU=( u )\nU+=v\nE=()\nE+=w\nN+=( n )\n")
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string][]string{
		"A": {"a", "b", "c"}, "S": {"xy"}, "T": {"x", "y"}, "U": {"uv"}, "E": {"w"}, "N": {"n"},
	} {
		if got, _ := c.Array(k); !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	sameInBash(t, write(t, "A=( a )\nA+=( b c )\nS=x\nS+=y\nT=x\nT+=( y )\nU=( u )\nU+=v\nE=()\nE+=w\nN+=( n )\n"), c)
}

// sameInBash: bash reads the file at p (bash -n, then sourced in a clean shell) as c has it.
func sameInBash(t *testing.T, p string, c *Conf) {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	if out, err := exec.Command(bash, "-n", p).CombinedOutput(); err != nil { // #nosec G204
		t.Fatalf("bash -n: %v: %s", err, out)
	}
	var names []string
	for k := range c.scalars {
		names = append(names, k)
	}
	for k := range c.arrays {
		names = append(names, k)
	}
	// each value, then each array element, on a line of its own, NUL-free
	script := `set -euo pipefail; source "$1"; shift; for n in "$@"; do declare -n v=$n; printf '%s=' "$n"; for x in "${v[@]}"; do printf '[%s]' "$x"; done; echo; done`
	out, err := exec.Command(bash, append([]string{"--noprofile", "--norc", "-c", script, "_", p}, names...)...).CombinedOutput() // #nosec G204
	if err != nil {
		t.Fatalf("bash: %v: %s", err, out)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		n, v, _ := strings.Cut(l, "=")
		got, _ := c.Array(n)
		var b strings.Builder
		for _, x := range got {
			b.WriteString("[" + x + "]")
		}
		if b.String() != v {
			t.Errorf("%s: bash %s, Go %s", n, v, b.String())
		}
	}
}

// the shipped example, and the dev container's conf: bash and khaos read the same values
func TestConfsInBash(t *testing.T) {
	for _, p := range []string{"../../khaos.conf.example", "../../.devcontainer/khaos.dev.conf"} {
		c, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		sameInBash(t, p, c)
	}
}
