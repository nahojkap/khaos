package controller

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/report"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/util"
)

// Status says whether the controller runs and is current: its container, whether it was
// made from s (khaos.conf as it is now; TSAddr the address CONTROLLER_TS_PORT would be
// published on), its login; as a Tailscale gateway, the tailnet as it sees it, its LAN
// port, and the tunnel it relays. confKey: khaos.conf has a TS_AUTHKEY. An error if
// anything is broken (the xx lines). It reads Docker only: it works while the node
// manager is down.
func (c *Controller) Status(ctx context.Context, s Settings, confKey bool) error {
	r := &report.Report{UI: c.UI, Color: c.Color}
	c.UI.Printf("controller %s (host %s, %s)\n", Name, c.Host, c.IP())
	ctl, err := c.Docker.Container(ctx, Name)
	switch {
	case errors.Is(err, docker.ErrNotFound):
		r.Line(report.Bad, "container", "none — sudo khaos controller start")
		return done(r)
	case err != nil:
		return docker.Explain("can't look at "+Name, err)
	case ctl.Labels[model.LabelNode] != model.KindController:
		r.Line(report.Bad, "container", "%s exists, but isn't the controller", Name)
		return done(r)
	}
	up := r.Container(ctl)
	c.settings(ctx, r, ctl, s, confKey)

	user := util.Printable(ctl.Labels[model.LabelSSHUser])
	b, _ := store.Read(c.dir("authorized_keys", ctl.Labels[model.LabelSSHUser]))
	keys, pub := lines(string(b)), ""
	if len(ctl.SSHPorts) > 0 {
		pub = "; published on host port " + ctl.SSHPorts[0]
	}
	if keys > 0 {
		r.Line(report.OK, "ssh", "%s, %d key(s)%s", user, keys, pub)
	} else {
		r.Line(report.Warn, "ssh", "no keys for %s: nobody can log in — controller start --key-file <key.pub>", user)
	}
	switch {
	case ctl.Labels[model.LabelTailscale] != "1":
		r.Line(report.OK, "tailscale", "off (not a gateway)")
		return done(r)
	case !up:
		r.Line(report.Bad, "tailscale", "down with the container")
		return done(r)
	}
	c.tailnet(r, c.ask(ctx, "tailscale status --json"))
	c.lan(ctx, r, ctl)
	if len(c.Gateways) == 0 {
		return done(r)
	}
	// the tunnel to the other hosts runs through it
	dst := fmt.Sprintf("--to-destination %s.%s.1:%s", c.CtrlPrefix, c.Host, s.wgPort())
	if strings.Contains(c.ask(ctx, "iptables -t nat -S KHAOS-TS-PRE"), dst) {
		r.Line(report.OK, "relay", "the tunnel (udp/%s) to this host", s.wgPort())
	} else {
		r.Line(report.Bad, "relay", "doesn't relay the tunnel (udp/%s) — controller start (needs /dev/net/tun)", s.wgPort())
	}
	return done(r)
}

func done(r *report.Report) error {
	if r.Broken {
		return &errs.Error{What: "the controller isn't all right: the xx lines"}
	}
	return nil
}

// settings is whether ctl was made from s: what 'controller start' would make of it now,
// against its label.
func (c *Controller) settings(ctx context.Context, r *report.Report, ctl docker.Container, s Settings, confKey bool) {
	if err := c.Check(s); err != nil {
		var e *errs.Error
		if errors.As(err, &e) {
			err = errors.New(e.What)
		}
		r.Line(report.Bad, "settings", "khaos.conf: %s", err)
		return
	}
	if c.Release != "" {
		r.Line(report.Warn, "image", "CONTROLLER_IMAGE in khaos.conf: %s, not this release's %s (development only)", s.Image, c.Release)
	}
	img, err := c.Docker.Image(ctx, s.Image)
	if err != nil {
		r.Line(report.Warn, "settings", "%s isn't on this host — 'controller start' needs it", s.Image)
		return
	}
	ts := s.Tailscale == "1"
	if ts && s.Internet == "1" {
		s.Proxy = ""
	}
	hasKey := ts && (exists(c.dir("ts-authkey")) || confKey)
	if config(img.ID, c.IP(), s, hasKey) == ctl.Labels[model.LabelCtlConfig] {
		r.Line(report.OK, "settings", "as in khaos.conf, on the current %s", s.Image)
	} else {
		r.Line(report.Warn, "settings", "khaos.conf (CONTROLLER_*, NODE_PROXY, WG_PORT), the host's LAN address or %s changed since it was made — controller start", s.Image)
	}
}

// ask is what a command in ctl writes; "" if it fails.
func (c *Controller) ask(ctx context.Context, script string) string {
	var out bytes.Buffer
	if code, err := c.Docker.Exec(ctx, Name, docker.Exec{Argv: []string{"sh", "-c", script + " 2>/dev/null"}, Stdout: &out}); err != nil || code != 0 {
		return ""
	}
	return out.String()
}

// tsStatus is what khaos reads of 'tailscale status --json'.
type tsStatus struct {
	BackendState string
	AuthURL      string
	Self         *tsPeer
	Peer         map[string]tsPeer
}

type tsPeer struct {
	HostName      string
	DNSName       string
	TailscaleIPs  []string
	PrimaryRoutes []string
	Online        bool
	Active        bool
	CurAddr       string
	Relay         string
}

