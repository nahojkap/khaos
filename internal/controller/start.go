package controller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/ui"
	"github.com/nahojkap/khaos/internal/util"
	"github.com/nahojkap/khaos/internal/version"
)

// Name is the controller's container and host name: every host's is ctl.
const Name = "ctl"

// Controller is the host's controller, with what it needs of the host.
type Controller struct {
	Network
	// Release is the image a release build of khaos runs, when khaos.conf names another
	// (CONTROLLER_IMAGE: development); "" otherwise. Status says so.
	Release      string
	StateDir     string
	Host         model.HostID
	CtrlNet      string // CTRL_NET
	Domain       string // DNS_DOMAIN
	DNSContainer string // DNS_CONTAINER: CoreDNS, on the controller network too
	Manager      string // the node manager's container, on it too
	Docker       docker.Engine
	UI           ui.UI
	// From package node: its login keys (PrepareKeys; WriteKeys for a ctl kept as it
	// is), waiting until it's up (Started), and it shown (Info).
	PrepareKeys func(user string, keys []string, from string) error
	WriteKeys   func(user string, keys []string, from string) error
	Started     func(ctx context.Context) error
	Info        func(ctx context.Context) error
	RefreshDNS  func(ctx context.Context)
	Now         func() time.Time

	// For status, on the host:
	Color bool
	// Gateways are the WireGuard peers' gateways: their tailnet address (the peer line's
	// endpoint), by host ID; this host's left out.
	Gateways map[model.HostID]string
	// Firewall is the host's KHAOS-FWD chain, as 'iptables -S' prints it.
	Firewall func(ctx context.Context) (string, error)
}

// IP is its address: always .3, also while it's stopped.
func (c *Controller) IP() string { return fmt.Sprintf("%s.%s.3", c.CtrlPrefix, c.Host) }

func (c *Controller) dir(parts ...string) string {
	return filepath.Join(append([]string{c.StateDir, "nodes", Name}, parts...)...)
}

// StartSpec is what 'controller start' was given besides the settings.
type StartSpec struct {
	Keys    []string     // model.ParseKeys's; none keeps those there
	From    string       // model.ParseFrom's, on each new key
	Replace bool         // recreate it, even if nothing changed
	TSKey   model.Secret // a Tailscale auth key to log in with (the gate's, never an argv)
}

// Start creates the controller, or recreates it if its settings or image changed (or
// with Replace); one that's current is started if it's stopped, and gets the new keys.
// Its host key stays, and its keys unless new ones are given.
func (c *Controller) Start(ctx context.Context, s Settings, sp StartSpec) error {
	if err := c.Check(s); err != nil {
		return err
	}
	if s.TSPort != "" && s.TSAddr == "" {
		return &errs.Error{What: "--ts-port needs --ts-addr (the host's LAN address, found on the host)"}
	}
	if err := c.Docker.Network(ctx, c.CtrlNet); errors.Is(err, docker.ErrNotFound) {
		return &errs.Error{What: "network '" + c.CtrlNet + "' missing", Fix: []string{"on the host: sudo khaos-setup.sh up"}}
	} else if err != nil {
		return docker.Explain("can't look at network "+c.CtrlNet, err)
	}
	img, err := docker.Ensure(ctx, c.Docker, s.Image, c.UI.Logf)
	if errors.Is(err, docker.ErrNotFound) {
		return &errs.Error{What: "image '" + s.Image + "' not found", Fix: version.ImageFix(s.Image, "CONTROLLER_IMAGE (or --image)", "build it: make images")}
	} else if err != nil {
		return docker.Explain("can't look at image "+s.Image, err)
	}
	if err := c.strays(ctx); err != nil {
		return err
	}
	// a gateway with direct internet: no proxy, and public resolvers after CoreDNS
	direct := s.Tailscale == "1" && s.Internet == "1"
	if direct {
		s.Proxy = ""
	} else if s.Tailscale == "1" {
		c.UI.Warnf("Tailscale will go through %s: works, but all traffic is relayed (slower) — CONTROLLER_INTERNET=1 connects it directly", s.Proxy)
	}
	keyFile := c.dir("ts-authkey")
	if v := sp.TSKey.Reveal(); v != "" {
		// #nosec G301 -- the controller's folder, as for every node: its key files are root's
		if err := os.MkdirAll(c.dir(), 0o755); err != nil {
			return cantWrite(c.dir(), err)
		}
		// Invariant: secrets never in an argv — root-only, not in its environment
		if err := store.Write(keyFile, []byte(v), 0o600); err != nil {
			return cantWrite(keyFile, err)
		}
	}
	hasKey := s.Tailscale == "1" && exists(keyFile)
	cfg := config(img.ID, c.IP(), s, hasKey)

	old, err := c.Docker.Container(ctx, Name)
	switch {
	case errors.Is(err, docker.ErrNotFound):
	case err != nil:
		return docker.Explain("can't look at "+Name, err)
	case old.Labels[model.LabelNode] != model.KindController:
		return &errs.Error{What: "a container named " + Name + " exists and isn't the controller — remove it first"}
	case !sp.Replace && old.Labels[model.LabelCtlConfig] == cfg:
		return c.keep(ctx, old, s.User, sp)
	default:
		why := "its settings or image changed"
		if sp.Replace {
			why = "--replace"
		}
		c.UI.Logf("recreating %s (%s)", Name, why)
		if err := c.Docker.Remove(ctx, Name, false); err != nil {
			return docker.Explain("can't remove the old controller", err)
		}
	}
	if err := c.PrepareKeys(s.User, sp.Keys, sp.From); err != nil {
		return err
	}
	spec, err := c.spec(s, cfg, direct, hasKey)
	if err != nil {
		return err
	}
	c.UI.Logf("starting the controller %s at %s", Name, c.IP())
	if err := c.Docker.Run(ctx, spec); err != nil {
		return docker.Explain("can't start the controller", err)
	}
	if err := c.Started(ctx); err != nil {
		return err
	}
	c.UI.Printf("\n")
	return c.Info(ctx)
}

