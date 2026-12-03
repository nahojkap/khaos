package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nahojkap/khaos/internal/ssh"
	"github.com/nahojkap/khaos/internal/ui"
)

// proxyManager is a node manager whose khaos.conf has these lines added, and the other
// hosts' node managers answering 'proxy state' as states has them.
func proxyManager(t *testing.T, states map[string]string, conf ...string) *manager {
	t.Helper()
	m := newManager(t)
	text := "HOST_ID=1\nSTATE_DIR=" + m.state + "\n" + strings.Join(conf, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(filepath.Dir(m.state), "khaos.conf"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	m.a.SSH = func(_ context.Context, c ssh.Call) error {
		s, ok := states[c.Target.Addr]
		if !ok {
			return errors.New("unreachable")
		}
		_, err := io.WriteString(c.Stdout, s)
		return err
	}
	return m
}

func (m *manager) proxyFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(m.state, "proxy", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestProxyThroughTheGate(t *testing.T) {
	m := proxyManager(t, nil)
	if code := m.gate("proxy", "domains", "add", "*.Example.COM.", "--local", "b.org"); code != 0 {
		t.Fatalf("add: exit %d, %s", code, m.err.String())
	}
	if got := m.proxyFile(t, "local-domains"); got != ".example.com\nb.org\n" {
		t.Errorf("%q", got)
	}
	if code := m.gate("proxy", "domains", "add", "c.io"); code != 0 || !strings.Contains(m.err.String(), "==> allowed on all hosts: c.io") {
		t.Fatalf("add: exit %d, %s", code, m.err.String())
	}
	if code := m.gate("proxy", "domains", "list"); code != 0 || !strings.Contains(m.out.String(), "\nc.io                                     global\n") {
		t.Errorf("list: exit %d, %q %q", code, m.out.String(), m.err.String())
	}
	if code := m.gate("proxy", "state"); code != 0 || !strings.HasPrefix(m.out.String(), "c.io\tadd\t") {
		t.Errorf("state: exit %d, %q", code, m.out.String())
	}
	if code := m.gate("proxy", "domains", "remove", "c.io"); code != 0 {
		t.Errorf("remove: exit %d, %s", code, m.err.String())
	}
	if got := m.proxyFile(t, "allowed-domains"); got != ".example.com\nb.org\n" {
		t.Errorf("%q", got)
	}
	// start, stop and logs are still the script's
	for _, args := range [][]string{{"proxy", "start"}, {"proxy", "stop"}, {"proxy", "logs", "10"}} {
		m.execs = nil
		m.gate(args...)
		if len(m.execs) != 1 || m.execs[0][1] != "proxy" || m.execs[0][2] != args[1] {
			t.Errorf("%q: %q", args, m.execs)
		}
	}
}

// a bad domain changes nothing, even with good ones before it
func TestProxyUsage(t *testing.T) {
	m := proxyManager(t, nil)
	for _, c := range []struct {
		args []string
		msg  string
	}{
		{[]string{"proxy", "domains", "add", "a.com", "nope"}, "khaos: not a domain: 'nope'"},
		{[]string{"proxy", "domains", "add"}, "proxy domains add: missing DOMAIN..."},
		{[]string{"proxy", "domains", "remove", "--global", "a.com"}, "unknown option '--global'"},
		{[]string{"proxy", "domains"}, "khaos: proxy: domains list, domains add, domains remove, state, sync"},
		{[]string{"proxy", "state", "x"}, "proxy state: too many arguments"},
	} {
		if code := m.gate(c.args...); code != 2 || !strings.Contains(m.err.String(), c.msg) {
			t.Errorf("%q: exit %d, %s", c.args, code, m.err.String())
		}
	}
	if _, err := os.Stat(filepath.Join(m.state, "proxy")); err == nil {
		t.Error("files made")
	}
}

func TestProxySyncThroughTheGate(t *testing.T) {
	m := proxyManager(t, map[string]string{"nodemgr@10.30.2.4": "two.com\tadd\t00000000000000000001\t2\n"},
		`CTRL_PREFIX=10.30`, `WG_PEERS=("2|pub|ep|sk")`)
	if err := os.WriteFile(filepath.Join(m.state, "sync_key"), []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := m.gate("proxy", "sync"); code != 0 || !strings.Contains(m.err.String(), "==> synced from 1 host(s): 1 domain(s) in effect") {
		t.Errorf("exit %d, %s", code, m.err.String())
	}
	if got := m.proxyFile(t, "allowed-domains"); got != "two.com\n" {
		t.Errorf("%q", got)
	}
}

func TestProxyConf(t *testing.T) {
	for _, c := range []struct{ line, msg string }{
		{"CTRL_PREFIX=10", "invalid CTRL_PREFIX: '10'"},
		{"PROXY_CONTAINER=-x", "invalid PROXY_CONTAINER: '-x'"},
		{"SYNC_INTERVAL=0", "invalid SYNC_INTERVAL: '0' (seconds, 1-86400)"},
		{"SYNC_INTERVAL=1m", "invalid SYNC_INTERVAL: '1m'"},
	} {
		m := proxyManager(t, nil, c.line)
		if code := m.gate("proxy", "domains", "add", "a.com"); code != 1 || !strings.Contains(m.err.String(), c.msg) {
			t.Errorf("%s: exit %d, %s", c.line, code, m.err.String())
		}
	}
}

// 'khaos sync', as the node manager's main process: one round, then it stops with its
// context
func TestSyncLoop(t *testing.T) {
	m := proxyManager(t, map[string]string{"nodemgr@10.21.2.4": "two.com\tadd\t00000000000000000001\t2\n"},
		`WG_PEERS=("2|pub|ep|sk" "3|pub|ep|sk")`)
	if err := os.WriteFile(filepath.Join(m.state, "sync_key"), []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.a.ConfPath = filepath.Join(filepath.Dir(m.state), "khaos.conf")
	m.a.LogLink = filepath.Join(t.TempDir(), "khaos-nodemgr.log")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if code := m.a.Main(ctx, []string{"sync"}); code != 0 {
		t.Fatalf("exit %d, %s", code, m.err.String())
	}
	if got := m.proxyFile(t, "allowed-domains"); got != "two.com\n" {
		t.Errorf("%q", got)
	}
	if target, err := os.Readlink(m.a.LogLink); err != nil || target != filepath.Join(m.state, "khaos-nodemgr.log") {
		t.Errorf("%q %v", target, err)
	}
	for _, w := range []string{
		"==> khaos sync: the audit log of the node manager's commands is " + filepath.Join(m.state, "khaos-nodemgr.log"),
		"!! host 3: can't read its list (node manager at 10.21.3.4 down, or its sync key not exchanged)",
		"==> synced from 1 host(s): 1 domain(s) in effect",
	} {
		if !strings.Contains(m.err.String(), w) {
			t.Errorf("no %q in:\n%s", w, m.err.String())
		}
	}
	// a failure: said, and it goes on (here: stops, the context being done)
	m.err.Reset()
	if err := os.Remove(filepath.Join(m.state, "sync_key")); err != nil {
		t.Fatal(err)
	}
	if code := m.a.Main(ctx, []string{"sync"}); code != 0 {
		t.Errorf("exit %d", code)
	}
	if !strings.Contains(m.err.String(), "!! khaos sync: failed, trying again in 30s\nkhaos: no sync key\n") {
		t.Errorf("%s", m.err.String())
	}
}

// a done context stops the wait between rounds
func TestSyncLoopStops(t *testing.T) {
	m := proxyManager(t, nil, "SYNC_INTERVAL=3600")
	m.a.ConfPath = filepath.Join(filepath.Dir(m.state), "khaos.conf")
	m.a.UI = &ui.Term{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int)
	go func() { done <- m.a.Main(ctx, []string{"sync"}) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("didn't stop")
	}
}
