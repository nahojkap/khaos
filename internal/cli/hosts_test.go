package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/ssh"
)

func fp(t *testing.T, key string) string {
	t.Helper()
	k, err := model.ParseSSHKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return k.Fingerprint()
}

func (c *client) pinned(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(c.home, ".config", "khaos", "known_hosts"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// hostKey makes the node managers answer with these keys, by host
func (c *client) hostKey(keys map[string]string, asked *[]ssh.Target) {
	c.a.HostKey = func(_ context.Context, x ssh.Target, jump, alias string) (string, error) {
		if asked != nil {
			*asked = append(*asked, x)
		}
		if alias != "khaos-h"+x.Host {
			return "", errors.New("alias " + alias)
		}
		if k, ok := keys[x.Host]; ok {
			return k, nil
		}
		return "", errors.New("can't reach it")
	}
}

func TestHostAdd(t *testing.T) {
	c := newClient(t, "")
	var asked []ssh.Target
	c.hostKey(map[string]string{"8": testKey(8), "2": testKey(9)}, &asked)
	// confirmed: recorded under its alias
	c.a.Ask = func(p string) (string, error) { c.asked = append(c.asked, p); return " Yes ", nil }
	if code := c.run("host", "add", "8"); code != 0 {
		t.Fatalf("exit %d: %s", code, c.err.String())
	}
	if asked[0] != (ssh.Target{Host: "8", Addr: "nodemgr@10.21.8.4"}) || !strings.Contains(c.out.String(), "host 8's node manager (nodemgr@10.21.8.4): ssh-ed25519 key "+fp(t, testKey(8))) ||
		!strings.HasSuffix(c.pinned(t), "khaos-h8 "+testKey(8)+"\n") || len(c.asked) != 1 {
		t.Errorf("%+v\n%s%s", asked, c.out.String(), c.pinned(t))
	}
	if st, err := os.Stat(filepath.Join(c.home, ".config", "khaos", "known_hosts")); err == nil && os.Geteuid() == 0 {
		if s := st.Sys().(*syscall.Stat_t); s.Uid != 1234 {
			t.Errorf("owner %d", s.Uid)
		}
	}
	// again: already there, nothing asked
	c.asked = nil
	if code := c.run("host", "add", "8"); code != 0 || c.asked != nil || !strings.Contains(c.err.String(), "is already recorded") {
		t.Errorf("again: %d %s", code, c.err.String())
	}
	// another key than the one recorded: refused, both shown; --replace: replaced
	before := c.pinned(t)
	if code := c.run("host", "add", "2"); code != 1 || !strings.Contains(c.err.String(), "khaos: host 2 has another key recorded\n  why: recorded: "+fp(t, testKey(2))+"; now: "+fp(t, testKey(9))) ||
		c.pinned(t) != before {
		t.Errorf("changed: %d %s", code, c.err.String())
	}
	if code := c.run("host", "add", "2", "--replace"); code != 0 || !strings.Contains(c.pinned(t), "khaos-h2 "+testKey(9)+"\n") ||
		strings.Contains(c.pinned(t), testKey(2)) || !strings.Contains(c.err.String(), "(was "+fp(t, testKey(2))+")") {
		t.Errorf("--replace: %d %s", code, c.err.String())
	}
	// --fingerprint: no question; a wrong one records nothing
	c = newClient(t, "")
	c.hostKey(map[string]string{"8": testKey(8)}, nil)
	c.a.Ask = func(string) (string, error) { t.Error("asked"); return "", nil }
	before = c.pinned(t)
	if code := c.run("host", "add", "8", "--fingerprint", fp(t, testKey(7))); code != 1 || c.pinned(t) != before ||
		!strings.Contains(c.err.String(), "has another key than the fingerprint given — nothing recorded") {
		t.Errorf("wrong fingerprint: %d %s", code, c.err.String())
	}
	if code := c.run("host", "add", "8", "--fingerprint", fp(t, testKey(8))); code != 0 || !strings.Contains(c.pinned(t), "khaos-h8 ") {
		t.Errorf("fingerprint: %d %s", code, c.err.String())
	}
	// not confirmed, or nobody to ask: nothing recorded
	for _, ask := range []func(string) (string, error){
		func(string) (string, error) { return "n", nil },
		func(string) (string, error) { return "", errors.New("no terminal") },
	} {
		c := newClient(t, "")
		c.hostKey(map[string]string{"8": testKey(8)}, nil)
		c.a.Ask = ask
		before := c.pinned(t)
		if code := c.run("host", "add", "8"); code != 1 || c.pinned(t) != before {
			t.Errorf("unconfirmed: %d %s", code, c.err.String())
		}
	}
	// its route: --via, -J; from a controller its DNS name
	c = newClient(t, "")
	asked = nil
	c.hostKey(map[string]string{"8": testKey(8)}, &asked)
	c.a.Ask = func(string) (string, error) { return "y", nil }
	c.run("-J", "a@j", "host", "add", "8", "--via", "192.168.1.8")
	if asked[0].Addr != "nodemgr@192.168.1.8" {
		t.Errorf("--via: %+v", asked)
	}
	c = newClient(t, "")
	c.notHost()
	c.env("KHAOS_HOST=1")
	asked = nil
	c.hostKey(map[string]string{"8": testKey(8)}, &asked)
	c.a.Ask = func(string) (string, error) { return "y", nil }
	if c.run("host", "add", "8"); len(asked) != 1 || asked[0].Addr != "nodemgr@nodemgr.ctl.h8.khaos.internal" {
		t.Errorf("controller: %+v %s", asked, c.err.String())
	}
	for _, x := range []struct {
		args []string
		want string
	}{
		{[]string{"host", "add", "x"}, "not a host id (1-254): 'x'"},
		{[]string{"host", "add", "8", "--fingerprint", "MD5:aa"}, "--fingerprint: SHA256:…"},
		{[]string{"-H", "2", "host", "add", "8"}, "host add: the host is its ID, not -H"},
		{[]string{"host", "add", "9"}, "can't reach it"},
	} {
		if code := c.run(x.args...); code == 0 || !strings.Contains(c.err.String(), x.want) {
			t.Errorf("%q: %d %s", x.args, code, c.err.String())
		}
	}
}

func TestHostImportListRemove(t *testing.T) {
	c := newClient(t, "")
	f := filepath.Join(c.dir, "m")
	machine := "host=8\naddress=10.21.8.4\nhostkey=" + testKey(8) + "\nfingerprint=" + fp(t, testKey(8)) + "\n"
	if err := os.WriteFile(f, []byte(machine), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := c.run("host", "import", f); code != 0 || !strings.Contains(c.pinned(t), "khaos-h8 "+testKey(8)+"\n") ||
		!strings.Contains(c.out.String(), "host 8's node manager (10.21.8.4): ssh-ed25519 key "+fp(t, testKey(8))) {
		t.Fatalf("exit %d: %s%s", code, c.out.String(), c.err.String())
	}
	// from stdin; another key for a host: only with --replace
	c.a.Stdin = strings.NewReader(strings.ReplaceAll(machine, "host=8", "host=3"))
	if code := c.run("host", "import", "-"); code != 1 || !strings.Contains(c.err.String(), "host 3 has another key recorded") {
		t.Errorf("%d %s", code, c.err.String())
	}
	c.a.Stdin = strings.NewReader(strings.ReplaceAll(machine, "host=8", "host=3"))
	if code := c.run("host", "import", "-", "--replace"); code != 0 || !strings.Contains(c.pinned(t), "khaos-h3 "+testKey(8)) {
		t.Errorf("%d %s", code, c.err.String())
	}
	for _, bad := range []string{"", "host=x\nhostkey=" + testKey(8), "host=8\nhostkey=ssh-rsa AAAA", "host=8\nhostkey=" + testKey(8) + "\nfingerprint=" + fp(t, testKey(7))} {
		c.a.Stdin = strings.NewReader(bad)
		if code := c.run("host", "import", "-"); code != 1 || !strings.Contains(c.err.String(), "khaos: host import: ") {
			t.Errorf("%q: %d %s", bad, code, c.err.String())
		}
	}
	// list: every recorded host, its fingerprint
	if code := c.run("host", "list"); code != 0 || !strings.HasPrefix(c.out.String(), "HOST  FINGERPRINT\n1     "+fp(t, testKey(1))+"\n") ||
		!strings.Contains(c.out.String(), "\n8     "+fp(t, testKey(8))+"\n") {
		t.Errorf("list: %s", c.out.String())
	}
	// remove: gone, then unreachable
	if code := c.run("host", "remove", "8"); code != 0 || strings.Contains(c.pinned(t), "khaos-h8") {
		t.Errorf("remove: %d %s", code, c.err.String())
	}
	if code := c.run("host", "remove", "8"); code != 1 || !strings.Contains(c.err.String(), "host 8: no key recorded") {
		t.Errorf("remove again: %d %s", code, c.err.String())
	}
	c = newClient(t, "")
	if err := os.Remove(filepath.Join(c.home, ".config", "khaos", "known_hosts")); err != nil {
		t.Fatal(err)
	}
	if code := c.run("host", "list"); code != 0 || !strings.HasPrefix(c.out.String(), "no node manager keys recorded") {
		t.Errorf("none: %d %s", code, c.out.String())
	}
}