func (p tsPeer) ip() string {
	if len(p.TailscaleIPs) == 0 {
		return ""
	}
	return p.TailscaleIPs[0]
}

// name is the peer's MagicDNS name (its first label), else its host name.
func (p tsPeer) name() string {
	if d, _, _ := strings.Cut(p.DNSName, "."); d != "" {
		return d
	}
	return p.HostName
}

// tailnet is the tailnet as ctl's tailscaled sees it (its JSON status; "" for none): its
// login and routes, and one line per WireGuard peer's gateway, found by its tailnet
// address (the peer line's endpoint), not by its name.
func (c *Controller) tailnet(r *report.Report, status string) {
	var st tsStatus
	if err := json.Unmarshal([]byte(status), &st); err != nil {
		r.Line(report.Bad, "tailscale", "no answer from tailscaled — docker logs %s", Name)
		st = tsStatus{}
	} else {
		self := st.Self
		if self == nil {
			self = &tsPeer{}
		}
		switch st.BackendState {
		case "Running":
			r.Line(report.OK, "tailscale", "%s as %s", util.Printable(self.ip()), util.Printable(self.HostName))
			if len(self.PrimaryRoutes) > 0 {
				r.Line(report.OK, "routes", "%s (approved)", util.Printable(strings.Join(self.PrimaryRoutes, " ")))
			} else {
				r.Line(report.Warn, "routes", "the controller subnet isn't approved yet: remote clients can't reach it — approve it in the Tailscale admin console")
			}
		case "NeedsLogin":
			r.Line(report.Bad, "tailscale", "not logged in — %s", cmp.Or(util.Printable(st.AuthURL), "the login URL is in: docker logs "+Name))
		default:
			r.Line(report.Bad, "tailscale", "%s — docker logs %s", cmp.Or(util.Printable(st.BackendState), "no answer from tailscaled"), Name)
		}
	}
	byIP := map[string]tsPeer{}
	for _, k := range slices.Sorted(maps.Keys(st.Peer)) {
		if p := st.Peer[k]; p.ip() != "" {
			byIP[p.ip()] = p
		}
	}
	ids := slices.SortedFunc(maps.Keys(c.Gateways), func(a, b model.HostID) int {
		x, y := a.String(), b.String()
		return cmp.Or(cmp.Compare(len(x), len(y)), strings.Compare(x, y)) // as numbers
	})
	for _, id := range ids {
		ip := c.Gateways[id]
		what := "host " + id.String()
		p, ok := byIP[ip]
		if !ok {
			// every WireGuard peer's gateway must be on the tailnet: the tunnel runs through it
			r.Line(report.Bad, what, "its gateway %s (its peer line's endpoint) isn't on this tailnet — logged out? re-registered with a new address (then a new 'wg-keys' line)? ACLs?", ip)
			continue
		}
		who := Name + "-h" + id.String()
		if n := p.name(); n != who {
			who += fmt.Sprintf(" (named '%s' on the tailnet, not %s-h%s)", util.Printable(n), Name, id)
		}
		cur := util.Printable(p.CurAddr)
		switch {
		case !p.Online:
			r.Line(report.Warn, what, "%s %s: offline (that host's controller is down or logged out)", who, ip)
		case strings.HasPrefix(p.CurAddr, c.CtrlPrefix+"."):
			r.Line(report.Bad, what, "%s %s: direct to %s — through the khaos tunnel, inside itself (a loop: tailscaled and WireGuard busy) — khaos-setup.sh apply on both hosts", who, ip, cur)
		case p.CurAddr != "":
			r.Line(report.OK, what, "%s %s: online, direct to %s", who, ip, cur)
		case p.Active && p.Relay != "":
			r.Line(report.Warn, what, "%s %s: online, through Tailscale's relay (%s): works, but slower — no direct UDP path (tailscale netcheck on both hosts)", who, ip, util.Printable(p.Relay))
		default:
			r.Line(report.OK, what, "%s %s: online, idle", who, ip)
		}
	}
}

// lan is ctl's Tailscale port on the host's LAN address, as it was started: published by
// Docker, and let in by the host's firewall.
func (c *Controller) lan(ctx context.Context, r *report.Report, ctl docker.Container) {
	ep := ""
	for _, e := range ctl.Env {
		if v, ok := strings.CutPrefix(e, "TS_LAN_ENDPOINT="); ok {
			ep = v
		}
	}
	if ep == "" {
		return
	}
	p := ep[strings.LastIndex(ep, ":")+1:]
	pub := ""
	if ps := ctl.Published[p+"/udp"]; len(ps) > 0 {
		pub = ps[0]
	}
	if pub != ep {
		r.Line(report.Bad, "lan", "%s isn't forwarded to it (Docker publishes: %s) — controller start", ep, cmp.Or(pub, "nothing"))
		return
	}
	rules, err := c.Firewall(ctx)
	ok := false
	for _, l := range strings.Split(rules, "\n") {
		if err == nil && strings.Contains(l, "-d "+c.IP()+"/32 ") && strings.Contains(l, "-p udp ") &&
			strings.Contains(l, "--dport "+p+" ") && strings.Contains(l, "DNAT") && strings.HasSuffix(l, " -j ACCEPT") {
			ok = true
		}
	}
	if !ok {
		r.Line(report.Bad, "lan", "the firewall doesn't let %s in — khaos-setup.sh apply", ep)
		return
	}
	r.Line(report.OK, "lan", "offers %s to the tailnet: a direct path for gateways on the same LAN", ep)
}
