package grant

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/model"
)

func provider(t *testing.T, s string) model.Provider {
	t.Helper()
	p, err := model.ParseProvider(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newStore(t *testing.T) Store {
	t.Helper()
	s := Store{Dir: filepath.Join(t.TempDir(), "creds")}
	l, err := s.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPutLoad(t *testing.T) {
	s := newStore(t)
	if es, err := s.Load(); err != nil || es != nil {
		t.Fatalf("empty: %v %v", es, err)
	}
	web, _ := model.ParseTag("web")
	nodes, _ := model.ParseNodeGlobs("a,b*")
	// a trailing '=' is the value's (bash's 'IFS== read' dropped it)
	e := &Entry{
		Provider: provider(t, "gemini"), Var: "GEMINI_API_KEY", Value: model.NewSecret("AIzaSy123="),
		Set: "2026-12-03T10:00:00+00:00", By: "host:admin -", Scope: model.Scope{Tag: web, Nodes: nodes},
	}
	if err := s.Put(e); err != nil {
		t.Fatal(err)
	}
	c := &Entry{Provider: provider(t, "claude"), Var: "CLAUDE_CODE_OAUTH_TOKEN", Value: model.NewSecret("sk-ant-oat01-x"), By: "10.21.1.3 SHA256:x\nre=a"}
	if err := s.Put(c); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(s.Dir, "gemini"))
	meta, _ := os.ReadFile(filepath.Join(s.Dir, "gemini.meta"))
	if string(got) != "GEMINI_API_KEY=AIzaSy123=\n" ||
		string(meta) != "set=2026-12-03T10:00:00+00:00\nby=host:admin -\ntag=web\nnodes=a,b*\n" {
		t.Errorf("%q %q", got, meta)
	}
	for _, f := range []string{"gemini", "gemini.meta"} {
		if st, err := os.Stat(filepath.Join(s.Dir, f)); err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", f, st.Mode(), err)
		}
	}
	es, err := s.Load()
	if err != nil || len(es) != 2 {
		t.Fatalf("%v %v", es, err)
	}
	// the providers' order; a newline in by= can't add a line to the meta
	if es[0].Provider.String() != "claude" || !es[0].Usable() || es[0].By != `10.21.1.3 SHA256:x\x0are=a` {
		t.Errorf("%+v", es[0])
	}
	g := es[1]
	if g.Var != "GEMINI_API_KEY" || g.Value.Reveal() != "AIzaSy123=" || g.Set != e.Set || g.By != e.By ||
		g.Scope.String() != "nodes tagged web and named a or b*" || !g.Usable() {
		t.Errorf("%+v", g)
	}
	if !s.Exists(e.Provider) || s.Exists(provider(t, "codex")) {
		t.Error("Exists")
	}
	if err := s.Delete(e.Provider); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(e.Provider); err != nil { // gone already: fine
		t.Fatal(err)
	}
	if s.Exists(e.Provider) {
		t.Error("deleted, still there")
	}
}

// what can't be read gives the provider to no node, never to every node
func TestLoadBad(t *testing.T) {
	good := "set=x\nby=y\ntag=\nnodes=\n"
	for _, c := range []struct {
		name, value, meta, bad string
	}{
		{"ok", "GH_TOKEN=ghp_abcdefgh\n", good, ""},
		{"no meta", "GH_TOKEN=ghp_abcdefgh\n", "", "its scope can't be read"},
		{"old --applies-to", "GH_TOKEN=ghp_abcdefgh\n", good + "re=ta\n", "its scope can't be read"},
		{"no scope", "GH_TOKEN=ghp_abcdefgh\n", "set=x\nby=y\n", "its scope can't be read"},
		{"twice", "GH_TOKEN=ghp_abcdefgh\n", good + "nodes=\n", "its scope can't be read"},
		{"bad tag", "GH_TOKEN=ghp_abcdefgh\n", "tag=Web\nnodes=\n", "its scope can't be read"},
		{"bad nodes", "GH_TOKEN=ghp_abcdefgh\n", "tag=\nnodes=a,,b\n", "its scope can't be read"},
		{"not a line", "GH_TOKEN=ghp_abcdefgh\n", "tag=\nnodes=\nx\n", "its scope can't be read"},
		{"wrong variable", "GEMINI_API_KEY=ghp_abcdefgh\n", good, "its file is damaged"},
		{"bad value", "GH_TOKEN=ghu_abcdefgh\n", good, "its file is damaged"},
		{"two lines", "GH_TOKEN=ghp_abcdefgh\nX=1\n", good, "its file is damaged"},
		{"no =", "GH_TOKEN\n", good, "its file is damaged"},
	} {
		s := newStore(t)
		write(t, filepath.Join(s.Dir, "github"), c.value)
		if c.meta != "" {
			write(t, filepath.Join(s.Dir, "github.meta"), c.meta)
		}
		es, err := s.Load()
		if err != nil || len(es) != 1 || !strings.HasPrefix(es[0].Bad, c.bad) || (c.bad == "") != es[0].Usable() {
			t.Errorf("%s: %+v %v", c.name, es, err)
		}
	}
	// a symlink is never followed
	s := newStore(t)
	other := filepath.Join(t.TempDir(), "x")
	write(t, other, "GH_TOKEN=ghp_abcdefgh\n")
	if err := os.Symlink(other, filepath.Join(s.Dir, "github")); err != nil {
		t.Fatal(err)
	}
	if es, err := s.Load(); err != nil || len(es) != 1 || es[0].Usable() || es[0].Var != "" {
		t.Errorf("symlink: %+v %v", es, err)
	}
	// nor is the store
	link := filepath.Join(t.TempDir(), "creds")
	if err := os.Symlink(s.Dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := (Store{Dir: link}).Load(); err == nil {
		t.Error("loaded through a symlink")
	}
	if _, err := (Store{Dir: link}).Lock(); err == nil {
		t.Error("locked through a symlink")
	}
}

func TestLock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "creds")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	l, err := Store{Dir: dir}.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Release() }()
	for _, d := range []string{dir, filepath.Join(dir, "nodes")} {
		if st, err := os.Lstat(d); err != nil || st.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v %v", d, st.Mode(), err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".lock")); err != nil {
		t.Error(err)
	}
	// nodes/ a symlink: refused
	d2 := filepath.Join(t.TempDir(), "creds")
	if err := os.Mkdir(d2, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(d2, "nodes")); err != nil {
		t.Fatal(err)
	}
	if _, err := (Store{Dir: d2}).Lock(); err == nil {
		t.Error("nodes/ a symlink")
	}
	// the trust lock
	state := t.TempDir()
	tl, err := TrustLock(state)
	if err != nil {
		t.Fatal(err)
	}
	_ = tl.Release()
	if st, err := os.Lstat(filepath.Join(state, "trust")); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("trust: %v %v", st.Mode(), err)
	}
}

