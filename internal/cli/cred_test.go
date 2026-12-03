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
	"github.com/nahojkap/khaos/internal/gate"
	"github.com/nahojkap/khaos/internal/model"
)

const credTok = "sk-ant-oat01-SECRETvalue"

func credNode(name string) docker.Container {
	return docker.Container{Name: name, State: "running", Labels: map[string]string{
		model.LabelNode: model.KindKhaos, model.LabelSSHUser: "admin", model.LabelCreds: "all",
	}}
}

// the host sends 'cred set' with --value; the gate takes it off, the Go code stores it
func TestCredThroughTheGate(t *testing.T) {
	m := newManager(t)
	m.engine.All = []docker.Container{credNode("ta"), credNode("tb")}
	if code := m.gate("cred", "set", "claude", "--value", credTok, "--nodes", "ta"); code != 0 {
		t.Fatalf("set: exit %d, %s", code, m.err.String())
	}
	if !strings.Contains(m.err.String(), "==> claude stored on host 1 (CLAUDE_CODE_OAUTH_TOKEN, fingerprint ") ||
		m.out.String() != "  ta: claude\n  tb: none\n" {
		t.Errorf("set: %q %q", m.out.String(), m.err.String())
	}
	data, err := os.ReadFile(filepath.Join(m.state, "creds", "claude"))
	if err != nil || string(data) != "CLAUDE_CODE_OAUTH_TOKEN="+credTok+"\n" {
		t.Errorf("store: %q %v", data, err)
	}
	if code := m.gate("cred", "list"); code != 0 {
		t.Fatalf("list: exit %d, %s", code, m.err.String())
	}
	lines := strings.Split(m.out.String(), "\n")
	fields := func(i int) string { return strings.Join(strings.Fields(lines[i]), " ") }
	if fields(0) != "PROVIDER VARIABLE FINGERPRINT SET BY FOR" || !strings.HasPrefix(fields(1), "claude CLAUDE_CODE_OAUTH_TOKEN ") ||
		!strings.HasSuffix(fields(1), " host:admin - nodes named ta") || lines[2] != "" ||
		fields(3) != "NODE CREDS HAS" || fields(4) != "ta all claude" || fields(5) != "tb all -" {
		t.Errorf("list:\n%s", m.out.String())
	}
	if code := m.gate("cred", "push", "--tag", "web"); code != 0 || m.out.String() != "  (no khaos nodes tagged web)\n" {
		t.Errorf("push: exit %d, %q %q", code, m.out.String(), m.err.String())
	}
	if code := m.gate("cred", "clear", "--nodes", "t?"); code != 0 || m.out.String() != "  ta: cleared\n  tb: cleared\n" {
		t.Errorf("clear: exit %d, %q %q", code, m.out.String(), m.err.String())
	}
	if code := m.gate("cred", "remove", "claude"); code != 0 {
		t.Errorf("remove: exit %d, %s", code, m.err.String())
	}
	if code := m.gate("cred", "remove", "claude"); code != 1 || !strings.Contains(m.err.String(), "khaos: no claude credentials stored on host 1") {
		t.Errorf("remove again: exit %d, %s", code, m.err.String())
	}
	// the value: only on a node's stdin; never in the output or the audit log
	for _, c := range m.engine.Calls {
		if strings.Contains(strings.Join(c.Argv, " ")+strings.Join(c.Env, " "), "SECRET") {
			t.Errorf("in an argv: %+v", c)
		}
	}
	log, err := os.ReadFile(filepath.Join(m.state, gate.LogName))
	if err != nil || strings.Contains(string(log), "SECRET") || !strings.Contains(string(log), "cred set claude --value <redacted> --nodes ta") {
		t.Errorf("audit log: %s %v", log, err)
	}
	if m.execs != nil {
		t.Errorf("the script ran: %q", m.execs)
	}
}

func TestCredUsageErrors(t *testing.T) {
	m := newManager(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"cred", "set", "openai", "--value", credTok}, "unknown provider 'openai' — one of: claude copilot codex gemini github"},
		{[]string{"cred", "set", "--value", credTok}, "cred set: missing PROVIDER"},
		{[]string{"cred", "set", "claude", "--value", credTok, "--tag", "Web"}, "invalid tag 'Web'"},
		{[]string{"cred", "set", "claude", "--value", credTok, "--nodes", "a,,b"}, "--nodes: node names or globs"},
		{[]string{"cred", "set", "claude", "--value", credTok, "--value-file", "/etc/passwd"}, "--value-file is read where you run khaos"},
		{[]string{"cred", "set", "claude", "--value", credTok, "--applies-to", "x"}, "cred set: unknown option '--applies-to'"},
		{[]string{"cred", "push", "--nodes", "a", "--nodes", "b"}, "cred push: --nodes given twice"},
		{[]string{"cred", "push", "--all"}, "cred push: unknown option '--all'"},
		{[]string{"cred", "clear", "--tag", "a", "--tag", "b"}, "cred clear: --tag given twice"},
		{[]string{"cred", "remove", "claude", "--tag", "web"}, "cred remove: unknown option '--tag'"},
		{[]string{"cred", "remove", "x"}, "unknown provider 'x'"},
		{[]string{"cred", "list", "x"}, "cred list: too many arguments"},
		{[]string{"cred", "rotate"}, "cred: set, remove, list, push, login-create, login-done, clear"},
		{[]string{"cred", "login-create"}, "cred login-create: missing PROVIDER"},
		{[]string{"cred", "login-create", "openai"}, "unknown provider 'openai'"},
		{[]string{"cred", "login-create", "claude", "--tag", "x"}, "cred login-create: unknown option '--tag'"},
		{[]string{"cred", "login-done", "x"}, "cred login-done: too many arguments"},
	} {
		code := m.gate(c.args...)
		if code != 2 || !strings.Contains(m.err.String(), c.want) || !strings.Contains(m.err.String(), "\nusage: khaos cred") ||
			strings.Contains(m.err.String(), "SECRET") {
			t.Errorf("%q: exit %d, %s", c.args, code, m.err.String())
		}
	}
	if _, err := os.Stat(filepath.Join(m.state, "creds")); err == nil {
		t.Error("a refused command made the store")
	}
}