// keep is a controller made from these settings: the new keys, started if it's stopped.
func (c *Controller) keep(ctx context.Context, old docker.Container, user string, sp StartSpec) error {
	if sp.Keys != nil {
		file := c.dir("authorized_keys", user)
		if err := c.WriteKeys(user, sp.Keys, sp.From); err != nil {
			return cantWrite(file, err)
		}
		b, _ := store.Read(file)
		c.UI.Logf("%s: %d key(s) for %s (active immediately)", Name, lines(string(b)), user)
	}
	if old.State != "running" {
		c.UI.Logf("starting %s", Name)
		if err := c.Docker.Start(ctx, Name); err != nil {
			return docker.Explain("can't start "+Name, err)
		}
	} else {
		c.UI.Logf("%s is up to date", Name)
	}
	c.UI.Printf("\n")
	return c.Info(ctx)
}

// strays refuses containers on the controller network but ctl, the node manager and
// CoreDNS: a host has exactly one controller.
func (c *Controller) strays(ctx context.Context) error {
	on, err := c.Docker.Attached(ctx, c.CtrlNet)
	if err != nil {
		return docker.Explain("can't list the controller network's containers", err)
	}
	var others []string
	for _, x := range on {
		if x.Name != Name && x.Name != c.Manager && x.Name != c.DNSContainer {
			others = append(others, util.Printable(x.Name))
		}
	}
	if others != nil {
		return &errs.Error{What: fmt.Sprintf("other containers on the controller network: %s — a host has exactly one controller (%s); remove them first", strings.Join(others, " "), Name)}
	}
	return nil
}

