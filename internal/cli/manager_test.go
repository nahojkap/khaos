package cli

import (
	"bytes"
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
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/ui"
	"github.com/nahojkap/khaos/internal/version"
)

// onHost is khaos on the host itself, as root, from a checkout with its khaos.conf.
type onHost struct {
	a        *App
	out, err bytes.Buffer
	home     string
	state    string
	engine   *dockertest.Engine
	dns      []string // HostDNS's khaos.conf, each time
}

func newOnHost(t *testing.T, conf string) *onHost {
	t.Helper()
	h := &onHost{home: t.TempDir()}
	h.state = filepath.Join(h.home, "state")
	if err := os.Mkdir(h.state, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.home, "khaos.conf"), []byte("HOST_ID=1\nSTATE_DIR="+h.state+"\n"+conf), 0o600); err != nil {
		t.Fatal(err)
	}
	h.engine = &dockertest.Engine{
		API: "1.47", Networks: []string{"khaos-controller"},
		Images: map[string]docker.Image{"khaos-nodemgr:latest": {ID: "sha256:aaa", Labels: map[string]string{model.LabelImageVersion: version.Version}}},
	}
	h.a = &App{
		Table: Table(), UI: &ui.Term{Out: &h.out, Err: &h.err},
		Docker: func() (docker.Engine, error) { return h.engine, nil },
		Now:    time.Now, Home: h.home, Euid: func() int { return 0 }, Sleep: func(time.Duration) {},
		HostDNS: func(_ context.Context, conf string) { h.dns = append(h.dns, conf) },
		Fetch: func(_ context.Context, url string) (string, error) {
			if url == "https://github.com/u.keys" {
				return "ssh-ed25519 GGGG u@github\n", nil
			}
			return "", errors.New("404 Not Found")
		},
	}
	return h
}

func (h *onHost) run(args ...string) int {
	h.out.Reset()
	h.err.Reset()
	return h.a.Main(context.Background(), args)
}

