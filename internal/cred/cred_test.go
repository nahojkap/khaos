package cred

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/grant"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/ui/uitest"
)

const (
	claudeTok = "sk-ant-oat01-SECRETclaude"
	codexKey  = "sk-proj-SECRETcodex"
	ghTok     = "github_pat_SECRETgh"
)

type fixture struct {
	c      *Creds
	ui     *uitest.Recorder
	engine *dockertest.Engine
	state  string
	fail   map[string]bool // node → its execs exit 1
}

func setup(t *testing.T, nodes ...docker.Container) *fixture {
	t.Helper()
	f := &fixture{ui: &uitest.Recorder{}, engine: &dockertest.Engine{All: nodes}, fail: map[string]bool{}}
	f.state = filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(f.state, 0o700); err != nil {
		t.Fatal(err)
	}
	f.engine.OnExec = func(c dockertest.Call) (string, string, int) {
		if f.fail[c.Container] {
			return "", "", 1
		}
		return "", "", 0
	}
	host, _ := model.ParseHostID("1")
	f.c = &Creds{
		Store: grant.Store{Dir: filepath.Join(f.state, "creds")}, StateDir: f.state, Host: host,
		Client: "host:admin -", Docker: f.engine, UI: f.ui,
		Now: func() time.Time { return time.Date(2026, 12, 3, 10, 0, 0, 0, time.FixedZone("", 3600)) },
	}
	return f
}

func ctr(name string, labels ...string) docker.Container {
	c := docker.Container{Name: name, State: "running", Labels: map[string]string{
		model.LabelNode: model.KindKhaos, model.LabelSSHUser: "admin", model.LabelCreds: "all",
	}}
	for i := 0; i+1 < len(labels); i += 2 {
		c.Labels[labels[i]] = labels[i+1]
	}
	return c
}

