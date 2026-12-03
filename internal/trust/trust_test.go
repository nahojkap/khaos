package trust

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/grant"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/ui/uitest"
)

const head = "# khaos trust group dev — written by the node manager (trust-group apply); changes here are overwritten"

// key is an ed25519 public key made of c.
func key(c string) string { return "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI" + strings.Repeat(c, 43) }

type fixture struct {
	t      *Trust
	ui     *uitest.Recorder
	engine *dockertest.Engine
	state  string
	noHC   map[string]bool   // node → 'command -v herdr-core' fails
	keygen map[string]string // node → what keygen prints
}

func setup(t *testing.T, nodes ...docker.Container) *fixture {
	t.Helper()
	f := &fixture{ui: &uitest.Recorder{}, engine: &dockertest.Engine{All: nodes}, noHC: map[string]bool{}, keygen: map[string]string{}}
	f.state = filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(f.state, 0o700); err != nil {
		t.Fatal(err)
	}
	f.engine.OnExec = func(c dockertest.Call) (string, string, int) {
		switch {
		case len(c.Argv) == 3 && c.Argv[2] == "command -v herdr-core":
			if f.noHC[c.Container] {
				return "", "", 1
			}
			return "/usr/local/bin/herdr-core\n", "", 0
		case len(c.Argv) == 5 && c.Argv[2] == keygen:
			out, ok := f.keygen[c.Container]
			if !ok {
				return "", "", 1
			}
			return out, "", 0
		}
		return "", "", 0
	}
	host, _ := model.ParseHostID("1")
	peer, _ := model.ParseHostID("2")
	f.t = &Trust{
		StateDir: f.state, Host: host, Prefix: "10.20", Domain: "khaos.internal",
		Peers: []model.HostID{peer}, Docker: f.engine, UI: f.ui,
	}
	for _, n := range nodes {
		if n.Labels[model.LabelTrustGroup] != "" {
			f.node(t, n.Name, key(n.Name[1:2]), key(strings.ToUpper(n.Name[1:2])))
		}
	}
	return f
}

