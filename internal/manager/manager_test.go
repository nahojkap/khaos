package manager

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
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

const imageID = "sha256:0123456789abcdef0123"

type fixture struct {
	m      *Manager
	engine *dockertest.Engine
	ui     *uitest.Recorder
	state  string
	calls  []string // RefreshDNS, WaitDNS, Info, WriteKeys, in order
}

func setup(t *testing.T, cs ...docker.Container) *fixture {
	t.Helper()
	f := &fixture{
		engine: &dockertest.Engine{
			API: "1.47", All: cs, Networks: []string{"khaos-controller"},
			Images: map[string]docker.Image{
				"khaos-nodemgr:latest": {ID: imageID, Labels: map[string]string{model.LabelImageVersion: "1.2.3"}},
				"other:dev":            {ID: "sha256:fff", Labels: map[string]string{model.LabelImageVersion: "1.2.4"}},
				"bare:1":               {ID: "sha256:eee"},
			},
		},
		ui: &uitest.Recorder{}, state: t.TempDir(),
	}
	conf := filepath.Join(t.TempDir(), "khaos.conf")
	if err := os.WriteFile(conf, []byte("HOST_ID=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	host, _ := model.ParseHostID("1")
	f.m = &Manager{
		StateDir: f.state, Host: host, CtrlNet: "khaos-controller", CtrlPrefix: "10.21",
		Domain: "khaos.internal", Image: "khaos-nodemgr:latest", Conf: conf, Interval: 30,
		Version: "1.2.3", Docker: f.engine, UI: f.ui,
		WriteKeys: func(keys []string, from string) error {
			f.calls = append(f.calls, fmt.Sprintf("keys %q %s", keys, from))
			return f.write(filepath.Join("nodes", Name, "authorized_keys", Name), strings.Join(keys, "\n")+"\n")
		},
		RefreshDNS: func(context.Context) { f.calls = append(f.calls, "dns") },
		WaitDNS:    func(_ context.Context, name, fqdn string) { f.calls = append(f.calls, "wait "+name+" "+fqdn) },
		Info:       func(context.Context) error { f.calls = append(f.calls, "info"); f.ui.Printf("INFO\n"); return nil },
		Now:        func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) },
		Sleep:      func(time.Duration) {},
	}
	return f
}

// write writes a file under $STATE_DIR, with its folders.
func (f *fixture) write(path, text string) error {
	p := filepath.Join(f.state, path)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(text), 0o644)
}

func manager(state string, labels ...string) docker.Container {
	l := map[string]string{model.LabelNode: model.KindManager}
	for i := 0; i+1 < len(labels); i += 2 {
		l[labels[i]] = labels[i+1]
	}
	return docker.Container{Name: Name, State: state, Image: imageID, Labels: l}
}

func what(err error) string {
	var e *errs.Error
	if errors.As(err, &e) {
		return e.What
	}
	if err != nil {
		return "plain: " + err.Error()
	}
	return ""
}

