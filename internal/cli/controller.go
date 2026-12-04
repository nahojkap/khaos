package cli

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"regexp"
	"strings"

	"github.com/nahojkap/khaos/internal/conf"
	"github.com/nahojkap/khaos/internal/controller"
	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/gate"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/node"
	"github.com/nahojkap/khaos/internal/util"
)

var subnetRE4 = regexp.MustCompile(`\A[0-9]{1,3}(\.[0-9]{1,3}){3}/[0-9]{1,2}\z`)

// scalar is a setting of khaos.conf as the scripts have it: def only if it isn't set
// at all (CONTROLLER_PUBLISH="" is empty, not the default).
func scalar(cf *conf.Conf, name, def string) string {
	if v, ok := cf.Scalar(name); ok {
		return v
	}
	return def
}

// network is what the controller's settings are checked against, from khaos.conf.
func ctlNetwork(cf *conf.Conf, stateDir string) (controller.Network, error) {
	var n controller.Network
	var err error
	if n.KhaosPrefix, err = confValue(cf, "KHAOS_PREFIX", "10.20", prefixRE); err != nil {
		return n, err
	}
	if n.CtrlPrefix, err = confValue(cf, "CTRL_PREFIX", "10.21", prefixRE); err != nil {
		return n, err
	}
	if n.EdgeSubnet, err = confValue(cf, "EDGE_SUBNET", "10.20.0.0/24", subnetRE4); err != nil {
		return n, err
	}
	ps, err := peers(cf, stateDir)
	n.Peers = len(ps) > 0
	return n, err
}

// ctl is the host's controller, from the host's settings (cf, stateDir), with nodes for
// what it shares with them.
func (a *App) ctl(cf *conf.Conf, stateDir string, n *node.Nodes) (*controller.Controller, error) {
	host, err := hostOf(cf)
	if err != nil {
		return nil, err
	}
	nw, err := ctlNetwork(cf, stateDir)
	if err != nil {
		return nil, err
	}
	c := &controller.Controller{Network: nw, StateDir: stateDir, Host: host, Manager: "nodemgr", UI: a.UI, Now: a.Now}
	if c.CtrlNet, err = confValue(cf, "CTRL_NET", "khaos-controller", netRE); err != nil {
		return nil, err
	}
	if c.Domain, err = confValue(cf, "DNS_DOMAIN", "khaos.internal", domainRE); err != nil {
		return nil, err
	}
	if c.DNSContainer, err = confValue(cf, "DNS_CONTAINER", "khaos-coredns", netRE); err != nil {
		return nil, err
	}
	if c.Docker, err = a.Docker(); err != nil {
		return nil, docker.Explain("can't use Docker", err)
	}
	if n == nil {
		return c, nil
	}
	n.DNSContainer = c.DNSContainer
	name, _ := model.ParseNodeName(controller.Name)
	c.PrepareKeys = func(user string, keys []string, from string) error { return n.PrepareKeys(name, user, keys, from) }
	c.WriteKeys = func(user string, keys []string, from string) error {
		return n.WriteKeys(name, user, node.KeysChange{Keys: keys, From: from})
	}
	c.Started = func(ctx context.Context) error { return n.Started(ctx, controller.Name) }
	c.Info = func(ctx context.Context) error { return n.Info(ctx, name, false) }
	c.RefreshDNS = a.RefreshDNS
	return c, nil
}

// inManager is the controller as the node manager has it, for start and stop.
func inManager(in *Input) (*controller.Controller, error) {
	n, err := nodes(in)
	if err != nil {
		return nil, err
	}
	return in.App.ctl(in.Request.Conf, in.Request.StateDir, n)
}

// controllerOptions are the settings 'controller start' takes: khaos-nodes.sh on the host
// reads them from khaos.conf and gives each one.
var controllerOptions = []Option{
	{"--user", "NAME", "its login user (default admin)"},
	{"--sudo", "0|1", "passwordless sudo for it (CONTROLLER_SUDO)"},
	{"--tailscale", "0|1", "the host's Tailscale gateway (CONTROLLER_TAILSCALE)"},
	{"--ts-routes", "ROUTES", "controller subnets it advertises (CONTROLLER_TS_ROUTES)"},
	{"--ts-ssh", "0|1", "Tailscale SSH (CONTROLLER_TS_SSH)"},
	{"--ts-dns", "SERVERS", "resolvers with direct internet (TS_GATEWAY_DNS)"},
	{"--wg-port", "PORT", "the host's WireGuard port, relayed (WG_PORT)"},
	{"--ts-port", "PORT", "tailscaled's UDP port on the LAN (CONTROLLER_TS_PORT)"},
	{"--ts-addr", "ADDR", "the host's LAN address for --ts-port"},
	{"--internet", "0|1", "direct internet (CONTROLLER_INTERNET)"},
	{"--publish", "PORT", "its SSH on this host port (CONTROLLER_PUBLISH)"},
	{"--proxy", "URL", "its HTTP(S) proxy (default NODE_PROXY)"},
	{"--image", "IMAGE", "its image (default CONTROLLER_IMAGE)"},
}

