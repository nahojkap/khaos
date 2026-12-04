package controller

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

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/ui/uitest"
)

const imageID = "sha256:img"

type fixture struct {
	c      *Controller
	engine *dockertest.Engine
	ui     *uitest.Recorder
	state  string
	calls  []string
}

func network() Network {
	return Network{KhaosPrefix: "10.20", CtrlPrefix: "10.21", EdgeSubnet: "10.20.0.0/24"}
}

func setup(t *testing.T, cs ...docker.Container) *fixture {
	t.Helper()
	f := &fixture{
		engine: &dockertest.Engine{
			All: cs, Networks: []string{"khaos-controller"},
			Images: map[string]docker.Image{"khaos-controller:latest": {ID: imageID}},
		},
		ui: &uitest.Recorder{}, state: t.TempDir(),
	}
	host, _ := model.ParseHostID("1")
	f.c = &Controller{
		Network: network(), StateDir: f.state, Host: host, CtrlNet: "khaos-controller", Domain: "khaos.internal",
		DNSContainer: "khaos-coredns", Manager: "nodemgr", Docker: f.engine, UI: f.ui,
		PrepareKeys: func(user string, keys []string, from string) error {
			f.calls = append(f.calls, fmt.Sprintf("prepare %s %q %s", user, keys, from))
			return nil
		},
		WriteKeys: func(user string, keys []string, from string) error {
			f.calls = append(f.calls, fmt.Sprintf("write %s %q %s", user, keys, from))
			return f.write("nodes/ctl/authorized_keys/"+user, strings.Join(keys, "\n")+"\n")
		},
		Started:    func(context.Context) error { f.calls = append(f.calls, "started"); return nil },
		Info:       func(context.Context) error { f.calls = append(f.calls, "info"); return nil },
		RefreshDNS: func(context.Context) { f.calls = append(f.calls, "dns") },
		Firewall:   func(context.Context) (string, error) { return "", nil },
	}
	return f
}

func (f *fixture) write(path, text string) error {
	p := filepath.Join(f.state, path)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(text), 0o644)
}

// plain is the dev conf's controller: no Tailscale, no published port, the proxy.
func plain() Settings {
	return Settings{
		User: "admin", Sudo: "1", Tailscale: "0", TSSSH: "0", TSDNS: "1.1.1.1 9.9.9.9", WGPort: "51820",
		Internet: "0", Proxy: "http://10.20.0.10:3128", Image: "khaos-controller:latest",
	}
}

