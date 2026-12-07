package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/errs"
	nodemgr "github.com/nahojkap/khaos/internal/manager"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/ssh"
	"github.com/nahojkap/khaos/internal/ui"
	"github.com/nahojkap/khaos/internal/version"
)

// client is khaos on a command line: on host 1 (its khaos.conf, as root, Docker with the
// khaos network and a current node manager), or elsewhere.
type client struct {
	t                *testing.T
	a                *App
	engine           *dockertest.Engine
	out, err         bytes.Buffer
	dir, state, conf string
	home             string // the user's
	gates            []gateCall
	onGate           func(args []string) (out, errOut string, exit int)
	ssh              []ssh.Call
	onSSH            func(c ssh.Call) error
	applied          []string
	asked            []string
	answer           string
}

// gateCall is one 'docker exec nodemgr khaos gate'.
type gateCall struct {
	args []string
	env  []string
}

func newClient(t *testing.T, conf string) *client {
	t.Helper()
	c := &client{t: t, dir: t.TempDir()}
	c.state, c.conf, c.home = filepath.Join(c.dir, "state"), filepath.Join(c.dir, "khaos.conf"), filepath.Join(c.dir, "home")
	for _, d := range []string{c.state, c.home} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(c.conf, []byte("HOST_ID=1\nSTATE_DIR="+c.state+"\n"+conf), 0o600); err != nil {
		t.Fatal(err)
	}
	// the user has recorded hosts 1-6's node managers' keys
	var pins strings.Builder
	for id := 1; id <= 6; id++ {
		fmt.Fprintf(&pins, "khaos-h%d %s\n", id, testKey(id))
	}
	if err := os.MkdirAll(filepath.Join(c.home, ".config", "khaos"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.home, ".config", "khaos", "known_hosts"), []byte(pins.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	c.engine = &dockertest.Engine{
		Networks: []string{"khaos"},
		All: []docker.Container{{
			Name: nodemgr.Name, State: "running", Image: "sha256:mgr",
			Labels: map[string]string{model.LabelNode: model.KindManager, model.LabelMountRoots: ""},
		}},
		Images: map[string]docker.Image{"khaos-nodemgr:latest": {ID: "sha256:mgr"}},
	}
	c.engine.OnExec = func(x dockertest.Call) (string, string, int) {
		switch strings.Join(x.Argv, " ") {
		case nodemgr.Binary + " version":
			return "khaos " + version.Version + "\n", "", 0
		case nodemgr.Binary + " gate":
			args := strings.Split(strings.TrimSuffix(x.Stdin, "\x00"), "\x00")
			if len(args) < 2 || args[0] != version.Arg || args[1] != version.Version {
				t.Errorf("the gate got no version first: %q", args)
			} else {
				args = args[2:]
			}
			c.gates = append(c.gates, gateCall{args, x.Env})
			if c.onGate != nil {
				return c.onGate(args)
			}
			return "done: " + strings.Join(args[:min(2, len(args))], " ") + "\n", "", 0 // never a secret
		}
		t.Errorf("exec %q", x.Argv)
		return "", "", 1
	}
	c.a = &App{
		Table: Table(), UI: &ui.Term{Out: &c.out, Err: &c.err}, Env: []string{"CONF=" + c.conf},
		Stdin:  strings.NewReader(""),
		Docker: func() (docker.Engine, error) { return c.engine, nil },
		Now:    func() time.Time { return time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC) },
		Euid:   func() int { return 0 }, Home: c.dir, Sleep: func(time.Duration) {},
		SSH: func(_ context.Context, x ssh.Call) error {
			if len(x.Args) < 2 || x.Args[0] != version.Arg || x.Args[1] != version.Version {
				t.Errorf("ssh: no version first: %q", x.Args)
			} else {
				x.Args = x.Args[2:] // the command, as the tests check it
			}
			c.ssh = append(c.ssh, x)
			if c.onSSH != nil {
				return c.onSSH(x)
			}
			_, _ = x.Stdout.Write([]byte("over ssh: " + strings.Join(x.Args[:min(2, len(x.Args))], " ") + "\n"))
			return nil
		},
		Apply: func(_ context.Context, conf string) error { c.applied = append(c.applied, conf); return nil },
		Addrs: func() []string { return []string{"127.0.0.1", "192.168.1.10"} },
		LANAddr: func(context.Context) string {
			return "192.168.1.10"
		},
		User: func() string { return "alice" },
		LookupUser: func(name string) (*user.User, error) {
			return &user.User{Username: name, Uid: "1234", Gid: "1235", HomeDir: c.home}, nil
		},
		Fetch: func(_ context.Context, url string) (string, error) {
			if url == "https://github.com/u.keys" {
				return "ssh-ed25519 GGGG u\n", nil
			}
			return "", errors.New("404 Not Found")
		},
		Secret: func(prompt string) (string, error) {
			c.asked = append(c.asked, prompt)
			if c.answer == "" {
				return "", errors.New("no terminal")
			}
			return c.answer, nil
		},
		HaveTerminal: func() bool { return true },
	}
	return c
}

// testKey is an ed25519 public key, one per n.
func testKey(n int) string {
	return "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI" + strings.Repeat(string(rune('A'+n)), 42) + "q"
}

func (c *client) run(args ...string) int {
	c.t.Helper()
	c.out.Reset()
	c.err.Reset()
	return c.a.Main(context.Background(), args)
}

// env adds to the environment.
func (c *client) env(kv ...string) { c.a.Env = append(c.a.Env, kv...) }

// notHost makes this a machine without khaos.conf: a controller, a remote client.
func (c *client) notHost() {
	if err := os.Remove(c.conf); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) gateArgs() [][]string {
	var out [][]string
	for _, g := range c.gates {
		out = append(out, g.args)
	}
	return out
}

func TestClientOnTheHost(t *testing.T) {
	c := newClient(t, "")
	c.env("SUDO_USER=bob")
	if code := c.run("node", "list"); code != 0 || c.out.String() != "done: node list\n" {
		t.Fatalf("exit %d: %s %s", code, c.out.String(), c.err.String())
	}
	if g := c.gates[0]; !slices.Equal(g.env, []string{"KHAOS_CALLER=host:bob"}) {
		t.Errorf("env %q", g.env)
	}
	// its own ID with -H, or KHAOS_HOST: the same
	for _, args := range [][]string{{"-H", "1", "node", "list"}, {"node", "list"}} {
		c.gates = nil
		if args[0] == "node" {
			c.env("KHAOS_HOST=2")
		}
		if code := c.run(args...); code != 0 || len(c.gates) != 1 || c.ssh != nil {
			t.Errorf("%q: exit %d, %d gate calls, ssh %+v", args, code, len(c.gates), c.ssh)
		}
	}
	// the node manager's refusal: as it said, with its exit code, nothing added
	c.onGate = func([]string) (string, string, int) { return "", "khaos: no such node\n", 2 }
	if code := c.run("node", "info", "x"); code != 2 || c.err.String() != "khaos: no such node\n" {
		t.Errorf("refused: exit %d, %q", code, c.err.String())
	}
	// not under sudo: the user who runs it
	c = newClient(t, "")
	if c.run("node", "list"); !slices.Equal(c.gates[0].env, []string{"KHAOS_CALLER=host:alice"}) {
		t.Errorf("env %q", c.gates[0].env)
	}
}

func TestClientManagerNotReady(t *testing.T) {
	for _, x := range []struct {
		name   string
		change func(c *client)
		want   string
	}{
		{"none", func(c *client) { c.engine.All = nil }, "khaos: the node manager isn't running, and all node changes go through it\n  fix: start it: sudo khaos manager start"},
		{"not ours", func(c *client) { c.engine.All[0].Labels = nil }, "the node manager isn't running"},
		{"stopped", func(c *client) { c.engine.All[0].State = "exited" }, "khaos: the node manager (nodemgr) isn't running\n  fix: docker logs nodemgr"},
		{"older image", func(c *client) {
			c.engine.All[0].Image = "sha256:old"
			c.engine.OnExec = func(dockertest.Call) (string, string, int) { return "khaos 0.0.1\n", "", 0 }
		}, "khaos: the node manager runs khaos 0.0.1, not this khaos's " + version.Version + "\n  why: it was made from an older image than khaos-nodemgr:latest\n  fix: recreate it: sudo khaos manager start"},
		{"another build", func(c *client) {
			c.engine.OnExec = func(dockertest.Call) (string, string, int) { return "", "", 127 }
		}, "runs khaos an unknown version, not this khaos's " + version.Version + "\n  fix: build both in one go: cd "},
	} {
		c := newClient(t, "")
		x.change(c)
		if code := c.run("node", "list"); code != 1 || !strings.Contains(c.err.String(), x.want) || c.gates != nil {
			t.Errorf("%s: exit %d, %s", x.name, code, c.err.String())
		}
	}
}

func TestClientNotAHost(t *testing.T) {
	c := newClient(t, "")
	c.notHost()
	if code := c.run("node", "list"); code != 1 || !strings.Contains(c.err.String(), "khaos: no "+c.conf+" here, so this isn't a khaos host\n  fix: use -H <host-id>") {
		t.Errorf("no conf: %d %s", code, c.err.String())
	}
	c = newClient(t, "")
	c.a.Euid = func() int { return 1000 }
	if code := c.run("node", "list"); code != 1 || !strings.Contains(c.err.String(), "khaos: node list: run as root\n") {
		t.Errorf("not root: %d %s", code, c.err.String())
	}
	c = newClient(t, "")
	c.engine.Networks = nil
	if code := c.run("node", "list"); code != 1 || !strings.Contains(c.err.String(), "khaos: Docker or the 'khaos' network isn't available\n  fix: sudo khaos-setup.sh up first") {
		t.Errorf("no network: %d %s", code, c.err.String())
	}
	c = newClient(t, "")
	if err := os.WriteFile(c.conf, []byte("STATE_DIR=/x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := c.run("node", "list"); code != 1 || !strings.Contains(c.err.String(), "has no HOST_ID") {
		t.Errorf("no HOST_ID: %d %s", code, c.err.String())
	}
}

func TestClientRemote(t *testing.T) {
	// from a host: by the node manager's address; KHAOS_JUMP isn't for that (the tunnel)
	c := newClient(t, "")
	c.env("KHAOS_JUMP=b@bastion")
	if code := c.run("-H", "2", "-i", "/k", "--debug", "node", "list"); code != 0 || c.out.String() != "over ssh: node list\n" || c.gates != nil {
		t.Fatalf("exit %d: %s %s", code, c.out.String(), c.err.String())
	}
	x := c.ssh[0]
	pinned := []string{
		"StrictHostKeyChecking=yes", "UserKnownHostsFile=" + c.home + "/.config/khaos/known_hosts", "GlobalKnownHostsFile=/dev/null",
		"HostKeyAlias=khaos-h2", "CheckHostIP=no",
	}
	if x.Target != (ssh.Target{Host: "2", Addr: "nodemgr@10.21.2.4"}) || x.Identity != "/k" || x.Jump != "" ||
		!slices.Equal(x.Options, pinned) || !slices.Equal(x.Args, []string{"node", "list"}) {
		t.Errorf("%+v", x)
	}
	// a host without a recorded key: never reached
	c.ssh = nil
	if code := c.run("-H", "7", "node", "list"); code != 1 || c.ssh != nil ||
		!strings.Contains(c.err.String(), "khaos: can't reach the node manager of host 7 (nodemgr@10.21.7.4)\n  why: khaos doesn't know its host key yet\n  fix: khaos host add 7") {
		t.Errorf("unknown key: %d %s", code, c.err.String())
	}
	// --via; -J
	c.ssh = nil
	c.run("-H", "2", "--via", "192.168.1.20", "-J", "a@j:2222", "node", "list")
	if x := c.ssh[0]; x.Target.Addr != "nodemgr@192.168.1.20" || x.Jump != "a@j:2222" {
		t.Errorf("%+v", x)
	}
	// with --via, even its own ID goes over SSH
	c.ssh = nil
	if c.run("-H", "1", "--via", "10.21.1.4", "node", "list"); len(c.ssh) != 1 || c.gates != nil {
		t.Errorf("own ID with --via: %+v", c.ssh)
	}

	// several hosts: one after the other, each under a heading; a failure doesn't stop it
	c.ssh = nil
	c.onSSH = func(x ssh.Call) error {
		if x.Target.Host == "3" {
			return &errs.Error{What: "can't reach the node manager of host 3", Why: "nothing listens there"}
		}
		_, _ = x.Stdout.Write([]byte("nodes of " + x.Target.Host + "\n"))
		return nil
	}
	code := c.run("-H", "2,3,4", "node", "list")
	if code != 1 || c.out.String() != "\n### host 2\nnodes of 2\n\n### host 3\n\n### host 4\nnodes of 4\n" ||
		!strings.Contains(c.err.String(), "khaos: can't reach the node manager of host 3\n  why: nothing listens there\n") ||
		!strings.HasSuffix(c.err.String(), "khaos: failed on host(s) 3\n") {
		t.Errorf("exit %d:\n%s%s", code, c.out.String(), c.err.String())
	}

	// a controller: no khaos.conf, KHAOS_HOST its host; names, never KHAOS_JUMP
	c = newClient(t, "")
	c.notHost()
	c.env("KHAOS_HOST=2", "KHAOS_JUMP=b@bastion")
	if code := c.run("node", "list"); code != 0 || c.ssh[0].Target.Addr != "nodemgr@nodemgr.ctl.h2.khaos.internal" || c.ssh[0].Jump != "" {
		t.Errorf("controller: %d %+v %s", code, c.ssh, c.err.String())
	}
	// a remote client: KHAOS_JUMP
	c = newClient(t, "")
	c.notHost()
	c.env("KHAOS_JUMP=b@bastion")
	if c.run("-H", "3", "volume", "list"); c.ssh[0].Jump != "b@bastion" || c.ssh[0].Target.Addr != "nodemgr@nodemgr.ctl.h3.khaos.internal" {
		t.Errorf("remote client: %+v", c.ssh)
	}
	// under sudo without the agent: a warning, and ssh's failure explained for it
	c = newClient(t, "")
	c.env("SUDO_USER=bob")
	if c.run("-H", "2", "node", "list"); !c.ssh[0].Target.Sudo || !strings.Contains(c.err.String(), "!! running under sudo without your SSH agent") {
		t.Errorf("sudo: %+v %s", c.ssh[0].Target, c.err.String())
	}
	c = newClient(t, "")
	c.env("SUDO_USER=bob", "SSH_AUTH_SOCK=/tmp/agent")
	if c.run("-H", "2", "node", "list"); c.ssh[0].Target.Sudo || c.err.String() != "" {
		t.Errorf("sudo with the agent: %+v %s", c.ssh[0].Target, c.err.String())
	}
}

func TestClientRefuses(t *testing.T) {
	for _, x := range []struct {
		env  []string
		args []string
		exit int
		want string
	}{
		{nil, []string{"-H", "2,3", "--via", "x", "node", "list"}, 2, "--via only works with a single -H"},
		{nil, []string{"-H", "a", "node", "list"}, 2, "-H: host ids, e.g. 2 or 1,2 (got 'a')"},
		{nil, []string{"-H", "0", "node", "list"}, 2, "-H: host ids"},
		{nil, []string{"-H", "2,2", "node", "list"}, 2, "-H: host 2 twice"},
		{[]string{"KHAOS_HOST=x"}, []string{"node", "list"}, 2, "KHAOS_HOST: host ids"},
		{nil, []string{"-J", "-oProxyCommand=x", "-H", "2", "node", "list"}, 2, "-J: a jump host is [user@]host[:port]"},
		{[]string{"KHAOS_JUMP=a b"}, []string{"-H", "2", "node", "list"}, 2, "KHAOS_JUMP: a jump host"},
		{nil, []string{"--via", "-x", "-H", "2", "node", "list"}, 2, "--via: an address or host name"},
		{nil, []string{"-H", "2", "proxy", "start"}, 1, "'proxy start' runs on the host itself (without -H)"},
		{nil, []string{"-H", "2", "controller", "stop"}, 1, "'controller stop' runs on the host itself"},
		{nil, []string{"-H", "2", "cred", "login-create", "claude"}, 1, "'cred login-create' runs on the host itself"},
		{nil, []string{"-H", "2,3", "volume", "create", "v"}, 2, "volume create: one host at a time (got -H 2,3)"},
		{nil, []string{"-H", "2,3", "trust-group", "rekey", "n"}, 2, "trust-group rekey: one host at a time"},
		{nil, []string{"-H", "2", "node", "add", "w", "--mount", "/srv:/mounts/x"}, 1, "--mount: a host folder only means something on its own host"},
		{nil, []string{"-H", "2,3", "node", "add", "w", "--ssh-config"}, 2, "--ssh-config needs a single host"},
		{nil, []string{"cred", "set", "claude", "--value", "sk-MARKER"}, 2, "cred set: unknown option '--value'"},
		{nil, []string{"node", "add"}, 2, "node add: missing NAME"},
		{nil, []string{"node", "add", "w", "--key-file", "/nonexistent"}, 1, "khaos: can't read /nonexistent"},
		{nil, []string{"node", "add", "w", "--github", "nobody"}, 1, "could not fetch the keys of GitHub user 'nobody'"},
		{nil, []string{"-H", "2", "controller", "start"}, 2, "controller start: runs here, without -H"},
		{nil, []string{"-H", "2", "manager", "start"}, 2, "manager start: runs here, without -H"},
	} {
		c := newClient(t, "")
		c.env(x.env...)
		if code := c.run(x.args...); code != x.exit || !strings.Contains(c.err.String(), x.want) || c.ssh != nil || c.gates != nil || strings.Contains(c.err.String(), "MARKER") {
			t.Errorf("%q: exit %d, %s (ssh %d, gate %d)", x.args, code, c.err.String(), len(c.ssh), len(c.gates))
		}
	}
	// in a controller, a host's own command
	c := newClient(t, "")
	c.notHost()
	c.env("KHAOS_HOST=1")
	for _, args := range [][]string{{"controller", "start"}, {"manager", "status"}, {"cred", "share", "claude", "--to", "2"}} {
		if code := c.run(args...); code != 1 || !strings.Contains(c.err.String(), "runs on the host itself, not in a controller") {
			t.Errorf("%q: %d %s", args, code, c.err.String())
		}
	}
}

// what the node manager can't read is read here, and sent as what it takes
func TestClientResolves(t *testing.T) {
	c := newClient(t, "")
	kf := filepath.Join(c.dir, "k.pub")
	if err := os.WriteFile(kf, []byte("ssh-ed25519 AAAA a\nssh-ed25519 BBBB b\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := c.run("node", "add", "w", "--key-file", kf, "--github", "u", "--ssh-config", "--tag", "t", "--", "app", "--key-file", "x"); code != 1 {
		// --ssh-config: the node manager answered with no details (below)
		t.Logf("exit %d: %s", code, c.err.String())
	}
	want := []string{"node", "add", "w", "--key", "ssh-ed25519 AAAA a\nssh-ed25519 BBBB b", "--key", "ssh-ed25519 GGGG u", "--tag", "t", "--", "app", "--key-file", "x"}
	if !slices.Equal(c.gates[0].args, want) {
		t.Errorf("sent %q", c.gates[0].args)
	}
	// node keys, like node add: --key-file and --github repeatable
	c.gates = nil
	if code := c.run("node", "keys", "w", "--key-file", kf, "--key-file", kf, "--github", "u", "--github", "u", "--append"); code != 0 {
		t.Fatalf("node keys: exit %d: %s", code, c.err.String())
	}
	want = []string{
		"node", "keys", "w", "--key", "ssh-ed25519 AAAA a\nssh-ed25519 BBBB b", "--key", "ssh-ed25519 AAAA a\nssh-ed25519 BBBB b",
		"--key", "ssh-ed25519 GGGG u", "--key", "ssh-ed25519 GGGG u", "--append",
	}
	if !slices.Equal(c.gates[0].args, want) {
		t.Errorf("node keys sent %q", c.gates[0].args)
	}

	// a value: from stdin without its CRs, line breaks, spaces and paste markers (a token
	// wrapped where it was copied); over SSH a secret, never shown
	c = newClient(t, "")
	c.a.Stdin = strings.NewReader("\x1b[200~sk-MAR \r\n  KER\x1b[201~\r\n\n")
	c.onSSH = func(x ssh.Call) error {
		if !slices.Equal(x.Secrets, []string{"sk-MARKER"}) {
			t.Errorf("secrets %q", x.Secrets)
		}
		return nil
	}
	if code := c.run("-H", "2,3", "cred", "set", "claude", "--value-file", "-", "--tag", "t"); code != 0 || len(c.ssh) != 2 {
		t.Fatalf("exit %d: %s", code, c.err.String())
	}
	if !slices.Equal(c.ssh[1].Args, []string{"cred", "set", "claude", "--value", "sk-MARKER", "--tag", "t"}) || c.asked != nil {
		t.Errorf("%q, asked %q", c.ssh[1].Args, c.asked)
	}
	// asked for once, for every host; a paste over lines, joined
	c.ssh, c.answer, c.onSSH = nil, "sk-AS  \n  KED", nil
	if code := c.run("-H", "2,3", "cred", "set", "gemini"); code != 0 || len(c.ssh) != 2 || !slices.Equal(c.asked, []string{"gemini token or key (not shown): "}) ||
		!slices.Equal(c.ssh[0].Args, []string{"cred", "set", "gemini", "--value", "sk-ASKED"}) {
		t.Errorf("exit %d: %+v %q", code, c.ssh, c.asked)
	}
	// no terminal to ask on
	c.answer, c.ssh = "", nil
	if code := c.run("cred", "set", "gemini"); code != 1 || !strings.Contains(c.err.String(), "cred set: no terminal to ask on\n  fix: give it in a file: --value-file FILE (- for stdin)") || c.gates != nil {
		t.Errorf("no terminal: %d %s", code, c.err.String())
	}
	// a file
	vf := filepath.Join(c.dir, "v")
	if err := os.WriteFile(vf, []byte(" sk-FI\r\nLE \r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := c.run("cred", "set", "gemini", "--value-file", vf); code != 0 || !slices.Equal(c.gates[0].args, []string{"cred", "set", "gemini", "--value", "sk-FILE"}) {
		t.Errorf("file: %d %q", code, c.gates)
	}
}

func TestClientProxyStart(t *testing.T) {
	c := newClient(t, "EDGE_SUBNET=10.20.0.0/24\nKHAOS_TO_EDGE=( \"tcp:10.20.0.53:53\" )\nNODE_PROXY=\"\"\n")
	if code := c.run("proxy", "start", "--mode", "open"); code != 0 {
		t.Fatalf("exit %d: %s", code, c.err.String())
	}
	b, _ := os.ReadFile(c.conf)
	for _, l := range []string{"KHAOS_TO_EDGE+=( \"tcp:10.20.0.10:3128\" )", "CTRL_TO_EDGE+=( \"tcp:10.20.0.10:3128\" )", "NODE_PROXY=\"http://10.20.0.10:3128\"   # set by khaos: proxy for new nodes (proxy start)"} {
		if !strings.Contains(string(b), l+"\n") {
			t.Errorf("no %s in:\n%s", l, b)
		}
	}
	if !slices.Equal(c.applied, []string{c.conf}) || !slices.Equal(flat(c.gateArgs()), []string{"proxy start --mode open"}) {
		t.Errorf("applied %q, gate %q", c.applied, c.gateArgs())
	}
	// again: nothing to change
	c.applied, c.gates = nil, nil
	if code := c.run("proxy", "start"); code != 0 || c.applied != nil || len(c.gates) != 1 || !strings.Contains(c.err.String(), "already matches the proxy at 10.20.0.10") {
		t.Errorf("again: %d %q %s", code, c.applied, c.err.String())
	}
	// another address: the rules for it
	c.applied = nil
	if code := c.run("proxy", "start", "--ip", "10.20.0.11"); code != 0 || len(c.applied) != 1 {
		t.Errorf("--ip: %d %s", code, c.err.String())
	}
	// not in the edge subnet: nothing at all
	c.applied, c.gates = nil, nil
	if code := c.run("proxy", "start", "--ip", "10.21.0.11"); code != 2 || c.applied != nil || c.gates != nil || !strings.Contains(c.err.String(), "--ip must be an address in the edge subnet 10.20.0.0/24") {
		t.Errorf("bad --ip: %d %s", code, c.err.String())
	}
	// apply fails: the proxy doesn't start
	c = newClient(t, "")
	c.a.Apply = func(context.Context, string) error { return errors.New("exit status 1") }
	if code := c.run("proxy", "start"); code != 1 || c.gates != nil || !strings.Contains(c.err.String(), "khaos: 'khaos-setup.sh apply' failed\n  why: the rules are in "+c.conf) {
		t.Errorf("apply failed: %d %s", code, c.err.String())
	}
}

func TestClientMountRoots(t *testing.T) {
	c := newClient(t, "MOUNT_ROOTS=( /srv /data )\n")
	if code := c.run("node", "add", "w", "--key", "k", "--mount", "/srv/a:/mounts/a"); code != 1 || c.gates != nil ||
		!strings.Contains(c.err.String(), "khaos: MOUNT_ROOTS changed since the node manager started\n  why: it has: none; "+c.conf+": /srv,/data\n  fix: restart it: sudo khaos manager start") {
		t.Errorf("%d %s", code, c.err.String())
	}
	c.engine.All[0].Labels[model.LabelMountRoots] = "/srv,/data"
	if code := c.run("node", "add", "w", "--key", "k", "--mount", "/srv/a:/mounts/a"); code != 0 || len(c.gates) != 1 {
		t.Errorf("%d %s", code, c.err.String())
	}
}

func TestControllerStartOnTheHost(t *testing.T) {
	c := newClient(t, "CONTROLLER_TAILSCALE=1\nCONTROLLER_INTERNET=1\nTS_AUTHKEY=tskey-MARKER\nCONTROLLER_TS_PORT=41641\n")
	kf := filepath.Join(c.dir, "k.pub")
	if err := os.WriteFile(kf, []byte("ssh-ed25519 AAAA a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := c.run("controller", "start", "--key-file", kf, "--replace"); code != 0 {
		t.Fatalf("exit %d: %s", code, c.err.String())
	}
	want := []string{
		"controller", "start", "--user", "admin", "--sudo", "1", "--tailscale", "1", "--ts-routes", "", "--ts-ssh", "0",
		"--ts-dns", "1.1.1.1 9.9.9.9", "--wg-port", "51820", "--ts-port", "41641", "--ts-addr", "192.168.1.10",
		"--internet", "1", "--publish", "", "--proxy", "", "--image", "khaos-controller:latest",
		"--key", "ssh-ed25519 AAAA a", "--replace", "--ts-authkey", "tskey-MARKER",
	}
	if !slices.Equal(c.gates[0].args, want) {
		t.Errorf("sent %q\nwant %q", c.gates[0].args, want)
	}
	if !slices.Equal(c.applied, []string{c.conf}) || !strings.Contains(c.err.String(), "the firewall isn't set up for CONTROLLER_INTERNET=1 CONTROLLER_TS_PORT=41641 yet — applying it") ||
		strings.Contains(c.out.String()+c.err.String(), "MARKER") {
		t.Errorf("applied %q: %s", c.applied, c.err.String())
	}
	// the firewall as it was applied last: not again; a key file's key, not khaos.conf's
	if err := os.WriteFile(filepath.Join(c.state, "controller.rules"), []byte("CONTROLLER_INTERNET=1 CONTROLLER_TS_PORT=41641\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tf := filepath.Join(c.dir, "ts")
	if err := os.WriteFile(tf, []byte("tskey-FILE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.applied, c.gates = nil, nil
	if code := c.run("controller", "start", "--ts-authkey-file", tf); code != 0 || c.applied != nil ||
		!slices.Equal(c.gates[0].args[len(c.gates[0].args)-2:], []string{"--ts-authkey", "tskey-FILE"}) || slices.Contains(c.gates[0].args, "tskey-MARKER") {
		t.Errorf("%d %q %s", code, c.gates, c.err.String())
	}
	for _, x := range []struct {
		conf   string
		change func(c *client)
		want   string
	}{
		{"CONTROLLER_SUDO=2\n", nil, "CONTROLLER_SUDO must be 0 or 1, got '2'"},
		{
			"CONTROLLER_TAILSCALE=1\nCONTROLLER_INTERNET=1\nCONTROLLER_TS_PORT=41641\n", func(c *client) { c.a.LANAddr = func(context.Context) string { return "" } },
			"CONTROLLER_TS_PORT: this host has no default route to take its LAN address from",
		},
		{
			"CONTROLLER_TAILSCALE=1\nCONTROLLER_INTERNET=1\nCONTROLLER_TS_PORT=41641\n", func(c *client) { c.a.LANAddr = func(context.Context) string { return "100.64.1.1" } },
			"CONTROLLER_TS_ADDR: '100.64.1.1' isn't one of the host's LAN (or public) IPv4 addresses",
		},
		{"CONTROLLER_TAILSCALE=1\nCONTROLLER_INTERNET=1\nCONTROLLER_TS_PORT=41641\nCONTROLLER_TS_ADDR=192.168.1.99\n", nil, "CONTROLLER_TS_ADDR: 192.168.1.99 isn't an address of this host"},
		{"", func(c *client) { c.engine.All = nil }, "the node manager isn't running"},
	} {
		c := newClient(t, x.conf)
		if x.change != nil {
			x.change(c)
		}
		if code := c.run("controller", "start"); code == 0 || !strings.Contains(c.err.String(), x.want) || c.gates != nil || c.applied != nil {
			t.Errorf("%q: %d %s", x.conf, code, c.err.String())
		}
	}
	// options are khaos.conf's, not the command line's
	c = newClient(t, "")
	if code := c.run("controller", "start", "--user", "root"); code != 2 || !strings.Contains(c.err.String(), "controller start: unknown option '--user'") {
		t.Errorf("%d %s", code, c.err.String())
	}
}

// the gate takes controller start's settings, and not the client's own options
func TestGateOptions(t *testing.T) {
	m := newManager(t)
	if code := m.gate("node", "remove", "x", "--ssh-config"); code != 2 || !strings.Contains(m.err.String(), "node remove: unknown option '--ssh-config'") {
		t.Errorf("%d %s", code, m.err.String())
	}
	if code := m.gate("controller", "start", "--ts-authkey-file", "f"); code != 2 || !strings.Contains(m.err.String(), "unknown option '--ts-authkey-file'") {
		t.Errorf("%d %s", code, m.err.String())
	}
}

// facts are what 'node info --machine' answers for these nodes
func facts(c *client, nodes map[string]string) {
	c.onGate = func(args []string) (string, string, int) {
		if len(args) == 4 && args[1] == "info" && args[3] == "--machine" {
			if f, ok := nodes[args[2]]; ok {
				return f, "", 0
			}
			return "", "khaos: no node " + args[2] + "\n", 1
		}
		return "", "", 0
	}
}

const (
	webFacts = "node=web\nhost=1\nrole=khaos\nshort=web.h1\nfqdn=web.h1.khaos.internal\nip=10.20.1.130\nhostname=web.h1.khaos.internal\nuser=admin\nhostkey=ssh-ed25519 WEBKEY\npubport=\nstatus=running\n"
	ctlFacts = "node=ctl\nhost=1\nrole=controller\nshort=ctl.h1\nfqdn=ctl.h1.khaos.internal\nip=10.21.1.3\nhostname=10.21.1.3\nuser=admin\nhostkey=ssh-ed25519 CTLKEY\npubport=\nstatus=exited\n"
)

func TestSSHConfig(t *testing.T) {
	c := newClient(t, "")
	facts(c, map[string]string{"web": webFacts, "ctl": ctlFacts})
	c.env("SUDO_USER=bob")
	if code := c.run("node", "add", "web", "--key", "k", "--ssh-config"); code != 0 {
		t.Fatalf("exit %d: %s", code, c.err.String())
	}
	if want := [][]string{{"node", "add", "web", "--key", "k"}, {"node", "info", "web", "--machine"}, {"node", "info", "ctl", "--machine"}}; !slices.Equal(flat(c.gateArgs()), flat(want)) {
		t.Errorf("gate %q", c.gateArgs())
	}
	cfg, _ := os.ReadFile(filepath.Join(c.home, ".ssh", "config"))
	kh, _ := os.ReadFile(filepath.Join(c.home, ".ssh", "known_hosts"))
	if !strings.Contains(string(cfg), "# >>> khaos-nodes: web on host 1\n") || !strings.Contains(string(cfg), "  ProxyJump admin@10.21.1.3\n") {
		t.Errorf("config:\n%s", cfg)
	}
	if string(kh) != "web.h1,web.h1.khaos.internal,10.20.1.130 ssh-ed25519 WEBKEY\n10.21.1.3 ssh-ed25519 CTLKEY\n" {
		t.Errorf("known_hosts:\n%s", kh)
	}
	for _, l := range []string{
		"==> jump host: admin@10.21.1.3, this host's controller", "!! the controller ctl is exited",
		"==> " + c.home + "/.ssh/config: added Host web.h1 (ProxyJump admin@10.21.1.3)",
		"==> " + c.home + "/.ssh/known_hosts: ssh-ed25519 key for jump host 10.21.1.3",
	} {
		if !strings.Contains(c.err.String(), l) {
			t.Errorf("no %q in:\n%s", l, c.err.String())
		}
	}
	if st, err := os.Stat(filepath.Join(c.home, ".ssh", "config")); err == nil && os.Geteuid() == 0 {
		if s := st.Sys().(*syscall.Stat_t); s.Uid != 1234 || s.Gid != 1235 {
			t.Errorf("owner %d:%d", s.Uid, s.Gid)
		}
	}
	// the controller itself on its host: its fixed address, no jump
	c.gates = nil
	if code := c.run("controller", "stop", "--ssh-config"); code != 0 {
		t.Fatalf("stop: %d %s", code, c.err.String())
	}
	if code := c.run("node", "remove", "web", "--ssh-config"); code != 0 {
		t.Fatalf("remove: %d %s", code, c.err.String())
	}
	cfg, _ = os.ReadFile(filepath.Join(c.home, ".ssh", "config"))
	kh, _ = os.ReadFile(filepath.Join(c.home, ".ssh", "known_hosts"))
	if strings.Contains(string(cfg), "web") || string(kh) != "10.21.1.3 ssh-ed25519 CTLKEY\n" || !strings.Contains(c.err.String(), "removed web (host 1) from") {
		t.Errorf("after remove:\n%s\n%s\n%s", cfg, kh, c.err.String())
	}

	// another host's node, from a host with -J: that jump, and a warning without its key
	c = newClient(t, "")
	c.onSSH = func(x ssh.Call) error {
		if x.Args[1] == "info" {
			_, _ = x.Stdout.Write([]byte(strings.ReplaceAll(webFacts, "h1", "h2")))
		}
		return nil
	}
	if code := c.run("-H", "2", "-J", "b@bastion:2222", "node", "add", "web", "--key", "k", "--ssh-config"); code != 0 {
		t.Fatalf("exit %d: %s", code, c.err.String())
	}
	if !slices.Equal(c.ssh[0].Args, []string{"node", "add", "web", "--key", "k"}) || c.gates != nil ||
		!strings.Contains(c.err.String(), "!! the key of jump host b@bastion:2222 isn't in "+c.home+"/.ssh/known_hosts yet — connect once by hand (ssh -p 2222 b@bastion)") {
		t.Errorf("%+v %s", c.ssh, c.err.String())
	}
	// a node without a host key yet
	c = newClient(t, "")
	facts(c, map[string]string{"web": strings.Replace(webFacts, "hostkey=ssh-ed25519 WEBKEY", "hostkey=", 1)})
	if code := c.run("node", "add", "web", "--key", "k", "--ssh-config"); code != 1 || !strings.Contains(c.err.String(), "--ssh-config: web has no host key yet") {
		t.Errorf("%d %s", code, c.err.String())
	}
}

func flat(x [][]string) []string {
	var out []string
	for _, a := range x {
		out = append(out, strings.Join(a, " "))
	}
	return out
}

func TestCredShare(t *testing.T) {
	c := newClient(t, "")
	if err := os.MkdirAll(filepath.Join(c.state, "creds"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.state, "creds", "claude"), []byte("CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-MARKER=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	meta := func(tag, nodes string) {
		t.Helper()
		m := "set=2026-12-07T10:00:00+00:00\nby=host:root\ntag=" + tag + "\nnodes=" + nodes + "\n"
		if err := os.WriteFile(filepath.Join(c.state, "creds", "claude.meta"), []byte(m), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	meta("ai", "w*,api")
	if code := c.run("cred", "share", "claude", "--to", "2,3", "--nodes", "w*"); code != 0 || len(c.ssh) != 2 {
		t.Fatalf("exit %d: %s", code, c.err.String())
	}
	// --tag or --nodes given: only those, instead of its scope here
	x := c.ssh[1]
	if x.Target.Addr != "nodemgr@10.21.3.4" || !slices.Equal(x.Args, []string{"cred", "set", "claude", "--value", "sk-ant-oat01-MARKER=", "--nodes", "w*"}) ||
		!slices.Equal(x.Secrets, []string{"sk-ant-oat01-MARKER="}) {
		t.Errorf("%+v", x)
	}
	fp := model.Fingerprint(model.NewSecret("sk-ant-oat01-MARKER="))
	if !strings.Contains(c.err.String(), "==> sending claude (CLAUDE_CODE_OAUTH_TOKEN, fingerprint "+fp+") to host(s) 2,3") ||
		strings.Contains(c.out.String()+c.err.String(), "MARKER") {
		t.Errorf("%s%s", c.out.String(), c.err.String())
	}
	// neither: its scope here, and every node for none
	for _, s := range []struct {
		tag, nodes string
		want       []string
	}{
		{"ai", "w*,api", []string{"--tag", "ai", "--nodes", "w*,api"}},
		{"ai", "", []string{"--tag", "ai"}},
		{"", "w*", []string{"--nodes", "w*"}},
		{"", "", nil},
	} {
		meta(s.tag, s.nodes)
		c.ssh = nil
		if code := c.run("cred", "share", "claude", "--to", "2"); code != 0 || len(c.ssh) != 1 ||
			!slices.Equal(c.ssh[0].Args, append([]string{"cred", "set", "claude", "--value", "sk-ant-oat01-MARKER="}, s.want...)) {
			t.Errorf("scope %q %q: exit %d, %+v %s", s.tag, s.nodes, code, c.ssh, c.err.String())
		}
	}
	c.ssh = nil
	if code := c.run("cred", "share", "claude", "--to", "2", "--tag", "web"); code != 0 || len(c.ssh) != 1 ||
		!slices.Equal(c.ssh[0].Args, []string{"cred", "set", "claude", "--value", "sk-ant-oat01-MARKER=", "--tag", "web"}) {
		t.Errorf("--tag: %d %+v", code, c.ssh)
	}
	meta("ai", "w*,api")
	for _, x := range []struct {
		args []string
		want string
	}{
		{[]string{"cred", "share", "claude", "--to", "1"}, "--to: 1 is this host"},
		{[]string{"cred", "share", "claude"}, "cred share: --to ID[,ID...]"},
		{[]string{"cred", "share", "codex", "--to", "2"}, "no codex credentials stored on this host"},
		{[]string{"cred", "share", "nope", "--to", "2"}, "unknown provider 'nope'"},
		{[]string{"cred", "share", "claude", "--to", "2,x"}, "--to: host ids"},
	} {
		c.ssh = nil
		if code := c.run(x.args...); code == 0 || !strings.Contains(c.err.String(), x.want) || c.ssh != nil {
			t.Errorf("%q: %d %s", x.args, code, c.err.String())
		}
	}
	// a value without its scope here: never sent with none (every node)
	if err := os.Remove(filepath.Join(c.state, "creds", "claude.meta")); err != nil {
		t.Fatal(err)
	}
	c.ssh = nil
	if code := c.run("cred", "share", "claude", "--to", "2"); code == 0 || c.ssh != nil ||
		!strings.Contains(c.err.String(), "claude on this host can't be shared: its scope can't be read: set it again") {
		t.Errorf("no scope: %d %s", code, c.err.String())
	}
}

func TestCredLogin(t *testing.T) {
	c := newClient(t, "")
	c.onGate = func(args []string) (string, string, int) {
		switch strings.Join(args, " ") {
		case "cred login-create claude":
			c.engine.All = append(c.engine.All, docker.Container{Name: "khaos-cred-login", State: "created", Labels: map[string]string{model.LabelNode: model.KindLogin}})
		case "cred login-done":
			c.engine.All = c.engine.All[:1]
		}
		return "", "", 0
	}
	var typed bytes.Buffer
	c.engine.OnAttach = func(name, in string) (string, int) {
		typed.WriteString(in)
		return "Your token: sk-ant-oat01-SHOWN\r\n", 0
	}
	var screen bytes.Buffer
	finished := false
	c.a.Terminal = func() (docker.Terminal, func(), error) {
		return docker.Terminal{In: strings.NewReader("y\r"), Out: &screen}, func() { finished = true }, nil
	}
	c.answer = " sk-ant-oat01-PASTED\t\r"
	if code := c.run("cred", "login", "claude", "--nodes", "ta", "--to", "2"); code != 0 {
		t.Fatalf("exit %d: %s", code, c.err.String())
	}
	want := []string{"cred login-create claude", "cred set claude --value sk-ant-oat01-PASTED --nodes ta", "cred login-done"}
	if got := flat(c.gateArgs()); !slices.Equal(got, want) {
		t.Errorf("gate %q", got)
	}
	if !finished || typed.String() != "y\r" || screen.String() != "Your token: sk-ant-oat01-SHOWN\r\n" || c.engine.Started[0] != "khaos-cred-login" {
		t.Errorf("terminal: %v %q %q", finished, typed.String(), screen.String())
	}
	if len(c.ssh) != 1 || !slices.Equal(c.ssh[0].Args, []string{"cred", "set", "claude", "--value", "sk-ant-oat01-PASTED", "--nodes", "ta"}) || c.ssh[0].Target.Host != "2" {
		t.Errorf("--to: %+v", c.ssh)
	}
	if strings.Contains(c.out.String()+c.err.String(), "PASTED") {
		t.Errorf("the token shown: %s%s", c.out.String(), c.err.String())
	}
	// cancelled: nothing stored, the container still removed
	c.gates, c.ssh, c.answer = nil, nil, " \r"
	if code := c.run("cred", "login", "claude"); code != 1 || !strings.Contains(c.err.String(), "no token — nothing stored") ||
		!slices.Equal(flat(c.gateArgs()), []string{"cred login-create claude", "cred login-done"}) {
		t.Errorf("cancelled: %d %s %q", code, c.err.String(), c.gateArgs())
	}
	for _, x := range []struct {
		args   []string
		change func(*client)
		want   string
	}{
		{[]string{"cred", "login", "copilot"}, nil, "cred login: only claude"},
		{[]string{"cred", "login", "claude"}, func(c *client) { c.a.HaveTerminal = func() bool { return false } }, "cred login needs a terminal"},
		{[]string{"cred", "login", "claude", "--to", "1"}, nil, "--to: 1 is this host"},
		{[]string{"cred", "login", "claude", "--value", "x"}, nil, "cred login: unknown option '--value'"},
		{[]string{"-H", "2", "cred", "login", "claude"}, nil, "cred login: runs here, without -H"},
	} {
		c := newClient(t, "")
		if x.change != nil {
			x.change(c)
		}
		if code := c.run(x.args...); code == 0 || !strings.Contains(c.err.String(), x.want) || c.gates != nil {
			t.Errorf("%q: %d %s", x.args, code, c.err.String())
		}
	}
	// a container by that name that isn't the login container: not touched
	c = newClient(t, "")
	c.engine.All = append(c.engine.All, docker.Container{Name: "khaos-cred-login", State: "running"})
	if code := c.run("cred", "login", "claude"); code != 1 || !strings.Contains(c.err.String(), "khaos-cred-login isn't the login container") || c.engine.Started != nil {
		t.Errorf("%d %s", code, c.err.String())
	}
}

func TestTrustLink(t *testing.T) {
	c := newClient(t, "")
	c.onGate = func(args []string) (string, string, int) {
		if args[1] == "export" {
			return "host 1\nmember a 10.20.1.130 ssh-ed25519 AKEY\n", "", 0
		}
		return "", "", 0
	}
	c.onSSH = func(x ssh.Call) error {
		if x.Args[1] == "export" {
			_, _ = x.Stdout.Write([]byte("host 2\nmember b 10.20.2.130 ssh-ed25519 BKEY\nmember c 10.20.2.131 ssh-ed25519 CKEY\n"))
		}
		return nil
	}
	if code := c.run("-H", "1,2", "trust-group", "link", "dev"); code != 0 {
		t.Fatalf("exit %d: %s", code, c.err.String())
	}
	local := flat(c.gateArgs())
	var remote []string
	for _, x := range c.ssh {
		remote = append(remote, strings.Join(x.Args, " "))
	}
	if !slices.Equal(local, []string{
		"trust-group export dev",
		"trust-group import dev --host 2 --member b 10.20.2.130 ssh-ed25519 BKEY --member c 10.20.2.131 ssh-ed25519 CKEY --dry-run",
		"trust-group import dev --host 2 --member b 10.20.2.130 ssh-ed25519 BKEY --member c 10.20.2.131 ssh-ed25519 CKEY",
	}) || !slices.Equal(remote, []string{
		"trust-group export dev",
		"trust-group import dev --host 1 --member a 10.20.1.130 ssh-ed25519 AKEY --dry-run",
		"trust-group import dev --host 1 --member a 10.20.1.130 ssh-ed25519 AKEY",
	}) {
		t.Errorf("local %q\nremote %q", local, remote)
	}
	if !strings.Contains(c.err.String(), "==> host 1 trusts host 2's members of dev (2)\n") || !strings.Contains(c.err.String(), "==> host 2 trusts host 1's members of dev (1)\n") {
		t.Errorf("%s", c.err.String())
	}

	// refused in the check: nothing imported for real anywhere
	c.gates, c.ssh = nil, nil
	c.onSSH = func(x ssh.Call) error {
		if x.Args[1] == "export" {
			_, _ = x.Stdout.Write([]byte("host 2\n"))
			return nil
		}
		return &errs.Error{What: "refused", Shown: true, Exit: 1}
	}
	if code := c.run("-H", "1,2", "trust-group", "link", "dev"); code != 1 || !strings.Contains(c.err.String(), "host 2 refused host 1's members of dev — nothing linked") {
		t.Errorf("%d %s", code, c.err.String())
	}
	for _, x := range append(flat(c.gateArgs()), "") {
		if strings.HasPrefix(x, "trust-group import") && !strings.HasSuffix(x, "--dry-run") {
			t.Errorf("imported: %s", x)
		}
	}
	// an export from another host than asked
	c.onSSH = func(x ssh.Call) error { _, _ = x.Stdout.Write([]byte("host 3\n")); return nil }
	if code := c.run("-H", "1,2", "trust-group", "link", "dev"); code != 1 || !strings.Contains(c.err.String(), "host 2 answered for another host: 'host 3'") {
		t.Errorf("%d %s", code, c.err.String())
	}
	// unlink: an empty import each way
	c.gates, c.ssh, c.onSSH = nil, nil, nil
	if code := c.run("-H", "1,2", "trust-group", "unlink", "dev"); code != 0 || !slices.Equal(flat(c.gateArgs()), []string{"trust-group import dev --host 2"}) ||
		len(c.ssh) != 1 || strings.Join(c.ssh[0].Args, " ") != "trust-group import dev --host 1" {
		t.Errorf("unlink: %d %q %+v", code, c.gateArgs(), c.ssh)
	}
	for _, x := range []struct {
		args []string
		want string
	}{
		{[]string{"trust-group", "link", "dev"}, "trust-group link: the hosts to link with -H A,B"},
		{[]string{"-H", "2", "trust-group", "link", "dev"}, "at least two hosts (-H A,B)"},
		{[]string{"-H", "1,2", "--via", "x", "trust-group", "link", "dev"}, "no --via (several hosts)"},
		{[]string{"-H", "1,2", "trust-group", "link", "Dev!"}, "invalid trust group"},
		{[]string{"-H", "1,1", "trust-group", "link", "dev"}, "-H: host 1 twice"},
	} {
		c.gates, c.ssh = nil, nil
		if code := c.run(x.args...); code != 2 || !strings.Contains(c.err.String(), x.want) || c.gates != nil || c.ssh != nil {
			t.Errorf("%q: %d %s", x.args, code, c.err.String())
		}
	}
}