func TestStart(t *testing.T) {
	f := setup(t, manager("running"))
	ctx := context.Background()
	if err := f.write("nodes/nodemgr/hostkeys/ssh_host_ed25519_key.pub", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAICaNSHteD8du/vLpRkQYQlh9LhAjS3oXfBDFwyC6tARq root@x\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Start(ctx, StartSpec{Keys: []string{"ssh-ed25519 AAAA a"}, From: "10.21.0.0/16"}); err != nil {
		t.Fatal(err)
	}
	if len(f.engine.Removed) != 1 || f.engine.Removed[0] != (dockertest.Removal{Name: Name}) {
		t.Errorf("the old one: %+v", f.engine.Removed)
	}
	if len(f.engine.Ran) != 1 {
		t.Fatalf("%+v", f.engine.Ran)
	}
	s := f.engine.Ran[0]
	want := docker.Spec{
		Name: Name, Hostname: Name, Image: "khaos-nodemgr:latest", Restart: "unless-stopped",
		Network: "khaos-controller", IP: "10.21.1.4", DNS: []string{"10.21.1.2"},
		DNSSearch: []string{"ctl.h1.khaos.internal", "h1.khaos.internal", "khaos.internal"},
		Labels:    map[string]string{model.LabelNode: model.KindManager, model.LabelSSHUser: Name, model.LabelConf: f.m.Conf},
		Env:       []string{"SSH_USER=nodemgr", "SSH_SUDO=0"},
		Mounts: []docker.Mount{
			{Source: "/var/run/docker.sock", Target: "/var/run/docker.sock"},
			{Source: f.state, Target: f.state},
			{Source: f.m.Conf, Target: "/opt/khaos/khaos.conf", ReadOnly: true},
			{Source: f.state + "/nodes/nodemgr/hostkeys", Target: "/etc/ssh/keys"},
			{Source: f.state + "/nodes/nodemgr/authorized_keys", Target: "/etc/ssh/authorized_keys", ReadOnly: true},
			{Source: f.state + "/sync", Target: "/etc/ssh/sync_keys", ReadOnly: true},
		},
	}
	if !reflect.DeepEqual(s, want) {
		t.Errorf("spec:\n%+v\nwant\n%+v", s, want)
	}
	if want := []string{`keys ["ssh-ed25519 AAAA a"] 10.21.0.0/16`, "dns", "wait nodemgr nodemgr.ctl.h1.khaos.internal", "info"}; !slices.Equal(f.calls, want) {
		t.Errorf("%q", f.calls)
	}
	if out := f.ui.Stdout(); out != "\nINFO\n\n" {
		t.Errorf("stdout %q", out)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{
		"replacing the running nodemgr", "starting node manager at 10.21.1.4",
		"its host key: SHA256:Ern95cOwq7Lc2OXGeU1sHOH4gWGjpeUHv2vWoU0FvPo — on a client: khaos host add 1 (compare it), or: khaos manager status --machine | khaos host import -",
		"from any controller:  khaos-nodes.sh -H 1 node list",
	}) {
		t.Errorf("%q", l)
	}
	for p, mode := range map[string]fs.FileMode{
		"nodes/nodemgr/hostkeys": fs.ModeDir | 0o700, "sync": fs.ModeDir | 0o755, "sync/authorized_keys": 0o644,
	} {
		if st, err := os.Lstat(filepath.Join(f.state, p)); err != nil || st.Mode() != mode {
			t.Errorf("%s: %v %v", p, st.Mode(), err)
		}
	}

	// again: the keys there are kept; the sync keys too
	if err := f.write("sync/authorized_keys", "ssh-ed25519 SYNC\n"); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	if err := f.m.Start(ctx, StartSpec{}); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, "keys") }) {
		t.Errorf("keys written: %q", f.calls)
	}
	if b, _ := os.ReadFile(filepath.Join(f.state, "sync/authorized_keys")); string(b) != "ssh-ed25519 SYNC\n" {
		t.Errorf("sync keys: %q", b)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Contains(l, "keeping its keys") {
		t.Errorf("%q", l)
	}
}

// Without its host key yet, it waits for it, a while.
func TestStartWaitsForTheHostKey(t *testing.T) {
	f := setup(t)
	n := 0
	f.m.Sleep = func(d time.Duration) {
		if d != 500*time.Millisecond {
			t.Errorf("%v", d)
		}
		if n++; n == 3 {
			_ = f.write("nodes/nodemgr/hostkeys/ssh_host_ed25519_key.pub", "ssh-ed25519 HOST\n")
		}
	}
	if err := f.m.Start(context.Background(), StartSpec{Keys: []string{"k"}}); err != nil || n != 3 {
		t.Errorf("%v, %d sleeps", err, n)
	}
	f, n = setup(t), 0
	f.m.Sleep = func(time.Duration) { n++ }
	if err := f.m.Start(context.Background(), StartSpec{Keys: []string{"k"}}); err != nil || n != 30 {
		t.Errorf("never: %v, %d sleeps", err, n)
	}
}

