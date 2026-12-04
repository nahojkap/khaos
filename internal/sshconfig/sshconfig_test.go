package sshconfig

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func files(t *testing.T, config, known string) Files {
	t.Helper()
	d := filepath.Join(t.TempDir(), ".ssh")
	f := Files{Config: filepath.Join(d, "config"), KnownHosts: filepath.Join(d, "known_hosts")}
	if config != "" || known != "" {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		for p, s := range map[string]string{f.Config: config, f.KnownHosts: known} {
			if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return f
}

func text(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func hashed(name string) string {
	salt := []byte("0123456789abcdefghij")
	m := hmac.New(sha1.New, salt)
	m.Write([]byte(name))
	return "|1|" + base64.StdEncoding.EncodeToString(salt) + "|" + base64.StdEncoding.EncodeToString(m.Sum(nil))
}

var web = Entry{
	Node: "web", Host: "1", Role: "khaos", Short: "web.h1", HostName: "web.h1.khaos.internal", User: "admin",
	Jump: "admin@10.21.1.3", Names: []string{"web.h1", "web.h1.khaos.internal", "10.20.1.130"}, HostKey: "ssh-ed25519 AAAAnew",
}

const webBlock = "# >>> khaos-nodes: web on host 1\n" +
	"# managed by khaos --ssh-config — removing web with --ssh-config removes it\n" +
	"# known_hosts names: web.h1,web.h1.khaos.internal,10.20.1.130\n" +
	"Host web.h1\n  HostName web.h1.khaos.internal\n  User admin\n" +
	"  # The host's controller (ctl) reaches it directly; this jump through the bastion is for outside\n" +
	"  ProxyJump admin@10.21.1.3\n" +
	"# <<< khaos-nodes: web on host 1\n"

func TestAdd(t *testing.T) {
	// a new ~/.ssh: private
	f := files(t, "", "")
	if err := f.Add(web); err != nil {
		t.Fatal(err)
	}
	if got := text(t, f.Config); got != webBlock {
		t.Errorf("config:\n%s", got)
	}
	if got := text(t, f.KnownHosts); got != "web.h1,web.h1.khaos.internal,10.20.1.130 ssh-ed25519 AAAAnew\n" {
		t.Errorf("known_hosts: %q", got)
	}
	for p, mode := range map[string]os.FileMode{filepath.Dir(f.Config): 0o700 | os.ModeDir, f.Config: 0o600} {
		if st, _ := os.Stat(p); st.Mode() != mode {
			t.Errorf("%s: %v", p, st.Mode())
		}
	}

	// again, with the user's own lines around it, an old block (other names), stale keys
	// for its names (hashed too, and one in a line with another host), no final newline
	f = files(t,
		"Host mine\n  User me\n"+strings.Replace(webBlock, "10.20.1.130", "10.20.1.131", 1)+"Host after\n  User x",
		"other.example ssh-ed25519 AAAAother\n"+
			"10.20.1.131 ssh-ed25519 AAAAold\n"+
			hashed("web.h1")+" ssh-ed25519 AAAAhashed\n"+
			"10.20.1.130,keep.example ssh-ed25519 AAAAshared\n"+
			"@cert-authority *.h1 ssh-ed25519 AAAAca\n"+
			"# a comment web.h1 x\n"+
			"web.h1.khaos.internal ssh-ed25519 AAAAstale")
	if err := f.Add(web); err != nil {
		t.Fatal(err)
	}
	if got, want := text(t, f.Config), "Host mine\n  User me\nHost after\n  User x\n"+webBlock; got != want {
		t.Errorf("config:\n%s\nwant:\n%s", got, want)
	}
	want := "other.example ssh-ed25519 AAAAother\n" +
		"keep.example ssh-ed25519 AAAAshared\n" +
		"@cert-authority *.h1 ssh-ed25519 AAAAca\n" +
		"# a comment web.h1 x\n" +
		"web.h1,web.h1.khaos.internal,10.20.1.130 ssh-ed25519 AAAAnew\n"
	if got := text(t, f.KnownHosts); got != want {
		t.Errorf("known_hosts:\n%s\nwant:\n%s", got, want)
	}
	if st, _ := os.Stat(f.Config); st.Mode() != 0o600 {
		t.Errorf("config mode %v", st.Mode())
	}
	if !f.Known("10.20.1.130") || f.Known("10.20.1.131") || !f.Known("other.example") {
		t.Error("Known")
	}
}

func TestRemove(t *testing.T) {
	f := files(t, "Host mine\n"+webBlock+"Host after\n",
		"web.h1,web.h1.khaos.internal,10.20.1.130 ssh-ed25519 AAAAnew\n"+hashed("web.ctl.h1")+" ssh-ed25519 AAAAx\nother ssh-ed25519 AAAAo\n")
	had, err := f.Remove("web", "1", "web.ctl.h1")
	if err != nil || !had {
		t.Fatal(had, err)
	}
	if got := text(t, f.Config); got != "Host mine\nHost after\n" {
		t.Errorf("config: %q", got)
	}
	if got := text(t, f.KnownHosts); got != "other ssh-ed25519 AAAAo\n" {
		t.Errorf("known_hosts: %q", got)
	}
	// another host's web: not this one's block
	f = files(t, webBlock, "")
	if had, err := f.Remove("web", "2"); err != nil || had || text(t, f.Config) != webBlock {
		t.Errorf("host 2: %v %v", had, err)
	}
	// no files at all: nothing to do
	if had, err := files(t, "", "").Remove("web", "1"); err != nil || had {
		t.Errorf("no files: %v %v", had, err)
	}
}

func TestSnippet(t *testing.T) {
	for _, c := range []struct{ role, jump, pub, want string }{
		{"khaos", "", "", "set KHAOS_JUMP"},
		{"khaos", "b@x:2222", "", "  ProxyJump b@x:2222\n"},
		{"controller", "b@x", "2222", "publishes SSH on port 2222"},
		{"manager", "", "", "The host's controller (and other hosts') reaches it directly. From outside"},
		{"controller", "", "", "Its host and other hosts' controllers reach it directly (a fixed address)"},
	} {
		got := Snippet(c.role, "n.h1", "n.h1.khaos.internal", "admin", c.jump, c.pub)
		if !strings.HasPrefix(got, "Host n.h1\n  HostName n.h1.khaos.internal\n  User admin\n") || !strings.Contains(got, c.want) {
			t.Errorf("%+v:\n%s", c, got)
		}
		if c.jump == "" || c.pub != "" {
			if strings.Contains(got, "ProxyJump") && !strings.Contains(got, "# ") {
				t.Errorf("a ProxyJump without a jump:\n%s", got)
			}
		}
	}
	for jump, want := range map[string]string{"admin@10.21.1.3": "10.21.1.3", "b@x:22": "x", "x:2222": "[x]:2222", "x": "x"} {
		if got := JumpName(jump); got != want {
			t.Errorf("JumpName(%s) = %s", jump, got)
		}
	}
}

func TestPin(t *testing.T) {
	f := files(t, "", "10.21.1.3 ssh-ed25519 AAAAold\nx ssh-ed25519 AAAAx")
	if err := f.Pin("10.21.1.3", "ssh-ed25519 AAAActl"); err != nil {
		t.Fatal(err)
	}
	if got := text(t, f.KnownHosts); got != "x ssh-ed25519 AAAAx\n10.21.1.3 ssh-ed25519 AAAActl\n" {
		t.Errorf("%q", got)
	}
	// what's there: plain names only, each of a line's
	f = files(t, "", "# c\na,b ssh-ed25519 AAAAab\n"+hashed("h")+" ssh-ed25519 AAAAh\n@revoked * ssh-ed25519 AAAAr\nc ssh-rsa AAAAc\n")
	if got := f.Entries(); len(got) != 3 || got[0] != [2]string{"a", "ssh-ed25519 AAAAab"} || got[1][0] != "b" || got[2] != [2]string{"c", "ssh-rsa AAAAc"} {
		t.Errorf("%q", got)
	}
	if k, ok := f.Lookup("b"); !ok || k != "ssh-ed25519 AAAAab" {
		t.Errorf("%q %v", k, ok)
	}
	if _, ok := f.Lookup("h"); ok {
		t.Error("a hashed name looked up")
	}
}

func TestOwn(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	home := t.TempDir()
	f := Files{Config: filepath.Join(home, ".ssh", "config"), KnownHosts: filepath.Join(home, ".ssh", "known_hosts")}
	if err := f.Add(web); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(outside, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Own(home, 1234, 1235, f.Config, f.KnownHosts, outside); err != nil {
		t.Fatal(err)
	}
	owner := func(p string) [2]uint32 {
		st, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		s := st.Sys().(*syscall.Stat_t)
		return [2]uint32{s.Uid, s.Gid}
	}
	for _, p := range []string{filepath.Dir(f.Config), f.Config, f.KnownHosts} {
		if got := owner(p); got != [2]uint32{1234, 1235} {
			t.Errorf("%s: %v", p, got)
		}
	}
	if got := owner(home); got[0] != 0 {
		t.Errorf("home itself: %v", got)
	}
	if got := owner(outside); got[0] != 0 {
		t.Errorf("outside home: %v", got)
	}
}