func TestCredNoValue(t *testing.T) {
	m := newManager(t)
	for _, args := range [][]string{{"cred", "set", "claude"}, {"cred", "set", "claude", "--value", ""}} {
		if code := m.gate(args...); code != 1 || !strings.Contains(m.err.String(), "khaos: no value\n  fix: give it at the prompt, or with --value-file") {
			t.Errorf("%q: exit %d, %s", args, code, m.err.String())
		}
	}
}

// a bad value is refused without being shown
func TestCredBadValue(t *testing.T) {
	m := newManager(t)
	if code := m.gate("cred", "set", "claude", "--value", "nope-SECRET-1234"); code != 1 ||
		!strings.Contains(m.err.String(), "claude: not a token from 'claude setup-token'") || strings.Contains(m.err.String(), "SECRET") {
		t.Errorf("exit %d, %s", code, m.err.String())
	}
}

func TestCredNoHostID(t *testing.T) {
	m := newManager(t)
	conf := filepath.Join(filepath.Dir(m.state), "khaos.conf")
	if err := os.WriteFile(conf, []byte("STATE_DIR="+m.state+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := m.gate("cred", "list"); code != 1 || !strings.Contains(m.err.String(), "khaos: the host's khaos.conf has no HOST_ID") {
		t.Errorf("exit %d, %s", code, m.err.String())
	}
}

// the login container: the host's settings; only for the host itself
func TestCredLoginContainer(t *testing.T) {
	m := proxyManager(t, nil, "NODE_PROXY=http://10.20.0.10:3128", "NODE_IMAGE=kn:1", "KHAOS_NET=kh", "DNS_DOMAIN=k.test")
	m.engine.Images = map[string]docker.Image{"kn:1": {ID: "sha256:n"}}
	m.engine.All = []docker.Container{{Name: "edge-proxy", State: "running", Labels: map[string]string{model.LabelNode: model.KindProxy}, Env: []string{"PROXY_MODE=open"}}}
	if code := m.gate("cred", "login-create", "claude"); code != 0 || m.out.String() != "khaos-cred-login\n" || m.err.String() != "" {
		t.Fatalf("exit %d, %q %q", code, m.out.String(), m.err.String())
	}
	s := m.engine.Created[0]
	if s.Image != "kn:1" || s.Network != "kh" || !slices.Equal(s.DNSSearch, []string{"h1.k.test", "k.test"}) ||
		!slices.Contains(s.Env, "HTTPS_PROXY=http://10.20.0.10:3128") {
		t.Errorf("%+v", s)
	}
	if code := m.gate("cred", "login-done"); code != 0 || len(m.engine.Removed) != 1 {
		t.Errorf("exit %d, %s", code, m.err.String())
	}
	// the node image's checks: not the controller's
	m.engine.Images["khaos-controller:latest"] = docker.Image{ID: "sha256:n"}
	if code := m.gate("cred", "login-create", "claude"); code != 1 || !strings.Contains(m.err.String(), "kn:1 is for the controller or the node manager only") {
		t.Errorf("exit %d, %s", code, m.err.String())
	}
	if code := m.gate("cred", "login-create", "copilot"); code != 1 || !strings.Contains(m.err.String(), "cred login: only claude") {
		t.Errorf("exit %d, %s", code, m.err.String())
	}
	if m.execs != nil || len(m.engine.Created) != 1 {
		t.Errorf("%q", m.execs)
	}

	cf, state, err := gate.LoadConf(filepath.Join(filepath.Dir(m.state), "khaos.conf"))
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"cred", "login-create", "claude"}, {"cred", "login-done"}} {
		err := m.a.Ported(args)(context.Background(), &gate.Request{Args: args, Trust: gate.TrustRemote, StateDir: state, Conf: cf})
		if !strings.Contains(fmt.Sprint(err), "cred login: only on the host itself") {
			t.Errorf("%q: %v", args, err)
		}
	}
	if len(m.engine.Created) != 1 || len(m.engine.Removed) != 1 {
		t.Error("a remote caller changed something")
	}
}

func TestCredHelp(t *testing.T) {
	r := run(t, nil, "help", "cred", "set")
	if r.exit != 0 || !strings.HasPrefix(r.out, "Usage: khaos cred set PROVIDER [--value-file FILE] [--tag T] [--nodes LIST]\n") ||
		!strings.HasSuffix(r.out, "\nMore: khaos help cred\n") {
		t.Errorf("%+v", r)
	}
}