func TestStartRoots(t *testing.T) {
	f := setup(t)
	r1, r2 := t.TempDir(), t.TempDir()
	if err := os.Chmod(r1, 0o777); err != nil {
		t.Fatal(err)
	}
	f.m.Roots = []string{r1, r2}
	if err := f.m.Start(context.Background(), StartSpec{Keys: []string{"k"}, Image: "other:dev"}); errs.ExitCode(err) != 1 {
		t.Errorf("another version: %v", err)
	}
	f.m.Version = "1.2.4"
	if err := f.m.Start(context.Background(), StartSpec{Keys: []string{"k"}, Image: "other:dev"}); err != nil {
		t.Fatal(err)
	}
	s := f.engine.Ran[0]
	if s.Image != "other:dev" || s.Labels[model.LabelMountRoots] != r1+","+r2 {
		t.Errorf("%+v", s)
	}
	if got := s.Mounts[len(s.Mounts)-2:]; !slices.Equal(got, []docker.Mount{{Source: r1, Target: r1, ReadOnly: true}, {Source: r2, Target: r2, ReadOnly: true}}) {
		t.Errorf("%+v", got)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Contains(l, "host folders for --mount (read-only in the manager): "+r1+" "+r2) {
		t.Errorf("%q", l)
	}
	// one others may write to is a warning, and so is every folder above one that isn't
	// root's or that others may write to (/tmp)
	w := f.ui.Texts(uitest.Warn)
	if !slices.ContainsFunc(w, func(s string) bool {
		return strings.HasPrefix(s, "MOUNT_ROOTS: "+r1+" is ") && strings.HasSuffix(s, " 777 — whoever can write there can change what '"+r1+"' gives nodes")
	}) {
		t.Errorf("%q", w)
	}
	if slices.ContainsFunc(w, func(s string) bool { return strings.HasPrefix(s, "MOUNT_ROOTS: "+r2+" is ") }) != (os.Geteuid() != 0) {
		t.Errorf("r2 is 755, and the test's: %q", w)
	}
}

// Every refusal leaves the running manager, its keys and the folders as they are.
func TestStartRefused(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name string
		prep func(f *fixture)
		spec StartSpec
		want string
	}{
		{"no conf", func(f *fixture) { f.m.Conf = filepath.Join(f.state, "nope") }, StartSpec{Keys: []string{"k"}}, "the node manager needs %STATE%/nope: it reads this host's settings there"},
		{"no network", func(f *fixture) { f.engine.Networks = nil }, StartSpec{Keys: []string{"k"}}, "network 'khaos-controller' missing"},
		{"no image", func(*fixture) {}, StartSpec{Keys: []string{"k"}, Image: "nope:1"}, "image 'nope:1' not found"},
		{"another version", func(*fixture) {}, StartSpec{Keys: []string{"k"}, Image: "other:dev"}, "image 'other:dev' is khaos 1.2.4, not this khaos's 1.2.3: this khaos couldn't use it"},
		{"no version", func(*fixture) {}, StartSpec{Keys: []string{"k"}, Image: "bare:1"}, "image 'bare:1' is khaos (no version), not this khaos's 1.2.3: this khaos couldn't use it"},
		{"no keys", func(*fixture) {}, StartSpec{}, "no SSH keys given"},
		{"blank keys", func(f *fixture) { _ = f.write("nodes/nodemgr/authorized_keys/nodemgr", "\n") }, StartSpec{}, "no SSH keys given"},
		{
			"old docker", func(f *fixture) { f.m.Roots = []string{"/srv"}; f.engine.API = "1.43" },
			StartSpec{Keys: []string{"k"}},
			"MOUNT_ROOTS needs Docker Engine 25 or newer (API 1.44, for bind-recursive=disabled); this one has API 1.43",
		},
		{
			"bad root", func(f *fixture) { f.m.Roots = []string{"/srv/a b"} },
			StartSpec{Keys: []string{"k"}},
			"MOUNT_ROOTS: bad path '/srv/a b' — absolute, A-Z a-z 0-9 . _ / @ + -, no . or .. or '//', no trailing /",
		},
		{
			"not ours", func(f *fixture) { f.engine.All[0].Labels = map[string]string{model.LabelNode: model.KindKhaos} },
			StartSpec{Keys: []string{"k"}},
			"a container named nodemgr exists and isn't the node manager; not touching it",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t, manager("running"))
			c.prep(f)
			err := f.m.Start(ctx, c.spec)
			if w := strings.ReplaceAll(c.want, "%STATE%", f.state); what(err) != w {
				t.Errorf("%v, want %q", err, w)
			}
			if len(f.engine.Ran) != 0 || len(f.engine.All) != 1 || f.calls != nil {
				t.Errorf("changed: %+v %+v %q", f.engine.Ran, f.engine.All, f.calls)
			}
			if _, err := os.Lstat(filepath.Join(f.state, "sync")); err == nil {
				t.Errorf("sync made")
			}
		})
	}
}

func TestRoots(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	file := filepath.Join(dir, "file")
	for _, p := range []error{os.Mkdir(real, 0o755), os.WriteFile(file, nil, 0o600), os.Symlink(real, filepath.Join(dir, "link"))} {
		if p != nil {
			t.Fatal(p)
		}
	}
	for _, c := range []struct {
		roots []string
		want  string
	}{
		{[]string{"srv"}, "MOUNT_ROOTS: bad path 'srv' — absolute, A-Z a-z 0-9 . _ / @ + -, no . or .. or '//', no trailing /"},
		{[]string{real + "/"}, "bad path"},
		{[]string{dir + "//real"}, "bad path"},
		{[]string{real + "/."}, "bad path"},
		{[]string{real + "/../real"}, "bad path"},
		{[]string{"/srv/\x1b[2J"}, "MOUNT_ROOTS: bad path '/srv/\\x1b[2J'"},
		{[]string{dir + "/link"}, "MOUNT_ROOTS: '" + dir + "/link' doesn't exist or has a symlink in its path — give the real path of a folder"},
		{[]string{dir + "/missing"}, "doesn't exist or has a symlink"},
		{[]string{file}, "MOUNT_ROOTS: '" + file + "' isn't a folder"},
		{[]string{"/"}, "MOUNT_ROOTS: bad path '/'"},
		{[]string{"/etc"}, "MOUNT_ROOTS: '/etc' is, is under or contains /etc — never mounted"},
		{[]string{"%STATE%"}, "is, is under or contains %STATE% — never mounted"},
		{[]string{"%CONFDIR%"}, "is, is under or contains %CONFDIR% — never mounted"},
		{[]string{real, real}, "MOUNT_ROOTS: '" + real + "' is listed twice"},
		{[]string{real}, ""},
	} {
		f := setup(t)
		for i, r := range c.roots {
			c.roots[i] = strings.NewReplacer("%STATE%", f.state, "%CONFDIR%", filepath.Dir(f.m.Conf)).Replace(r)
		}
		c.want = strings.NewReplacer("%STATE%", f.state, "%CONFDIR%", filepath.Dir(f.m.Conf)).Replace(c.want)
		f.m.Roots = c.roots
		ms, err := f.m.roots(context.Background())
		if got := what(err); c.want == "" && err != nil || !strings.Contains(got, c.want) || c.want == "" && len(ms) != 1 {
			t.Errorf("%q: %v %+v, want %q", c.roots, err, ms, c.want)
		}
	}
	if !apiAtLeast("1.44", 1, 44) || !apiAtLeast("2.0", 1, 44) || apiAtLeast("1.9", 1, 44) || apiAtLeast("x", 1, 44) || apiAtLeast("", 1, 44) {
		t.Error("apiAtLeast")
	}
}