func TestRecord(t *testing.T) {
	s := newStore(t)
	n, _ := model.ParseNodeName("ta")
	if r, err := s.Record(n); err != nil || len(r) != 0 {
		t.Errorf("none: %v %v", r, err)
	}
	es := []*Entry{
		{Provider: provider(t, "claude"), Value: model.NewSecret("abc")},
		{Provider: provider(t, "codex"), Value: model.NewSecret("def")},
	}
	if err := s.SetRecord(n, es); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(s.Dir, "nodes", "ta"))
	if string(data) != "claude ba7816bf8f01\ncodex "+model.Fingerprint(es[1].Value)+"\n" {
		t.Errorf("%q", data)
	}
	if r, err := s.Record(n); err != nil || len(r) != 2 || r["claude"] != "ba7816bf8f01" {
		t.Errorf("%v %v", r, err)
	}
	if err := s.SetRecord(n, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "nodes", "ta")); !os.IsNotExist(err) {
		t.Errorf("not deleted: %v", err)
	}
	if err := s.SetRecord(n, nil); err != nil { // none already: fine
		t.Fatal(err)
	}
}

func TestWith(t *testing.T) {
	es := []*Entry{{Provider: provider(t, "claude")}, {Provider: provider(t, "gemini")}}
	codex := &Entry{Provider: provider(t, "codex")}
	claude := &Entry{Provider: provider(t, "claude")}
	got := With(With(es, codex), claude)
	if len(got) != 3 || got[0] != claude || got[1] != codex || got[2] != es[1] {
		t.Errorf("%v", got)
	}
}

func container(name string, labels ...string) docker.Container {
	c := docker.Container{Name: name, State: "running", Labels: map[string]string{
		model.LabelNode: model.KindKhaos, model.LabelSSHUser: "admin", model.LabelCreds: "all",
	}}
	for i := 0; i+1 < len(labels); i += 2 {
		c.Labels[labels[i]] = labels[i+1]
	}
	return c
}

func TestNodeOf(t *testing.T) {
	n, err := NodeOf(container("ta", model.LabelTags, "db,web", model.LabelCreds, "claude,gemini", model.LabelTrustGroup, "dev:lead"))
	if err != nil || n.Name.String() != "ta" || len(n.Tags) != 2 || n.Wants.String() != "claude,gemini" ||
		n.User.String() != "admin" || !n.Running || n.Group != "dev" || !n.Lead {
		t.Errorf("%+v %v", n, err)
	}
	stopped := container("tb", model.LabelCreds, "", model.LabelTrustGroup, "dev")
	stopped.State = "exited"
	if n, err := NodeOf(stopped); err != nil || n.Running || n.Wants.String() != "all" || n.Group != "dev" || n.Lead {
		t.Errorf("%+v %v", n, err)
	}
	for _, c := range []docker.Container{
		container("Bad"),
		container("ta", model.LabelTags, "a,,b"),
		container("ta", model.LabelCreds, "bogus"),
		container("ta", model.LabelSSHUser, ""),
		container("ta", model.LabelTrustGroup, "dev:boss"),
		container("ta", model.LabelTrustGroup, "Dev"),
		container("ta", model.LabelTrustGroup, ":lead"),
	} {
		if n, err := NodeOf(c); err == nil {
			t.Errorf("%v: %+v", c, n)
		}
	}
}

