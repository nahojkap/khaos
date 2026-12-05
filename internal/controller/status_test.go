package controller

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/report"
	"github.com/nahojkap/khaos/internal/ui/uitest"
)

// running is a current controller, as 'controller start' made it from plain(), with a key.
func running(t *testing.T) *fixture {
	t.Helper()
	c := ctl("running", "72374c65e1ef8811")
	c.Image, c.StartedAt = imageID, time.Date(2026, 1, 2, 3, 4, 0, 0, time.Local)
	f := setup(t, c)
	if err := f.write("nodes/ctl/authorized_keys/admin", "ssh-ed25519 A\n"); err != nil {
		t.Fatal(err)
	}
	return f
}

func has(t *testing.T, out, re string) {
	t.Helper()
	if !regexp.MustCompile(`(?m)^` + re + `$`).MatchString(out) {
		t.Errorf("no line %q in:\n%s", re, out)
	}
}

func status(t *testing.T, f *fixture, s Settings) (string, error) {
	t.Helper()
	err := f.c.Status(context.Background(), s, false)
	return f.ui.Stdout(), err
}

const broken = "the controller isn't all right: the xx lines"

func TestStatusPlain(t *testing.T) {
	f := running(t)
	out, err := status(t, f, plain())
	if err != nil {
		t.Fatal(err)
	}
	want := "controller ctl (host 1, 10.21.1.3)\n" +
		"  ok container  running since 2026-01-02 03:04, restarts: 0\n" +
		"  ok settings   as in khaos.conf, on the current khaos-controller:latest\n" +
		"  ok ssh        admin, 1 key(s)\n" +
		"  ok tailscale  off (not a gateway)\n"
	if out != want {
		t.Errorf("%s\nwant\n%s", out, want)
	}
}

func TestStatusSettings(t *testing.T) {
	f := running(t)
	s := plain()
	s.Publish = "2222"
	f.engine.All[0].SSHPorts = []string{"2200"}
	out, err := status(t, f, s)
	if err != nil {
		t.Errorf("a warning only: %v", err)
	}
	has(t, out, `  !! settings   khaos.conf \(CONTROLLER_\*, NODE_PROXY, WG_PORT\), the host's LAN address or khaos-controller:latest changed since it was made — controller start`)
	has(t, out, `  ok ssh        admin, 1 key\(s\); published on host port 2200`)

	f = running(t)
	s = plain()
	s.Sudo = "yes"
	if out, err := status(t, f, s); err == nil || !strings.Contains(out, "  xx settings   khaos.conf: CONTROLLER_SUDO must be 0 or 1, got 'yes'\n") {
		t.Errorf("%v\n%s", err, out)
	}
	f = running(t)
	f.c.Peers = true
	out, _ = status(t, f, plain())
	has(t, out, `  xx settings   khaos.conf: this host has WireGuard peers, so its controller must be a Tailscale gateway.*`)

	f = running(t)
	delete(f.engine.Images, "khaos-controller:latest")
	out, _ = status(t, f, plain())
	has(t, out, `  !! settings   khaos-controller:latest isn't on this host — 'controller start' needs it`)

	// a gateway: its key, in khaos.conf or the key file, is part of what it's made from
	f = running(t)
	f.engine.All[0].Labels[model.LabelCtlConfig] = "267d88e8da9ed978" // made with a key
	_ = f.c.Status(context.Background(), gateway(), true)
	has(t, f.ui.Stdout(), `  ok settings   as in khaos.conf, on the current khaos-controller:latest`)
	f = running(t)
	f.engine.All[0].Labels[model.LabelCtlConfig] = "267d88e8da9ed978"
	_ = f.c.Status(context.Background(), gateway(), false)
	has(t, f.ui.Stdout(), `  !! settings   khaos.conf .*`)
}

