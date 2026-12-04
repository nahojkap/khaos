package node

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
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/ui/uitest"
)

const hostKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIIAfmne86hpBp8dMIX0sDF6e2ZDqL7Rx8ht8si3bjpFH"

type fixture struct {
	n      *Nodes
	ui     *uitest.Recorder
	engine *dockertest.Engine
	state  string
	left   []string // name:group, from Left
	dns    int
}

func setup(t *testing.T, cs ...docker.Container) *fixture {
	t.Helper()
	f := &fixture{ui: &uitest.Recorder{}, engine: &dockertest.Engine{All: cs, Images: map[string]docker.Image{}}}
	f.state = filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(f.state, 0o700); err != nil {
		t.Fatal(err)
	}
	host, _ := model.ParseHostID("1")
	f.n = &Nodes{
		StateDir: f.state, Host: host, KhaosNet: "khaos", CtrlNet: "khaos-controller", CtrlPrefix: "10.21",
		Domain: "khaos.internal", Docker: f.engine, UI: f.ui, Now: time.Now,
		Peers: func(_ context.Context, name, g string) ([]string, error) {
			return []string{"ub.h1", "ul.h1 (lead)"}, nil
		},
		Left: func(_ context.Context, name, g string) error {
			f.left = append(f.left, name+":"+g)
			return nil
		},
		RefreshDNS: func(context.Context) { f.dns++ },
	}
	return f
}

func node(name, role, state string, labels ...string) docker.Container {
	c := docker.Container{
		Name: name, State: state, Image: "sha256:new", ImageRef: "khaos-node:latest",
		Labels: map[string]string{model.LabelNode: role, model.LabelSSHUser: "admin"}, IPs: map[string]string{},
	}
	for i := 0; i+1 < len(labels); i += 2 {
		c.Labels[labels[i]] = labels[i+1]
	}
	return c
}

func (f *fixture) write(t *testing.T, path, text string) {
	t.Helper()
	p := filepath.Join(f.state, "nodes", path)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) out() string { return strings.Join(f.ui.Texts(uitest.Print), "") }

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

func name(s string) model.NodeName { n, _ := model.ParseNodeName(s); return n }