func TestWritable(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, os.ModeSticky|0o777); err != nil {
		t.Fatal(err)
	}
	who, w := writable(dir)
	if !w || !strings.HasSuffix(who, " 1777") || !strings.Contains(who, ":") {
		t.Errorf("%q %v", who, w)
	}
	if os.Geteuid() == 0 {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if who, w := writable(dir); w {
			t.Errorf("root's, 755: %q", who)
		}
	}
	if _, w := writable(filepath.Join(dir, "nope")); w {
		t.Error("missing")
	}
}

func TestStop(t *testing.T) {
	ctx := context.Background()
	f := setup(t, manager("running"))
	if err := f.m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.engine.All) != 0 || !slices.Equal(f.calls, []string{"dns"}) {
		t.Errorf("%+v %q", f.engine.All, f.calls)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{"node manager stopped (keys kept; 'manager start' brings it back)"}) {
		t.Errorf("%q", l)
	}
	if err := f.m.Stop(ctx); err != nil || !slices.Equal(f.ui.Texts(uitest.Warn), []string{"node manager isn't running"}) {
		t.Errorf("again: %v %q", err, f.ui.Texts(uitest.Warn))
	}
	f = setup(t, docker.Container{Name: Name, Labels: map[string]string{}})
	if err := f.m.Stop(ctx); what(err) != "nodemgr isn't the node manager; not touching it" || len(f.engine.All) != 1 || f.calls != nil {
		t.Errorf("not ours: %v", err)
	}
}

func TestLogs(t *testing.T) {
	f := setup(t)
	if err := f.m.Logs(5); what(err) != "no audit log yet ("+f.state+"/khaos-nodemgr.log)" {
		t.Errorf("%v", err)
	}
	var b strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&b, "2026-01-02T03:04:05+00:00 host:root line %d %s\n", i, strings.Repeat("x", 40))
	}
	b.WriteString("2026-01-02T03:04:05+00:00 host:root \x1b[2J last\n")
	if err := f.write(LogName, b.String()); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Logs(3); err != nil {
		t.Fatal(err)
	}
	want := "2026-01-02T03:04:05+00:00 host:root line 2998 " + strings.Repeat("x", 40) + "\n" +
		"2026-01-02T03:04:05+00:00 host:root line 2999 " + strings.Repeat("x", 40) + "\n" +
		"2026-01-02T03:04:05+00:00 host:root \\x1b[2J last\n"
	if out := f.ui.Stdout(); out != want {
		t.Errorf("%q", out)
	}
}

func TestTail(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		text string
		n    int
		want []string
	}{
		{"", 5, nil},
		{"a\nb\nc\n", 2, []string{"b", "c"}},
		{"a\nb\nc", 2, []string{"b", "c"}},
		{"a\nb\n", 5, []string{"a", "b"}},
		{"a\nb\n", 0, nil},
		{"\n\na\n", 3, []string{"", "", "a"}},
		{strings.Repeat("y", 200000) + "\nz\n", 2, []string{strings.Repeat("y", 200000), "z"}},
		{strings.Repeat("l\n", 100000), 99999, slices.Repeat([]string{"l"}, 99999)},
	} {
		p := filepath.Join(dir, "log")
		if err := os.WriteFile(p, []byte(c.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := tail(p, c.n); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%.20q %d: %d lines %v", c.text, c.n, len(got), err)
		}
	}
	if _, err := tail(dir, 1); err == nil {
		t.Error("a folder")
	}
}
