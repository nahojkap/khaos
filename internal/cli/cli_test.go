package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/gate"
	"github.com/nahojkap/khaos/internal/ui"
	"github.com/nahojkap/khaos/internal/version"
)

// result is what a command line did.
type result struct {
	exit     int
	out, err string
}

func run(t *testing.T, env []string, args ...string) result {
	t.Helper()
	var out, errOut bytes.Buffer
	a := &App{Table: Table(), UI: &ui.Term{Out: &out, Err: &errOut}, Env: env}
	r := result{exit: a.Main(context.Background(), args)}
	r.out, r.err = out.String(), errOut.String()
	return r
}

func TestVersion(t *testing.T) {
	if r := run(t, nil, "version"); r.exit != 0 || r.out != "khaos "+version.Version+"\n" {
		t.Errorf("%+v", r)
	}
	if r := run(t, nil, "version", "--images"); r.exit != 0 ||
		r.out != "controller=khaos-controller:latest\nnodemgr=khaos-nodemgr:latest\nproxy=khaos-proxy:latest\nwg=khaos-wg:latest\nnode=khaos-node:latest\n" {
		t.Errorf("--images: %+v", r)
	}
}

// a group on its own: its help on stdout, a usage error (and nothing else, before any
// host is reached); --help: the same, exit 0; an unknown command of it: a usage error
func TestGroups(t *testing.T) {
	for _, g := range []string{"node", "volume", "cred", "trust-group", "proxy", "controller", "manager"} {
		help := run(t, nil, "help", g)
		if help.exit != 0 || !strings.HasPrefix(help.out, "Usage: khaos "+g+" ") || !strings.Contains(help.out, "\nCommands:\n") {
			t.Errorf("help %s: %+v", g, help)
		}
		for _, args := range [][]string{{g}, {"-H", "7", g}} {
			if r := run(t, nil, args...); r.exit != 2 || r.out != help.out || r.err != "" {
				t.Errorf("%q: %+v", args, r)
			}
		}
		for _, h := range []string{"--help", "-h"} {
			if r := run(t, nil, g, h); r.exit != 0 || r.out != help.out || r.err != "" {
				t.Errorf("%s %s: %+v", g, h, r)
			}
		}
		if r := run(t, nil, g, "bogus"); r.exit != 2 || !strings.Contains(r.err, "khaos: "+g+": no command 'bogus'") || !strings.Contains(r.err, "\nusage: khaos "+g+" ") {
			t.Errorf("%s bogus: %+v", g, r)
		}
	}
	// the first word of commands of their own
	if r := run(t, nil, "proxy", "domains"); r.exit != 2 || !strings.Contains(r.err, "khaos: proxy domains: which command? (list, add, remove)\nusage: khaos proxy domains list|add|remove …\n") {
		t.Errorf("proxy domains: %+v", r)
	}
	// the topics: under a group's commands, and on their own
	if r := run(t, nil, "help", "node"); !strings.Contains(r.out, "\nMounts (node add;") {
		t.Errorf("node's topic: %s", r.out)
	}
	if r := run(t, nil, "help", "hosts"); r.exit != 0 || !strings.HasPrefix(r.out, "Which host runs a command") {
		t.Errorf("hosts: %+v", r)
	}
	for _, bad := range []string{"../app", "topics/hosts", "hosts.txt"} {
		if r := run(t, nil, "help", bad); r.exit != 2 {
			t.Errorf("help %s: %+v", bad, r)
		}
	}
}

// in the node manager, a command line never reaches a node manager: the gate is its way in
func TestNotInTheManager(t *testing.T) {
	r := run(t, []string{"NODEMGR=1"}, "node", "list")
	if r.exit != 1 || !strings.Contains(r.err, "node list: comes to the node manager through its gate") {
		t.Errorf("%+v", r)
	}
}

func TestUsageErrors(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "no command"},
		{[]string{"bogus"}, "unknown command 'bogus'"},
		{[]string{"help", "bogus"}, "unknown command 'bogus'"},
		{[]string{"-x", "node"}, "unknown option '-x'"},
		{[]string{"-H"}, "-H needs a value"},
		{[]string{"-H", "", "node"}, "-H needs a value"},
		{[]string{"version", "--value=sk-MARKER"}, "version: unknown option '--value'"},
		{[]string{"version", "x"}, "version: too many arguments"},
		{[]string{"-H", "2", "version"}, "version: runs here"},
		{[]string{"-H", "2", "gate"}, "gate: runs here"},
		{[]string{"--via", "x", "gate"}, "gate: runs here"},
		{[]string{"gate", "node"}, "gate: too many arguments"},
	} {
		r := run(t, nil, c.args...)
		if r.exit != 2 || !strings.Contains(r.err, c.want) || !strings.Contains(r.err, "\nusage: khaos") ||
			strings.Contains(r.err, "MARKER") || r.out != "" {
			t.Errorf("%q: %+v", c.args, r)
		}
	}
}

