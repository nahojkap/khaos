package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/model"
)

func trustKey(c string) string {
	return "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI" + strings.Repeat(c, 43)
}

// trustManager is a node manager with ua and ub in trust group dev, their records written,
// and khaos.conf with these lines added.
func trustManager(t *testing.T, conf ...string) *manager {
	t.Helper()
	m := newManager(t)
	text := "HOST_ID=1\nSTATE_DIR=" + m.state + "\n" + strings.Join(conf, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(filepath.Dir(m.state), "khaos.conf"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"ua", "ub"} {
		c := credNode(n)
		c.Labels[model.LabelTrustGroup] = "dev"
		m.engine.All = append(m.engine.All, c)
		dir := filepath.Join(m.state, "nodes", n)
		if err := os.MkdirAll(filepath.Join(dir, "hostkeys"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "trust-key.pub"), []byte(trustKey(n[1:])+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "hostkeys", "ssh_host_ed25519_key.pub"), []byte(trustKey(strings.ToUpper(n[1:]))+" root@x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func (m *manager) trustFile(t *testing.T, node, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(m.state, "nodes", node, "trust", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTrustThroughTheGate(t *testing.T) {
	m := trustManager(t, `KHAOS_PREFIX=10.30`, `DNS_DOMAIN=test.lan`, `WG_PEERS=("2|pub|1.2.3.4:51820|sync" "x|bad")`)
	if code := m.gate("trust-group", "apply"); code != 0 || !strings.Contains(m.err.String(), "==> trust group dev: files written") {
		t.Fatalf("apply: exit %d, %s", code, m.err.String())
	}
	// KHAOS_PREFIX and DNS_DOMAIN from khaos.conf
	if got := m.trustFile(t, "ua", "admin"); !strings.Contains(got, `from="10.30.1.0/24",restrict,command="herdr-core connect" `+trustKey("b")+" khaos-trust:ub.h1\n") {
		t.Error(got)
	}
	if got := m.trustFile(t, "ua", "known_hosts"); !strings.HasSuffix(got, "\nub.h1.test.lan "+trustKey("B")+"\n") {
		t.Error(got)
	}
	if code := m.gate("trust-group", "list", "dev"); code != 0 || !strings.HasPrefix(m.out.String(), "trust group dev: 2 member(s); credentials: ok\n") {
		t.Errorf("list: exit %d, %q %q", code, m.out.String(), m.err.String())
	}
	if code := m.gate("trust-group", "export", "dev"); code != 0 ||
		m.out.String() != "host 1\nmember ua member admin "+trustKey("a")+" "+trustKey("A")+" -\nmember ub member admin "+trustKey("b")+" "+trustKey("B")+" -\n" {
		t.Errorf("export: exit %d, %q %q", code, m.out.String(), m.err.String())
	}
	// import: host 2 is a peer (WG_PEERS); --member any number of times
	c2 := "c2 member admin " + trustKey("x") + " " + trustKey("X") + " -"
	c3 := "c3 lead admin " + trustKey("y") + " " + trustKey("Y") + " -"
	if code := m.gate("trust-group", "import", "dev", "--host", "2", "--member", c2, "--dry-run", "--member", c3); code != 0 || m.out.String() != "host 1: ok\n" {
		t.Errorf("dry run: exit %d, %q %q", code, m.out.String(), m.err.String())
	}
	if code := m.gate("trust-group", "import", "dev", "--member", c2, "--host", "2", "--member", c3); code != 0 {
		t.Fatalf("import: exit %d, %s", code, m.err.String())
	}
	b, err := os.ReadFile(filepath.Join(m.state, "trust", "dev", "h2"))
	if err != nil || string(b) != c2+"\n"+c3+"\n" {
		t.Errorf("snapshot %q %v", b, err)
	}
	if got := m.trustFile(t, "ub", "peers"); !strings.HasSuffix(got, "\nua.h1\nc2.h2\n") {
		t.Error(got)
	}
	if code := m.gate("trust-group", "import", "dev", "--host", "2"); code != 0 {
		t.Errorf("unlink: exit %d, %s", code, m.err.String())
	}
	if _, err := os.Stat(filepath.Join(m.state, "trust", "dev")); err == nil {
		t.Error("unlink kept the snapshot")
	}
}

// the peers 'peer add' keeps in $STATE_DIR/peers count too; comments don't
func TestTrustPeersFile(t *testing.T) {
	m := trustManager(t)
	c3 := "c3 member admin " + trustKey("x") + " " + trustKey("X") + " -"
	if code := m.gate("trust-group", "import", "dev", "--host", "3", "--member", c3); code != 2 ||
		!strings.Contains(m.err.String(), "host 3 isn't a WireGuard peer of host 1") {
		t.Errorf("no peers: exit %d, %s", code, m.err.String())
	}
	peers := "# managed by: khaos-setup.sh peer add/remove   (id|pubkey|endpoint|synckey)\n#4|x|y|\n3|pub|ep|sk\n"
	if err := os.WriteFile(filepath.Join(m.state, "peers"), []byte(peers), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := m.gate("trust-group", "import", "dev", "--host", "3", "--member", c3); code != 0 {
		t.Errorf("peer 3: exit %d, %s", code, m.err.String())
	}
	if code := m.gate("trust-group", "import", "dev", "--host", "4", "--member", c3); code != 2 || !strings.Contains(m.err.String(), "host 4 isn't a WireGuard peer") {
		t.Errorf("a commented-out peer: exit %d, %s", code, m.err.String())
	}
}

func TestTrustUsage(t *testing.T) {
	m := trustManager(t)
	for _, c := range []struct {
		args []string
		msg  string
	}{
		{[]string{"trust-group", "list", "Dev"}, "khaos: invalid trust group 'Dev'"},
		{[]string{"trust-group", "apply", "a_b"}, "khaos: invalid trust group 'a_b'"},
		{[]string{"trust-group", "export", "-x"}, "trust-group export: unknown option '-x'"},
		{[]string{"trust-group", "rekey", "UA"}, "khaos: invalid node name 'UA'"},
		{[]string{"trust-group", "import", "dev"}, "khaos: --host: the host whose members these are"},
		{[]string{"trust-group", "import", "dev", "--host", "255"}, "khaos: --host: invalid host id '255'"},
		{[]string{"trust-group", "import", "dev", "--host", "2", "--dry-run", "--dry-run"}, "--dry-run given twice"},
		{[]string{"trust-group", "import", "dev", "--host", "2", "--host", "3"}, "--host given twice"},
		{[]string{"trust-group", "import", "dev", "--host", "2", "--member"}, "--member needs a value (LINE)"},
		{[]string{"trust-group", "import", "dev", "--host", "1"}, "khaos: --host 1 is this host"},
		{[]string{"trust-group", "import", "dev", "--host", "2"}, "khaos: host 2 isn't a WireGuard peer of host 1"},
	} {
		if code := m.gate(c.args...); code != 2 || !strings.Contains(m.err.String(), c.msg) {
			t.Errorf("%q: exit %d, %s", c.args, code, m.err.String())
		}
	}
	if m.engine.Calls != nil {
		t.Errorf("execs: %+v", m.engine.Calls)
	}
}

func TestTrustConf(t *testing.T) {
	for _, c := range []struct{ line, msg string }{
		{"KHAOS_PREFIX=10.20.1", "the host's khaos.conf has an invalid KHAOS_PREFIX: '10.20.1'"},
		{"DNS_DOMAIN='a b'", "the host's khaos.conf has an invalid DNS_DOMAIN: 'a b'"},
		{"HOST_ID=", "the host's khaos.conf has no HOST_ID"},
	} {
		m := trustManager(t, c.line)
		if code := m.gate("trust-group", "apply"); code != 1 || !strings.Contains(m.err.String(), c.msg) {
			t.Errorf("%s: exit %d, %s", c.line, code, m.err.String())
		}
		if _, err := os.Stat(filepath.Join(m.state, "nodes", "ua", "trust")); err == nil {
			t.Errorf("%s: files written", c.line)
		}
	}
}

// what a remote caller sends doesn't reach the terminal raw
func TestTrustErrorsArePrintable(t *testing.T) {
	m := trustManager(t, `WG_PEERS=("2|p|e|s")`)
	if code := m.gate("trust-group", "import", "dev", "--host", "2", "--member", "c2 member admin\x1b[2J x y z w -"); code != 2 ||
		strings.Contains(m.err.String(), "\x1b") || !strings.Contains(m.err.String(), `--member: c2: invalid user name 'admin\x1b[2J'`) {
		t.Errorf("exit %d, %q", code, m.err.String())
	}
}

func TestTrustRekeyThroughTheGate(t *testing.T) {
	m := trustManager(t)
	m.engine.OnExec = func(c dockertest.Call) (string, string, int) {
		if c.Container == "ua" && c.User == "admin" && len(c.Argv) == 5 && c.Argv[4] == "new" {
			return trustKey("n") + "\n", "", 0
		}
		return "", "", 1
	}
	if code := m.gate("trust-group", "rekey", "ua"); code != 0 || !strings.Contains(m.err.String(), "==> ua has a new trust key") {
		t.Fatalf("exit %d, %s", code, m.err.String())
	}
	if got := m.trustFile(t, "ub", "admin"); !strings.Contains(got, trustKey("n")+" khaos-trust:ua.h1") {
		t.Error(got)
	}
	if code := m.gate("trust-group", "rekey", "ub"); code != 1 || !strings.Contains(m.err.String(), "khaos: ub: no new trust key") {
		t.Errorf("exit %d, %s", code, m.err.String())
	}
}

func TestTrustHelp(t *testing.T) {
	r := run(t, nil, "help", "trust-group", "import")
	if r.exit != 0 || !strings.HasPrefix(r.out, "Usage: khaos trust-group import G [--host ID] [--member LINE]... [--dry-run]\n") ||
		!strings.HasSuffix(r.out, "\nMore: khaos help trust-group\n") {
		t.Errorf("%+v", r)
	}
}