func TestStatusBroken(t *testing.T) {
	for _, c := range []struct {
		name string
		prep func(*fixture)
		line string
	}{
		{"none", func(f *fixture) { f.engine.All = nil }, `  xx container  none — sudo khaos controller start`},
		{"not ours", func(f *fixture) { f.engine.All[0].Labels[model.LabelNode] = model.KindKhaos }, `  xx container  ctl exists, but isn't the controller`},
		{"exited", func(f *fixture) { f.engine.All[0].State, f.engine.All[0].ExitCode = "exited", 1 }, `  xx container  exited \(code 1\), restarts: 0 — docker logs ctl`},
		{"down gateway", func(f *fixture) {
			f.engine.All[0].State, f.engine.All[0].Labels[model.LabelTailscale] = "exited", "1"
		}, `  xx tailscale  down with the container`},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := running(t)
			c.prep(f)
			out, err := status(t, f, plain())
			if what(err) != broken {
				t.Errorf("%v", err)
			}
			has(t, out, c.line)
		})
	}
	f := running(t)
	if err := f.write("nodes/ctl/authorized_keys/admin", ""); err != nil {
		t.Fatal(err)
	}
	out, err := status(t, f, plain())
	if err != nil {
		t.Errorf("no keys: a warning, %v", err)
	}
	has(t, out, `  !! ssh        no keys for admin: nobody can log in — controller start --key-file <key.pub>`)
	f.engine.Err = errors.New("down")
	if _, err := status(t, f, plain()); what(err) != "can't look at ctl" {
		t.Errorf("%v", err)
	}
}

// A gateway: the tailnet from its tailscaled, its LAN port and the tunnel it relays.
func TestStatusGateway(t *testing.T) {
	f := running(t)
	c := &f.engine.All[0]
	c.Labels[model.LabelTailscale] = "1"
	c.Env = []string{"TS_LAN_ENDPOINT=192.168.1.10:41641"}
	c.Published = map[string][]string{"41641/udp": {"192.168.1.10:41641"}}
	h2, _ := model.ParseHostID("2")
	f.c.Gateways = map[model.HostID]string{h2: "100.64.0.2"}
	f.c.Firewall = func(context.Context) (string, error) {
		return "-A KHAOS-FWD -d 10.21.1.3/32 ! -i br-+ -o br-ctrl -p udp -m conntrack --ctstate DNAT -m udp --dport 41641 -j ACCEPT\n", nil
	}
	f.engine.OnExec = func(c dockertest.Call) (string, string, int) {
		switch c.Argv[2] {
		case "tailscale status --json 2>/dev/null":
			return `{"BackendState":"Running","Self":{"HostName":"ctl-h1","TailscaleIPs":["100.64.0.1"],"PrimaryRoutes":["10.21.1.0/24"]},
"Peer":{"k":{"DNSName":"ctl-h2.tail.ts.net.","TailscaleIPs":["100.64.0.2"],"Online":true,"Active":true,"CurAddr":"203.0.113.5:41641"}}}`, "", 0
		case "iptables -t nat -S KHAOS-TS-PRE 2>/dev/null":
			return "-A KHAOS-TS-PRE -p udp --dport 51820 -j DNAT --to-destination 10.21.1.1:51820\n", "", 0
		}
		return "", "", 1
	}
	out, err := status(t, f, plain())
	if err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	for _, l := range []string{
		`  ok tailscale  100\.64\.0\.1 as ctl-h1`,
		`  ok routes     10\.21\.1\.0/24 \(approved\)`,
		`  ok host 2     ctl-h2 100\.64\.0\.2: online, direct to 203\.0\.113\.5:41641`,
		`  ok lan        offers 192\.168\.1\.10:41641 to the tailnet: a direct path for gateways on the same LAN`,
		`  ok relay      the tunnel \(udp/51820\) to this host`,
	} {
		has(t, out, l)
	}
	if !strings.HasSuffix(out, "  ok relay      the tunnel (udp/51820) to this host\n") || strings.Index(out, "lan") < strings.Index(out, "host 2") {
		t.Errorf("order:\n%s", out)
	}

	// the firewall without the rule, Docker publishing another address, no relay
	for _, c := range []struct {
		prep func(*fixture)
		line string
	}{
		{
			func(f *fixture) {
				f.c.Firewall = func(context.Context) (string, error) { return "-A KHAOS-FWD -j DROP\n", nil }
			},
			`  xx lan        the firewall doesn't let 192\.168\.1\.10:41641 in — khaos-setup.sh apply`,
		},
		{
			func(f *fixture) {
				f.c.Firewall = func(context.Context) (string, error) { return "", errors.New("no iptables") }
			},
			`  xx lan        the firewall doesn't let 192\.168\.1\.10:41641 in — khaos-setup.sh apply`,
		},
		{
			func(f *fixture) { f.engine.All[0].Published = nil },
			`  xx lan        192\.168\.1\.10:41641 isn't forwarded to it \(Docker publishes: nothing\) — controller start`,
		},
		{
			func(f *fixture) { f.engine.All[0].Published["41641/udp"] = []string{"0.0.0.0:41641"} },
			`  xx lan        192\.168\.1\.10:41641 isn't forwarded to it \(Docker publishes: 0\.0\.0\.0:41641\) — controller start`,
		},
		{func(f *fixture) {
			on := f.engine.OnExec
			f.engine.OnExec = func(c dockertest.Call) (string, string, int) {
				if strings.HasPrefix(c.Argv[2], "iptables") {
					return "", "", 1
				}
				return on(c)
			}
		}, `  xx relay      doesn't relay the tunnel \(udp/51820\) — controller start \(needs /dev/net/tun\)`},
	} {
		f.ui = &uitest.Recorder{}
		f.c.UI = f.ui
		saved, savedExec, savedPub := f.c.Firewall, f.engine.OnExec, f.engine.All[0].Published
		f.engine.All[0].Published = map[string][]string{"41641/udp": {"192.168.1.10:41641"}}
		c.prep(f)
		out, err := status(t, f, plain())
		if what(err) != broken {
			t.Errorf("%v", err)
		}
		has(t, out, c.line)
		f.c.Firewall, f.engine.OnExec, f.engine.All[0].Published = saved, savedExec, savedPub
	}
}