func TestManagerStartOnTheHost(t *testing.T) {
	h := newOnHost(t, "MOUNT_ROOTS=()\nDNS_DOMAIN=example.test\n")
	keys := filepath.Join(h.home, "k.pub")
	if err := os.WriteFile(keys, []byte("ssh-ed25519 AAAA a\n# c\nssh-ed25519 BBBB b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := h.run("manager", "start", "--key-file", keys, "--key", "ssh-ed25519 CCCC c", "--github", "u", "--from", "10.21.0.0/16"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	b, _ := os.ReadFile(filepath.Join(h.state, "nodes/nodemgr/authorized_keys/nodemgr"))
	if want := "from=\"10.21.0.0/16\" ssh-ed25519 CCCC c\nfrom=\"10.21.0.0/16\" ssh-ed25519 GGGG u@github\nfrom=\"10.21.0.0/16\" ssh-ed25519 AAAA a\nfrom=\"10.21.0.0/16\" ssh-ed25519 BBBB b\n"; string(b) != want {
		t.Errorf("keys %q", b)
	}
	if len(h.engine.Ran) != 1 {
		t.Fatalf("%+v", h.engine.Ran)
	}
	s := h.engine.Ran[0]
	conf := filepath.Join(h.home, "khaos.conf")
	if s.Labels[model.LabelConf] != conf || s.IP != "10.21.1.4" || s.DNSSearch[0] != "ctl.h1.example.test" || s.Mounts[1].Source != h.state {
		t.Errorf("%+v", s)
	}
	if !slices.Equal(h.dns, []string{conf}) {
		t.Errorf("dns %q", h.dns)
	}
	// node info for it, as 'node info nodemgr' in the node manager
	if out := h.out.String(); !strings.HasPrefix(out, "\nnode:      nodemgr (manager, host 1, running)\nip:        10.21.1.4\ndns:       nodemgr.ctl.h1.example.test\n") ||
		!strings.Contains(out, "login:     nodemgr  (4 key(s) in "+h.state+"/nodes/nodemgr/authorized_keys/nodemgr)") {
		t.Errorf("%s", out)
	}
	if !strings.Contains(h.err.String(), "==> from any controller:  khaos -H 1 node list") {
		t.Errorf("%s", h.err.String())
	}

	// CONF, through a symlink: the label and the mount are its real path, the DNS gets it
	// as given
	link := filepath.Join(t.TempDir(), "khaos.conf")
	if err := os.Symlink(conf, link); err != nil {
		t.Fatal(err)
	}
	h.a.Env = []string{"CONF=" + link}
	if code := h.run("manager", "start", "--image", "khaos-nodemgr:latest"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	if s := h.engine.Ran[1]; s.Labels[model.LabelConf] != conf || s.Mounts[2].Source != conf || h.dns[1] != link {
		t.Errorf("%+v %q", s, h.dns)
	}
}

func TestManagerOnTheHostRefused(t *testing.T) {
	for _, c := range []struct {
		name  string
		env   []string
		euid  int
		conf  string
		args  []string
		exit  int
		want  string
		usage bool
	}{
		{
			name: "in the node manager", env: []string{"NODEMGR=1"}, args: []string{"manager", "status"}, exit: 1,
			want: "khaos: 'manager status' runs on the host itself, not in the node manager\n",
		},
		{
			name: "not root", euid: 1000, args: []string{"manager", "stop"}, exit: 1,
			want: "khaos: manager stop: run as root\n  fix: sudo khaos manager stop …\n",
		},
		{name: "relative CONF", env: []string{"CONF=khaos.conf"}, args: []string{"manager", "status"}, exit: 1, want: "khaos: CONF must be an absolute path (got 'khaos.conf')\n"},
		{name: "remote", args: []string{"-H", "2", "manager", "status"}, exit: 2, want: "manager status: runs here, without -H, -i, -J and --via", usage: true},
		{name: "bad image setting", conf: "NODE_MGR_IMAGE='a b'\n", args: []string{"manager", "status"}, exit: 1, want: "invalid NODE_MGR_IMAGE"},
		{name: "bad interval", conf: "SYNC_INTERVAL=0\n", args: []string{"manager", "status"}, exit: 1, want: "invalid SYNC_INTERVAL"},
		{name: "--github, no such user", args: []string{"manager", "start", "--github", "nobody"}, exit: 1, want: "khaos: could not fetch the keys of GitHub user 'nobody'\n  why: 404 Not Found\n"},
		{name: "--github, bad name", args: []string{"manager", "start", "--github", "-x"}, exit: 2, want: "--github: '-x' isn't a GitHub user name"},
		{name: "bad key", args: []string{"manager", "start", "--key", "nope"}, exit: 2, want: "not a public key: 'nope...'", usage: true},
		{name: "unreadable key file", args: []string{"manager", "start", "--key-file", "/nonexistent"}, exit: 1, want: "khaos: can't read /nonexistent"},
		{name: "--from alone", args: []string{"manager", "start", "--from", "10.0.0.0/8"}, exit: 2, want: "--from is for the keys given", usage: true},
		{name: "bad --from", args: []string{"manager", "start", "--key", "ssh-ed25519 AAAA", "--from", "a b"}, exit: 2, want: "--from: 'a b'", usage: true},
		{name: "bad --image", args: []string{"manager", "start", "--key", "ssh-ed25519 AAAA", "--image", "a b"}, exit: 2, want: "--image: 'a b' isn't an image reference", usage: true},
		{name: "--ip", args: []string{"manager", "start", "--ip", "10.21.1.9"}, exit: 2, want: "manager start: unknown option '--ip'", usage: true},
		{name: "--mount", args: []string{"manager", "start", "--mount", "/srv:/mounts/x"}, exit: 2, want: "manager start: unknown option '--mount'", usage: true},
		{name: "logs N", args: []string{"manager", "logs", "x"}, exit: 2, want: "the number of lines, N, is 0-99999 (got 'x')", usage: true},
		{name: "logs too many", args: []string{"manager", "logs", "123456"}, exit: 2, want: "(got '123456')", usage: true},
		{name: "status args", args: []string{"manager", "status", "x"}, exit: 2, want: "manager status: too many arguments", usage: true},
		{name: "no subcommand", args: []string{"manager"}, exit: 2, want: ""},
		{name: "unknown subcommand", args: []string{"manager", "x"}, exit: 2, want: "khaos: manager: no command 'x' (see khaos help manager)\nusage: khaos manager start|stop|logs|status …\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newOnHost(t, c.conf)
			h.a.Env = c.env
			h.a.Euid = func() int { return c.euid }
			code := h.run(c.args...)
			if code != c.exit || !strings.Contains(h.err.String(), c.want) || c.usage && !strings.Contains(h.err.String(), "usage: khaos manager") {
				t.Errorf("exit %d: %s", code, h.err.String())
			}
			if len(h.engine.Ran) != 0 || h.dns != nil {
				t.Errorf("did something: %+v %q", h.engine.Ran, h.dns)
			}
		})
	}
}

func TestManagerStopLogsStatusOnTheHost(t *testing.T) {
	h := newOnHost(t, "")
	h.engine.All = []docker.Container{{Name: "nodemgr", State: "running", Image: "sha256:aaa", Labels: map[string]string{
		model.LabelNode: model.KindManager, model.LabelConf: filepath.Join(h.home, "khaos.conf"),
	}}}
	h.engine.OnExec = func(dockertest.Call) (string, string, int) { return "khaos " + version.Version + "\n", "", 0 }
	if err := os.WriteFile(filepath.Join(h.state, "khaos-nodemgr.log"), []byte("a\nb\nc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := h.run("manager", "logs", "2"); code != 0 || h.out.String() != "b\nc\n" {
		t.Errorf("logs: %d %q %s", code, h.out.String(), h.err.String())
	}
	if code := h.run("manager", "logs"); code != 0 || h.out.String() != "a\nb\nc\n" {
		t.Errorf("logs, 50: %d %q", code, h.out.String())
	}
	if code := h.run("manager", "status"); code != 0 || !strings.Contains(h.out.String(), "  ok version    khaos "+version.Version+", as this khaos\n") {
		t.Errorf("status: %d %s %s", code, h.out.String(), h.err.String())
	}
	h.engine.OnExec = func(dockertest.Call) (string, string, int) { return "khaos 9.9.9\n", "", 0 }
	if code := h.run("manager", "status"); code != 1 || !strings.Contains(h.out.String(), "  xx version    khaos 9.9.9, not this") ||
		h.err.String() != "khaos: the node manager isn't all right: the xx lines\n" {
		t.Errorf("status, another version: %d %s %s", code, h.out.String(), h.err.String())
	}
	if code := h.run("manager", "stop"); code != 0 || len(h.engine.All) != 0 || len(h.dns) != 1 {
		t.Errorf("stop: %d %s", code, h.err.String())
	}
	if code := h.run("manager", "stop"); code != 0 || !strings.Contains(h.err.String(), "!! node manager isn't running") {
		t.Errorf("stop again: %d %s", code, h.err.String())
	}
}

func TestManagerHelp(t *testing.T) {
	h := newOnHost(t, "")
	for _, args := range [][]string{{"help", "manager"}, {"manager", "--help"}, {"manager", "-h"}} {
		if code := h.run(args...); code != 0 || !strings.HasPrefix(h.out.String(), "Usage: khaos manager start|stop|logs|status …\n\nThis host's node manager.\n\nCommands:\n  start    Start the node manager") ||
			!strings.Contains(h.out.String(), "\nMore: khaos help manager COMMAND\n\nThe node manager (nodemgr") ||
			!strings.HasSuffix(h.out.String(), "\nKeys: khaos help node\n") {
			t.Errorf("%q: %d %s", args, code, h.out.String())
		}
	}
	if code := h.run("help", "manager", "logs"); code != 0 || !strings.HasPrefix(h.out.String(), "Usage: khaos manager logs [N]\n") {
		t.Errorf("%d %s", code, h.out.String())
	}
	if code := h.run("manager", "start", "--help"); code != 0 || !strings.Contains(h.out.String(), "  --image IMAGE     its image (default NODE_MGR_IMAGE)\n") {
		t.Errorf("%d %s", code, h.out.String())
	}
}

// what another host's 'khaos host import' reads
func TestManagerStatusMachine(t *testing.T) {
	h := newOnHost(t, "")
	if err := os.MkdirAll(filepath.Join(h.state, "nodes/nodemgr/hostkeys"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.state, "nodes/nodemgr/hostkeys/ssh_host_ed25519_key.pub"), []byte(testKey(1)+" root@nodemgr\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	k, _ := model.ParseSSHKey(testKey(1))
	if code := h.run("manager", "status", "--machine"); code != 0 ||
		h.out.String() != "host=1\naddress=10.21.1.4\nhostkey="+testKey(1)+"\nfingerprint="+k.Fingerprint()+"\n" {
		t.Errorf("%d %q %s", code, h.out.String(), h.err.String())
	}
}

// a release build runs its registry's image, by digest (here by tag: none is built in),
// pulled if it isn't here; khaos.conf's NODE_MGR_IMAGE still wins
func TestManagerStartReleased(t *testing.T) {
	defer func(r string) { version.Registry = r }(version.Registry)
	version.Registry = "ghcr.io/o"
	ref := "ghcr.io/o/khaos-nodemgr:" + version.Version
	h := newOnHost(t, "")
	h.engine.Pullable = map[string]docker.Image{ref: {ID: "sha256:rel", Labels: map[string]string{model.LabelImageVersion: version.Version}}}
	if code := h.run("manager", "start", "--key", "ssh-ed25519 AAAA a"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	if !slices.Equal(h.engine.Pulled, []string{ref}) || h.engine.Ran[0].Image != ref || !strings.Contains(h.err.String(), "==> pulling "+ref+"\n") {
		t.Errorf("pulled %q, ran %s: %s", h.engine.Pulled, h.engine.Ran[0].Image, h.err.String())
	}
	h = newOnHost(t, "NODE_MGR_IMAGE=khaos-nodemgr:latest\n")
	if code := h.run("manager", "start", "--key", "ssh-ed25519 AAAA a"); code != 0 || h.engine.Pulled != nil || h.engine.Ran[0].Image != "khaos-nodemgr:latest" {
		t.Errorf("the override: %d %q %s", code, h.engine.Pulled, h.err.String())
	}
	h.run("manager", "status")
	if !strings.Contains(h.out.String(), "  !! image      NODE_MGR_IMAGE in khaos.conf: khaos-nodemgr:latest, not this release's "+ref+" (development only)\n") {
		t.Errorf("status: %s", h.out.String())
	}
}