// node writes a node's records: its trust key and host key ("" for none).
func (f *fixture) node(t *testing.T, name, trustKey, hostKey string) {
	t.Helper()
	dir := filepath.Join(f.state, "nodes", name)
	if err := os.MkdirAll(filepath.Join(dir, "hostkeys"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, k := range map[string]string{
		filepath.Join(dir, "trust-key.pub"):                        trustKey,
		filepath.Join(dir, "hostkeys", "ssh_host_ed25519_key.pub"): hostKey,
	} {
		if k == "" {
			_ = os.Remove(path)
			continue
		}
		if err := os.WriteFile(path, []byte(k+" a comment\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func ctr(name, group string, labels ...string) docker.Container {
	c := docker.Container{Name: name, State: "running", Labels: map[string]string{
		model.LabelNode: model.KindKhaos, model.LabelSSHUser: "admin", model.LabelCreds: "all",
	}}
	if group != "" {
		c.Labels[model.LabelTrustGroup] = group
	}
	for i := 0; i+1 < len(labels); i += 2 {
		c.Labels[labels[i]] = labels[i+1]
	}
	return c
}

func (f *fixture) read(t *testing.T, node, file string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.state, "nodes", node, "trust", file))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// snapshot writes host id's snapshot of g.
func (f *fixture) snapshot(t *testing.T, g, id, body string) {
	t.Helper()
	dir := filepath.Join(f.state, "trust", g)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "h"+id), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) store(t *testing.T, p, value string, scope model.Scope) {
	t.Helper()
	s := grant.Store{Dir: filepath.Join(f.state, "creds")}
	l, err := s.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Release() }()
	pr, _ := model.ParseProvider(p)
	v, err := model.CredVar(pr, model.NewSecret(value))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(&grant.Entry{Provider: pr, Var: v, Value: model.NewSecret(value), Scope: scope, Set: "now", By: "test"}); err != nil {
		t.Fatal(err)
	}
}

func c2line(creds string) string { return "c2 member admin " + key("x") + " " + key("X") + " " + creds }

func what(err error) string {
	var e *errs.Error
	if errors.As(err, &e) {
		return e.What
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

// The files, byte for byte as khaos-nodes.sh's trust_files writes them: a member accepts
// every member and the lead, and reaches the members; a lead accepts nobody.
func TestFiles(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ub", "dev"), ctr("ul", "dev:lead"), ctr("un", ""))
	f.snapshot(t, "dev", "2", c2line("-")+"\n")
	if err := f.t.apply(context.Background(), "dev"); err != nil {
		t.Fatal(err)
	}
	from := `from="10.20.%s.0/24",restrict,command="herdr-core connect" `
	accept := func(host, k, id string) string {
		return strings.Replace(from, "%s", host, 1) + key(k) + " khaos-trust:" + id
	}
	block := func(id string) string {
		return "Host " + id + "\n  HostName " + id + ".khaos.internal\n  User admin\n  HostKeyAlias " + id + ".khaos.internal\n" +
			"  IdentityFile ~/.ssh/khaos_trust_ed25519\n  IdentitiesOnly yes\n  GlobalKnownHostsFile /etc/ssh/trust/known_hosts\n" +
			"  UserKnownHostsFile /dev/null\n  StrictHostKeyChecking yes\n  BatchMode yes\n  ConnectTimeout 5\n"
	}
	want := map[string]map[string]string{
		"ua": {
			"admin":       head + "\n" + accept("1", "b", "ub.h1") + "\n" + accept("1", "l", "ul.h1") + "\n" + accept("2", "x", "c2.h2") + "\n",
			"known_hosts": head + "\nub.h1.khaos.internal " + key("B") + "\nc2.h2.khaos.internal " + key("X") + "\n",
			"ssh_config":  head + "\n" + block("ub.h1") + block("c2.h2"),
			"peers":       head + "\nub.h1\nc2.h2\n",
		},
		"ul": {
			"admin":       head + "\n",
			"known_hosts": head + "\nua.h1.khaos.internal " + key("A") + "\nub.h1.khaos.internal " + key("B") + "\nc2.h2.khaos.internal " + key("X") + "\n",
			"ssh_config":  head + "\n" + block("ua.h1") + block("ub.h1") + block("c2.h2"),
			"peers":       head + "\nua.h1\nub.h1\nc2.h2\n",
		},
	}
	for node, files := range want {
		for name, body := range files {
			if got := f.read(t, node, name); got != body {
				t.Errorf("%s/%s:\n%s\nwant:\n%s", node, name, got, body)
			}
		}
	}
	for p, mode := range map[string]fs.FileMode{
		"nodes/ua": 0o755 | fs.ModeDir, "nodes/ua/trust": 0o755 | fs.ModeDir,
		"nodes/ua/trust/admin": 0o644, "nodes/ua/trust/known_hosts": 0o644, "nodes/ua/trust/ssh_config": 0o644, "nodes/ua/trust/peers": 0o644,
	} {
		if st, err := os.Lstat(filepath.Join(f.state, p)); err != nil || st.Mode() != mode {
			t.Errorf("%s: %v %v", p, st.Mode(), err)
		}
	}
	if _, err := os.Stat(filepath.Join(f.state, "nodes", "un", "trust")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("un (no group) has trust files: %v", err)
	}
}

// a member without a trust key isn't accepted, one without a host key isn't reached
func TestFilesWithoutKeys(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ub", "dev"), ctr("uc", "dev"))
	f.node(t, "ub", "", key("B"))
	f.node(t, "uc", key("c"), "")
	f.node(t, "ua", key("a"), key("A"))
	if err := f.t.apply(context.Background(), "dev"); err != nil {
		t.Fatal(err)
	}
	if got := f.read(t, "ua", "admin"); strings.Contains(got, "ub.h1") || !strings.Contains(got, "khaos-trust:uc.h1") {
		t.Error(got)
	}
	if got := f.read(t, "ua", "peers"); got != head+"\nub.h1\n" {
		t.Error(got)
	}
	// a key file that isn't one key counts as none
	f.node(t, "uc", "ssh-ed25519 AAAA", key("C"))
	if err := f.t.apply(context.Background(), "dev"); err != nil {
		t.Fatal(err)
	}
	if got := f.read(t, "ua", "admin"); strings.Contains(got, "uc.h1") {
		t.Error(got)
	}
}

func TestRenderCheckAndRepair(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ub", "dev"))
	ctx := context.Background()
	all, _, err := f.t.members(ctx, "dev", nil)
	if err != nil {
		t.Fatal(err)
	}
	// nothing written yet: stale, and checking writes nothing
	if stale, err := f.t.render("dev", all[0], all, true); !stale || err != nil {
		t.Errorf("before: %v %v", stale, err)
	}
	if _, err := os.Stat(filepath.Join(f.state, "nodes", "ua", "trust")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("check made the folder: %v", err)
	}
	if stale, err := f.t.render("dev", all[0], all, false); !stale || err != nil {
		t.Errorf("write: %v %v", stale, err)
	}
	if stale, err := f.t.render("dev", all[0], all, true); stale || err != nil {
		t.Errorf("after: %v %v", stale, err)
	}
	dir := filepath.Join(f.state, "nodes", "ua", "trust")
	// a hand-edited file, an extra one, a symlink in place of a file: stale, then repaired
	for _, damage := range []func() error{
		func() error {
			return os.WriteFile(filepath.Join(dir, "admin"), []byte("ssh-ed25519 AAAA planted\n"), 0o644)
		},
		func() error { return os.WriteFile(filepath.Join(dir, "extra"), nil, 0o644) },
		func() error { return os.Mkdir(filepath.Join(dir, "sub"), 0o755) },
		func() error { return os.WriteFile(filepath.Join(dir, ".peers.tmp-1"), nil, 0o644) },
		func() error {
			want := f.read(t, "ua", "peers")
			other := filepath.Join(f.state, "elsewhere")
			if err := os.WriteFile(other, []byte(want), 0o644); err != nil {
				return err
			}
			_ = os.Remove(filepath.Join(dir, "peers"))
			return os.Symlink(other, filepath.Join(dir, "peers"))
		},
	} {
		if err := damage(); err != nil {
			t.Fatal(err)
		}
		if stale, err := f.t.render("dev", all[0], all, true); !stale || err != nil {
			t.Errorf("damaged: %v %v", stale, err)
		}
		if _, err := f.t.render("dev", all[0], all, false); err != nil {
			t.Fatal(err)
		}
		if stale, err := f.t.render("dev", all[0], all, true); stale || err != nil {
			t.Errorf("repaired: %v %v", stale, err)
		}
	}
	names, _ := os.ReadDir(dir)
	var got []string
	for _, n := range names {
		got = append(got, n.Name())
		if n.Type()&fs.ModeSymlink != 0 {
			t.Errorf("%s is still a symlink", n.Name())
		}
	}
	if !slices.Equal(got, []string{"admin", "known_hosts", "peers", "ssh_config"}) {
		t.Errorf("%q", got)
	}
	// a symlinked trust folder is refused, not followed
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.state, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := f.t.render("dev", all[0], all, false); err == nil || !strings.Contains(err.Error(), "isn't a folder") {
		t.Errorf("symlinked folder: %v", err)
	}
}

// a user named like one of the files would be written over by it
func TestFilesUserCollision(t *testing.T) {
	f := setup(t, ctr("ua", "dev", model.LabelSSHUser, "peers"), ctr("ub", "dev"))
	err := f.t.apply(context.Background(), "dev")
	if err == nil || !strings.Contains(err.Error(), "not every member's files are current: ua") {
		t.Errorf("%v", err)
	}
	if w := f.ui.Texts(uitest.Warn); len(w) != 1 || !strings.Contains(w[0], "its user peers has the name of one of the trust files") {
		t.Errorf("%q", w)
	}
}

// labels that can't be read: left out (nobody reaches it, it reaches nobody), files emptied
func TestApplyBrokenMember(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ub", "dev"))
	ctx := context.Background()
	if err := f.t.apply(ctx, "dev"); err != nil {
		t.Fatal(err)
	}
	f.engine.All[1].Labels[model.LabelCreds] = "bogus"
	err := f.t.Apply(ctx, "")
	if err == nil || what(err) != "not every trust file is current" || !strings.Contains(err.Error(), "dev: not every member's files are current: ub") {
		t.Errorf("%v", err)
	}
	if w := f.ui.Texts(uitest.Warn); len(w) != 1 || !strings.HasPrefix(w[0], "ub: its labels can't be read (khaos.creds: ") ||
		!strings.HasSuffix(w[0], " — left out of trust group dev") {
		t.Errorf("%q", w)
	}
	if got := f.read(t, "ua", "admin"); strings.Contains(got, "ub.h1") {
		t.Errorf("ua still accepts ub: %s", got)
	}
	if names, err := os.ReadDir(filepath.Join(f.state, "nodes", "ub", "trust")); err != nil || len(names) != 0 {
		t.Errorf("ub's files: %v %v", names, err)
	}
	if l := f.ui.Texts(uitest.Log); l != nil {
		t.Errorf("logged %q", l)
	}
}

func TestLinked(t *testing.T) {
	f := setup(t, ctr("ua", "dev"))
	two, _ := model.ParseHostID("2")
	f.snapshot(t, "dev", "2", "# a comment\n\n"+c2line("-")+"\n"+"c3 lead admin "+key("y")+" "+key("Y")+" claude:0123456789ab\n"+
		"ctl member admin "+key("z")+" "+key("Z")+" -\n")
	f.snapshot(t, "dev", "3", "d3 member admin "+key("w")+" "+key("W")+" -")
	f.snapshot(t, "dev", "03", c2line("-")) // not how a host ID is written: not read
	f.snapshot(t, "dev", "999", c2line("-"))
	if err := os.WriteFile(filepath.Join(f.state, "trust", "dev", "notes"), []byte(c2line("-")), 0o600); err != nil {
		t.Fatal(err)
	}
	ms, err := f.t.linked("dev", nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range ms {
		got = append(got, m.id()+" "+m.role()+" "+model.CredsList(m.Creds))
		if m.since.IsZero() || m.node != nil {
			t.Errorf("%s: %+v", m.id(), m)
		}
	}
	if !slices.Equal(got, []string{"c2.h2 member -", "c3.h2 lead claude:0123456789ab", "d3.h3 member -"}) {
		t.Errorf("%q", got)
	}
	if w := f.ui.Texts(uitest.Warn); len(w) != 1 || !strings.HasSuffix(w[0], "/trust/dev/h2, line 5: 'ctl' is never a khaos node — left out") {
		t.Errorf("%q", w)
	}
	if ms, _ = f.t.linked("dev", &two); len(ms) != 1 || ms[0].id() != "d3.h3" {
		t.Errorf("except 2: %+v", ms)
	}
	if ms, err = f.t.linked("ops", nil); ms != nil || err != nil {
		t.Errorf("no snapshots: %v %v", ms, err)
	}
	// a symlinked group folder isn't read
	if err := os.Symlink(filepath.Join(f.state, "trust", "dev"), filepath.Join(f.state, "trust", "ops")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.t.linked("ops", nil); err == nil {
		t.Error("read through a symlink")
	}
}

func TestParseMember(t *testing.T) {
	two, _ := model.ParseHostID("2")
	m, err := parseMember(c2line("claude:0123456789ab,codex:aaaaaaaaaaaa"), two)
	if err != nil || m.line() != c2line("claude:0123456789ab,codex:aaaaaaaaaaaa") || m.id() != "c2.h2" || m.Lead {
		t.Fatalf("%+v %v", m, err)
	}
	if m, err = parseMember(strings.ReplaceAll(c2line("-"), " ", " \t "), two); err != nil || m.line() != c2line("-") {
		t.Errorf("tabs and spaces: %v", err)
	}
	k, h := key("x"), key("X")
	for _, c := range []struct{ line, err string }{
		{"", "NAME ROLE USER KEYTYPE KEY HOSTKEYTYPE HOSTKEY CREDS, got ''"},
		{"c2 member admin " + k + " " + h, "NAME ROLE USER"},
		{c2line("-") + " extra", "NAME ROLE USER"},
		{"C2 member admin " + k + " " + h + " -", "invalid node name 'C2'"},
		{"nodemgr member admin " + k + " " + h + " -", "'nodemgr' is never a khaos node"},
		{"c2 boss admin " + k + " " + h + " -", "c2: role member or lead, got 'boss'"},
		{"c2 member Admin " + k + " " + h + " -", "c2: invalid user name 'Admin'"},
		{"c2 member admin ssh-rsa AAAA " + h + " -", "c2: the trust key must be one ssh-ed25519 key"},
		{"c2 member admin " + k + " ssh-rsa AAAA -", "c2: the host key must be one ssh-ed25519 key"},
		{c2line("claude:xyz"), "c2: credentials must be"},
		{c2line("openai:0123456789ab"), "c2: unknown provider 'openai'"},
		{c2line("-\nc3"), "one line"},
		{c2line("-\x00"), "one line"},
		{c2line("-\r"), "c2: credentials must be"},
	} {
		if _, err := parseMember(c.line, two); err == nil || !strings.HasPrefix(err.Error(), c.err) {
			t.Errorf("%q: %v", c.line, err)
		}
	}
	long := strings.Repeat("é", 100)
	if _, err := parseMember(long, two); err == nil || err.Error() != "NAME ROLE USER KEYTYPE KEY HOSTKEYTYPE HOSTKEY CREDS, got '"+strings.Repeat("é", 80)+"'" {
		t.Errorf("long: %v", err)
	}
}

func TestGroups(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ub", "ops:lead"), ctr("uc", "Bad"), ctr("un", ""),
		docker.Container{Name: "ctl", Labels: map[string]string{model.LabelNode: model.KindController, model.LabelTrustGroup: "ctlg"}})
	for _, d := range []string{"web", "dev", ".hidden", "Bad"} {
		if err := os.MkdirAll(filepath.Join(f.state, "trust", d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(f.state, "trust", "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.state, filepath.Join(f.state, "trust", "link")); err != nil {
		t.Fatal(err)
	}
	got, err := f.t.groups(context.Background())
	if err != nil || !slices.Equal(got, []string{"dev", "ops", "web"}) {
		t.Errorf("%q %v", got, err)
	}
}

func TestList(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ub", "dev"), ctr("ul", "dev:lead"), ctr("ux", "ops"))
	ctx := context.Background()
	f.snapshot(t, "dev", "2", c2line("-")+"\n")
	f.node(t, "ul", "", key("L"))
	if err := f.t.apply(ctx, "dev"); err != nil {
		t.Fatal(err)
	}
	f.engine.All[1].State = "exited" // ub
	f.noHC["ul"] = true
	if err := os.WriteFile(filepath.Join(f.state, "nodes", "ua", "trust", "extra"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.t.List(ctx, "dev"); err != nil {
		t.Fatal(err)
	}
	fp := func(c string) string { k, _ := model.ParseSSHKey(key(c)); return k.Fingerprint() }
	st, _ := os.Stat(filepath.Join(f.state, "trust", "dev", "h2"))
	row := func(cells ...any) string { return fmt.Sprintf(listRow, cells...) }
	want := "trust group dev: 4 member(s); credentials: ok\n" +
		"  NAME                     HOST  ROLE    USER       TRUST-KEY                                            STATE\n" +
		row("ua", "1", "member", "admin", fp("a"), "stale") +
		row("ub", "1", "member", "admin", fp("b"), "ok, stopped") +
		row("ul", "1", "lead", "admin", "-", "no-key, no-hc") +
		row("c2", "2", "member", "admin", fp("x"), "linked "+st.ModTime().Local().Format("2006-01-02 15:04"))
	if len(fp("a")) != 50 || !strings.HasPrefix(row("ua", "1", "member", "admin", fp("a"), "x"), "  ua                       1     member  admin      SHA256:") {
		t.Errorf("layout: %q", row("ua", "1", "member", "admin", fp("a"), "x"))
	}
	if got := strings.Join(f.ui.Texts(uitest.Print), ""); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	// listing writes nothing
	if _, err := os.Stat(filepath.Join(f.state, "nodes", "ua", "trust", "extra")); err != nil {
		t.Error(err)
	}
}

func TestListCredentials(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ub", "dev", model.LabelCreds, "none"), ctr("ul", "dev:lead"), ctr("ux", "ops", model.LabelCreds, "bogus"))
	f.store(t, "claude", "sk-ant-oat01-SECRET", model.Scope{})
	ctx := context.Background()
	if err := f.t.List(ctx, ""); err != nil {
		t.Fatal(err)
	}
	out := strings.Join(f.ui.Texts(uitest.Print), "")
	for _, w := range []string{
		"trust group dev: 3 member(s); credentials: DIFFER\n" +
			"  trust group dev: ub.h1 (member) reaches ua.h1, which gets credentials it does not: claude\n" +
			"  " + sameCreds + "\n",
		"trust group ops: 1 member(s); credentials: can't be checked\n",
		"\n" + fmt.Sprintf(listRow, "ux", "1", "?", "?", "-", "its labels can't be read"),
	} {
		if !strings.Contains(out, w) {
			t.Errorf("no %q in:\n%s", w, out)
		}
	}
	if strings.Contains(out, "SECRET") {
		t.Error("a value in the output")
	}
}

func TestListNone(t *testing.T) {
	f := setup(t, ctr("un", ""))
	ctx := context.Background()
	for _, g := range []string{"", "dev"} {
		if err := f.t.List(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.ui.Texts(uitest.Print); !slices.Equal(got, []string{"(no trust groups on host 1)\n", "(no trust groups named dev on host 1)\n"}) {
		t.Errorf("%q", got)
	}
}

func TestExport(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ul", "dev:lead", model.LabelCreds, "claude"), ctr("ub", "dev"), ctr("uc", "dev", model.LabelTags, "Bad"), ctr("ux", "ops"))
	f.store(t, "claude", "sk-ant-oat01-SECRET", model.Scope{})
	f.node(t, "ub", "", key("B"))
	f.snapshot(t, "dev", "2", c2line("-")+"\n")
	if err := f.t.Export(context.Background(), "dev"); err != nil {
		t.Fatal(err)
	}
	cl := "claude:" + model.Fingerprint(model.NewSecret("sk-ant-oat01-SECRET"))
	want := []string{
		"host 1\n",
		"member ua member admin " + key("a") + " " + key("A") + " " + cl + "\n",
		"member ul lead admin " + key("l") + " " + key("L") + " " + cl + "\n",
	}
	if got := f.ui.Texts(uitest.Print); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	w := f.ui.Texts(uitest.Warn)
	if len(w) != 2 || !strings.HasPrefix(w[0], "uc: its labels can't be read") || !strings.HasSuffix(w[0], " — not exported") ||
		w[1] != "ub: no trust key or host key yet — not exported" {
		t.Errorf("%q", w)
	}
}

func TestImport(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ul", "dev:lead"))
	ctx := context.Background()
	two, _ := model.ParseHostID("2")
	if err := f.t.Import(ctx, "dev", two, []string{c2line("-")}, true); err != nil {
		t.Fatal(err)
	}
	if got := f.ui.Texts(uitest.Print); !slices.Equal(got, []string{"host 1: ok\n"}) {
		t.Errorf("dry run: %q", got)
	}
	if _, err := os.Stat(filepath.Join(f.state, "trust", "dev")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a dry run wrote: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.state, "nodes", "ua", "trust")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a dry run rendered: %v", err)
	}
	if err := f.t.Import(ctx, "dev", two, []string{c2line("-"), "c3 lead admin " + key("y") + " " + key("Y") + " -"}, false); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(f.state, "trust", "dev", "h2")
	b, err := os.ReadFile(snap)
	if err != nil || string(b) != c2line("-")+"\nc3 lead admin "+key("y")+" "+key("Y")+" -\n" {
		t.Errorf("%q %v", b, err)
	}
	for p, mode := range map[string]fs.FileMode{snap: 0o600, filepath.Dir(snap): 0o700 | fs.ModeDir} {
		if st, err := os.Stat(p); err != nil || st.Mode() != mode {
			t.Errorf("%s: %v %v", p, st.Mode(), err)
		}
	}
	if got := f.read(t, "ua", "admin"); !strings.Contains(got, "khaos-trust:c2.h2") || !strings.Contains(got, "khaos-trust:c3.h2") {
		t.Error(got)
	}
	if got := f.read(t, "ua", "peers"); got != head+"\nc2.h2\n" {
		t.Errorf("ua reaches the lead c3: %s", got)
	}
	if got := f.ui.Texts(uitest.Log); len(got) != 1 || got[0] != "host 1: trust group dev now trusts host 2's 2 member(s) (a snapshot: 'link' again after changes there)" {
		t.Errorf("%q", got)
	}
	// none: unlinked, the folder gone, the files without them
	if err := f.t.Import(ctx, "dev", two, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(snap)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("unlink kept the folder: %v", err)
	}
	if got := f.read(t, "ua", "admin"); strings.Contains(got, ".h2") {
		t.Error(got)
	}
	if got := f.ui.Texts(uitest.Log); got[len(got)-1] != "host 1: trust group dev no longer trusts host 2's members" {
		t.Errorf("%q", got)
	}
	// unlinking what isn't linked is fine too
	if err := f.t.Import(ctx, "dev", two, nil, false); err != nil {
		t.Error(err)
	}
}

func TestImportRefused(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ub", "dev"))
	f.store(t, "claude", "sk-ant-oat01-SECRET", model.Scope{})
	cl := "claude:" + model.Fingerprint(model.NewSecret("sk-ant-oat01-SECRET"))
	ctx := context.Background()
	id := func(s string) model.HostID { h, _ := model.ParseHostID(s); return h }
	many := func(n int) []string {
		var out []string
		for i := range n {
			out = append(out, "c"+strings.Repeat("x", i+1)+" member admin "+key("x")+" "+key("X")+" "+cl)
		}
		return out
	}
	f.snapshot(t, "dev", "3", strings.Join(many(61), "\n")+"\n")
	f.t.Peers = append(f.t.Peers, id("3"))
	for _, c := range []struct {
		host  string
		lines []string
		what  string
		usage bool
	}{
		{"1", nil, "--host 1 is this host — its members come from their labels", true},
		{"4", nil, "host 4 isn't a WireGuard peer of host 1 — trust groups are linked between peers only", true},
		{"2", many(65), "65 members from host 2 — at most 64 per group", true},
		{"2", []string{"c2 boss"}, "--member: NAME ROLE USER KEYTYPE KEY HOSTKEYTYPE HOSTKEY CREDS, got 'c2 boss'", true},
		{"2", []string{c2line(cl), c2line(cl)}, "--member: c2 twice", true},
		{"2", many(2), "trust group dev would have 65 members — at most 64", false},
		{"2", []string{c2line("-")}, "not linked: host 2's members of dev get other credentials", false},
	} {
		err := f.t.Import(ctx, "dev", id(c.host), c.lines, false)
		if what(err) != c.what || (errs.ExitCode(err) == errs.ExitUsage) != c.usage {
			t.Errorf("%s %q: %v (exit %d)", c.host, c.lines, err, errs.ExitCode(err))
		}
	}
	if w := f.ui.Texts(uitest.Warn); !slices.Equal(w, []string{
		"trust group dev: c2.h2 (member) reaches ua.h1, which gets credentials it does not: claude",
		"trust group dev: c2.h2 (member) reaches ub.h1, which gets credentials it does not: claude",
	}) {
		t.Errorf("%q", w)
	}
	if _, err := os.Stat(filepath.Join(f.state, "trust", "dev", "h2")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused import wrote: %v", err)
	}
	// a member here that can't be read: the group can't be checked
	f.engine.All[1].Labels[model.LabelCreds] = "bogus"
	if err := f.t.Import(ctx, "dev", id("2"), []string{c2line(cl)}, true); what(err) != "not linked: trust group dev can't be checked" {
		t.Errorf("%v", err)
	}
	// ... but unlinking still works
	if err := f.t.Import(ctx, "dev", id("3"), nil, false); err == nil || !strings.Contains(err.Error(), "ub") {
		t.Errorf("unlink with a broken member: %v", err) // done, but ub's files aren't current
	}
	if _, err := os.Stat(filepath.Join(f.state, "trust", "dev", "h3")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("not unlinked: %v", err)
	}
}

func TestRekey(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ub", "dev"), ctr("un", ""),
		docker.Container{Name: "ctl", State: "running", Labels: map[string]string{model.LabelNode: model.KindController}})
	f.engine.All[1].State = "exited"
	ctx := context.Background()
	name := func(s string) model.NodeName { n, _ := model.ParseNodeName(s); return n }
	for n, w := range map[string]string{
		"nope": "no khaos node named nope", "ctl": "no khaos node named ctl",
		"un": "un isn't in a trust group", "ub": "ub isn't running",
	} {
		if err := f.t.Rekey(ctx, name(n)); what(err) != w {
			t.Errorf("%s: %v", n, err)
		}
	}
	if f.engine.Calls != nil {
		t.Errorf("execs: %+v", f.engine.Calls)
	}
	// keygen fails, or prints something else: no new key, the old one stays
	for _, out := range []string{"", "ssh-ed25519 AAAA\n", key("q") + "\n" + key("r") + "\n"} {
		if out != "" {
			f.keygen["ua"] = out
		}
		if err := f.t.Rekey(ctx, name("ua")); what(err) != "ua: no new trust key" {
			t.Errorf("%q: %v", out, err)
		}
	}
	f.keygen["ua"] = key("n") + "\n"
	if err := f.t.Rekey(ctx, name("ua")); err != nil {
		t.Fatal(err)
	}
	c := f.engine.Calls[len(f.engine.Calls)-1]
	if c.Container != "ua" || c.User != "admin" || c.Dir != "/" || !slices.Equal(c.Argv, []string{"sh", "-c", keygen, "sh", "new"}) {
		t.Errorf("%+v", c)
	}
	if b, err := os.ReadFile(filepath.Join(f.state, "nodes", "ua", "trust-key.pub")); err != nil || string(b) != key("n")+"\n" {
		t.Errorf("%q %v", b, err)
	}
	if got := f.read(t, "ub", "admin"); !strings.Contains(got, key("n")+" khaos-trust:ua.h1") {
		t.Errorf("ub doesn't accept the new key: %s", got)
	}
	if l := f.ui.Texts(uitest.Log); len(l) != 1 || l[0] != "ua has a new trust key; on other hosts linked to dev: 'trust-group link' again" {
		t.Errorf("%q", l)
	}
}

func TestApplyAll(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ux", "ops"))
	ctx := context.Background()
	if err := f.t.Apply(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{"trust group dev: files written", "trust group ops: files written"}) {
		t.Errorf("%q", l)
	}
	if err := f.t.Apply(ctx, "web"); err != nil {
		t.Fatal(err)
	}
	if p := f.ui.Texts(uitest.Print); !slices.Equal(p, []string{"(no trust groups named web on host 1)\n"}) {
		t.Errorf("%q", p)
	}
	// the lock's folder: made private
	if st, err := os.Lstat(filepath.Join(f.state, "trust")); err != nil || st.Mode() != 0o700|fs.ModeDir {
		t.Errorf("%v %v", st.Mode(), err)
	}
}

// a node gone (or out of its group): its records go, the others' files follow
func TestLeft(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ub", "dev"))
	ctx := context.Background()
	if err := f.t.apply(ctx, "dev"); err != nil {
		t.Fatal(err)
	}
	f.engine.All = f.engine.All[:1] // ub's container is gone
	if err := f.t.Left(ctx, "ub", "dev"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"nodes/ub/trust-key.pub", "nodes/ub/trust"} {
		if _, err := os.Lstat(filepath.Join(f.state, p)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if got := f.read(t, "ua", "admin"); strings.Contains(got, "ub.h1") {
		t.Errorf("ua still accepts ub: %s", got)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{"ub left trust group dev"}) {
		t.Errorf("%q", l)
	}
	// no group: only its records, nobody else's files
	f.node(t, "ux", key("x"), key("X"))
	before := f.read(t, "ua", "admin")
	if err := f.t.Left(ctx, "ux", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(f.state, "nodes", "ux", "trust-key.pub")); !errors.Is(err, fs.ErrNotExist) || f.read(t, "ua", "admin") != before {
		t.Errorf("%v", err)
	}
}

func TestOthers(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ub", "dev"), ctr("ul", "dev:lead"), ctr("ux", "ops"))
	f.snapshot(t, "dev", "2", c2line("-")+"\n")
	got, err := f.t.Others(context.Background(), "ub", "dev")
	if err != nil || !slices.Equal(got, []string{"ua.h1", "ul.h1 (lead)", "c2.h2"}) {
		t.Errorf("%q %v", got, err)
	}
	if got, _ := f.t.Others(context.Background(), "ux", "ops"); got != nil {
		t.Errorf("%q", got)
	}
}

func gnode(name, group string, lead bool, wants string, tags ...string) *grant.Node {
	n := &grant.Node{Group: group, Lead: lead, Running: true}
	n.Name, _ = model.ParseNodeName(name)
	n.User, _ = model.ParseUserName("admin")
	n.Wants, _ = model.ParseWants(wants)
	n.Tags, _ = model.ParseTags(tags)
	return n
}

// CheckJoin: what the joining node would get, against this host's members (not the
// linked ones: their host checks on import); and the group's size.
func TestCheckJoin(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ub", "dev"))
	f.store(t, "claude", "sk-ant-oat01-SECRET", model.Scope{})
	f.snapshot(t, "dev", "2", c2line("github:0123456789ab")+"\n")
	ctx := context.Background()
	if err := f.t.CheckJoin(ctx, gnode("un", "dev", false, "all")); err != nil {
		t.Errorf("same credentials: %v", err)
	}
	// with none, ua and ub would reach it with claude, and it them without: refused
	err := f.t.CheckJoin(ctx, gnode("un", "dev", false, "none"))
	var e *errs.Error
	if !errors.As(err, &e) || e.What != "un can't be in trust group dev with these credentials (--creds, --tag, or the scopes in 'cred list')" ||
		!strings.Contains(e.Why, "un.h1 (member) reaches ua.h1, which gets credentials it does not: claude") || e.Fix[0] != sameCreds {
		t.Errorf("%+v", err)
	}
	if strings.Contains(err.Error(), "SECRET") {
		t.Error("a value in the error")
	}
	// a lead with fewer than the members: refused; with more: fine (nobody reaches it)
	if err := f.t.CheckJoin(ctx, gnode("ul", "dev", true, "none")); err == nil {
		t.Error("a lead with fewer credentials")
	}
	f2 := setup(t, ctr("ua", "dev", model.LabelCreds, "none"))
	f2.store(t, "claude", "sk-ant-oat01-SECRET", model.Scope{})
	if err := f2.t.CheckJoin(ctx, gnode("ul", "dev", true, "all")); err != nil {
		t.Errorf("a lead with more: %v", err)
	}
	if err := f2.t.CheckJoin(ctx, gnode("un", "dev", false, "all")); err == nil {
		t.Error("a member with more")
	}
	// replacing a member: itself isn't another member
	if err := f2.t.CheckJoin(ctx, gnode("ua", "dev", false, "none")); err != nil {
		t.Errorf("replacing ua: %v", err)
	}
	// the size: TrustMax with it
	var lines []string
	for i := range model.TrustMax - 2 {
		lines = append(lines, fmt.Sprintf("n%d member admin %s %s -", i, key("x"), key("X")))
	}
	f.snapshot(t, "dev", "2", strings.Join(lines, "\n")+"\n")
	if err := f.t.CheckJoin(ctx, gnode("ua", "dev", false, "all")); err != nil {
		t.Errorf("TrustMax: %v", err)
	}
	if err := f.t.CheckJoin(ctx, gnode("un", "dev", false, "all")); what(err) != fmt.Sprintf("trust group dev would have %d members — at most %d", model.TrustMax+1, model.TrustMax) {
		t.Errorf("TrustMax+1: %v", err)
	}
}

func TestJoined(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ul", "dev:lead"))
	f.snapshot(t, "dev", "2", c2line("-")+"\n")
	ctx := context.Background()
	// un just started: no trust key yet; it's made in it
	f.engine.All = append(f.engine.All, ctr("un", "dev"))
	f.node(t, "un", "", key("N"))
	f.keygen["un"] = key("n") + "\n"
	if err := f.t.Joined(ctx, model.NodeName{}); err == nil {
		t.Error("no such node")
	}
	un, _ := model.ParseNodeName("un")
	if err := f.t.Joined(ctx, un); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.state, "nodes", "un", "trust-key.pub")); string(b) != key("n")+"\n" {
		t.Errorf("its key: %q", b)
	}
	if c := f.engine.Calls[len(f.engine.Calls)-1]; c.Container != "un" || c.User != "admin" || c.Argv[4] != "" {
		t.Errorf("keygen: %+v", c)
	}
	if got := f.read(t, "ua", "admin"); !strings.Contains(got, key("n")+" khaos-trust:un.h1") {
		t.Errorf("ua doesn't accept un:\n%s", got)
	}
	if got := f.read(t, "un", "peers"); !strings.Contains(got, "ua.h1\n") {
		t.Errorf("un's peers:\n%s", got)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{"trust group dev:"}) {
		t.Errorf("%q", l)
	}
	if p := strings.Join(f.ui.Texts(uitest.Print), ""); p != "  ua.h1 (member)\n  ul.h1 (lead)\n  c2.h2 (member)\n" {
		t.Errorf("%q", p)
	}
	// a lead, whose key can't be made: said, and the files are still written
	f.ui = &uitest.Recorder{}
	f.t.UI = f.ui
	ul, _ := model.ParseNodeName("ul")
	f.node(t, "ul", "", key("L"))
	if err := f.t.Joined(ctx, ul); err != nil {
		t.Fatal(err)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{"trust group dev (as its lead):"}) {
		t.Errorf("%q", l)
	}
	if w := f.ui.Texts(uitest.Warn); len(w) != 1 || !strings.Contains(w[0], "ul: couldn't make or read its trust key") || !strings.Contains(w[0], "'trust-group rekey ul' once it runs") {
		t.Errorf("%q", w)
	}
	// not in a group
	f.engine.All = append(f.engine.All, ctr("uz", ""))
	uz, _ := model.ParseNodeName("uz")
	if err := f.t.Joined(ctx, uz); err == nil {
		t.Error("uz isn't in a group")
	}
}

func TestRewrite(t *testing.T) {
	f := setup(t, ctr("ua", "dev"), ctr("ub", "dev"))
	ctx := context.Background()
	if err := f.t.Rewrite(ctx, "dev"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.read(t, "ua", "peers"), "ub.h1") {
		t.Error("ua doesn't reach ub")
	}
	f.engine.All[1].Labels[model.LabelTrustGroup] = "ops" // ub moved to ops
	if err := f.t.Rewrite(ctx, "dev"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.read(t, "ua", "peers"), "ub.h1") {
		t.Error("ua still reaches ub")
	}
}