func prov(t *testing.T, s string) model.Provider {
	t.Helper()
	p, err := model.ParseProvider(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func scope(t *testing.T, tag, nodes string) model.Scope {
	t.Helper()
	var s model.Scope
	var err error
	if tag != "" {
		if s.Tag, err = model.ParseTag(tag); err != nil {
			t.Fatal(err)
		}
	}
	if nodes != "" {
		if s.Nodes, err = model.ParseNodeGlobs(nodes); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// lines are the "  node: …" lines printed since the last call.
func (f *fixture) lines() []string {
	var out []string
	for _, s := range f.ui.Texts(uitest.Print) {
		out = append(out, strings.TrimSuffix(s, "\n"))
	}
	f.ui = &uitest.Recorder{}
	f.c.UI = f.ui
	return out
}

// files are the env files the nodes were sent since the last call, by node; "" for a
// removed one.
func (f *fixture) files() map[string]string {
	out := map[string]string{}
	for _, c := range f.engine.Calls {
		switch c.Argv[2] {
		case credWrite:
			out[c.Container] = c.Stdin
		case credClear:
			out[c.Container] = ""
		}
	}
	f.engine.Calls = nil
	return out
}

func (f *fixture) record(t *testing.T, n string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.c.Store.Dir, "nodes", n))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSet(t *testing.T) {
	f := setup(t,
		ctr("ta", model.LabelTags, "db,web"),
		ctr("tb"),
		ctr("tc", model.LabelCreds, "none"),
		ctr("td", model.LabelCreds, "claude,gemini", model.LabelTags, "web"),
	)
	ctx := context.Background()
	if err := f.c.Set(ctx, prov(t, "claude"), model.NewSecret(claudeTok), model.Scope{}); err != nil {
		t.Fatal(err)
	}
	fp := model.Fingerprint(model.NewSecret(claudeTok))
	if logs := f.ui.Texts(uitest.Log); len(logs) != 1 ||
		logs[0] != "claude stored on host 1 (CLAUDE_CODE_OAUTH_TOKEN, fingerprint "+fp+", for every node); the nodes now have:" {
		t.Errorf("%q", logs)
	}
	if l := f.lines(); !slices.Equal(l, []string{"  ta: claude", "  tb: claude", "  tc: none (--creds none)", "  td: claude"}) {
		t.Errorf("%q", l)
	}
	want := fileHeader + "export CLAUDE_CODE_OAUTH_TOKEN='" + claudeTok + "'\n"
	for _, c := range f.engine.Calls {
		// Invariant: secrets never in an argv — only on stdin, as the node's user, in /
		if c.User != "admin" || c.Dir != "/" || len(c.Argv) != 3 || c.Argv[0] != "sh" || c.Argv[1] != "-c" || c.Env != nil {
			t.Errorf("%+v", c)
		}
	}
	if files := f.files(); files["ta"] != want || files["tb"] != want || files["td"] != want || files["tc"] != "" || len(files) != 4 {
		t.Errorf("%q", files)
	}
	if r := f.record(t, "ta"); r != "claude "+fp+"\n" {
		t.Errorf("record: %q", r)
	}
	if r := f.record(t, "tc"); r != "" {
		t.Errorf("tc's record: %q", r)
	}
	meta, _ := os.ReadFile(filepath.Join(f.c.Store.Dir, "claude.meta"))
	if string(meta) != "set=2026-12-03T10:00:00+01:00\nby=host:admin -\ntag=\nnodes=\n" {
		t.Errorf("%q", meta)
	}

	// a scope; set again: every node, so the ones out of it lose it
	if err := f.c.Set(ctx, prov(t, "github"), model.NewSecret(ghTok), scope(t, "web", "t?")); err != nil {
		t.Fatal(err)
	}
	if l := f.lines(); !slices.Equal(l, []string{"  ta: claude github", "  tb: claude", "  tc: none (--creds none)", "  td: claude"}) {
		t.Errorf("%q", l)
	}
	f.files()
	if err := f.c.Set(ctx, prov(t, "github"), model.NewSecret(ghTok), scope(t, "", "tb")); err != nil {
		t.Fatal(err)
	}
	if l := f.lines(); !slices.Equal(l, []string{"  ta: claude", "  tb: claude github", "  tc: none (--creds none)", "  td: claude"}) {
		t.Errorf("%q", l)
	}
	if files := f.files(); !strings.Contains(files["tb"], "GH_TOKEN") || strings.Contains(files["ta"], "GH_TOKEN") {
		t.Errorf("%q", files)
	}
	for _, c := range f.ui.Calls() {
		if strings.Contains(c.Text, "SECRET") {
			t.Errorf("a value in the output: %q", c.Text)
		}
	}
}

func TestSetRefused(t *testing.T) {
	f := setup(t, ctr("ta"))
	ctx := context.Background()
	for _, c := range []struct{ p, v, want string }{
		{"claude", "nope-1234567890", "claude: not a token"},
		{"claude", "short", "doesn't look like a token"},
		{"copilot", "ghp_abcdefghijk", "classic tokens"},
	} {
		err := f.c.Set(ctx, prov(t, c.p), model.NewSecret(c.v), model.Scope{})
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(errs.Render(err, true), c.v) {
			t.Errorf("%s: %v", c.p, err)
		}
	}
	if _, err := os.Stat(f.c.Store.Dir); !errors.Is(err, os.ErrNotExist) || f.engine.Calls != nil {
		t.Errorf("something changed: %v %v", err, f.engine.Calls)
	}
	// Docker fails: nothing stored
	f.engine.Err = errors.New("daemon down")
	if err := f.c.Set(ctx, prov(t, "claude"), model.NewSecret(claudeTok), model.Scope{}); err == nil ||
		!strings.Contains(err.Error(), "can't list the khaos nodes") || f.c.Store.Exists(prov(t, "claude")) {
		t.Errorf("%v", err)
	}
}

// No node may gain credentials through trust: refused, the store unchanged
func TestSetTrust(t *testing.T) {
	f := setup(t,
		ctr("ua", model.LabelTrustGroup, "dev"),
		ctr("ub", model.LabelTrustGroup, "dev"),
		ctr("ul", model.LabelTrustGroup, "dev:lead"),
	)
	ctx := context.Background()
	if err := f.c.Set(ctx, prov(t, "claude"), model.NewSecret(claudeTok), model.Scope{}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(f.c.Store.Dir, "claude.meta"))
	f.lines()
	f.files()
	err := f.c.Set(ctx, prov(t, "claude"), model.NewSecret(claudeTok), scope(t, "", "ua"))
	if err == nil || what(err) != "claude not stored: with nodes named ua it would give members of a trust group different credentials" {
		t.Fatalf("%v", err)
	}
	warns := f.ui.Texts(uitest.Warn)
	if !slices.Contains(warns, "trust group dev: ub.h1 (member) reaches ua.h1, which gets credentials it does not: claude") ||
		!slices.Contains(warns, "trust group dev: ul.h1 (lead) reaches ua.h1, which gets credentials it does not: claude") {
		t.Errorf("%q", warns)
	}
	after, _ := os.ReadFile(filepath.Join(f.c.Store.Dir, "claude.meta"))
	if string(after) != string(before) || f.files()["ua"] != "" || len(f.engine.Calls) != 0 {
		t.Errorf("changed: %q", after)
	}
	// a new provider for the lead only: fine; for one member only: refused
	if err := f.c.Set(ctx, prov(t, "github"), model.NewSecret(ghTok), scope(t, "", "ul")); err != nil {
		t.Error(err)
	}
	if err := f.c.Set(ctx, prov(t, "codex"), model.NewSecret(codexKey), scope(t, "", "ub")); err == nil || f.c.Store.Exists(prov(t, "codex")) {
		t.Errorf("%v", err)
	}
	// a member whose labels can't be read: the group can't be checked
	f.engine.All = append(f.engine.All, ctr("ux", model.LabelCreds, "bogus", model.LabelTrustGroup, "dev"))
	if err := f.c.Set(ctx, prov(t, "codex"), model.NewSecret(codexKey), model.Scope{}); err == nil ||
		!strings.Contains(errs.Render(err, false), "ux's labels can't be read") {
		t.Errorf("%v", err)
	}
	// the trust lock, then the store's
	if _, err := os.Stat(filepath.Join(f.state, "trust", ".lock")); err != nil {
		t.Error(err)
	}
}

func TestPush(t *testing.T) {
	stopped := ctr("tb")
	stopped.State = "exited"
	f := setup(t, ctr("ta", model.LabelTags, "web"), stopped, ctr("tc"), ctr("Bad"))
	ctx := context.Background()
	f.fail["tc"] = true
	err := f.c.Set(ctx, prov(t, "codex"), model.NewSecret(codexKey), model.Scope{})
	if err == nil || what(err) != "not every node is up to date: Bad, tb, tc" || !f.c.Store.Exists(prov(t, "codex")) {
		t.Fatalf("%v", err)
	}
	if l := f.lines(); !slices.Equal(l, []string{
		"  Bad: its labels can't be read (invalid node name 'Bad' (lowercase letters, digits and '-')) — skipped",
		"  ta: codex",
		"  tb: not running — skipped",
		"  tc: failed to write ~/.config/khaos/creds.env",
	}) {
		t.Errorf("%q", l)
	}
	// codex: its login gets the key on stdin
	var login *dockertest.Call
	for i, c := range f.engine.Calls {
		if c.Container == "ta" && c.Argv[2] == codexLogin {
			login = &f.engine.Calls[i]
		}
	}
	if login == nil || login.Stdin != codexKey+"\n" {
		t.Errorf("%+v", login)
	}
	f.files()
	// a selection: only those nodes, and the others' files untouched
	f.fail["tc"] = false
	if err := f.c.Push(ctx, scope(t, "", "tc")); err != nil {
		t.Fatal(err)
	}
	if l := f.lines(); !slices.Equal(l, []string{"  tc: codex"}) {
		t.Errorf("%q", l)
	}
	if files := f.files(); len(files) != 1 || files["tc"] == "" {
		t.Errorf("%q", files)
	}
	if err := f.c.Push(ctx, scope(t, "db", "t")); err != nil {
		t.Fatal(err)
	}
	if l := f.lines(); !slices.Equal(l, []string{"  (no khaos nodes tagged db named t)"}) {
		t.Errorf("%q", l)
	}
	// removed: the file goes, and codex logs out where khaos logged it in
	if err := f.c.Remove(ctx, prov(t, "codex")); err == nil || what(err) != "not every node is up to date: Bad, tb" {
		t.Fatal(err)
	}
	if l := f.lines(); !slices.Contains(l, "  ta: none") {
		t.Errorf("%q", l)
	}
	var logout []string
	for _, c := range f.engine.Calls {
		if c.Argv[2] == codexLogout {
			logout = append(logout, c.Container)
		}
	}
	if !slices.Equal(logout, []string{"ta", "tc"}) || f.record(t, "ta") != "" {
		t.Errorf("logout %q, record %q", logout, f.record(t, "ta"))
	}
	if err := f.c.Remove(ctx, prov(t, "codex")); err == nil || what(err) != "no codex credentials stored on host 1" {
		t.Errorf("%v", err)
	}
}

// a failed codex login fails the node
func TestPushCodexFails(t *testing.T) {
	f := setup(t, ctr("ta"))
	f.engine.OnExec = func(c dockertest.Call) (string, string, int) {
		if c.Argv[2] == codexLogin {
			return "", "", 1
		}
		return "", "", 0
	}
	if err := f.c.Set(context.Background(), prov(t, "codex"), model.NewSecret(codexKey), model.Scope{}); err == nil {
		t.Error("no error")
	}
	if l := f.lines(); !slices.Equal(l, []string{"  ta: 'codex login --with-api-key' failed"}) || f.record(t, "ta") != "" {
		t.Errorf("%q", l)
	}
}

// claude's first-start settings: written in the nodes that get claude, as their user, no
// secret on stdin; a failure is said, and the node has its credentials all the same
func TestPushClaudeSetup(t *testing.T) {
	f := setup(t, ctr("ta"), ctr("tb", model.LabelCreds, "codex"), ctr("tc"))
	f.engine.OnExec = func(c dockertest.Call) (string, string, int) {
		if c.Container == "tc" && c.Argv[2] == claudeSetup {
			return "", "", 1
		}
		return "", "", 0
	}
	if err := f.c.Set(context.Background(), prov(t, "claude"), model.NewSecret(claudeTok), model.Scope{}); err != nil {
		t.Fatal(err)
	}
	var on []string
	for _, c := range f.engine.Calls {
		if c.Argv[2] == claudeSetup {
			if c.User != "admin" || c.Stdin != "" {
				t.Errorf("%+v", c)
			}
			on = append(on, c.Container)
		}
	}
	if !slices.Equal(on, []string{"ta", "tc"}) {
		t.Errorf("claude setup on %q", on)
	}
	if l := f.lines(); !slices.Equal(l, []string{
		"  ta: claude",
		"  tb: none",
		"  tc: claude's first-start settings (theme, /workspace trusted) not written: is ~/.claude.json JSON?",
		"  tc: claude",
	}) || f.record(t, "tc") == "" {
		t.Errorf("%q, record %q", l, f.record(t, "tc"))
	}
}

func TestClear(t *testing.T) {
	stopped := ctr("tc")
	stopped.State = "exited"
	f := setup(t, ctr("ta"), ctr("tb"), stopped)
	ctx := context.Background()
	if err := f.c.Set(ctx, prov(t, "codex"), model.NewSecret(codexKey), scope(t, "", "ta,tb")); err == nil ||
		what(err) != "not every node is up to date: tc" {
		t.Fatal(err)
	}
	f.lines()
	f.files()
	if err := f.c.Clear(ctx, scope(t, "", "ta")); err != nil {
		t.Fatal(err)
	}
	if l := f.lines(); !slices.Equal(l, []string{"  ta: cleared"}) {
		t.Errorf("%q", l)
	}
	if len(f.engine.Calls) != 2 || f.engine.Calls[0].Argv[2] != credClear || f.engine.Calls[1].Argv[2] != codexLogout {
		t.Errorf("%+v", f.engine.Calls)
	}
	f.files()
	if f.record(t, "ta") != "" || f.record(t, "tb") == "" || !f.c.Store.Exists(prov(t, "codex")) {
		t.Error("records or store")
	}
	if err := f.c.Clear(ctx, model.Scope{}); err == nil || what(err) != "not every node is up to date: tc" {
		t.Errorf("%v", err)
	}
	if l := f.lines(); !slices.Equal(l, []string{"  ta: cleared", "  tb: cleared", "  tc: not running — skipped"}) {
		t.Errorf("%q", l)
	}
}

func TestList(t *testing.T) {
	stopped := ctr("tb")
	stopped.State = "exited"
	f := setup(t, ctr("ta", model.LabelTags, "web"), stopped, ctr("tc", model.LabelCreds, "none"), ctr("Bad"))
	ctx := context.Background()
	if s, h, err := f.c.List(ctx); err != nil || len(s) != 0 || len(h) != 4 || h[1].Has != nil {
		t.Fatalf("%v %v %v", s, h, err)
	}
	_ = f.c.Set(ctx, prov(t, "claude"), model.NewSecret(claudeTok), model.Scope{})
	_ = f.c.Set(ctx, prov(t, "codex"), model.NewSecret(codexKey), scope(t, "web", ""))
	// tb was stopped: missing; now claude changes, which ta had: old; codex leaves ta's scope
	_ = os.WriteFile(filepath.Join(f.c.Store.Dir, "claude"), []byte("ANTHROPIC_API_KEY=sk-ant-api03-OTHER\n"), 0o600)
	_ = os.WriteFile(filepath.Join(f.c.Store.Dir, "codex.meta"), []byte("set=x\nby=y\ntag=db\nnodes=\n"), 0o600)
	// and github: a scope from before (re=), which no node gets
	_ = os.WriteFile(filepath.Join(f.c.Store.Dir, "github"), []byte("GH_TOKEN="+ghTok+"\n"), 0o600)
	_ = os.WriteFile(filepath.Join(f.c.Store.Dir, "github.meta"), []byte("set=x\nby=y\ntag=\nnodes=\nre=ta\n"), 0o600)
	stored, held, err := f.c.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 3 || stored[0] != (Stored{
		Provider: "claude", Var: "ANTHROPIC_API_KEY", Fingerprint: model.Fingerprint(model.NewSecret("sk-ant-api03-OTHER")),
		Set: "2026-12-03T10:00:00+01:00", By: "host:admin -", For: "every node",
	}) || stored[1].For != "nodes tagged db" ||
		stored[2].For != "no node (its scope can't be read: set it again)" || stored[2].Fingerprint != model.Fingerprint(model.NewSecret(ghTok)) {
		t.Errorf("%+v", stored)
	}
	want := []Held{
		{Node: "Bad", Creds: "?", Has: []string{"? (its labels can't be read)"}},
		{Node: "ta", Creds: "all", Has: []string{"claude(old)", "codex(removed)"}},
		{Node: "tb", Creds: "all", Has: []string{"claude(missing)"}},
		{Node: "tc", Creds: "none"},
	}
	if len(held) != len(want) {
		t.Fatalf("%+v", held)
	}
	for i := range want {
		if held[i].Node != want[i].Node || held[i].Creds != want[i].Creds || !slices.Equal(held[i].Has, want[i].Has) {
			t.Errorf("%+v, want %+v", held[i], want[i])
		}
	}
	for _, s := range stored {
		if strings.Contains(s.Var+s.Fingerprint+s.Set+s.By+s.For, "SECRET") {
			t.Errorf("a value: %+v", s)
		}
	}
}

func TestStoreUnusable(t *testing.T) {
	f := setup(t, ctr("ta"))
	if err := os.Symlink(t.TempDir(), f.c.Store.Dir); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for name, run := range map[string]func() error{
		"set":    func() error { return f.c.Set(ctx, prov(t, "claude"), model.NewSecret(claudeTok), model.Scope{}) },
		"remove": func() error { return f.c.Remove(ctx, prov(t, "claude")) },
		"push":   func() error { return f.c.Push(ctx, model.Scope{}) },
		"clear":  func() error { return f.c.Clear(ctx, model.Scope{}) },
		"list":   func() error { _, _, err := f.c.List(ctx); return err },
	} {
		if err := run(); err == nil || !strings.Contains(err.Error(), f.c.Store.Dir) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if f.engine.Calls != nil {
		t.Errorf("%+v", f.engine.Calls)
	}
}

// what is the error's first line, without why and fix.
func what(err error) string {
	var e *errs.Error
	if errors.As(err, &e) {
		return e.What
	}
	return err.Error()
}

// Given: a node just added gets what it should; nothing stored and nothing given before:
// not a word.
func TestGiven(t *testing.T) {
	f := setup(t, ctr("ta"))
	ctx := context.Background()
	ta, _ := model.ParseNodeName("ta")
	if err := f.c.Given(ctx, ta); err != nil || f.engine.Calls != nil || f.ui.Texts(uitest.Log) != nil {
		t.Fatalf("nothing stored: %v %+v %q", err, f.engine.Calls, f.ui.Texts(uitest.Log))
	}
	if err := f.c.Set(ctx, prov(t, "claude"), model.NewSecret(claudeTok), model.Scope{}); err != nil {
		t.Fatal(err)
	}
	f.lines()
	f.files()
	if err := f.c.Given(ctx, ta); err != nil {
		t.Fatal(err)
	}
	if l := f.lines(); !slices.Equal(l, []string{"  ta: claude"}) {
		t.Errorf("%q", l)
	}
	if files := f.files(); !strings.Contains(files["ta"], "export CLAUDE_CODE_OAUTH_TOKEN='"+claudeTok+"'") {
		t.Errorf("%q", files)
	}
	// none any more, but it was given some: its file goes
	if err := f.c.Remove(ctx, prov(t, "claude")); err != nil {
		t.Fatal(err)
	}
	if err := f.c.Store.SetRecord(ta, []*grant.Entry{{Provider: prov(t, "claude"), Value: model.NewSecret("x")}}); err != nil {
		t.Fatal(err)
	}
	f.lines()
	f.files()
	if err := f.c.Given(ctx, ta); err != nil {
		t.Fatal(err)
	}
	if l := f.lines(); !slices.Equal(l, []string{"  ta: none"}) || f.record(t, "ta") != "" {
		t.Errorf("%q %q", l, f.record(t, "ta"))
	}
	if files := f.files(); files["ta"] != "" || len(files) != 1 {
		t.Errorf("%q", files)
	}
	// stopped, or not there: an error
	if err := f.c.Set(ctx, prov(t, "claude"), model.NewSecret(claudeTok), model.Scope{}); err != nil {
		t.Fatal(err)
	}
	f.engine.All[0].State = "exited"
	if err := f.c.Given(ctx, ta); what(err) != "not every node is up to date: ta" {
		t.Errorf("stopped: %v", err)
	}
	tz, _ := model.ParseNodeName("tz")
	if err := f.c.Given(ctx, tz); err == nil {
		t.Error("no such node")
	}
}