func TestList(t *testing.T) {
	web := node("web", model.KindKhaos, "running", model.LabelTags, "a,b", model.LabelWorkspace, "ws1",
		model.LabelVolumes, "v:/mounts/v:rw", model.LabelTmpfs, "/mounts/t:64m,/mounts/u:1m")
	web.IPs = map[string]string{"khaos": "10.20.1.5", "other": "", "a-net": "172.18.0.2"}
	ctl := node("ctl", model.KindController, "running")
	ctl.IPs = map[string]string{"khaos-controller": "10.21.1.3"}
	f := setup(t, web, ctl, node("db", model.KindKhaos, "exited", model.LabelMounts, "/srv/x:/mounts/x:ro"))
	if err := f.n.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	row := func(c ...any) string { return fmt.Sprintf(listRow, c...) }
	want := row("NAME", "ROLE", "IP", "USER", "MOUNTS", "TAGS", "STATUS") +
		row("ctl", "controller", "10.21.1.3", "admin", "-", "-", "running") +
		row("db", "khaos", "", "admin", "+1", "-", "exited") +
		row("web", "khaos", "172.18.0.2 10.20.1.5", "admin", "ws:ws1 +3", "a,b", "running")
	if got := f.out(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if w := f.ui.Texts(uitest.Warn); w != nil {
		t.Errorf("%q", w)
	}
}

func TestListController(t *testing.T) {
	for state, want := range map[string]string{
		"":       "this host has no controller — on the host: khaos-nodes.sh controller start",
		"exited": "the controller ctl is exited — on the host: khaos-nodes.sh controller start",
	} {
		var cs []docker.Container
		if state != "" {
			cs = append(cs, node("ctl", model.KindController, state))
		}
		f := setup(t, cs...)
		if err := f.n.List(context.Background()); err != nil {
			t.Fatal(err)
		}
		if w := f.ui.Texts(uitest.Warn); !slices.Equal(w, []string{want}) {
			t.Errorf("%q: %q", state, w)
		}
	}
}

func TestStatus(t *testing.T) {
	started := time.Date(2026, 12, 3, 9, 30, 0, 0, time.UTC)
	up := node("up", model.KindKhaos, "running")
	up.StartedAt, up.Health, up.Restarts = started, "healthy", 2
	old := node("old", model.KindKhaos, "running")
	old.StartedAt, old.Image = started, "sha256:old"
	sick := node("sick", model.KindKhaos, "running")
	sick.StartedAt, sick.Health = started, "unhealthy"
	down := node("down", model.KindKhaos, "exited")
	down.ExitCode, down.Health, down.StartedAt = 137, "unhealthy", started // a stopped one: no health, no since
	gone := node("gone", model.KindKhaos, "running")
	gone.ImageRef, gone.StartedAt = "nope:1", started
	f := setup(t, up, old, sick, down, gone, node("ctl", model.KindController, "running"))
	f.engine.Images["khaos-node:latest"] = docker.Image{ID: "sha256:new"}
	ctx := context.Background()
	err := f.n.Status(ctx, nil)
	if what(err) != "not running, or unhealthy: down, sick" {
		t.Errorf("%v", err)
	}
	since := started.Local().Format("2006-01-02 15:04")
	row := func(c ...any) string { return fmt.Sprintf(statusRow, c...) }
	want := row("NAME", "STATE", "HEALTH", "SINCE", "RESTARTS", "IMAGE") +
		row("down", "exited (137)", "-", "-", "0", "khaos-node:latest") +
		row("gone", "running", "-", since, "0", "nope:1 (gone)") +
		row("old", "running", "-", since, "0", "khaos-node:latest (rebuilt: node add old --replace)") +
		row("sick", "running", "unhealthy", since, "0", "khaos-node:latest") +
		row("up", "running", "healthy", since, "2", "khaos-node:latest")
	if got := f.out(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	// by name: only those, in that order; ctl and strangers refused
	f.ui = &uitest.Recorder{}
	f.n.UI = f.ui
	if err := f.n.Status(ctx, []model.NodeName{name("up")}); err != nil {
		t.Error(err)
	}
	if got := f.out(); !strings.HasSuffix(got, row("up", "running", "healthy", since, "2", "khaos-node:latest")) || strings.Count(got, "\n") != 2 {
		t.Errorf("%s", got)
	}
	for n, w := range map[string]string{"ctl": "'ctl' isn't a khaos node", "x": "no container named x"} {
		if err := f.n.Status(ctx, []model.NodeName{name(n)}); what(err) != w {
			t.Errorf("%s: %v", n, err)
		}
	}
	// none at all
	g := setup(t)
	if err := g.n.Status(ctx, nil); err != nil || g.out() != "no khaos nodes on host 1\n" {
		t.Errorf("%v %q", err, g.out())
	}
}

func TestInfo(t *testing.T) {
	web := node("web", model.KindKhaos, "running", model.LabelDNS, "www,api", model.LabelTags, "a,b",
		model.LabelCreds, "claude,codex", model.LabelTrustGroup, "dev",
		model.LabelWorkspace, "ws1", model.LabelVolumes, "v:/mounts/vol:ro", model.LabelMounts, "/srv/x:/mounts/x:rw",
		model.LabelTmpfs, "/mounts/scratch:64m")
	web.IPs = map[string]string{"khaos": "10.20.1.5"}
	f := setup(t, web)
	f.write(t, "web/authorized_keys/admin", "ssh-ed25519 AAAA a\n\nssh-ed25519 BBBB b\n")
	f.write(t, "web/hostkeys/ssh_host_ed25519_key.pub", hostKey+" root@web\n")
	if err := os.MkdirAll(filepath.Join(f.state, "nodes", "web", "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := f.n.Info(ctx, name("web"), false); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.state, "nodes", "web")
	want := "node:      web (khaos, host 1, running)\n" +
		"ip:        10.20.1.5\n" +
		"dns:       web.h1.khaos.internal www.h1.khaos.internal api.h1.khaos.internal\n" +
		"login:     admin  (2 key(s) in " + dir + "/authorized_keys/admin)\n" +
		"data:      " + dir + "/data  (home and /workspace, kept on --replace)\n" +
		"tags:      a, b\n" +
		"creds:     claude, codex  (credentials it gets: 'cred list')\n" +
		"trust:     dev, as a member — with ub.h1, ul.h1 (lead)  ('trust-group list')\n" +
		"workspace: ws1  (/workspace/data, rw)\n" +
		"mount:     /mounts/vol      volume v, ro\n" +
		"mount:     /mounts/x        host /srv/x, rw\n" +
		"mount:     /mounts/scratch  tmpfs 64m\n" +
		"\n# known_hosts:\nweb.h1,web.h1.khaos.internal,10.20.1.5 " + hostKey + "\n" +
		"\n# ~/.ssh/config  (--ssh-config on 'node add' writes both):\n" +
		"Host web.h1\n  HostName web.h1.khaos.internal\n  User admin\n" +
		"  # The host's controller (ctl) reaches it directly. From outside khaos, set KHAOS_JUMP\n" +
		"  # (your bastion controller) where you run khaos-nodes.sh --ssh-config\n" +
		"  # (under sudo: --preserve-env=KHAOS_JUMP), or add a ProxyJump line yourself.\n"
	if got := f.out(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestInfoMachine(t *testing.T) {
	ctl := node("ctl", model.KindController, "exited")
	ctl.SSHPorts = []string{"2222", "2223"}
	mgr := node("nodemgr", model.KindManager, "running")
	mgr.Labels[model.LabelSSHUser] = "nodemgr"
	mgr.IPs = map[string]string{"khaos-controller": "10.21.1.4"}
	f := setup(t, ctl, mgr, node("bare", model.KindKhaos, "created"))
	f.write(t, "ctl/hostkeys/ssh_host_ed25519_key.pub", hostKey+" root@ctl\n")
	ctx := context.Background()
	if err := f.n.Info(ctx, name("ctl"), true); err != nil {
		t.Fatal(err)
	}
	want := "node=ctl\nhost=1\nrole=controller\nshort=ctl.h1\nfqdn=ctl.h1.khaos.internal\nip=10.21.1.3\nhostname=10.21.1.3\n" +
		"user=admin\nhostkey=" + hostKey + "\npubport=2222\nstatus=exited\nworkspace=\nvolumes=\nmounts=\ntmpfs=\ntags=\ncreds=\ntrust_group=\n"
	if got := f.out(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	f.ui = &uitest.Recorder{}
	f.n.UI = f.ui
	if err := f.n.Info(ctx, name("nodemgr"), false); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{
		"ip:        10.21.1.4\n", "dns:       nodemgr.ctl.h1.khaos.internal\n", "login:     nodemgr  (0 key(s) in ",
		"Host nodemgr.ctl.h1\n  HostName nodemgr.ctl.h1.khaos.internal\n  User nodemgr\n  # The host's controller (and other hosts') reaches it directly.",
	} {
		if !strings.Contains(f.out(), w) {
			t.Errorf("no %q in:\n%s", w, f.out())
		}
	}
	if strings.Contains(f.out(), "known_hosts") || strings.Contains(f.out(), "creds:") {
		t.Errorf("%s", f.out())
	}
	// a khaos node without the label gets all credentials; no ip, no data
	f.ui = &uitest.Recorder{}
	f.n.UI = f.ui
	if err := f.n.Info(ctx, name("bare"), true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out(), "\nip=\n") || !strings.Contains(f.out(), "\ncreds=all\n") {
		t.Errorf("%s", f.out())
	}
	if err := f.n.Info(ctx, name("nope"), false); what(err) != "no container named nope" {
		t.Errorf("%v", err)
	}
}

func TestInfoPublishedAndTailscale(t *testing.T) {
	ctl := node("ctl", model.KindController, "running", model.LabelTailscale, "1")
	ctl.SSHPorts = []string{"2222"}
	f := setup(t, ctl)
	f.engine.OnExec = func(c dockertest.Call) (string, string, int) {
		switch c.Argv[2] {
		case "tailscale status --json 2>/dev/null | jq -r .BackendState":
			return "NeedsLogin\n", "", 0
		case "tailscale ip -4":
			return "100.64.0.7\n", "", 0
		}
		return "", "", 1
	}
	if err := f.n.Info(context.Background(), name("ctl"), false); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{
		"tailscale: NeedsLogin, 100.64.0.7 (machine ctl-h1)\n           log in via the URL in: docker logs ctl\n",
		"Host ctl.h1\n  HostName 10.21.1.3\n  User admin\n  # Its host and other hosts' controllers reach it directly (a fixed address). It publishes SSH on port 2222 of its host\n  # (it's a bastion): from outside, connect to that port, no jump.\n",
	} {
		if !strings.Contains(f.out(), w) {
			t.Errorf("no %q in:\n%s", w, f.out())
		}
	}
}

// what a caller put in labels doesn't reach the terminal raw
func TestInfoPrintable(t *testing.T) {
	f := setup(t, node("web", model.KindKhaos, "running", model.LabelTags, "a\x1b[2J", model.LabelMounts, "/s\x07:/mounts/x:ro"))
	ctx := context.Background()
	for _, m := range []bool{false, true} {
		if err := f.n.Info(ctx, name("web"), m); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.n.List(ctx); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(f.out(), "\x1b\x07") {
		t.Errorf("%q", f.out())
	}
}

func TestKeys(t *testing.T) {
	f := setup(t, node("web", model.KindKhaos, "running"), node("box", model.KindKhaos, "running", model.LabelSSHUser, "Bad"),
		docker.Container{Name: "other", Labels: map[string]string{}})
	ctx := context.Background()
	file := filepath.Join(f.state, "nodes", "web", "authorized_keys", "admin")
	read := func() string { b, _ := os.ReadFile(file); return string(b) }
	if err := f.n.Keys(ctx, name("web"), KeysChange{Keys: []string{"ssh-ed25519 AAAA a", "ssh-ed25519 BBBB b", "ssh-ed25519 AAAA a"}}); err != nil {
		t.Fatal(err)
	}
	if read() != "ssh-ed25519 AAAA a\nssh-ed25519 BBBB b\n" {
		t.Errorf("%q", read())
	}
	for _, p := range []string{"", "nodes", "nodes/web", "nodes/web/authorized_keys", "nodes/web/authorized_keys/admin"} {
		st, err := os.Lstat(filepath.Join(f.state, p))
		want := fs.FileMode(0o755) | fs.ModeDir
		if strings.HasSuffix(p, "admin") {
			want = 0o644
		}
		if err != nil || st.Mode() != want {
			t.Errorf("%s: %v %v", p, st.Mode(), err)
		}
	}
	if err := f.n.Keys(ctx, name("web"), KeysChange{Keys: []string{"ssh-ed25519 CCCC c", "ssh-ed25519 BBBB b"}, From: "10.0.0.0/8", Append: true}); err != nil {
		t.Fatal(err)
	}
	if read() != "ssh-ed25519 AAAA a\nssh-ed25519 BBBB b\nfrom=\"10.0.0.0/8\" ssh-ed25519 CCCC c\nfrom=\"10.0.0.0/8\" ssh-ed25519 BBBB b\n" {
		t.Errorf("%q", read())
	}
	if l := f.ui.Texts(uitest.Log); l[len(l)-1] != "web: 4 key(s) for admin (active immediately)" {
		t.Errorf("%q", l)
	}
	if err := f.n.Keys(ctx, name("web"), KeysChange{Keys: []string{"ssh-ed25519 DDDD d"}}); err != nil || read() != "ssh-ed25519 DDDD d\n" {
		t.Errorf("replace: %v %q", err, read())
	}
	if err := f.n.Keys(ctx, name("web"), KeysChange{Clear: true}); err != nil || read() != "" {
		t.Errorf("clear: %v %q", err, read())
	}
	if l := f.ui.Texts(uitest.Log); l[len(l)-1] != "web: all keys removed for admin — nobody can log in" {
		t.Errorf("%q", l)
	}
	// the container gone: its key file names the user
	f.write(t, "gone/authorized_keys/dev", "ssh-ed25519 AAAA a\n")
	f.write(t, "gone/authorized_keys/.keys.tmp", "x")
	if err := f.n.Keys(ctx, name("gone"), KeysChange{Keys: []string{"ssh-ed25519 EEEE e"}, Append: true}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.state, "nodes", "gone", "authorized_keys", "dev")); string(b) != "ssh-ed25519 AAAA a\nssh-ed25519 EEEE e\n" {
		t.Errorf("%q", b)
	}
	for n, w := range map[string]string{
		"nope": "unknown node 'nope'", "other": "'other' wasn't created by khaos; not touching it",
		"box": "box: its login user can't be read",
	} {
		if err := f.n.Keys(ctx, name(n), KeysChange{Keys: []string{"ssh-ed25519 AAAA a"}}); what(err) != w {
			t.Errorf("%s: %v", n, err)
		}
	}
	// a symlinked folder on the way is refused, not followed
	if err := os.RemoveAll(filepath.Join(f.state, "nodes", "web", "authorized_keys")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(f.state, "nodes", "web", "authorized_keys")); err != nil {
		t.Fatal(err)
	}
	if err := f.n.Keys(ctx, name("web"), KeysChange{Keys: []string{"ssh-ed25519 AAAA a"}}); !strings.HasPrefix(what(err), "can't write ") {
		t.Errorf("%v", err)
	}
}

// WriteKeys writes a key file without a container or one there: the node manager's, before
// it starts.
func TestWriteKeys(t *testing.T) {
	f := setup(t)
	file := filepath.Join(f.state, "nodes", "nodemgr", "authorized_keys", "nodemgr")
	if err := f.n.WriteKeys(name("nodemgr"), "nodemgr", KeysChange{Keys: []string{"ssh-ed25519 AAAA a"}, From: "10.21.0.0/16"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != "from=\"10.21.0.0/16\" ssh-ed25519 AAAA a\n" {
		t.Errorf("%q", b)
	}
	if err := f.n.WriteKeys(name("nodemgr"), "nodemgr", KeysChange{Keys: []string{"ssh-ed25519 BBBB b"}}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != "ssh-ed25519 BBBB b\n" {
		t.Errorf("replaced: %q", b)
	}
	if f.ui.Texts(uitest.Log) != nil {
		t.Errorf("it says nothing: %q", f.ui.Texts(uitest.Log))
	}
}

func TestRemove(t *testing.T) {
	f := setup(t, node("web", model.KindKhaos, "running", model.LabelTrustGroup, "dev:lead"), node("db", model.KindKhaos, "exited"),
		docker.Container{Name: "other", Labels: map[string]string{}})
	ctx := context.Background()
	f.write(t, "web/data/home/x", "x")
	f.write(t, "db/authorized_keys/admin", "k\n")
	if err := os.MkdirAll(filepath.Join(f.state, "creds", "nodes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.state, "creds", "nodes", "db"), []byte("claude 0123456789ab\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.n.Remove(ctx, name("web"), false); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.left, []string{"web:dev"}) || len(f.engine.Removed) != 1 || f.engine.Removed[0] != (dockertest.Removal{Name: "web"}) || f.dns != 1 {
		t.Errorf("%q %+v %d", f.left, f.engine.Removed, f.dns)
	}
	if _, err := os.Stat(filepath.Join(f.state, "nodes", "web", "data", "home", "x")); err != nil {
		t.Error("its data went without --purge")
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{"removing web", "kept " + filepath.Join(f.state, "nodes", "web", "data") + " (home and /workspace; --purge deletes it)"}) {
		t.Errorf("%q", l)
	}
	// --purge: its folder and its credentials record go; not in a group, but it had a folder: Left
	if err := f.n.Remove(ctx, name("db"), true); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"nodes/db", "creds/nodes/db"} {
		if _, err := os.Lstat(filepath.Join(f.state, p)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if !slices.Equal(f.left, []string{"web:dev", "db:"}) {
		t.Errorf("%q", f.left)
	}
	// gone already: a warning, and the rest still done
	if err := f.n.Remove(ctx, name("web"), true); err != nil {
		t.Fatal(err)
	}
	if w := f.ui.Texts(uitest.Warn); !slices.Equal(w, []string{"no container named web"}) {
		t.Errorf("%q", w)
	}
	if _, err := os.Lstat(filepath.Join(f.state, "nodes", "web")); !errors.Is(err, fs.ErrNotExist) {
		t.Error("not purged")
	}
	// never a container khaos didn't make
	if err := f.n.Remove(ctx, name("other"), true); what(err) != "'other' wasn't created by khaos; not touching it" {
		t.Errorf("%v", err)
	}
	if len(f.engine.Removed) != 2 {
		t.Errorf("%+v", f.engine.Removed)
	}
	// the trust lock's folder: made private
	if st, err := os.Lstat(filepath.Join(f.state, "trust")); err != nil || st.Mode() != 0o700|fs.ModeDir {
		t.Errorf("%v %v", st.Mode(), err)
	}
}
