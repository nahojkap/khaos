package proxy

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/ssh"
	"github.com/nahojkap/khaos/internal/ui/uitest"
	"github.com/nahojkap/khaos/internal/version"
)

var now = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

func id(s string) model.HostID { h, _ := model.ParseHostID(s); return h }

type fixture struct {
	p        *Proxy
	ui       *uitest.Recorder
	engine   *dockertest.Engine
	state    string
	rejects  bool              // squid -k parse fails
	peers    map[string]string // address → its 'proxy state'
	fails    map[string]error  // address → how reading it fails (not in peers: "unreachable")
	sshCalls []ssh.Call
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{ui: &uitest.Recorder{}, peers: map[string]string{}, fails: map[string]error{}}
	f.state = filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(f.state, 0o700); err != nil {
		t.Fatal(err)
	}
	f.engine = &dockertest.Engine{All: []docker.Container{{
		Name: "edge-proxy", State: "running", Labels: map[string]string{model.LabelNode: model.KindProxy},
		Env: []string{"PATH=/bin", "PROXY_MODE=allowlist"},
	}}}
	f.engine.OnExec = func(c dockertest.Call) (string, string, int) {
		if f.rejects && slices.Contains(c.Argv, "parse") {
			return "", "bad", 1
		}
		return "", "", 0
	}
	f.p = &Proxy{
		StateDir: f.state, Host: id("1"), CtrlPrefix: "10.21", Peers: []model.HostID{id("3"), id("2"), id("1"), id("2")},
		Interval: 30, Container: "edge-proxy", Docker: f.engine, UI: f.ui, Now: func() time.Time { return now },
		SSH: func(_ context.Context, c ssh.Call) error {
			if len(c.Args) < 2 || c.Args[0] != version.Arg || c.Args[1] != version.Version {
				t.Errorf("sync: no version first: %q", c.Args)
			} else {
				c.Args = c.Args[2:]
			}
			f.sshCalls = append(f.sshCalls, c)
			out, ok := f.peers[c.Target.Addr]
			if err := f.fails[c.Target.Addr]; err != nil {
				return err
			}
			if !ok {
				return errors.New("unreachable")
			}
			_, err := io.WriteString(c.Stdout, out)
			return err
		},
	}
	return f
}