// tailnet: the lines status.sh had made from made-up tailscaled output, now from its JSON.
func TestTailnet(t *testing.T) {
	ids := func(s ...string) map[model.HostID]string {
		out := map[model.HostID]string{}
		for _, x := range s {
			id, _ := model.ParseHostID(x)
			out[id] = "100.64.0." + x
		}
		return out
	}
	run := func(gws map[model.HostID]string, json string) (string, bool) {
		u := &uitest.Recorder{}
		host, _ := model.ParseHostID("1")
		c := &Controller{Network: network(), Host: host, Gateways: gws}
		r := &report.Report{UI: u}
		c.tailnet(r, json)
		return u.Stdout(), r.Broken
	}
	full := `{"BackendState":"Running","AuthURL":"",
 "Self":{"HostName":"ctl-h1","DNSName":"ctl-h1.tail1.ts.net.","TailscaleIPs":["100.64.0.1","fd7a::1"],"PrimaryRoutes":["10.21.1.0/24"]},
 "Peer":{
  "k2":{"HostName":"ctl","DNSName":"ctl-h2.tail1.ts.net.","TailscaleIPs":["100.64.0.2"],"Online":true,"Active":true,"CurAddr":"203.0.113.5:41641","Relay":"fra"},
  "k3":{"HostName":"ctl-h3","DNSName":"ctl-h3.tail1.ts.net.","TailscaleIPs":["100.64.0.3"],"Online":true,"Active":true,"CurAddr":"10.21.3.3:41641","Relay":"fra"},
  "k4":{"HostName":"ctl-h4","DNSName":"","TailscaleIPs":["100.64.0.4"],"Online":true,"Active":true,"CurAddr":"","Relay":"hel"},
  "k5":{"HostName":"laptop","DNSName":"laptop.tail1.ts.net.","TailscaleIPs":["100.64.0.99"],"Online":true,"Active":true,"CurAddr":"198.51.100.1:41641","Relay":""},
  "k6":{"HostName":"ctl","DNSName":"ctl-h6-1.tail1.ts.net.","TailscaleIPs":["100.64.0.6"],"Online":false,"Active":false},
  "k7":{"HostName":"ctl-h7","TailscaleIPs":["100.64.0.7"],"Online":true,"Active":false,"Relay":"fra"},
  "k8":{"HostName":"x","TailscaleIPs":null}}}`
	out, bad := run(ids("2", "3", "4", "5", "6", "7", "12"), full)
	want := "  ok tailscale  100.64.0.1 as ctl-h1\n" +
		"  ok routes     10.21.1.0/24 (approved)\n" +
		"  ok host 2     ctl-h2 100.64.0.2: online, direct to 203.0.113.5:41641\n" +
		"  xx host 3     ctl-h3 100.64.0.3: direct to 10.21.3.3:41641 — through the khaos tunnel, inside itself (a loop: tailscaled and WireGuard busy) — khaos-setup.sh apply on both hosts\n" +
		"  !! host 4     ctl-h4 100.64.0.4: online, through Tailscale's relay (hel): works, but slower — no direct UDP path (tailscale netcheck on both hosts)\n" +
		"  xx host 5     its gateway 100.64.0.5 (its peer line's endpoint) isn't on this tailnet — logged out? re-registered with a new address (then a new 'wg-keys' line)? ACLs?\n" +
		"  !! host 6     ctl-h6 (named 'ctl-h6-1' on the tailnet, not ctl-h6) 100.64.0.6: offline (that host's controller is down or logged out)\n" +
		"  ok host 7     ctl-h7 100.64.0.7: online, idle\n" +
		"  xx host 12    its gateway 100.64.0.12 (its peer line's endpoint) isn't on this tailnet — logged out? re-registered with a new address (then a new 'wg-keys' line)? ACLs?\n"
	if out != want || !bad {
		t.Errorf("%v\n%s\nwant\n%s", bad, out, want)
	}
	if strings.Contains(out, "laptop") || strings.Contains(out, "100.64.0.99") {
		t.Error("a peer that isn't a gateway of ours")
	}
	for _, c := range []struct {
		json string
		want string
		bad  bool
	}{
		{
			`{"BackendState":"Running","Self":{"HostName":"ctl-h1","TailscaleIPs":["100.64.0.1"]}}`,
			"  ok tailscale  100.64.0.1 as ctl-h1\n  !! routes     the controller subnet isn't approved yet: remote clients can't reach it — approve it in the Tailscale admin console\n", false,
		},
		{`{"BackendState":"NeedsLogin","AuthURL":"https://login.tailscale.com/a/x","Self":null}`, "  xx tailscale  not logged in — https://login.tailscale.com/a/x\n", true},
		{`{"BackendState":"NeedsLogin"}`, "  xx tailscale  not logged in — the login URL is in: docker logs ctl\n", true},
		{`{"BackendState":"Starting"}`, "  xx tailscale  Starting — docker logs ctl\n", true},
		{`{}`, "  xx tailscale  no answer from tailscaled — docker logs ctl\n", true},
		{``, "  xx tailscale  no answer from tailscaled — docker logs ctl\n", true},
		{`not json`, "  xx tailscale  no answer from tailscaled — docker logs ctl\n", true},
		{`{"BackendState":"Run\u001bning"}`, "  xx tailscale  Run\\x1bning — docker logs ctl\n", true},
	} {
		if out, bad := run(nil, c.json); out != c.want || bad != c.bad {
			t.Errorf("%s: %v %q", c.json, bad, out)
		}
	}
}

// The firewall's rules are read only for a LAN port; Docker errors are Docker's.
func TestStatusAsksNothingElse(t *testing.T) {
	f := running(t)
	f.c.Firewall = func(context.Context) (string, error) { t.Error("firewall read"); return "", nil }
	if _, err := status(t, f, plain()); err != nil {
		t.Error(err)
	}
	if len(f.engine.Calls) != 0 {
		t.Errorf("exec in ctl: %+v", f.engine.Calls)
	}
}

// a release build whose khaos.conf names another controller image: said, not broken
func TestStatusOverride(t *testing.T) {
	f := running(t)
	f.c.Release = "ghcr.io/o/khaos-controller@sha256:abc"
	out, err := status(t, f, plain())
	if err != nil {
		t.Fatal(err)
	}
	has(t, out, `^  !! image      CONTROLLER_IMAGE in khaos.conf: khaos-controller:latest, not this release's ghcr.io/o/khaos-controller@sha256:abc \(development only\)$`)
}