func runControllerStart(ctx context.Context, in *Input) error {
	for _, o := range []string{"--key-file", "--github"} {
		if _, ok := in.Options[o]; ok {
			return usage("controller start", in, errors.New(o+" is read where you run khaos, not in the node manager"))
		}
	}
	cf := in.Request.Conf
	opt := func(name, def string) string {
		if v, ok := in.Options[name]; ok {
			return v
		}
		return def
	}
	img, err := confValue(cf, "CONTROLLER_IMAGE", "khaos-controller:latest", model.ImageRE)
	if err != nil {
		return err
	}
	s := controller.Settings{
		User: opt("--user", "admin"), Sudo: opt("--sudo", "1"), Tailscale: opt("--tailscale", "0"),
		TSRoutes: opt("--ts-routes", ""), TSSSH: opt("--ts-ssh", "0"),
		TSDNS: opt("--ts-dns", scalar(cf, "TS_GATEWAY_DNS", "1.1.1.1 9.9.9.9")), WGPort: opt("--wg-port", "51820"),
		TSPort: opt("--ts-port", ""), TSAddr: opt("--ts-addr", ""), Internet: opt("--internet", "0"),
		Publish: opt("--publish", ""), Proxy: opt("--proxy", ""), Image: opt("--image", img),
	}
	if !model.ImageRE.MatchString(s.Image) {
		return usage("controller start", in, errors.New("--image: '"+util.Printable(s.Image)+"' isn't an image reference"))
	}
	if s.Proxy != "" && !model.ProxyRE.MatchString(s.Proxy) {
		return usage("controller start", in, errors.New("--proxy: '"+util.Printable(s.Proxy)+"' isn't an http:// proxy URL"))
	}
	if strings.ContainsFunc(s.TSDNS, func(r rune) bool { return !strings.ContainsRune("0123456789abcdef.: ", r) }) {
		return usage("controller start", in, errors.New("--ts-dns: '"+util.Printable(s.TSDNS)+"' isn't a list of addresses"))
	}
	sp := controller.StartSpec{TSKey: in.Request.Secrets[gate.EnvTSAuthKey]}
	_, sp.Replace = in.Options["--replace"]
	for _, text := range in.All["--key"] {
		keys, err := model.ParseKeys(text)
		if err != nil {
			return usage("controller start", in, err)
		}
		sp.Keys = append(sp.Keys, keys...)
	}
	if f, ok := in.Options["--from"]; ok {
		if sp.From, err = model.ParseFrom(f); err != nil {
			return usage("controller start", in, err)
		}
	}
	c, err := inManager(in)
	if err != nil {
		return err
	}
	return c.Start(ctx, s, sp)
}

func runControllerStop(ctx context.Context, in *Input) error {
	c, err := inManager(in)
	if err != nil {
		return err
	}
	_, purge := in.Options["--purge"]
	return c.Stop(ctx, purge)
}

// runControllerStatus is on the host: khaos.conf as it is now, against the controller.
func runControllerStatus(ctx context.Context, in *Input) error {
	a := in.App
	h, err := a.host("controller status")
	if err != nil {
		return err
	}
	c, err := a.ctl(h.conf, h.stateDir, nil)
	if err != nil {
		return err
	}
	cf := h.conf
	c.Color, c.Firewall = a.OutColor, a.Firewall
	if c.Gateways, err = gateways(cf, h.stateDir, h.id); err != nil {
		return err
	}
	s := controller.Settings{
		User: scalar(cf, "CONTROLLER_USER", "admin"), Sudo: scalar(cf, "CONTROLLER_SUDO", "1"),
		Tailscale: scalar(cf, "CONTROLLER_TAILSCALE", "0"), TSRoutes: scalar(cf, "CONTROLLER_TS_ROUTES", ""),
		TSSSH: scalar(cf, "CONTROLLER_TS_SSH", "0"), TSDNS: scalar(cf, "TS_GATEWAY_DNS", "1.1.1.1 9.9.9.9"),
		WGPort: scalar(cf, "WG_PORT", "51820"), TSPort: scalar(cf, "CONTROLLER_TS_PORT", ""),
		Internet: scalar(cf, "CONTROLLER_INTERNET", "0"), Publish: scalar(cf, "CONTROLLER_PUBLISH", ""),
		Proxy: scalar(cf, "NODE_PROXY", ""), Image: scalar(cf, "CONTROLLER_IMAGE", "khaos-controller:latest"),
	}
	if s.TSPort != "" {
		s.TSAddr = scalar(cf, "CONTROLLER_TS_ADDR", "")
		if s.TSAddr == "" {
			s.TSAddr = a.LANAddr(ctx)
		}
	}
	return c.Status(ctx, s, scalar(cf, "TS_AUTHKEY", "") != "")
}

// hostPath is the PATH for the host's own tools (ip, iptables).
const hostPath = "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// lanAddr is the address of the host's default route ('ip -4 route get 1.1.1.1”s src):
// the LAN address CONTROLLER_TS_PORT is published on without CONTROLLER_TS_ADDR. "" if
// there's none.
func lanAddr(ctx context.Context) string {
	cmd := exec.CommandContext(ctx, "ip", "-4", "route", "get", "1.1.1.1")
	cmd.Env = []string{hostPath}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	f := strings.Fields(string(out))
	for i, w := range f {
		if w == "src" && i+1 < len(f) {
			return f[i+1]
		}
	}
	return ""
}

// firewall is the host's KHAOS-FWD chain ('iptables -S').
func firewall(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, "iptables", "-S", "KHAOS-FWD")
	cmd.Env = []string{hostPath}
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}
