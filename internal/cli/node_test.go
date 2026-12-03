package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/gate"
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
}

// node add, through the gate: into trust group dev, its app after --
func TestNodeAddThroughTheGate(t *testing.T) {
	m := trustManager(t, `NODE_PROXY=http://10.20.0.10:3128`)
	m.engine.All = append(m.engine.All, docker.Container{
		Name: "ctl", State: "running", Labels: map[string]string{model.LabelNode: model.KindController, model.LabelSSHUser: "admin"},
	})
	m.engine.Images = map[string]docker.Image{"khaos-node:latest": {ID: "sha256:n"}}
	m.engine.OnRun = func(s docker.Spec) error {
		p := filepath.Join(m.state, "nodes", s.Name, "hostkeys", "ssh_host_ed25519_key.pub")
		return os.WriteFile(p, []byte(trustKey("C")+" root@uc\n"), 0o644)
	}
	m.engine.OnOutput = func(docker.Spec) (string, int, error) {
		return "authorizedkeysfile .ssh/authorized_keys /etc/ssh/trust/%u\nssh-include\nhc\n", 0, nil
	}
	m.engine.OnExec = func(c dockertest.Call) (string, string, int) {
		if len(c.Argv) > 2 && strings.Contains(c.Argv[2], "khaos_trust_ed25519") {
			return trustKey("c") + "\n", "", 0
		}
		return "", "", 0
	}
	if code := m.gate("trust-group", "apply"); code != 0 {
		t.Fatalf("apply: %s", m.err.String())
	}
	if code := m.gate("node", "add", "uc", "--key", k1, "--trust-group", "dev", "--tag", "y,x", "--env", "A=1", "--", "app", "-v"); code != 0 {
		t.Fatalf("add: exit %d, %s", code, m.err.String())
	}
	r := m.engine.Ran[0]
	if !slices.Equal(r.Cmd, []string{"app", "-v"}) || r.Labels[model.LabelTrustGroup] != "dev" || r.Labels[model.LabelTags] != "x,y" ||
		!slices.Contains(r.Env, "A=1") || !slices.Contains(r.Env, "HTTP_PROXY=http://10.20.0.10:3128") {
		t.Errorf("%+v", r)
	}
	if got := m.trustFile(t, "ua", "admin"); !strings.Contains(got, trustKey("c")+" khaos-trust:uc.h1\n") {
		t.Errorf("ua doesn't accept uc: %s", got)
	}
	if out := m.out.String(); !strings.HasPrefix(out, "\nnode:      uc (khaos, host 1, running)\n") || !strings.HasSuffix(out, "\n  ua.h1 (member)\n  ub.h1 (member)\n") {
		t.Errorf("%q", out)
	}
	if e := m.err.String(); !strings.Contains(e, "==> starting khaos node uc\n") || !strings.Contains(e, "==> trust group dev:\n") {
		t.Errorf("%q", e)
	}
	if m.execs != nil {
		t.Errorf("went to the script: %q", m.execs)
	}
}

