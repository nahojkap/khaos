package node

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/grant"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/ui/uitest"
)

const (
	kA = "ssh-ed25519 AAAAone a@x"
	kB = "ssh-ed25519 AAAAtwo b@x"
)

// adder is a fixture for node add: the controller, the node manager (MOUNT_ROOTS
// roots), images, volumes in vols, and what add asked of trust and cred.
type adder struct {
	*fixture
	vols, roots string
	lockFile    string
	heldInRun   bool     // the volumes' lock was held while the node was created
	checked     []string // TrustCheck: name:group:lead:wants:tags
	joined      []string // TrustJoined
	rewritten   []string // TrustRewrite
	given       []string // Creds
	credsErr    error    // what Creds fails with
	checkErr    error    // what TrustCheck fails with
	noHostKey   bool     // the node never makes its host key
	slept       int
}

func setupAdd(t *testing.T, cs ...docker.Container) *adder {
	t.Helper()
	a := &adder{}
	a.roots = filepath.Join(t.TempDir(), "srv")
	if err := os.MkdirAll(filepath.Join(a.roots, "share", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	mgr := node(Manager, model.KindManager, "running", model.LabelMountRoots, a.roots, model.LabelConf, "/etc/khaos/khaos.conf")
	mgr.Image = "sha256:mgrrun"
	ctl := node(Controller, model.KindController, "running")
	ctl.Image = "sha256:ctlrun" // as ctl and the node manager run them: their images by ID
	all := append([]docker.Container{ctl, mgr}, cs...)
	a.fixture = setup(t, all...)
	a.engine.Images = map[string]docker.Image{
		"khaos-node:latest": {ID: "sha256:node", Labels: map[string]string{model.LabelNodeInterface: "1"}}, "mine:1": {ID: "sha256:mine", Labels: map[string]string{model.LabelNodeInterface: "1"}},
		"khaos-controller:latest": {ID: "sha256:ctl"}, "ctl-again:x": {ID: "sha256:ctl"}, "khaos-nodemgr:latest": {ID: "sha256:mgr"},
		// the images ctl and the node manager run, under other names (a release's, by digest)
		"ctl-run:1": {ID: "sha256:ctlrun", Labels: map[string]string{model.LabelNodeInterface: "1"}},
		"mgr-run:1": {ID: "sha256:mgrrun", Labels: map[string]string{model.LabelNodeInterface: "1"}},
		// not node images this khaos runs: no label, another interface, a cleared one
		"plain:1": {ID: "sha256:plain"}, "future:1": {ID: "sha256:f", Labels: map[string]string{model.LabelNodeInterface: "2"}},
		"cleared:1": {ID: "sha256:c", Labels: map[string]string{model.LabelNodeInterface: ""}},
	}
	a.vols = filepath.Join(a.state, "volumes")
	a.lockFile = filepath.Join(a.vols, ".lock")
	for _, v := range []string{"ws1", "data"} {
		if err := os.MkdirAll(filepath.Join(a.vols, v, "data"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	n := a.n
	n.KhaosPrefix, n.DNSContainer, n.NodeImage, n.NodeProxy = "10.20", "khaos-coredns", "khaos-node:latest", "http://10.20.0.10:3128"
	n.Reserved, n.TmpfsMax = []string{"khaos-controller:latest", "khaos-nodemgr:latest"}, "1g"
	n.VolumeLock = func() (*store.Lock, error) { return store.Acquire(a.lockFile) }
	n.VolumeData = func(v model.VolumeName) (string, error) {
		d := filepath.Join(a.vols, v.String(), "data")
		if _, err := os.Stat(d); err != nil {
			return "", errors.New("no volume '" + v.String() + "' — create it first: volume create " + v.String())
		}
		return d, nil
	}
	n.TrustCheck = func(_ context.Context, g *grant.Node) error {
		a.checked = append(a.checked, strings.Join([]string{g.Name.String(), g.Group, map[bool]string{true: "lead"}[g.Lead], g.Wants.String(), model.TagsString(g.Tags)}, ":"))
		return a.checkErr
	}
	n.TrustJoined = func(_ context.Context, nm model.NodeName) error { a.joined = append(a.joined, nm.String()); return nil }
	n.TrustRewrite = func(_ context.Context, g string) error { a.rewritten = append(a.rewritten, g); return nil }
	n.Creds = func(_ context.Context, nm model.NodeName) error {
		a.given = append(a.given, nm.String())
		return a.credsErr
	}
	n.Sleep = func(time.Duration) { a.slept++ }
	a.engine.OnRun = func(s docker.Spec) error {
		fd, err := unix.Open(a.lockFile, unix.O_RDONLY, 0)
		if err == nil {
			a.heldInRun = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB) != nil
			_ = unix.Close(fd)
		}
		if !a.noHostKey {
			a.write(t, s.Name+"/hostkeys/ssh_host_ed25519_key.pub", hostKey+" root@"+s.Name+"\n")
		}
		return nil
	}
	return a
}

func user(s string) model.UserName { u, _ := model.ParseUserName(s); return u }

func spec(n string) AddSpec { return AddSpec{Name: name(n), User: user("admin"), Keys: []string{kA}} }

func (a *adder) ran(t *testing.T) docker.Spec {
	t.Helper()
	if len(a.engine.Ran) == 0 {
		t.Fatal("nothing ran")
	}
	return a.engine.Ran[len(a.engine.Ran)-1]
}

func (a *adder) keys(t *testing.T, n, u string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(a.state, "nodes", n, "authorized_keys", u))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mounts(s docker.Spec) []string {
	var out []string
	for _, m := range s.Mounts {
		x := m.Source + ">" + m.Target
		switch {
		case m.Tmpfs:
			x = "tmpfs>" + m.Target + ":" + strconv.FormatInt(m.TmpfsSize, 10)
		case m.ReadOnly:
			x += ":ro"
		}
		if m.NonRecursive {
			x += ":nr"
		}
		out = append(out, x)
	}
	return out
}

func TestAddNew(t *testing.T) {
	a := setupAdd(t)
	a.engine.All = append(a.engine.All, node("khaos-coredns", "", "running"))
	s := spec("web")
	s.Keys, s.From = []string{kA, kB}, "10.21.0.0/16"
	s.IP, s.Aliases, s.Env, s.RunAs, s.Cmd = "10.20.1.50", []model.NodeName{name("www"), name("w2")}, []string{"A=b c"}, "app", []string{"my-app", "--x"}
	tags, _ := model.ParseTags([]string{"b,a"})
	s.Tags = &tags
	if err := a.n.Add(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	r := a.ran(t)
	d := filepath.Join(a.state, "nodes", "web")
	if r.Name != "web" || r.Hostname != "web" || r.Image != "khaos-node:latest" || r.Network != "khaos" || r.IP != "10.20.1.50" ||
		r.Restart != "unless-stopped" || !slices.Equal(r.Cmd, []string{"my-app", "--x"}) || r.Entrypoint != nil || r.User != "" ||
		!slices.Equal(r.DNS, []string{"10.20.1.2"}) || !slices.Equal(r.DNSSearch, []string{"h1.khaos.internal", "khaos.internal"}) {
		t.Errorf("%+v", r)
	}
	np := ".khaos.internal,10.20.0.0/16,10.21.0.0/16,localhost,127.0.0.1"
	p := "http://10.20.0.10:3128"
	if want := []string{
		"SSH_USER=admin", "SSH_SUDO=1", "RUN_AS=app", "HTTP_PROXY=" + p, "HTTPS_PROXY=" + p, "http_proxy=" + p,
		"https_proxy=" + p, "NO_PROXY=" + np, "no_proxy=" + np, "A=b c",
	}; !slices.Equal(r.Env, want) {
		t.Errorf("env %q", r.Env)
	}
	if want := map[string]string{
		model.LabelNode: "khaos", model.LabelSSHUser: "admin", model.LabelCreds: "all",
		model.LabelDNS: "www,w2", model.LabelTags: "a,b",
	}; !mapsEqual(r.Labels, want) {
		t.Errorf("labels %q", r.Labels)
	}
	if want := []string{
		d + "/hostkeys>/etc/ssh/keys", d + "/authorized_keys>/etc/ssh/authorized_keys:ro",
		d + "/data/home>/home/admin", d + "/data/workspace>/workspace",
	}; !slices.Equal(mounts(r), want) {
		t.Errorf("mounts %q", mounts(r))
	}
	if k := a.keys(t, "web", "admin"); k != `from="10.21.0.0/16" `+kA+"\n"+`from="10.21.0.0/16" `+kB+"\n" {
		t.Errorf("keys %q", k)
	}
	for p, want := range map[string]os.FileMode{d: 0o755, d + "/authorized_keys": 0o755, d + "/hostkeys": 0o700, d + "/data": 0o700, d + "/data/home": 0o755} {
		if st, err := os.Lstat(p); err != nil || st.Mode().Perm() != want || !st.IsDir() {
			t.Errorf("%s: %v %v", p, st.Mode(), err)
		}
	}
	// the node's info, DNS refreshed and waited for, its credentials; not in a group
	if out := a.out(); !strings.HasPrefix(out, "\nnode:      web (khaos, host 1, running)\n") {
		t.Errorf("%q", out)
	}
	if a.dns != 1 || !slices.Equal(a.given, []string{"web"}) || !slices.Equal(a.left, []string{"web:"}) || a.joined != nil || a.checked != nil {
		t.Errorf("dns %d, given %q, left %q, joined %q, checked %q", a.dns, a.given, a.left, a.joined, a.checked)
	}
	if c := a.engine.Calls; len(c) != 1 || c[0].Container != "web" || !slices.Equal(c[0].Argv, []string{"getent", "hosts", "web.h1.khaos.internal"}) {
		t.Errorf("DNS wait: %+v", c)
	}
	if l := a.ui.Texts(uitest.Log); !slices.Equal(l, []string{"starting khaos node web"}) {
		t.Errorf("%q", l)
	}
	if a.engine.Outputs != nil || a.heldInRun {
		t.Error("probed the image, or held the volumes' lock without volumes")
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// --no-sudo, no proxy, another image; DNS off: no wait
func TestAddOptions(t *testing.T) {
	a := setupAdd(t)
	s := spec("web")
	none := ""
	s.NoSudo, s.Proxy, s.Image, s.User = true, &none, "mine:1", user("dev")
	w, _ := model.ParseWants("none")
	s.Creds = &w
	if err := a.n.Add(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	r := a.ran(t)
	if !slices.Equal(r.Env, []string{"SSH_USER=dev", "SSH_SUDO=0"}) || r.Image != "mine:1" || r.Labels[model.LabelCreds] != "none" ||
		r.Labels[model.LabelSSHUser] != "dev" || r.Labels[model.LabelDNS] != "" || r.Labels[model.LabelTags] != "" || r.IP != "" {
		t.Errorf("%+v", r)
	}
	if a.engine.Calls != nil {
		t.Errorf("waited for DNS without CoreDNS: %+v", a.engine.Calls)
	}
}

func TestAddReplace(t *testing.T) {
	old := node("web", model.KindKhaos, "running", model.LabelTags, "x", model.LabelCreds, "claude",
		model.LabelWorkspace, "ws1", model.LabelVolumes, "data:/mounts/d:ro", model.LabelTmpfs, "/mounts/t:2m",
		model.LabelSSHUser, "old")
	a := setupAdd(t, old)
	a.write(t, "web/authorized_keys/old", kB+"\n")
	a.write(t, "web/data/home/.bashrc", "keep\n")
	ctx := context.Background()
	s := spec("web")
	s.Keys = nil
	if err := a.n.Add(ctx, s); what(err) != "container 'web' exists — use --replace to recreate it" || a.engine.Removed != nil {
		t.Fatalf("%v", err)
	}
	s.Replace = true
	if err := a.n.Add(ctx, s); err != nil {
		t.Fatal(err)
	}
	r := a.ran(t)
	if r.Labels[model.LabelTags] != "x" || r.Labels[model.LabelCreds] != "claude" || r.Labels[model.LabelWorkspace] != "ws1" ||
		r.Labels[model.LabelVolumes] != "data:/mounts/d:ro" || r.Labels[model.LabelTmpfs] != "/mounts/t:2m" {
		t.Errorf("labels %q", r.Labels)
	}
	if m := mounts(r)[4:]; !slices.Equal(m, []string{a.vols + "/ws1/data>/workspace/data", a.vols + "/data/data>/mounts/d:ro", "tmpfs>/mounts/t:2097152"}) {
		t.Errorf("mounts %q", m)
	}
	if !a.heldInRun {
		t.Error("the volumes' lock wasn't held")
	}
	// the keys kept, under the new user's name; home kept
	if a.keys(t, "web", "admin") != kB+"\n" {
		t.Error("keys")
	}
	if _, err := os.Stat(filepath.Join(a.state, "nodes", "web", "authorized_keys", "old")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the old user's file: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(a.state, "nodes", "web", "data", "home", ".bashrc")); string(b) != "keep\n" {
		t.Error("home")
	}
	if l := a.ui.Texts(uitest.Log); !slices.Equal(l, []string{"removing existing web", "keeping existing keys", "starting khaos node web"}) {
		t.Errorf("%q", l)
	}
	if len(a.engine.Removed) != 1 || a.engine.Removed[0].Volumes {
		t.Errorf("%+v", a.engine.Removed)
	}
	// cleared, and given: new keys drop another user's file
	a.write(t, "web/authorized_keys/zed", kB+"\n")
	empty := []model.VolumeMount{}
	var noWS model.VolumeName
	nt := []model.Tag{}
	s.Volumes, s.Workspace, s.Tags, s.Keys = &empty, &noWS, &nt, []string{kA}
	tm, _ := model.ParseTmpfs("/mounts/u")
	s.Tmpfs = &[]model.Tmpfs{tm}
	if err := a.n.Add(ctx, s); err != nil {
		t.Fatal(err)
	}
	r = a.ran(t)
	if _, ok := r.Labels[model.LabelWorkspace]; ok || r.Labels[model.LabelVolumes] != "" || r.Labels[model.LabelTags] != "" || r.Labels[model.LabelTmpfs] != "/mounts/u:64m" {
		t.Errorf("labels %q", r.Labels)
	}
	if fs, _ := os.ReadDir(filepath.Join(a.state, "nodes", "web", "authorized_keys")); len(fs) != 1 || fs[0].Name() != "admin" {
		t.Errorf("%v", fs)
	}
}

func TestAddRefused(t *testing.T) {
	ip := func(s string) AddSpec { x := spec("web"); x.IP = s; return x }
	img := func(s string) AddSpec { x := spec("web"); x.Image = s; return x }
	alias := func(s string) AddSpec { x := spec("web"); x.Aliases = []model.NodeName{name(s)}; return x }
	vol := func(v ...string) AddSpec {
		x := spec("web")
		var ms []model.VolumeMount
		for _, e := range v {
			m, _ := model.ParseVolumeMount(e)
			ms = append(ms, m)
		}
		x.Volumes = &ms
		return x
	}
	tmpfs := func(e ...string) AddSpec {
		x := spec("web")
		var ms []model.Tmpfs
		for _, s := range e {
			m, _ := model.ParseTmpfs(s)
			ms = append(ms, m)
		}
		x.Tmpfs = &ms
		return x
	}
	ws := func(v string) AddSpec { x := spec("web"); n, _ := model.ParseVolumeName(v); x.Workspace = &n; return x }
	noKeys := spec("web")
	noKeys.Keys = nil
	many := spec("web")
	var ts []model.Tmpfs
	for i := range 17 {
		m, _ := model.ParseTmpfs("/mounts/t" + strconv.Itoa(i))
		ts = append(ts, m)
	}
	many.Tmpfs = &ts
	remoteMount := spec("web")
	hm, _ := model.ParseHostMount("/srv:/mounts/s")
	remoteMount.Mounts = &[]model.HostMount{hm}
	for _, c := range []struct {
		s    AddSpec
		want string
	}{
		{spec("nodemgr"), "'nodemgr' is reserved for the node manager — use 'khaos manager start'"},
		{spec("ctl"), "'ctl' is this host's controller — use 'khaos controller start'"},
		{alias("ctl"), "--alias: 'ctl' is reserved"},
		{alias("nodemgr"), "--alias: 'nodemgr' is reserved"},
		{ip("10.20.1.2"), "--ip must be 10.20.1.3 - 10.20.1.127 on this host's khaos network"},
		{ip("10.20.1.128"), "--ip must be"},
		{ip("10.20.2.5"), "--ip must be"},
		{ip("10.20.1.05"), "--ip must be"},
		{ip("10.2001.5"), "--ip must be"},
		{img("nope:1"), "image 'nope:1' not found"},
		{img("khaos-controller:latest"), "khaos-controller:latest is for the controller or the node manager only — never run it on khaos"},
		{img("ctl-again:x"), "ctl-again:x is for the controller or the node manager only"},
		{img("khaos-nodemgr:latest"), "khaos-nodemgr:latest is for the controller or the node manager only"},
		{img("khaos-nodemgr@sha256:aa"), "khaos-nodemgr@sha256:aa is for the controller or the node manager only"},
		{img("khaos-controller:0.0.3"), "khaos-controller:0.0.3 is for the controller or the node manager only"},
		{img("ctl-run:1"), "ctl-run:1 is for the controller or the node manager only"},
		{img("mgr-run:1"), "mgr-run:1 is for the controller or the node manager only"},
		{img("plain:1"), "image 'plain:1' isn't a khaos node image this khaos can run"},
		{img("future:1"), "image 'future:1' isn't a khaos node image this khaos can run"},
		{img("cleared:1"), "image 'cleared:1' isn't a khaos node image this khaos can run"},
		{noKeys, "no SSH keys given — use --key, --key-file or --github"},
		{remoteMount, "--mount (host folders) only from the host itself"},
		{many, "17 mounts — at most 16 per node"},
		{vol("nope:/mounts/n"), "no volume 'nope' — create it first: volume create nope"},
		{ws("nope"), "no volume 'nope' — create it first: volume create nope"},
		{vol("data:/mounts/d", "ws1:/mounts/d"), "--volume: target /mounts/d is used twice"},
		{tmpfs("/mounts/t:2g"), "--tmpfs: 2g is more than TMPFS_MAX (1g)"},
		{tmpfs("/mounts/t", "/mounts/t:1m"), "--tmpfs: target /mounts/t is used twice"},
	} {
		a := setupAdd(t)
		if err := a.n.Add(context.Background(), c.s); !strings.HasPrefix(what(err), c.want) {
			t.Errorf("%s: %v", c.want, err)
		}
		if a.engine.Ran != nil {
			t.Errorf("%s: it ran", c.want)
		}
		if _, err := os.Lstat(filepath.Join(a.state, "nodes", "web")); c.want != "no SSH keys given — use --key, --key-file or --github" && err == nil {
			t.Errorf("%s: wrote its folder", c.want)
		}
	}
	// no controller; ours, but not a khaos node; not ours
	a := setupAdd(t)
	a.engine.All = a.engine.All[1:]
	if err := a.n.Add(context.Background(), spec("web")); !strings.HasPrefix(what(err), "this host has no controller yet — create it first") {
		t.Errorf("%v", err)
	}
	for role, want := range map[string]string{
		model.KindProxy: "'prx' is a proxy node, not a khaos node",
		"":              "'prx' exists but wasn't created by khaos; not touching it",
	} {
		a := setupAdd(t, node("prx", role, "running"))
		s := spec("prx")
		s.Replace = true
		if err := a.n.Add(context.Background(), s); what(err) != want || a.engine.Removed != nil {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func TestAddHostFolders(t *testing.T) {
	a := setupAdd(t)
	hm := func(s string) *[]model.HostMount {
		m, err := model.ParseHostMount(s)
		if err != nil {
			t.Fatal(err)
		}
		return &[]model.HostMount{m}
	}
	share := filepath.Join(a.roots, "share")
	if err := os.WriteFile(filepath.Join(a.roots, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(share, filepath.Join(a.roots, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(a.roots+"2", 0o755); err != nil { // by component: srv2 isn't under srv
		t.Fatal(err)
	}
	ctx := context.Background()
	s := spec("web")
	s.Host, s.Mounts = true, hm(share+":/mounts/s:rw")
	if err := a.n.Add(ctx, s); err != nil {
		t.Fatal(err)
	}
	r := a.ran(t)
	if m := mounts(r); m[len(m)-1] != share+">/mounts/s:nr" || r.Labels[model.LabelMounts] != share+":/mounts/s:rw" {
		t.Errorf("%q %q", m, r.Labels)
	}
	for src, want := range map[string]string{
		a.roots + "/nope":     "--mount: '" + a.roots + "/nope' doesn't exist, or there's a symlink in its path — give the real path",
		a.roots + "/link":     "doesn't exist, or there's a symlink in its path",
		a.roots + "/link/sub": "doesn't exist, or there's a symlink in its path",
		a.roots + "/file":     "--mount: '" + a.roots + "/file' isn't a folder",
		filepath.Dir(a.roots): "isn't under MOUNT_ROOTS (" + a.roots + ")",
		a.roots + "2":         "isn't under MOUNT_ROOTS (" + a.roots + ")",
		share + "/sub":        "--mount: '" + share + "/sub' (ro) nests with web's host folder " + share + " (rw) — a folder that's mounted rw",
		a.roots:               "nests with web's host folder",
	} {
		s := spec("api")
		s.Host, s.Mounts = true, hm(src+":/mounts/s")
		if err := a.n.Add(ctx, s); !strings.Contains(what(err), want) {
			t.Errorf("%s: %v", src, err)
		}
	}
	// both read-only: they may nest
	a.engine.All[len(a.engine.All)-1].Labels[model.LabelMounts] = share + ":/mounts/s:ro"
	s = spec("api")
	s.Host, s.Mounts = true, hm(share+"/sub:/mounts/s")
	if err := a.n.Add(ctx, s); err != nil {
		t.Errorf("ro in ro: %v", err)
	}
	// protected: $STATE_DIR, under it or above it
	a.engine.All[1].Labels[model.LabelMountRoots] = filepath.Dir(a.state)
	if err := os.MkdirAll(filepath.Join(a.state, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{a.state, filepath.Join(a.state, "x"), filepath.Dir(a.state)} {
		s := spec("db")
		s.Host, s.Mounts = true, hm(src+":/mounts/s")
		if err := a.n.Add(ctx, s); !strings.Contains(what(err), "is, is under or contains "+a.state+" — never mounted") {
			t.Errorf("%s: %v", src, err)
		}
	}
	// no MOUNT_ROOTS
	a.engine.All[1].Labels[model.LabelMountRoots] = ""
	s = spec("db")
	s.Host, s.Mounts = true, hm(share+":/mounts/s")
	if err := a.n.Add(ctx, s); !strings.HasPrefix(what(err), "--mount: no host folders on this host") {
		t.Errorf("%v", err)
	}
	// kept on --replace, but no longer allowed: said as such
	s = spec("web")
	s.Replace, s.Host = true, true
	var e *errs.Error
	if err := a.n.Add(ctx, s); !errors.As(err, &e) || e.What != "web's host folder "+share+" (kept on --replace) doesn't pass the checks any more — --replace with --no-mounts, or fix it on the host" ||
		!strings.Contains(e.Why, "no host folders") {
		t.Errorf("%+v", err)
	}
}

func TestAddWorkspaceGuard(t *testing.T) {
	a := setupAdd(t, node("web", model.KindKhaos, "running", model.LabelWorkspace, "ws1"))
	a.write(t, "web/authorized_keys/admin", kA+"\n")
	p := filepath.Join(a.state, "nodes", "web", "data", "workspace", "data")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", p); err != nil {
		t.Fatal(err)
	}
	s := spec("web")
	s.Replace = true
	if err := a.n.Add(context.Background(), s); !strings.HasPrefix(what(err), p+" is a symlink or not a folder") || a.engine.Removed != nil {
		t.Fatalf("%v", err)
	}
	// moved aside if it turns up after the old container is gone
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := a.n.wsGuard(filepath.Dir(filepath.Dir(p)), false); err != nil {
		t.Fatal(err)
	}
	for i, mk := range []func() error{
		func() error { return os.WriteFile(p, nil, 0o644) },
		func() error { return os.Symlink("/etc", p) },
	} {
		a.n.Now = func() time.Time { return time.Date(2026, 12, 3, 10, 0, i, 0, time.UTC) }
		if err := mk(); err != nil {
			t.Fatal(err)
		}
		if err := a.n.wsGuard(filepath.Dir(filepath.Dir(p)), true); err != nil {
			t.Fatal(err)
		}
		// moved aside, not deleted (nor followed)
		if st, err := os.Lstat(p + ".moved-2026120310000" + strconv.Itoa(i)); err != nil || i == 1 && st.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%d: %v %v", i, st, err)
		}
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%d: still there: %v", i, err)
		}
	}
	if w := a.ui.Texts(uitest.Warn); len(w) != 2 || !strings.Contains(w[0], p+" was a symlink or not a folder: moved it to "+p+".moved-20261203100000") {
		t.Errorf("%q", w)
	}
}

func TestAddTrust(t *testing.T) {
	a := setupAdd(t, node("web", model.KindKhaos, "running", model.LabelTrustGroup, "dev", model.LabelCreds, "claude", model.LabelTags, "x"))
	a.write(t, "web/authorized_keys/admin", kA+"\n")
	probe := "AuthorizedKeysFile .ssh/authorized_keys /etc/ssh/authorized_keys/%u /etc/ssh/trust/%u\nssh-include\nhc\n"
	a.engine.OnOutput = func(docker.Spec) (string, int, error) { return probe, 0, nil }
	ctx := context.Background()
	s := spec("web")
	s.Replace = true
	// kept: checked with its labels, the image probed, joined
	if err := a.n.Add(ctx, s); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(a.checked, []string{"web:dev::claude:x"}) || !slices.Equal(a.joined, []string{"web"}) || a.rewritten != nil || a.left != nil {
		t.Errorf("checked %q joined %q rewritten %q left %q", a.checked, a.joined, a.rewritten, a.left)
	}
	o := a.engine.Outputs[0]
	if o.Image != "khaos-node:latest" || o.Network != "none" || o.User != "0" || !slices.Equal(o.Entrypoint, []string{"/bin/sh"}) || o.Cmd[1] != trustProbe {
		t.Errorf("%+v", o)
	}
	r := a.ran(t)
	tdir := filepath.Join(a.state, "nodes", "web", "trust")
	if r.Labels[model.LabelTrustGroup] != "dev" || !slices.Contains(mounts(r), tdir+">/etc/ssh/trust:ro") {
		t.Errorf("%q %q", r.Labels, mounts(r))
	}
	if st, err := os.Lstat(tdir); err != nil || st.Mode().Perm() != 0o755 {
		t.Errorf("%v %v", st, err)
	}
	// to another group, as its lead: the old one's files follow
	ops, _ := model.ParseTrustLabel("ops:lead")
	s.Trust = &ops
	if err := a.n.Add(ctx, s); err != nil {
		t.Fatal(err)
	}
	if a.ran(t).Labels[model.LabelTrustGroup] != "ops:lead" || !slices.Equal(a.rewritten, []string{"dev"}) || a.checked[1] != "web:ops:lead:claude:x" {
		t.Errorf("%q %q", a.rewritten, a.checked)
	}
	if l := a.ui.Texts(uitest.Log); l[len(l)-1] != "web left trust group dev" {
		t.Errorf("%q", l)
	}
	// out of it: Left with its group, before it starts
	var none model.TrustLabel
	s.Trust = &none
	a.engine.All[len(a.engine.All)-1].Labels[model.LabelTrustGroup] = "ops:lead"
	if err := a.n.Add(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.ran(t).Labels[model.LabelTrustGroup]; ok || !slices.Equal(a.left, []string{"web:ops"}) {
		t.Errorf("%q", a.left)
	}
	// refused: an image that can't, a check that fails — before the old container goes
	removed := len(a.engine.Removed)
	dev, _ := model.ParseTrustLabel("dev")
	s.Trust = &dev
	a.engine.OnOutput = func(docker.Spec) (string, int, error) { return "AuthorizedKeysFile .ssh/authorized_keys\n", 0, nil }
	if err := a.n.Add(ctx, s); what(err) != "image 'khaos-node:latest' can't be in a trust group" {
		t.Errorf("%v", err)
	}
	a.engine.OnOutput = func(docker.Spec) (string, int, error) { return "", 0, errors.New("boom") }
	if err := a.n.Add(ctx, s); what(err) != "can't check image 'khaos-node:latest' for a trust group" {
		t.Errorf("%v", err)
	}
	a.engine.OnOutput = func(docker.Spec) (string, int, error) { return strings.Replace(probe, "hc\n", "", 1), 0, nil }
	a.checkErr = errors.New("too many")
	if err := a.n.Add(ctx, s); what(err) != "too many" || len(a.engine.Removed) != removed {
		t.Errorf("%v", err)
	}
	if w := a.ui.Texts(uitest.Warn); !slices.Contains(w, "image 'khaos-node:latest' has no hc (herdr-core): the trust group's keys only work with hc") {
		t.Errorf("%q", w)
	}
}

func TestAddStart(t *testing.T) {
	a := setupAdd(t)
	ctx := context.Background()
	// Docker can't start it
	a.engine.OnRun = func(docker.Spec) error { return errors.New("network khaos not found") }
	if err := a.n.Add(ctx, spec("web")); what(err) != "can't start web" || !strings.Contains(err.Error(), "network khaos not found") {
		t.Errorf("%v", err)
	}
	// it stops during start-up: its last lines say why
	a = setupAdd(t)
	a.noHostKey = true
	a.engine.Logged = map[string]string{"web": "sshd: bad config\n"}
	a.n.Sleep = func(time.Duration) {
		for i := range a.engine.All {
			if a.engine.All[i].Name == "web" {
				a.engine.All[i].State = "exited"
			}
		}
	}
	var e *errs.Error
	if err := a.n.Add(ctx, spec("web")); !errors.As(err, &e) || e.What != "web stopped during start-up" || !strings.Contains(e.Why, "sshd: bad config") {
		t.Errorf("%+v", err)
	}
	// no host key in time: a warning, and on
	a = setupAdd(t)
	a.noHostKey = true
	if err := a.n.Add(ctx, spec("web")); err != nil {
		t.Fatal(err)
	}
	if w := a.ui.Texts(uitest.Warn); !slices.Contains(w, "host key not generated yet — check 'docker logs web'") || a.slept != int(startWait/tick) {
		t.Errorf("%q, slept %d", w, a.slept)
	}
	// its name doesn't resolve in time: a warning; credentials that can't be given: one too
	a = setupAdd(t)
	a.engine.All = append(a.engine.All, node("khaos-coredns", "", "running"))
	a.engine.OnExec = func(dockertest.Call) (string, string, int) { return "", "", 2 }
	a.credsErr = errors.New("not running")
	if err := a.n.Add(ctx, spec("web")); err != nil {
		t.Fatal(err)
	}
	if w := a.ui.Texts(uitest.Warn); !slices.Equal(w, []string{
		"web.h1.khaos.internal doesn't resolve yet — check the khaos-coredns container",
		"web: credentials not updated (not running) — 'cred push --nodes web'",
	}) || len(a.engine.Calls) != int(dnsWait/tick) {
		t.Errorf("%q, %d calls", w, len(a.engine.Calls))
	}
	// an image without getent: no wait
	a = setupAdd(t)
	a.engine.All = append(a.engine.All, node("khaos-coredns", "", "running"))
	a.engine.OnExec = func(dockertest.Call) (string, string, int) { return "", "", 127 }
	if err := a.n.Add(ctx, spec("web")); err != nil || len(a.engine.Calls) != 1 || a.ui.Texts(uitest.Warn) != nil {
		t.Errorf("%v %d %q", err, len(a.engine.Calls), a.ui.Texts(uitest.Warn))
	}
}

// a release's reserved images are its tags, while a host has them by digest: one of their
// repositories is refused whatever its tag or digest, before it's pulled
func TestCheckImageReservedRepository(t *testing.T) {
	a := setupAdd(t)
	a.n.Reserved = []string{"ghcr.io/o/khaos-controller:0.0.3", "ghcr.io/o/khaos-nodemgr:0.0.3"}
	for _, ref := range []string{"ghcr.io/o/khaos-controller@sha256:bb", "ghcr.io/o/khaos-nodemgr:latest", "ghcr.io/o/khaos-nodemgr"} {
		if _, err := a.n.CheckImage(context.Background(), ref); err == nil || err.Error() != ref+" is for the controller or the node manager only — never run it on khaos" {
			t.Errorf("%s: %v", ref, err)
		}
	}
	if a.engine.Pulled != nil {
		t.Errorf("pulled %q", a.engine.Pulled)
	}
	// another registry's, or a name that only starts the same, is a node image like any
	a.engine.Images["ghcr.io/p/khaos-controller:1"] = docker.Image{ID: "sha256:p", Labels: map[string]string{model.LabelNodeInterface: "1"}}
	a.engine.Images["ghcr.io/o/khaos-controller-ish:1"] = docker.Image{ID: "sha256:i", Labels: map[string]string{model.LabelNodeInterface: "1"}}
	for _, ref := range []string{"ghcr.io/p/khaos-controller:1", "ghcr.io/o/khaos-controller-ish:1"} {
		if got, err := a.n.CheckImage(context.Background(), ref); err != nil || got != ref {
			t.Errorf("%s: %q %v", ref, got, err)
		}
	}
}

// why an image isn't one this khaos runs, and what to do
func TestCheckImageInterface(t *testing.T) {
	a := setupAdd(t)
	for ref, why := range map[string]string{
		"plain:1":   "it has no khaos.node-interface label: it isn't built FROM khaos-node (or khaos-base)",
		"cleared:1": "it has no khaos.node-interface label: it isn't built FROM khaos-node (or khaos-base)",
		"future:1":  "its node interface is 2; this khaos runs 1",
	} {
		_, err := a.n.CheckImage(context.Background(), ref)
		var e *errs.Error
		if !errors.As(err, &e) || e.Why != why || !strings.Contains(strings.Join(e.Fix, " "), "FROM a current khaos-node") {
			t.Errorf("%s: %+v", ref, err)
		}
	}
	if got, err := a.n.CheckImage(context.Background(), "mine:1"); err != nil || got != "mine:1" {
		t.Errorf("mine:1: %q %v", got, err)
	}
}

// a node image from a registry that isn't here yet is pulled first (a released khaos's
// NODE_IMAGE), and latest every time; a local one never is
func TestAddPulls(t *testing.T) {
	a := setupAdd(t)
	ref := "ghcr.io/o/khaos-node:latest"
	a.engine.Pullable = map[string]docker.Image{ref: {ID: "sha256:pulled", Labels: map[string]string{model.LabelNodeInterface: "1"}}}
	s := spec("web")
	s.Image = ref
	if err := a.n.Add(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(a.engine.Pulled, []string{ref}) || a.engine.Ran[0].Image != ref || !slices.Contains(a.ui.Texts(uitest.Log), "pulling "+ref) {
		t.Errorf("pulled %q, ran %s, log %q", a.engine.Pulled, a.engine.Ran[0].Image, a.ui.Texts(uitest.Log))
	}
	// latest is pulled again: the next node gets the registry's newest
	a.engine.Pullable[ref] = docker.Image{ID: "sha256:newer", Labels: map[string]string{model.LabelNodeInterface: "1"}}
	s = spec("api")
	s.Image = ref
	if err := a.n.Add(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if len(a.engine.Pulled) != 2 || a.engine.Images[ref].ID != "sha256:newer" {
		t.Errorf("pulled %q, have %s", a.engine.Pulled, a.engine.Images[ref].ID)
	}
	a = setupAdd(t)
	s.Image = "local:1"
	if err := a.n.Add(context.Background(), s); err == nil || !strings.Contains(err.Error(), "image 'local:1' not found") || a.engine.Pulled != nil {
		t.Errorf("local: %v %q", err, a.engine.Pulled)
	}
}
