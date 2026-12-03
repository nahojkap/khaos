package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/model"
)

const k1, k2 = "ssh-ed25519 AAAAone one@x", "ssh-ed25519 AAAAtwo two@x"

func TestNodeThroughTheGate(t *testing.T) {
	m := trustManager(t) // ua and ub in trust group dev
	dns := 0
	m.a.RefreshDNS = func(context.Context) { dns++ }
	m.engine.All = append(m.engine.All, docker.Container{
		Name: "ctl", State: "running",
		Labels: map[string]string{model.LabelNode: model.KindController, model.LabelSSHUser: "admin"},
	})
	if code := m.gate("trust-group", "apply"); code != 0 {
		t.Fatalf("apply: %s", m.err.String())
	}
	if code := m.gate("node", "list"); code != 0 || !strings.Contains(m.out.String(), "\nua ") || !strings.Contains(m.out.String(), "\nctl ") {
		t.Errorf("list: exit %d, %q %q", code, m.out.String(), m.err.String())
	}
	if code := m.gate("node", "info", "ua"); code != 0 || !strings.Contains(m.out.String(), "trust:     dev, as a member — with ub.h1  ('trust-group list')\n") {
		t.Errorf("info: exit %d, %q %q", code, m.out.String(), m.err.String())
	}
	if code := m.gate("node", "info", "ctl", "--machine"); code != 0 || !strings.Contains(m.out.String(), "\nip=10.21.1.3\n") {
		t.Errorf("info ctl: exit %d, %q", code, m.out.String())
	}
	// keys: --key any number of times, each one or more lines
	if code := m.gate("node", "keys", "ua", "--key", k1+"\n"+k2, "--key", k1, "--from", "10.0.0.0/8"); code != 0 {
		t.Fatalf("keys: exit %d, %s", code, m.err.String())
	}
	b, _ := os.ReadFile(filepath.Join(m.state, "nodes", "ua", "authorized_keys", "admin"))
	if string(b) != `from="10.0.0.0/8" `+k1+"\n"+`from="10.0.0.0/8" `+k2+"\n" {
		t.Errorf("%q", b)
	}
	// remove: ub out of the group, ua's files without it, DNS written again
	if code := m.gate("node", "remove", "ub", "--purge"); code != 0 {
		t.Fatalf("remove: exit %d, %s", code, m.err.String())
	}
	if got := m.trustFile(t, "ua", "admin"); strings.Contains(got, "ub.h1") {
		t.Errorf("ua still accepts ub: %s", got)
	}
	if !strings.Contains(m.err.String(), "==> ub left trust group dev") || dns != 1 {
		t.Errorf("%d, %s", dns, m.err.String())
	}
	if _, err := os.Stat(filepath.Join(m.state, "nodes", "ub")); err == nil {
		t.Error("not purged")
	}
	// node add is still the script's
	m.execs = nil
	m.gate("node", "add", "uc", "--key", k1)
	if len(m.execs) != 1 || m.execs[0][1] != "node" || m.execs[0][2] != "add" {
		t.Errorf("%q", m.execs)
	}
}

func TestNodeUsage(t *testing.T) {
	m := trustManager(t)
	for _, c := range []struct {
		args []string
		msg  string
	}{
		{[]string{"node", "info", "UA"}, "khaos: invalid node name 'UA'"},
		{[]string{"node", "status", "ua", "B_"}, "khaos: invalid node name 'B_'"},
		{[]string{"node", "keys", "ua"}, "no keys given — use --key, --key-file or --github (or --clear)"},
		{[]string{"node", "keys", "ua", "--key", "nope"}, "khaos: not a public key: 'nope...'"},
		{[]string{"node", "keys", "ua", "--key", "# just a comment"}, "no public keys found in the given input"},
		{[]string{"node", "keys", "ua", "--clear", "--key", k1}, "--clear can't be combined with new keys"},
		{[]string{"node", "keys", "ua", "--key", k1, "--from", `x",command="sh`}, `khaos: --from: 'x",command="sh'`},
		{[]string{"node", "keys", "ua", "--key-file", "/etc/passwd"}, "--key-file is read where you run khaos"},
		{[]string{"node", "keys", "ua", "--github", "x"}, "--github is read where you run khaos"},
		{[]string{"node", "remove", "ctl"}, "the controller is changed with 'khaos-nodes.sh controller start/stop'"},
		{[]string{"node", "list", "x"}, "node list: too many arguments"},
	} {
		if code := m.gate(c.args...); code != 2 || !strings.Contains(m.err.String(), c.msg) {
			t.Errorf("%q: exit %d, %s", c.args, code, m.err.String())
		}
	}
	if _, err := os.Stat(filepath.Join(m.state, "nodes", "ua", "authorized_keys")); err == nil {
		t.Error("keys written")
	}
}

func TestNodeHelp(t *testing.T) {
	r := run(t, nil, "help", "node", "keys")
	if r.exit != 0 || !strings.HasPrefix(r.out, "Usage: khaos node keys NAME [OPTIONS]\n") || !strings.Contains(r.out, "  --key KEY ") {
		t.Errorf("%+v", r)
	}
}