func TestNodeAddUsage(t *testing.T) {
	m := trustManager(t)
	for _, c := range []struct {
		args []string
		msg  string
	}{
		{[]string{"node", "add", "uc", "app"}, "one NAME, then options; the app's command after --"},
		{[]string{"node", "add", "UC"}, "khaos: invalid node name 'UC'"},
		{[]string{"node", "add", "uc", "--key-file", "/etc/passwd"}, "--key-file is read where you run khaos"},
		{[]string{"node", "add", "uc", "--github", "x"}, "--github is read where you run khaos"},
		{[]string{"node", "add", "uc", "--no-tags"}, "--no-tags only with --replace"},
		{[]string{"node", "add", "uc", "--replace", "--tag", "x", "--no-tags"}, "--tag and --no-tags can't be used together"},
		{[]string{"node", "add", "uc", "--replace", "--volume", "v:/mounts/v", "--no-volumes"}, "--volume and --no-volumes can't be used together"},
		{[]string{"node", "add", "uc", "--no-trust-group"}, "--no-trust-group only with --replace"},
		{[]string{"node", "add", "uc", "--trust-group", "dev:boss"}, "invalid trust group role in 'dev:boss'"},
		{[]string{"node", "add", "uc", "--trust-group", "dev", "--trust-group", "ops"}, "--trust-group given twice"},
		{[]string{"node", "add", "uc", "--env", "SSH_USER=root"}, "--env: SSH_USER is set by khaos — use --user"},
		{[]string{"node", "add", "uc", "--env", "X"}, "--env: 'X' — NAME=VALUE"},
		{[]string{"node", "add", "uc", "--alias", "a,CTL"}, "--alias: invalid node name 'CTL'"},
		{[]string{"node", "add", "uc", "--volume", "v:/etc"}, "--volume: bad target '/etc'"},
		{[]string{"node", "add", "uc", "--tmpfs", "/mounts/t:9z"}, "--tmpfs: bad size '9z'"},
		{[]string{"node", "add", "uc", "--workspace", "V"}, "--workspace: invalid volume name 'V'"},
		{[]string{"node", "add", "uc", "--creds", "every"}, "--creds: all, none, or providers"},
		{[]string{"node", "add", "uc", "--proxy", "socks5://p"}, "--proxy: 'socks5://p'"},
		{[]string{"node", "add", "uc", "--image", "a b"}, "invalid image 'a b'"},
		{[]string{"node", "add", "uc", "--run-as", "Root"}, "--run-as: invalid user name 'Root'"},
		{[]string{"node", "add", "uc", "--user", "Root"}, "invalid user name 'Root'"},
		{[]string{"node", "add", "nodemgr"}, "the node manager is started with 'khaos-nodes.sh manager start'"},
	} {
		if code := m.gate(c.args...); code != 2 || !strings.Contains(m.err.String(), c.msg) {
			t.Errorf("%q: exit %d, %s", c.args, code, m.err.String())
		}
	}
	if m.engine.Ran != nil || m.execs != nil {
		t.Errorf("ran: %+v %q", m.engine.Ran, m.execs)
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

// node add's settings from khaos.conf: a bad one stops node add, not the other commands
func TestNodeAddSettings(t *testing.T) {
	for line, msg := range map[string]string{
		"TMPFS_MAX=lots":             "the host's khaos.conf has an invalid TMPFS_MAX: 'lots'",
		"NODE_IMAGE='a b'":           "the host's khaos.conf has an invalid NODE_IMAGE: 'a b'",
		"CONTROLLER_IMAGE=-x":        "the host's khaos.conf has an invalid CONTROLLER_IMAGE: '-x'",
		"NODE_MGR_IMAGE=';x'":        "the host's khaos.conf has an invalid NODE_MGR_IMAGE: ';x'",
		"NODE_PROXY=10.20.0.10:3128": "the host's khaos.conf has an invalid NODE_PROXY: '10.20.0.10:3128'",
		"DNS_CONTAINER='a b'":        "the host's khaos.conf has an invalid DNS_CONTAINER: 'a b'",
	} {
		m := trustManager(t, line)
		if code := m.gate("node", "add", "uc", "--key", k1); code != 1 || !strings.Contains(m.err.String(), msg) {
			t.Errorf("%s: exit %d, %s", line, code, m.err.String())
		}
		if code := m.gate("node", "list"); code != 0 {
			t.Errorf("%s: list: exit %d, %s", line, code, m.err.String())
		}
	}
}

// --mount from a remote caller: refused here too, also where the gate's check stops (at
// a "--" that's --env's value), before anything else is read
func TestNodeAddMountRemote(t *testing.T) {
	m := trustManager(t)
	cf, state, err := gate.LoadConf(filepath.Join(filepath.Dir(m.state), "khaos.conf"))
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"node", "add", "uc", "--key", k1, "--mount", "/srv:/mounts/s"},
		{"node", "add", "uc", "--key", k1, "--env", "--", "--mount", "/srv:/mounts/s"},
		{"node", "add", "uc", "--key", "bad", "--mount", "/srv:/mounts/s"},
	} {
		h := m.a.Ported(args)
		err := h(context.Background(), &gate.Request{Args: args, Trust: gate.TrustRemote, StateDir: state, Conf: cf})
		if !strings.Contains(fmt.Sprint(err), "--mount (host folders) only from the host itself") {
			t.Errorf("%q: %v", args, err)
		}
	}
	if m.engine.Ran != nil {
		t.Error("it ran")
	}
}