// gateway is a Tailscale gateway with direct internet, routes, a published SSH port and
// the LAN port.
func gateway() Settings {
	s := plain()
	s.Tailscale, s.Internet, s.TSRoutes, s.Publish, s.TSPort, s.TSAddr = "1", "1", "10.21.1.0/24", "2222", "41641", "192.168.1.10"
	return s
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

func TestCheck(t *testing.T) {
	n := network()
	with := func(f func(*Settings)) Settings { s := plain(); f(&s); return s }
	for _, c := range []struct {
		s    Settings
		want string
	}{
		{plain(), ""},
		{gateway(), ""},
		{with(func(s *Settings) { s.User = "Root" }), "CONTROLLER_USER: invalid user name 'Root'"},
		{with(func(s *Settings) { s.User = "a\x1bb" }), "CONTROLLER_USER: invalid user name 'a\\x1bb'"},
		{with(func(s *Settings) { s.Sudo = "yes" }), "CONTROLLER_SUDO must be 0 or 1, got 'yes'"},
		{with(func(s *Settings) { s.Tailscale = "" }), "CONTROLLER_TAILSCALE must be 0 or 1, got ''"},
		{with(func(s *Settings) { s.TSSSH = "2" }), "CONTROLLER_TS_SSH must be 0 or 1, got '2'"},
		{with(func(s *Settings) { s.Internet = "true" }), "CONTROLLER_INTERNET must be 0 or 1, got 'true'"},
		{with(func(s *Settings) { s.Publish = "65536" }), "CONTROLLER_PUBLISH must be a host port (1-65535) or empty, got '65536'"},
		{with(func(s *Settings) { s.Publish = "022" }), "CONTROLLER_PUBLISH must be a host port"},
		{with(func(s *Settings) { s.TSRoutes = "10.21.1.0/24" }), "CONTROLLER_TS_ROUTES / CONTROLLER_TS_SSH need CONTROLLER_TAILSCALE=1"},
		{with(func(s *Settings) { s.TSSSH = "1" }), "CONTROLLER_TS_ROUTES / CONTROLLER_TS_SSH need CONTROLLER_TAILSCALE=1"},
		{with(func(s *Settings) { s.WGPort = "0" }), "WG_PORT must be 1-65535, got '0'"},
		{with(func(s *Settings) { s.WGPort = "" }), ""}, // 51820
		{with(func(s *Settings) { s.Tailscale, s.TSRoutes = "1", "10.21.1.0/24, 10.21.0.0/16" }), ""},
		{with(func(s *Settings) { s.Tailscale, s.TSRoutes = "1", "10.20.1.0/24" }), "CONTROLLER_TS_ROUTES: '10.20.1.0/24' is not a controller subnet (10.21.x.x) — khaos is never advertised"},
		{with(func(s *Settings) { s.Tailscale, s.TSRoutes = "1", "10.21.0.0/8" }), "CONTROLLER_TS_ROUTES: '10.21.0.0/8' is not a controller subnet"},
		{with(func(s *Settings) { s.Tailscale, s.TSRoutes = "1", "10x21.1.0/24" }), "is not a controller subnet"},
		{with(func(s *Settings) { s.Tailscale, s.Proxy = "1", "" }), "CONTROLLER_TAILSCALE=1 needs internet: CONTROLLER_INTERNET=1, or the edge proxy (NODE_PROXY, set by 'proxy start')"},
		{with(func(s *Settings) { s.Tailscale = "1" }), ""}, // through the proxy
		{with(func(s *Settings) { *s = gateway(); s.TSPort = "0" }), "CONTROLLER_TS_PORT must be a UDP port (1-65535) or empty, got '0'"},
		{with(func(s *Settings) { s.TSPort = "41641" }), "CONTROLLER_TS_PORT needs CONTROLLER_TAILSCALE=1"},
		{with(func(s *Settings) { s.Tailscale, s.TSPort = "1", "41641" }), "CONTROLLER_TS_PORT needs CONTROLLER_INTERNET=1 (through the proxy, Tailscale has no UDP at all)"},
		{with(func(s *Settings) { *s = gateway(); s.TSPort = "51820" }), "CONTROLLER_TS_PORT can't be WG_PORT (51820): both are UDP ports on the host"},
		{with(func(s *Settings) { s.TSAddr = "192.168.1.10" }), "CONTROLLER_TS_ADDR needs CONTROLLER_TS_PORT"},
		{with(func(s *Settings) { *s = gateway(); s.TSAddr = "127.0.0.1" }), "CONTROLLER_TS_ADDR: '127.0.0.1' isn't one of the host's LAN (or public) IPv4 addresses — not 127.x, 0.x, 100.64.0.0/10, 10.20.x.x or 10.21.x.x"},
	} {
		if err := n.Check(c.s); !strings.Contains(what(err), c.want) || c.want == "" && err != nil {
			t.Errorf("%+v: %v, want %q", c.s, err, c.want)
		}
	}
	n.Peers = true
	if err := n.Check(plain()); what(err) != "this host has WireGuard peers, so its controller must be a Tailscale gateway: set CONTROLLER_TAILSCALE=1 in the host's khaos.conf (with CONTROLLER_INTERNET=1, or the edge proxy)" {
		t.Errorf("peers: %v", err)
	}
	if err := n.Check(gateway()); err != nil {
		t.Errorf("peers, a gateway: %v", err)
	}
}

func TestLANAddr(t *testing.T) {
	n := network()
	for ip, want := range map[string]bool{
		"192.168.1.10": true, "203.0.113.5": true, "10.0.0.1": true, "100.63.0.1": true, "100.63.255.255": true, "100.128.0.1": true, "223.1.1.1": true,
		"0.1.2.3": false, "127.0.0.1": false, "224.0.0.1": false, "100.64.0.1": false, "100.127.255.1": false,
		"10.20.1.1": false, "10.21.1.3": false, "10.20.0.10": false, "256.1.1.1": false, "1.2.3": false, "a.b.c.d": false, "": false,
	} {
		if n.LANAddr(ip) != want {
			t.Errorf("%s: %v", ip, !want)
		}
	}
	n.EdgeSubnet = "172.30.5.0/24"
	if n.LANAddr("172.30.5.9") || !n.LANAddr("172.30.6.9") {
		t.Error("another edge subnet")
	}
}

// The same label as the bash script's ctl_config had: a controller it made isn't
// recreated just because khaos makes it now (printf '%s\n' … | sha256sum | cut -c1-16).
func TestConfig(t *testing.T) {
	g := gateway()
	g.Proxy = "" // a gateway with direct internet has none
	if got := config(imageID, "10.21.1.3", g, true); got != "267d88e8da9ed978" {
		t.Errorf("gateway: %s", got)
	}
	s := plain()
	if got := config(imageID, "10.21.1.3", s, false); got != "72374c65e1ef8811" {
		t.Errorf("plain: %s", got)
	}
	s.WGPort = ""
	if config(imageID, "10.21.1.3", s, false) != "72374c65e1ef8811" {
		t.Error("WG_PORT empty is 51820")
	}
	for _, c := range []string{config("sha256:other", "10.21.1.3", plain(), false), config(imageID, "10.21.1.3", plain(), true)} {
		if c == "72374c65e1ef8811" {
			t.Error("not every setting counts")
		}
	}
}

func TestStartNew(t *testing.T) {
	f := setup(t, docker.Container{Name: "nodemgr", IPs: map[string]string{"khaos-controller": "10.21.1.4"}},
		docker.Container{Name: "khaos-coredns", IPs: map[string]string{"khaos-controller": "10.21.1.2"}})
	if err := f.c.Start(context.Background(), plain(), StartSpec{Keys: []string{"k1"}, From: "10.0.0.0/8"}); err != nil {
		t.Fatal(err)
	}
	if want := []string{`prepare admin ["k1"] 10.0.0.0/8`, "started", "info"}; !slices.Equal(f.calls, want) {
		t.Errorf("%q", f.calls)
	}
	want := docker.Spec{
		Name: "ctl", Hostname: "ctl", Image: "khaos-controller:latest", Restart: "always",
		Network: "khaos-controller", IP: "10.21.1.3", DNS: []string{"10.21.1.2"},
		DNSSearch: []string{"ctl.h1.khaos.internal", "h1.khaos.internal", "khaos.internal"},
		Labels:    map[string]string{model.LabelNode: model.KindController, model.LabelSSHUser: "admin", model.LabelCtlConfig: "72374c65e1ef8811"},
		Env: append([]string{"SSH_USER=admin", "SSH_SUDO=1", "KHAOS_HOST=1", "SSH_EXPORT_ENV=KHAOS_HOST"},
			model.ProxyEnv("http://10.20.0.10:3128", "khaos.internal", "10.20", "10.21")...),
		Mounts: []docker.Mount{
			{Source: f.state + "/nodes/ctl/hostkeys", Target: "/etc/ssh/keys"},
			{Source: f.state + "/nodes/ctl/authorized_keys", Target: "/etc/ssh/authorized_keys", ReadOnly: true},
		},
	}
	if len(f.engine.Ran) != 1 || !reflect.DeepEqual(f.engine.Ran[0], want) {
		t.Errorf("spec:\n%+v\nwant\n%+v", f.engine.Ran, want)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{"starting the controller ctl at 10.21.1.3"}) {
		t.Errorf("%q", l)
	}
	if out := f.ui.Stdout(); out != "\n" {
		t.Errorf("%q", out)
	}
}

func TestStartGateway(t *testing.T) {
	f := setup(t)
	s := gateway()
	if err := f.c.Start(context.Background(), s, StartSpec{Keys: []string{"k"}, TSKey: model.NewSecret("tskey-auth-MARKER")}); err != nil {
		t.Fatal(err)
	}
	key := f.state + "/nodes/ctl/ts-authkey"
	if b, err := os.ReadFile(key); err != nil || string(b) != "tskey-auth-MARKER" {
		t.Errorf("key file: %q %v", b, err)
	}
	if st, err := os.Stat(key); err != nil || st.Mode() != 0o600 {
		t.Errorf("key file mode: %v %v", st.Mode(), err)
	}
	if st, err := os.Stat(f.state + "/nodes/ctl/tailscale"); err != nil || st.Mode() != fs.ModeDir|0o700 {
		t.Errorf("tailscale state: %v %v", st.Mode(), err)
	}
	sp := f.engine.Ran[0]
	if !slices.Equal(sp.DNS, []string{"10.21.1.2", "1.1.1.1", "9.9.9.9"}) || !slices.Equal(sp.CapAdd, []string{"NET_ADMIN", "NET_RAW"}) ||
		!slices.Equal(sp.Devices, []string{"/dev/net/tun"}) || !reflect.DeepEqual(sp.Sysctls, map[string]string{"net.ipv4.ip_forward": "1"}) {
		t.Errorf("%+v", sp)
	}
	if !slices.Equal(sp.Ports, []docker.Port{{HostPort: "2222", Port: "22/tcp"}, {HostIP: "192.168.1.10", HostPort: "41641", Port: "41641/udp"}}) {
		t.Errorf("ports: %+v", sp.Ports)
	}
	if want := []string{
		"SSH_USER=admin", "SSH_SUDO=1", "KHAOS_HOST=1", "SSH_EXPORT_ENV=KHAOS_HOST",
		"KHAOS_PREFIX=10.20", "CTRL_PREFIX=10.21", "TS_MODE=gateway", "TS_HOSTNAME=ctl-h1", "TS_SSH=0", "KHAOS_WG_PORT=51820",
		"TS_ROUTES=10.21.1.0/24", "TS_PORT=41641", "TS_LAN_ENDPOINT=192.168.1.10:41641", "TS_AUTHKEY_FILE=/run/secrets/ts-authkey",
	}; !slices.Equal(sp.Env, want) {
		t.Errorf("env (no proxy: direct):\n%q\nwant\n%q", sp.Env, want)
	}
	if want := []docker.Mount{
		{Source: f.state + "/nodes/ctl/hostkeys", Target: "/etc/ssh/keys"},
		{Source: f.state + "/nodes/ctl/authorized_keys", Target: "/etc/ssh/authorized_keys", ReadOnly: true},
		{Source: f.state + "/nodes/ctl/tailscale", Target: "/var/lib/tailscale"},
		{Source: key, Target: "/run/secrets/ts-authkey", ReadOnly: true},
	}; !slices.Equal(sp.Mounts, want) {
		t.Errorf("mounts: %+v", sp.Mounts)
	}
	if sp.Labels[model.LabelTailscale] != "1" || sp.Labels[model.LabelCtlConfig] != "267d88e8da9ed978" {
		t.Errorf("labels: %v", sp.Labels)
	}
	for _, c := range f.ui.Calls() {
		if strings.Contains(c.Text, "MARKER") || strings.Contains(fmt.Sprint(sp), "MARKER") {
			t.Errorf("the key shown: %q", c.Text)
		}
	}
	if w := f.ui.Texts(uitest.Warn); w != nil {
		t.Errorf("direct: no warning, %q", w)
	}

	// through the proxy: a warning, its settings, no public resolvers; the key file kept
	f = setup(t)
	s = plain()
	s.Tailscale = "1"
	if err := f.write("nodes/ctl/ts-authkey", "K"); err != nil {
		t.Fatal(err)
	}
	if err := f.c.Start(context.Background(), s, StartSpec{Keys: []string{"k"}}); err != nil {
		t.Fatal(err)
	}
	sp = f.engine.Ran[0]
	if !slices.Equal(sp.DNS, []string{"10.21.1.2"}) || !slices.Contains(sp.Env, "HTTPS_PROXY=http://10.20.0.10:3128") || sp.Ports != nil ||
		!slices.Contains(sp.Env, "TS_AUTHKEY_FILE=/run/secrets/ts-authkey") {
		t.Errorf("%+v", sp)
	}
	if w := f.ui.Texts(uitest.Warn); !slices.Equal(w, []string{"Tailscale will go through http://10.20.0.10:3128: works, but all traffic is relayed (slower) — CONTROLLER_INTERNET=1 connects it directly"}) {
		t.Errorf("%q", w)
	}
}

func ctl(state, config string, labels ...string) docker.Container {
	l := map[string]string{model.LabelNode: model.KindController, model.LabelSSHUser: "admin", model.LabelCtlConfig: config}
	for i := 0; i+1 < len(labels); i += 2 {
		l[labels[i]] = labels[i+1]
	}
	return docker.Container{Name: "ctl", State: state, Labels: l, IPs: map[string]string{"khaos-controller": "10.21.1.3"}}
}

func TestStartKept(t *testing.T) {
	ctx := context.Background()
	f := setup(t, ctl("running", "72374c65e1ef8811"))
	if err := f.c.Start(ctx, plain(), StartSpec{}); err != nil {
		t.Fatal(err)
	}
	if len(f.engine.Ran)+len(f.engine.Removed)+len(f.engine.Started) != 0 || !slices.Equal(f.calls, []string{"info"}) {
		t.Errorf("changed: %+v %q", f.engine, f.calls)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{"ctl is up to date"}) {
		t.Errorf("%q", l)
	}
	// new keys for the one there; stopped: started
	f = setup(t, ctl("exited", "72374c65e1ef8811"))
	if err := f.c.Start(ctx, plain(), StartSpec{Keys: []string{"a", "b"}, From: "10.0.0.0/8"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.engine.Started, []string{"ctl"}) || len(f.engine.Ran) != 0 || !slices.Equal(f.calls, []string{`write admin ["a" "b"] 10.0.0.0/8`, "info"}) {
		t.Errorf("%+v %q", f.engine.Started, f.calls)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{"ctl: 2 key(s) for admin (active immediately)", "starting ctl"}) {
		t.Errorf("%q", l)
	}
}

func TestStartRecreated(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		config  string
		replace bool
		why     string
	}{
		{"0000000000000000", false, "recreating ctl (its settings or image changed)"},
		{"72374c65e1ef8811", true, "recreating ctl (--replace)"},
	} {
		f := setup(t, ctl("running", c.config))
		if err := f.c.Start(ctx, plain(), StartSpec{Replace: c.replace}); err != nil {
			t.Fatal(err)
		}
		if len(f.engine.Removed) != 1 || len(f.engine.Ran) != 1 || f.ui.Texts(uitest.Log)[0] != c.why {
			t.Errorf("%+v %q", f.engine.Removed, f.ui.Texts(uitest.Log))
		}
		if !slices.Equal(f.calls, []string{"prepare admin [] ", "started", "info"}) {
			t.Errorf("%q", f.calls)
		}
	}
}

func TestStartRefused(t *testing.T) {
	ctx := context.Background()
	stray := docker.Container{Name: "stray", IPs: map[string]string{"khaos-controller": ""}}
	for _, c := range []struct {
		name string
		prep func(*fixture, *Settings)
		want string
	}{
		{"bad settings", func(_ *fixture, s *Settings) { s.Sudo = "x" }, "CONTROLLER_SUDO must be 0 or 1, got 'x'"},
		{"ts-port without the address", func(_ *fixture, s *Settings) { *s = gateway(); s.TSAddr = "" }, "--ts-port needs --ts-addr (the host's LAN address, found on the host)"},
		{"no network", func(f *fixture, _ *Settings) { f.engine.Networks = nil }, "network 'khaos-controller' missing"},
		{"no image", func(_ *fixture, s *Settings) { s.Image = "nope:1" }, "image 'nope:1' not found"},
		{"strays", func(f *fixture, _ *Settings) {
			f.engine.All = append(f.engine.All, stray, docker.Container{Name: "b2", IPs: map[string]string{"khaos-controller": "10.21.1.9"}})
		}, "other containers on the controller network: b2 stray — a host has exactly one controller (ctl); remove them first"},
		{
			"not ours", func(f *fixture, _ *Settings) { f.engine.All[0].Labels[model.LabelNode] = model.KindKhaos },
			"a container named ctl exists and isn't the controller — remove it first",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t, ctl("running", "0000000000000000"))
			s := plain()
			c.prep(f, &s)
			if err := f.c.Start(ctx, s, StartSpec{Keys: []string{"k"}, TSKey: model.NewSecret("K")}); what(err) != c.want {
				t.Errorf("%v, want %q", err, c.want)
			}
			if len(f.engine.Ran)+len(f.engine.Removed) != 0 || f.calls != nil {
				t.Errorf("changed: %+v %q", f.engine, f.calls)
			}
		})
	}
}