func TestParse(t *testing.T) {
	c := &Command{Path: "x", MaxArgs: 3, Options: []Option{{"--tag", "T", "a tag"}, {"--all", "", "all"}}}
	in, err := parse(c, []string{"a", "--tag", "-v", "--all", "-", "--", "--tag"})
	if err != nil || !slices.Equal(in.Args, []string{"a", "-", "--tag"}) || in.Options["--tag"] != "-v" || len(in.Options) != 2 {
		t.Errorf("%+v %v", in, err)
	}
	for _, bad := range [][]string{{"--tag"}, {"--all", "--all"}, {"a", "b", "c", "d"}} {
		if _, err := parse(c, bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if got := c.usage(); got != "khaos x [--tag T] [--all]" {
		t.Error(got)
	}
	// a Many option: every value, in order; a flag still once
	m := &Command{Path: "x", Many: []string{"--member"}, Options: []Option{{"--member", "LINE", "one"}, {"--all", "", "all"}}}
	in, err = parse(m, []string{"--member", "a b", "--all", "--member", "", "--member", "-c"})
	if err != nil || !slices.Equal(in.All["--member"], []string{"a b", "", "-c"}) || len(in.Options) != 1 || len(in.All) != 1 {
		t.Errorf("%+v %v", in, err)
	}
	if in, err = parse(m, nil); err != nil || in.All["--member"] != nil {
		t.Errorf("none: %+v %v", in, err)
	}
	for _, bad := range [][]string{{"--member"}, {"--all", "--all"}} {
		if _, err := parse(m, bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if got := m.usage(); got != "khaos x [--member LINE]... [--all]" {
		t.Error(got)
	}
	// too long for a line: [OPTIONS]
	long := &Command{Path: "x y", Args: "NAME", Options: []Option{
		{"--aaaaaaaaaa", "AAAAAAAAAA", "a"}, {"--bbbbbbbbbb", "BBBBBBBBBB", "b"}, {"--cccccccccc", "CCCCCCCCCC", "c"},
	}}
	if got := long.usage(); got != "khaos x y NAME [OPTIONS]" {
		t.Error(got)
	}
	long.Options = long.Options[:2]
	if got := long.usage(); got != "khaos x y NAME [--aaaaaaaaaa AAAAAAAAAA] [--bbbbbbbbbb BBBBBBBBBB]" {
		t.Error(got)
	}
}

func TestHelp(t *testing.T) {
	want := run(t, nil, "help")
	if want.exit != 0 || !strings.Contains(want.out, "trust-group") {
		t.Errorf("%+v", want)
	}
	for _, args := range [][]string{{"--help"}, {"-h"}, {"-H", "1", "--help"}} {
		if r := run(t, nil, args...); r.exit != 0 || r.out != want.out {
			t.Errorf("%q: %+v", args, r)
		}
	}
	byHelp, byOption := run(t, nil, "help", "version"), run(t, nil, "version", "--help")
	if byHelp.exit != 0 || byHelp.out != byOption.out || !strings.HasPrefix(byHelp.out, "Usage: khaos version [--images]\n\nThe version") {
		t.Errorf("%+v", byHelp)
	}
	layout := commandHelp(&Command{
		Path: "x y", Args: "Z", Summary: "Do it.", Topic: "xs", Examples: []string{"khaos x y 1"},
		Options: []Option{{"--tag", "T", "only T"}, {"--all", "", "all of them"}},
	})
	if layout != "Usage: khaos x y Z [--tag T] [--all]\n\nDo it.\n\nOptions:\n  --tag T   only T\n  --all     all of them\n\n"+
		"Examples:\n  khaos x y 1\n\nMore: khaos help xs\n" {
		t.Error(layout)
	}
}

// ownSummary are the options that mean something else in some commands.
var ownSummary = map[string]bool{"--machine": true, "--tag": true, "--ip": true, "--image": true, "--mode": true, "--replace": true, "--purge": true}

// The rules every entry of the table keeps.
func TestTable(t *testing.T) {
	described := map[string]Option{}
	seen := map[string]bool{}
	help := overview(Table())
	for _, c := range Table() {
		if c.Summary == "" || seen[c.Path] || len(c.Examples) > 3 {
			t.Errorf("%s: no summary, twice in the table, or over three examples", c.Path)
		}
		seen[c.Path] = true
		if c.Run != nil || c.Manager != nil {
			help += commandHelp(c)
		}
		if c.Run != nil && c.Manager != nil && c.Gate == nil {
			t.Errorf("%s: both Run and Manager, without Gate's options", c.Path)
		}
		if c.HostOnly && c.Manager == nil || c.OneHost && c.Manager == nil || c.Hosts && c.Run == nil {
			t.Errorf("%s: HostOnly, OneHost: a node manager's command; Hosts: a Run", c.Path)
		}
		for _, m := range c.Many {
			o, ok := find(c.Options, m)
			g, inGate := find(c.gateOptions(), m)
			if (!ok || o.Value == "") && (!inGate || g.Value == "") {
				t.Errorf("%s: Many %s isn't one of its options with a value", c.Path, m)
			}
		}
		if _, ok := find(c.gateOptions(), "--ssh-config"); ok {
			t.Errorf("%s: the gate takes --ssh-config", c.Path)
		}
		for _, o := range c.Options {
			if d, ok := described[o.Name]; o.Summary == "" || ok && d.Value != o.Value || ok && d.Summary != o.Summary && !ownSummary[o.Name] {
				t.Errorf("%s %s: no description, or not the same as elsewhere", c.Path, o.Name)
			}
			described[o.Name] = o
		}
	}
	for _, l := range strings.Split(help, "\n") {
		if utf8.RuneCountInString(l) > 80 {
			t.Errorf("over 80 columns: %s", l)
		}
	}
}

// 'khaos gate' runs the node manager's gate on the App's stdin and environment, and an
// allowed command in this process
func TestGate(t *testing.T) {
	var out, errOut bytes.Buffer
	dir := t.TempDir()
	a := &App{
		Table: Table(), UI: &ui.Term{Out: &out, Err: &errOut},
		Env:    []string{"KHAOS_CALLER=host:admin"},
		Stdin:  strings.NewReader(strings.Join(version.Stated([]string{"node", "list"}), "\x00") + "\x00"),
		Docker: func() (docker.Engine, error) { return nil, errors.New("no docker here") },
	}
	a.Gate = func() *gate.Gate {
		return &gate.Gate{
			Env: a.Env, Stdin: a.Stdin, UI: a.UI, Ported: a.Ported, Version: version.Version,
			Roles: func(context.Context, string) (string, error) { return "", nil },
			Umask: func(int) int { return 0 }, Now: time.Now,
			Conf: dir + "/khaos.conf", SyncKeys: dir + "/sync", Console: dir + "/console",
		}
	}
	if err := os.WriteFile(dir+"/khaos.conf", []byte("HOST_ID=1\nSTATE_DIR="+dir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := a.Main(context.Background(), []string{"gate"}); code != 1 || !strings.Contains(errOut.String(), "no docker here") {
		t.Errorf("exit %d, %s", code, errOut.String())
	}
	a.Stdin = strings.NewReader(strings.Join(version.Stated([]string{"manager", "stop"}), "\x00") + "\x00")
	errOut.Reset()
	if code := a.Main(context.Background(), []string{"gate"}); code != 2 ||
		errOut.String() != "khaos: 'manager' is not a node-manager command\n" {
		t.Errorf("exit %d, %q", code, errOut.String())
	}
}

// the reference has a section for every command, and the help's other parts
func TestMarkdown(t *testing.T) {
	r := run(t, nil, "help", "--markdown")
	if r.exit != 0 || !strings.HasPrefix(r.out, "# Command reference\n") {
		t.Fatalf("%+v", r)
	}
	for _, c := range Table() {
		if strings.Contains(c.Path, " ") || c.Run != nil || c.Manager != nil {
			if !strings.Contains(r.out, "\n### khaos "+c.Path+"\n") {
				t.Errorf("no section for %s", c.Path)
			}
		}
	}
	for _, want := range []string{"| `-H ID[,ID]` |", "## Which host\n", "\nMounts (node add;", "| `--ssh-config` | also in your ~/.ssh/config and known_hosts |"} {
		if !strings.Contains(r.out, want) {
			t.Errorf("no %q", want)
		}
	}
	if r := run(t, nil, "help", "node", "--markdown"); r.exit != 2 || !strings.Contains(r.err, "help --markdown: every command, no COMMAND") {
		t.Errorf("with a command: %+v", r)
	}
}