// spec is the controller's container.
func (c *Controller) spec(s Settings, cfg string, direct, hasKey bool) (docker.Spec, error) {
	host := c.Host.String()
	sp := docker.Spec{
		Name: Name, Hostname: Name, Image: s.Image, Restart: "always",
		Network: c.CtrlNet, IP: c.IP(), DNS: []string{c.CtrlPrefix + "." + host + ".2"},
		DNSSearch: []string{"ctl.h" + host + "." + c.Domain, "h" + host + "." + c.Domain, c.Domain},
		Labels:    map[string]string{model.LabelNode: model.KindController, model.LabelSSHUser: s.User, model.LabelCtlConfig: cfg},
		// khaos inside defaults to this host's node manager
		Env: []string{"SSH_USER=" + s.User, "SSH_SUDO=" + s.Sudo, "KHAOS_HOST=" + host, "SSH_EXPORT_ENV=KHAOS_HOST"},
		Mounts: []docker.Mount{
			{Source: c.dir("hostkeys"), Target: "/etc/ssh/keys"},
			{Source: c.dir("authorized_keys"), Target: "/etc/ssh/authorized_keys", ReadOnly: true},
		},
	}
	if s.Proxy != "" {
		sp.Env = append(sp.Env, model.ProxyEnv(s.Proxy, c.Domain, c.KhaosPrefix, c.CtrlPrefix)...)
	}
	if s.Publish != "" {
		sp.Ports = append(sp.Ports, docker.Port{HostPort: s.Publish, Port: "22/tcp"})
	}
	if s.Tailscale != "1" {
		return sp, nil
	}
	// CoreDNS answers SERVFAIL for outside names, so Docker's DNS moves on to these
	if direct {
		sp.DNS = append(sp.DNS, strings.Fields(s.TSDNS)...)
	}
	ts := c.dir("tailscale")
	if err := store.PrivateDir(ts); err != nil {
		return sp, cantWrite(ts, err)
	}
	sp.CapAdd = []string{"NET_ADMIN", "NET_RAW"}
	sp.Devices = []string{"/dev/net/tun"}
	sp.Sysctls = map[string]string{"net.ipv4.ip_forward": "1"}
	sp.Mounts = append(sp.Mounts, docker.Mount{Source: ts, Target: "/var/lib/tailscale"})
	sp.Labels[model.LabelTailscale] = "1"
	sp.Env = append(sp.Env, "KHAOS_PREFIX="+c.KhaosPrefix, "CTRL_PREFIX="+c.CtrlPrefix,
		"TS_MODE=gateway", "TS_HOSTNAME="+Name+"-h"+host, "TS_SSH="+s.TSSSH,
		"KHAOS_WG_PORT="+s.wgPort()) // relayed to the host over the tailnet
	if s.TSRoutes != "" {
		sp.Env = append(sp.Env, "TS_ROUTES="+s.TSRoutes)
	}
	// a direct path for the other hosts' gateways on the same LAN: Docker forwards the
	// host's ADDR:PORT to tailscaled's port, and tailscaled offers it
	if s.TSPort != "" {
		sp.Ports = append(sp.Ports, docker.Port{HostIP: s.TSAddr, HostPort: s.TSPort, Port: s.TSPort + "/udp"})
		sp.Env = append(sp.Env, "TS_PORT="+s.TSPort, "TS_LAN_ENDPOINT="+s.TSAddr+":"+s.TSPort)
	}
	if hasKey {
		sp.Mounts = append(sp.Mounts, docker.Mount{Source: c.dir("ts-authkey"), Target: "/run/secrets/ts-authkey", ReadOnly: true})
		sp.Env = append(sp.Env, "TS_AUTHKEY_FILE=/run/secrets/ts-authkey")
	}
	return sp, nil
}

// Stop removes the controller, keeping its keys, host key and Tailscale state (Purge:
// those too). Refused while khaos nodes exist: a host with khaos nodes keeps its
// controller; stopping it is for tearing the host down.
func (c *Controller) Stop(ctx context.Context, purge bool) error {
	nodes, err := c.Docker.Containers(ctx, model.LabelNode+"="+model.KindKhaos)
	if err != nil {
		return docker.Explain("can't list the khaos nodes", err)
	}
	if len(nodes) > 0 {
		names := make([]string, len(nodes))
		for i, n := range nodes {
			names[i] = util.Printable(n.Name)
		}
		return &errs.Error{What: "khaos nodes still exist (" + strings.Join(names, " ") + ") — a host with khaos nodes keeps its controller; remove them first"}
	}
	old, err := c.Docker.Container(ctx, Name)
	switch {
	case errors.Is(err, docker.ErrNotFound):
		c.UI.Warnf("no controller (%s) on this host", Name)
	case err != nil:
		return docker.Explain("can't look at "+Name, err)
	case old.Labels[model.LabelNode] != model.KindController:
		return &errs.Error{What: Name + " isn't the controller; not touching it"}
	default:
		how := "keys kept; 'controller start' brings it back"
		if purge {
			how = "--purge: keys go too"
		}
		c.UI.Logf("stopping the controller %s (%s)", Name, how)
		if err := c.Docker.Remove(ctx, Name, false); err != nil {
			return docker.Explain("can't remove the controller", err)
		}
	}
	if purge {
		if st, err := os.Lstat(c.dir()); err == nil && st.IsDir() {
			c.UI.Logf("deleting %s (keys, host key, Tailscale state)", c.dir())
			if err := os.RemoveAll(c.dir()); err != nil {
				return &errs.Error{What: "can't delete " + c.dir(), Why: util.Printable(err.Error()), Cause: err}
			}
		}
	}
	c.RefreshDNS(ctx)
	return nil
}

func cantWrite(path string, err error) error {
	return &errs.Error{What: "can't write " + path, Why: util.Printable(err.Error()), Cause: err}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// lines is the number of non-blank lines.
func lines(text string) int {
	n := 0
	for _, l := range strings.Split(text, "\n") {
		if l != "" {
			n++
		}
	}
	return n
}