func TestStop(t *testing.T) {
	ctx := context.Background()
	f := setup(t, ctl("running", "x"), docker.Container{Name: "web", Labels: map[string]string{model.LabelNode: model.KindKhaos}},
		docker.Container{Name: "api", Labels: map[string]string{model.LabelNode: model.KindKhaos}})
	if err := f.c.Stop(ctx, false); what(err) != "khaos nodes still exist (api web) — a host with khaos nodes keeps its controller; remove them first" {
		t.Errorf("%v", err)
	}
	if len(f.engine.Removed) != 0 || f.calls != nil {
		t.Error("changed")
	}
	f = setup(t, ctl("running", "x"))
	if err := f.write("nodes/ctl/hostkeys/k", "x"); err != nil {
		t.Fatal(err)
	}
	if err := f.c.Stop(ctx, false); err != nil {
		t.Fatal(err)
	}
	if len(f.engine.All) != 0 || !slices.Equal(f.calls, []string{"dns"}) || !exists(f.state+"/nodes/ctl/hostkeys/k") {
		t.Errorf("%+v %q", f.engine.All, f.calls)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{"stopping the controller ctl (keys kept; 'controller start' brings it back)"}) {
		t.Errorf("%q", l)
	}
	// gone already: a warning; --purge deletes its folder
	if err := f.c.Stop(ctx, true); err != nil {
		t.Fatal(err)
	}
	if exists(f.state + "/nodes/ctl") {
		t.Error("purge kept the folder")
	}
	if w := f.ui.Texts(uitest.Warn); !slices.Equal(w, []string{"no controller (ctl) on this host"}) {
		t.Errorf("%q", w)
	}
	if l := f.ui.Texts(uitest.Log); l[len(l)-1] != "deleting "+f.state+"/nodes/ctl (keys, host key, Tailscale state)" {
		t.Errorf("%q", l)
	}
	f = setup(t, ctl("running", "x"))
	if err := f.c.Stop(ctx, true); err != nil || len(f.engine.All) != 0 {
		t.Errorf("purge, no folder: %v", err)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{"stopping the controller ctl (--purge: keys go too)"}) {
		t.Errorf("%q", l)
	}
	f = setup(t, docker.Container{Name: "ctl", Labels: map[string]string{model.LabelNode: model.KindProxy}})
	if err := f.c.Stop(ctx, true); what(err) != "ctl isn't the controller; not touching it" || len(f.engine.All) != 1 {
		t.Errorf("%v", err)
	}
}