func (f *fixture) file(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.state, "proxy", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (f *fixture) put(t *testing.T, name, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(f.state, "proxy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.state, "proxy", name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) squid() int {
	n := 0
	for _, c := range f.engine.Calls {
		if c.Container == "edge-proxy" && len(c.Argv) > 2 && c.Argv[2] == "reconfigure" {
			n++
		}
	}
	return n
}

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

const (
	t1 = "00000000000000000001"
	t2 = "00000000000000000002"
	t3 = "00000000000000000003"
)

func TestParseStateAndMerge(t *testing.T) {
	text := "b.com\tadd\t" + t1 + "\t2\n" +
		"a.com\tdel\t" + t2 + "\t1\n" +
		"a.com\tadd\t" + t1 + "\t9\n" +
		"b.com\tdel\t" + t1 + "\t3\n" + // same time, higher host: wins
		".c.com\tadd\t" + t3 + "\t1\n" +
		// left out:
		"d.com\tadd\t" + t1 + "\n" + "d.com\tadd\t" + t1 + "\t1\textra\n" + "d.com\tkeep\t" + t1 + "\t1\n" +
		"d.com\tadd\t0001\t1\n" + "d.com\tadd\t" + t1 + "\t0\n" + "d.com\tadd\t" + t1 + "\t01\n" + "d.com\tadd\t" + t1 + "\t255\n" +
		"D.com\tadd\t" + t1 + "\t1\n" + "*.d.com\tadd\t" + t1 + "\t1\n" + "d..com\tadd\t" + t1 + "\t1\n" + "d.com.\tadd\t" + t1 + "\t1\n" +
		"d com\tadd\t" + t1 + "\t1\n" + "\n" + "garbage\n"
	got := Format(Merge(ParseState(text, "")))
	want := ".c.com\tadd\t" + t3 + "\t1\n" + "a.com\tdel\t" + t2 + "\t1\n" + "b.com\tdel\t" + t1 + "\t3\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	// the same whatever the order
	lines := strings.Split(strings.TrimSpace(text), "\n")
	slices.Reverse(lines)
	if again := Format(Merge(ParseState(strings.Join(lines, "\n"), ""))); again != want {
		t.Errorf("reversed:\n%s", again)
	}
	// a tie with the same host: the first stays
	tie := Merge([]Change{{Domain: "x.com", Add: true, Time: t1, Host: id("1")}}, []Change{{Domain: "x.com", Time: t1, Host: id("1")}})
	if len(tie) != 1 || !tie[0].Add {
		t.Errorf("%+v", tie)
	}
	// notAfter
	if got := ParseState("x.com\tadd\t"+t3+"\t1\ny.com\tadd\t"+t2+"\t1", t2); len(got) != 1 || got[0].Domain != "y.com" {
		t.Errorf("%+v", got)
	}
	if Stamp(5) != "00000000000000000005" || after(t2) != t3 {
		t.Error(Stamp(5), after(t2))
	}
}

func TestEffective(t *testing.T) {
	got := Effective([]string{"a.example.com", ".example.com", "example.org", "x.io"}, []string{"example.com", "x.io", ".io.example.org", "b.example.org"})
	if want := []string{".example.com", ".io.example.org", "b.example.org", "example.org", "x.io"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if Effective(nil, nil) != nil {
		t.Error("none")
	}
}

func TestAddRemoveGlobal(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if err := f.p.Change(ctx, true, false, []string{"example.com", ".github.com", "example.com", "api.github.com"}); err != nil {
		t.Fatal(err)
	}
	stamp := Stamp(now.UnixNano())
	if got := f.file(t, "domains.state"); got != ".github.com\tadd\t"+stamp+"\t1\napi.github.com\tadd\t"+stamp+"\t1\nexample.com\tadd\t"+stamp+"\t1\n" {
		t.Error(got)
	}
	if got := f.file(t, "allowed-domains"); got != ".github.com\nexample.com\n" {
		t.Errorf("%q", got)
	}
	if f.squid() != 1 {
		t.Errorf("reloaded %d times", f.squid())
	}
	if got := f.ui.Texts(uitest.Log); !slices.Equal(got, []string{
		"allowed on all hosts: example.com", "allowed on all hosts: .github.com", "example.com is already in the global list",
		"allowed on all hosts: api.github.com", "2 domain(s) in effect on host 1",
		"other hosts pick this up within 30s (or now: proxy sync on them)",
	}) {
		t.Errorf("%q", got)
	}
	for _, name := range []string{"", "allowed-domains", "domains.state", "local-domains"} {
		st, err := os.Stat(filepath.Join(f.state, "proxy", name))
		want := fs.FileMode(0o644)
		if name == "" {
			want = 0o755 | fs.ModeDir
		}
		if err != nil || st.Mode() != want {
			t.Errorf("%s: %v %v", name, st.Mode(), err)
		}
	}
	// remove: a del change; one that isn't listed, a warning and no change
	f.p.Now = func() time.Time { return now.Add(time.Second) }
	if err := f.p.Change(ctx, false, false, []string{"example.com", "nope.com"}); err != nil {
		t.Fatal(err)
	}
	if got := f.file(t, "domains.state"); !strings.Contains(got, "example.com\tdel\t"+Stamp(now.Add(time.Second).UnixNano())+"\t1\n") {
		t.Error(got)
	}
	if got := f.file(t, "allowed-domains"); got != ".github.com\n" {
		t.Errorf("%q", got)
	}
	if w := f.ui.Texts(uitest.Warn); !slices.Equal(w, []string{"nope.com isn't in the global list"}) {
		t.Errorf("%q", w)
	}
	// nothing to change: nothing written, no reload, no messages after the first
	before := len(f.ui.Calls())
	if err := f.p.Change(ctx, false, false, []string{"example.com"}); err != nil {
		t.Fatal(err)
	}
	if calls := f.ui.Calls()[before:]; len(calls) != 1 || f.squid() != 2 {
		t.Errorf("%+v, %d reloads", calls, f.squid())
	}
}

// a change dated ahead (another host's clock) doesn't make a later one here lose
func TestChangeAfterAFutureOne(t *testing.T) {
	f := setup(t)
	ahead := Stamp(now.Add(4 * time.Minute).UnixNano())
	f.put(t, "domains.state", "example.com\tdel\t"+ahead+"\t9\n")
	if err := f.p.Change(context.Background(), true, false, []string{"example.com"}); err != nil {
		t.Fatal(err)
	}
	if got := f.file(t, "domains.state"); got != "example.com\tadd\t"+after(ahead)+"\t1\n" {
		t.Error(got)
	}
	if got := f.file(t, "allowed-domains"); got != "example.com\n" {
		t.Errorf("%q", got)
	}
}

func TestAddRemoveLocal(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.put(t, "local-domains", "keep.org\n  \n\nkeep.org\n")
	if err := f.p.Change(ctx, true, true, []string{"a.com", "keep.org"}); err != nil {
		t.Fatal(err)
	}
	if got := f.file(t, "local-domains"); got != "keep.org\nkeep.org\na.com\n" {
		t.Errorf("%q", got)
	}
	if got := f.file(t, "domains.state"); got != "" {
		t.Errorf("the global list: %q", got)
	}
	if got := f.file(t, "allowed-domains"); got != "a.com\nkeep.org\n" {
		t.Errorf("%q", got)
	}
	if l := f.ui.Texts(uitest.Log); slices.Contains(l, "other hosts pick this up within 30s (or now: proxy sync on them)") ||
		!slices.Contains(l, "keep.org is already in the local list") {
		t.Errorf("%q", l)
	}
	if err := f.p.Change(ctx, false, true, []string{"keep.org", "b.com"}); err != nil {
		t.Fatal(err)
	}
	if got := f.file(t, "local-domains"); got != "a.com\n" {
		t.Errorf("%q", got)
	}
	if w := f.ui.Texts(uitest.Warn); !slices.Equal(w, []string{"b.com isn't in the local list"}) {
		t.Errorf("%q", w)
	}
	// a local entry removed as global: pointed at --local
	if err := f.p.Change(ctx, false, false, []string{"a.com"}); err != nil {
		t.Fatal(err)
	}
	if w := f.ui.Texts(uitest.Warn); w[len(w)-1] != "a.com is in the local list — use: proxy domains remove --local a.com" {
		t.Errorf("%q", w)
	}
}

// the proxy rejects the new list: every file as it was, and an error
func TestRejected(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if err := f.p.Change(ctx, true, false, []string{"a.com"}); err != nil {
		t.Fatal(err)
	}
	f.put(t, "local-domains", "l.org\n")
	state, local := f.file(t, "domains.state"), f.file(t, "local-domains")
	f.rejects = true
	if err := f.p.Change(ctx, true, false, []string{"b.com"}); what(err) != "list not changed" {
		t.Fatalf("%v", err)
	}
	if f.file(t, "domains.state") != state || f.file(t, "local-domains") != local || f.file(t, "allowed-domains") != "a.com\nl.org\n" {
		t.Errorf("%q %q %q", f.file(t, "domains.state"), f.file(t, "local-domains"), f.file(t, "allowed-domains"))
	}
	if w := f.ui.Texts(uitest.Warn); !slices.Equal(w, []string{"the proxy rejected the new list — restoring the previous one"}) {
		t.Errorf("%q", w)
	}
}

// no proxy (or not running, or not ours): the list is written, nothing reloaded
func TestNoProxy(t *testing.T) {
	for _, c := range []docker.Container{
		{Name: "edge-proxy", State: "exited", Labels: map[string]string{model.LabelNode: model.KindProxy}},
		{Name: "edge-proxy", State: "running", Labels: map[string]string{model.LabelNode: model.KindKhaos}},
		{Name: "other"},
	} {
		f := setup(t)
		f.engine.All = []docker.Container{c}
		if err := f.p.Change(context.Background(), true, false, []string{"a.com"}); err != nil {
			t.Fatal(err)
		}
		if f.file(t, "allowed-domains") != "a.com\n" || f.engine.Calls != nil {
			t.Errorf("%+v: %+v", c, f.engine.Calls)
		}
		if l := f.ui.Texts(uitest.Log); !slices.Contains(l, "proxy not running on this host — the list is used when it starts") {
			t.Errorf("%q", l)
		}
	}
}

func TestList(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if err := f.p.Change(ctx, true, false, []string{".example.com", "a.example.com", "both.org"}); err != nil {
		t.Fatal(err)
	}
	if err := f.p.Change(ctx, true, true, []string{"both.org", "z.io"}); err != nil {
		t.Fatal(err)
	}
	f.ui = &uitest.Recorder{}
	f.p.UI = f.ui
	if err := f.p.List(ctx); err != nil {
		t.Fatal(err)
	}
	want := "# host 1 proxy: allowlist mode\n# global = synced to all hosts, local = this host only\n" +
		".example.com                             global\n" +
		"a.example.com                            global (covered by .example.com)\n" +
		"both.org                                 global\n" +
		"both.org                                 local \n" +
		"z.io                                     local \n"
	if got := strings.Join(f.ui.Texts(uitest.Print), ""); got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
	f.engine.All[0].State = "exited"
	f.engine.All[0].Env = nil
	f.ui = &uitest.Recorder{}
	f.p.UI = f.ui
	if err := f.p.List(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.ui.Texts(uitest.Print)[0]; got != "# host 1 proxy: ? mode, not running\n" {
		t.Errorf("%q", got)
	}
}

func TestState(t *testing.T) {
	f := setup(t)
	f.put(t, "domains.state", "b.com\tadd\t"+t1+"\t2\nb.com\tdel\t"+t2+"\t1\na.com\tadd\t"+t1+"\t1\nbad\n")
	if err := f.p.State(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.ui.Texts(uitest.Print), ""); got != "a.com\tadd\t"+t1+"\t1\nb.com\tdel\t"+t2+"\t1\n" {
		t.Errorf("%q", got)
	}
	// a symlinked file is refused, not followed
	if err := os.Remove(filepath.Join(f.state, "proxy", "domains.state")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(f.state, "proxy", "domains.state")); err != nil {
		t.Fatal(err)
	}
	if err := f.p.State(); !strings.HasPrefix(what(err), "can't use ") {
		t.Errorf("%v", err)
	}
}

func (f *fixture) syncKey(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.state, "sync_key"), []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSync(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if err := f.p.Sync(ctx, false); what(err) != "no sync key" {
		t.Fatalf("%v", err)
	}
	// without peers (this host isn't one) there's nothing to read: no key needed
	f.p.Peers = []model.HostID{id("1")}
	if err := f.p.Sync(ctx, false); err != nil || f.sshCalls != nil {
		t.Fatalf("%v %+v", err, f.sshCalls)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{"in sync with 0 host(s)"}) {
		t.Errorf("%q", l)
	}
	f.p.Peers = []model.HostID{id("3"), id("2"), id("1"), id("2")}
	f.syncKey(t)
	if err := f.p.Change(ctx, true, false, []string{"mine.com", "gone.com"}); err != nil {
		t.Fatal(err)
	}
	late := Stamp(now.Add(time.Minute).UnixNano())
	future := Stamp(now.Add(6 * time.Minute).UnixNano())
	f.peers["nodemgr@10.21.2.4"] = "theirs.com\tadd\t" + t1 + "\t2\n" +
		"gone.com\tdel\t" + late + "\t2\n" +
		"evil.com\tadd\t" + future + "\t2\n" + // too far ahead
		"Bad.com\tadd\t" + t1 + "\t2\n" + "x\n"
	f.ui = &uitest.Recorder{}
	f.p.UI = f.ui
	if err := f.p.Sync(ctx, false); err != nil {
		t.Fatal(err)
	}
	if got := f.file(t, "allowed-domains"); got != "mine.com\ntheirs.com\n" {
		t.Errorf("%q", got)
	}
	// each peer once, in order, never this host; with the sync key and the pinned known_hosts
	var addrs []string
	for _, c := range f.sshCalls {
		addrs = append(addrs, c.Target.Addr)
		if c.Identity != filepath.Join(f.state, "sync_key") || !slices.Equal(c.Args, []string{"proxy", "state"}) ||
			!slices.Equal(c.Options, []string{"BatchMode=yes", "StrictHostKeyChecking=accept-new", "UserKnownHostsFile=" + filepath.Join(f.state, "sync", "known_hosts")}) {
			t.Errorf("%+v", c)
		}
	}
	if !slices.Equal(addrs, []string{"nodemgr@10.21.2.4", "nodemgr@10.21.3.4"}) {
		t.Errorf("%q", addrs)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{"synced from 1 host(s): 2 domain(s) in effect"}) {
		t.Errorf("%q", l)
	}
	if w := f.ui.Texts(uitest.Warn); !slices.Equal(w, []string{"host 3: can't read its list from 10.21.3.4: unreachable"}) {
		t.Errorf("%q", w)
	}
	// why, for 'manager status'
	down := filepath.Join(f.state, "sync", ".down-3")
	downIs := func(want string) {
		t.Helper()
		if b, err := os.ReadFile(down); err != nil || string(b) != want {
			t.Errorf("%s: %q %v", down, b, err)
		}
	}
	downIs("unreachable\n")
	// again, quiet: in sync, nothing said; host 3 still down: not said again, its time kept
	old := time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)
	if err := os.Chtimes(down, old, old); err != nil {
		t.Fatal(err)
	}
	f.ui = &uitest.Recorder{}
	f.p.UI = f.ui
	if err := f.p.Sync(ctx, true); err != nil {
		t.Fatal(err)
	}
	if c := f.ui.Calls(); c != nil {
		t.Errorf("quiet: %+v", c)
	}
	since := func() {
		t.Helper()
		if st, err := os.Stat(down); err != nil || !st.ModTime().Equal(old) {
			t.Errorf("down since: %v %v", st.ModTime(), err)
		}
	}
	since()
	// another reason: said once, even quiet, and recorded; its time still kept
	f.fails["nodemgr@10.21.3.4"] = &errs.Error{What: "host 3 refused or failed the command", Why: "khaos 9.9.0 can't use this node manager's khaos 1.2.3"}
	for range 2 {
		if err := f.p.Sync(ctx, true); err != nil {
			t.Fatal(err)
		}
	}
	if w := f.ui.Texts(uitest.Warn); !slices.Equal(w, []string{"host 3: can't read its list from 10.21.3.4: khaos 9.9.0 can't use this node manager's khaos 1.2.3"}) {
		t.Errorf("%q", w)
	}
	downIs("khaos 9.9.0 can't use this node manager's khaos 1.2.3\n")
	since()
	delete(f.fails, "nodemgr@10.21.3.4")
	// a mark without a reason (an older khaos's): the reason is added, the time kept
	if err := os.WriteFile(down, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(down, old, old); err != nil {
		t.Fatal(err)
	}
	f.ui = &uitest.Recorder{}
	f.p.UI = f.ui
	if err := f.p.Sync(ctx, true); err != nil {
		t.Fatal(err)
	}
	downIs("unreachable\n")
	since()
	// not quiet: said, with the count
	if err := f.p.Sync(ctx, false); err != nil {
		t.Fatal(err)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{"in sync with 1 host(s), 1 unreachable"}) {
		t.Errorf("%q", l)
	}
	// host 3 back: its file goes
	f.peers["nodemgr@10.21.3.4"] = ""
	if err := f.p.Sync(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(down); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%v", err)
	}
}

// why a host can't be read: what ssh or its node manager said, on one short line
func TestReason(t *testing.T) {
	long := strings.Repeat("é", maxReason+5)
	for _, c := range []struct {
		err  error
		want string
	}{
		{errors.New("unreachable"), "unreachable"},
		{&errs.Error{What: "can't reach the node manager of host 2 (nodemgr@10.21.2.4)", Why: "it refused your SSH key"}, "it refused your SSH key"},
		{&errs.Error{What: "stopped", Cause: context.DeadlineExceeded}, "no answer within 20s: the tunnel, the tailnet or the host is down"},
		{&errs.Error{What: "host 2 refused or failed the command"}, "host 2 refused or failed the command"},
		{errors.New("two\nlines\tand\x1b[31m"), `two lines and\x1b[31m`},
		{errors.New(long), strings.Repeat("é", maxReason) + "…"},
		{errors.New(" \n"), "it failed without saying why"},
	} {
		if got := Reason(c.err); got != c.want {
			t.Errorf("%v: %q, want %q", c.err, got, c.want)
		}
	}
}

// a host that sends too much is unreachable, not read
func TestSyncTooBig(t *testing.T) {
	f := setup(t)
	f.syncKey(t)
	f.p.Peers = []model.HostID{id("2")}
	f.peers["nodemgr@10.21.2.4"] = "a.com\tadd\t" + t1 + "\t2\n" + strings.Repeat("x", maxState)
	if err := f.p.Sync(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if f.file(t, "allowed-domains") != "" || len(f.ui.Texts(uitest.Warn)) != 1 {
		t.Errorf("%q %q", f.file(t, "allowed-domains"), f.ui.Texts(uitest.Warn))
	}
}

func TestSymlinks(t *testing.T) {
	f := setup(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(f.state, "proxy")); err != nil {
		t.Fatal(err)
	}
	if err := f.p.Change(context.Background(), true, false, []string{"a.com"}); !strings.HasPrefix(what(err), "can't use ") {
		t.Errorf("%v", err)
	}
	g := setup(t)
	g.syncKey(t)
	if err := os.Remove(filepath.Join(g.state, "sync_key")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hostname", filepath.Join(g.state, "sync_key")); err != nil {
		t.Fatal(err)
	}
	if err := g.p.Sync(context.Background(), false); what(err) != "no sync key" {
		t.Errorf("%v", err)
	}
}