func TestGets(t *testing.T) {
	web, _ := model.ParseTag("web")
	only, _ := model.ParseNodeGlobs("tb")
	claude := &Entry{Provider: provider(t, "claude"), Value: model.NewSecret("a")}
	copilot := &Entry{Provider: provider(t, "copilot"), Value: model.NewSecret("b"), Scope: model.Scope{Tag: web}}
	codex := &Entry{Provider: provider(t, "codex"), Value: model.NewSecret("c"), Scope: model.Scope{Nodes: only}}
	bad := &Entry{Provider: provider(t, "github"), Value: model.NewSecret("d"), Bad: "its scope can't be read"}
	es := []*Entry{claude, copilot, codex, bad}
	for _, c := range []struct {
		c    docker.Container
		want []*Entry
	}{
		{container("ta", model.LabelTags, "web"), []*Entry{claude, copilot}},
		{container("tb"), []*Entry{claude, codex}},
		{container("tc", model.LabelCreds, "none"), nil},
		{container("td", model.LabelCreds, "copilot,codex", model.LabelTags, "web"), []*Entry{copilot}},
	} {
		n, err := NodeOf(c.c)
		if err != nil {
			t.Fatal(err)
		}
		if got := n.Gets(es); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v", c.c.Name, got)
		}
	}
}

func TestViolations(t *testing.T) {
	m := func(name string, lead bool, creds ...string) *Member {
		return &Member{Name: name, Host: "1", Lead: lead, Creds: creds}
	}
	ok := [][]*Member{
		{m("a", false, "claude:1"), m("b", false, "claude:1")},
		{m("a", false), m("b", false)},
		{m("l", true, "claude:1", "codex:2"), m("a", false, "claude:1")},   // a lead at least theirs
		{m("l", true, "claude:1"), m("k", true, "codex:2"), m("a", false)}, // nobody reaches a lead
		{m("a", false, "claude:1")},
	}
	for i, ms := range ok {
		if v := Violations("dev", ms); v != nil {
			t.Errorf("%d: %q", i, v)
		}
	}
	v := Violations("dev", []*Member{m("ua", false, "claude:1", "copilot:2"), m("ub", false, "claude:1"), m("ul", true, "copilot:2")})
	want := []string{
		"trust group dev: ub.h1 (member) reaches ua.h1, which gets credentials it does not: copilot",
		"trust group dev: ul.h1 (lead) reaches ua.h1, which gets credentials it does not: claude",
		"trust group dev: ul.h1 (lead) reaches ub.h1, which gets credentials it does not: claude",
	}
	if !slices.Equal(v, want) {
		t.Errorf("%q", v)
	}
	// another value is another credential; the same name on another host another member
	v = Violations("dev", []*Member{m("a", false, "claude:1"), {Name: "a", Host: "2", Creds: []string{"claude:9"}}})
	if len(v) != 2 || !strings.Contains(v[0], "a.h1 (member) reaches a.h2") {
		t.Errorf("%q", v)
	}
}

func TestCheckLocal(t *testing.T) {
	host, _ := model.ParseHostID("1")
	web, _ := model.ParseTag("web")
	claude := &Entry{Provider: provider(t, "claude"), Value: model.NewSecret("a")}
	copilot := &Entry{Provider: provider(t, "copilot"), Value: model.NewSecret("b"), Scope: model.Scope{Tag: web}}
	var nodes []*Node
	for _, c := range []docker.Container{
		container("ua", model.LabelTrustGroup, "dev", model.LabelTags, "web"),
		container("ub", model.LabelTrustGroup, "dev"),
		container("uc", model.LabelTrustGroup, "ops"),
		container("ud", model.LabelTrustGroup, "ops", model.LabelCreds, "none"),
		container("ue", model.LabelCreds, "none"), // in no group
	} {
		n, err := NodeOf(c)
		if err != nil {
			t.Fatal(err)
		}
		nodes = append(nodes, n)
	}
	v := CheckLocal(nodes, host, []*Entry{claude, copilot})
	want := []string{
		"trust group dev: ub.h1 (member) reaches ua.h1, which gets credentials it does not: copilot",
		"trust group ops: ud.h1 (member) reaches uc.h1, which gets credentials it does not: claude",
	}
	if !slices.Equal(v, want) {
		t.Errorf("%q", v)
	}
	if v := CheckLocal(nodes[:2], host, []*Entry{claude}); v != nil {
		t.Errorf("%q", v)
	}
}
