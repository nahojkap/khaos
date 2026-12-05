package proxy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"slices"
	"strings"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/util"
	"github.com/nahojkap/khaos/internal/version"
)

// Settings are what proxy start reads of the host's khaos.conf.
type Settings struct {
	EdgeNet     string       // EDGE_NET
	EdgeSubnet  netip.Prefix // EDGE_SUBNET
	IP          string       // PROXY_IP; "": the edge subnet's .10
	Mode        string       // PROXY_MODE: allowlist or open
	Image       string       // PROXY_IMAGE
	KhaosPrefix string       // KHAOS_PREFIX: the khaos nodes may use the proxy
	Domain      string       // DNS_DOMAIN: for the nodes' NO_PROXY
	NodeProxy   string       // NODE_PROXY: what new nodes get
	KhaosToEdge []string     // KHAOS_TO_EDGE: the firewall's rules from khaos to the edge
}

// StartSpec is what 'proxy start' was given; "" is the host's setting.
type StartSpec struct {
	IP, Mode, Image string
	UpdateNodes     bool
}

// Modes are the proxy's modes: only the allowed domains, or every public address.
var Modes = []string{"allowlist", "open"}

// port is the proxy's port.
const port = "3128"

// profile is where --update-nodes writes a node's proxy settings: SSH logins read it.
const profile = "/etc/profile.d/khaos-proxy.sh"

// Start (re)starts the proxy with the effective list, written now; --update-nodes gives
// the khaos nodes that have no proxy the settings for their new SSH sessions.
func (p *Proxy) Start(ctx context.Context, s StartSpec) error {
	st := p.Settings
	ip, mode, image := cmpOr(s.IP, st.IP), cmpOr(s.Mode, st.Mode), cmpOr(s.Image, st.Image)
	if ip == "" && st.EdgeSubnet.Addr().Is4() {
		a := st.EdgeSubnet.Masked().Addr().As4()
		a[3] = 10
		ip = netip.AddrFrom4(a).String()
	}
	if a, err := netip.ParseAddr(ip); err != nil || !a.Is4() || !st.EdgeSubnet.Contains(a) {
		return &errs.Error{What: fmt.Sprintf("--ip must be an address in the edge subnet %s (got '%s')", st.EdgeSubnet, util.Printable(ip))}
	}
	if mode != Modes[0] && mode != Modes[1] {
		return &errs.Error{What: "--mode must be allowlist or open"}
	}
	if err := p.Docker.Network(ctx, st.EdgeNet); errors.Is(err, docker.ErrNotFound) {
		return &errs.Error{What: "network '" + st.EdgeNet + "' missing", Fix: []string{"on the host: sudo khaos-setup.sh up"}}
	} else if err != nil {
		return docker.Explain("can't look at network "+st.EdgeNet, err)
	}
	if _, err := docker.Ensure(ctx, p.Docker, image, p.UI.Logf); errors.Is(err, docker.ErrNotFound) {
		return &errs.Error{What: "image '" + image + "' not found", Fix: version.ImageFix(image, "PROXY_IMAGE (or --image)", "build it: make images")}
	} else if err != nil {
		return docker.Explain("can't look at image "+image, err)
	}
	eff, err := p.launch(ctx, ip, mode, image)
	if err != nil {
		return err
	}

	if !allows("tcp", ip, port, st.KhaosToEdge) {
		p.UI.Warnf("khaos can't reach the proxy yet: add \"tcp:%s:%s\" to KHAOS_TO_EDGE in the host's khaos.conf, then 'khaos-setup.sh apply'", ip, port)
	}
	if mode == "allowlist" && len(eff) == 0 {
		p.UI.Warnf("allow-list is empty, so nothing gets through yet: proxy domains add DOMAIN")
	}
	url := "http://" + ip + ":" + port
	p.UI.Logf("nodes use it with: --proxy %s (or NODE_PROXY in the host's khaos.conf)", url)
	if s.UpdateNodes {
		return p.updateNodes(ctx, url)
	}
	return nil
}

// launch replaces the proxy: under the lists' lock, so a change meanwhile waits and then
// reaches the new one; once the lists have been read, so a proxy whose files can't be
// read stays as it is. The list it started with.
func (p *Proxy) launch(ctx context.Context, ip, mode, image string) (eff []string, err error) {
	l, err := p.lock()
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, l.Release()) }()
	ls, err := p.read()
	if err != nil {
		return nil, err
	}
	if err := p.removeOld(ctx); err != nil {
		return nil, err
	}
	eff = ls.effective()
	if err := store.Write(p.path(listFile), []byte(lines(eff)), 0o644); err != nil {
		return nil, p.unusable(err)
	}
	p.UI.Logf("starting proxy at %s:%s (mode: %s)", ip, port, mode)
	err = p.Docker.Run(ctx, docker.Spec{
		Name: p.Container, Hostname: p.Container, Image: image, Restart: "unless-stopped",
		Network: p.Settings.EdgeNet, IP: ip,
		Labels: map[string]string{model.LabelNode: model.KindProxy},
		Env:    []string{"PROXY_MODE=" + mode, "PROXY_CLIENTS=" + p.Settings.KhaosPrefix + ".0.0/16 " + p.CtrlPrefix + ".0.0/16"},
		Mounts: []docker.Mount{{Source: p.dir(), Target: "/etc/squid/allow", ReadOnly: true}},
	})
	if err != nil {
		return nil, docker.Explain("can't start the proxy", err)
	}
	return eff, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// removeOld removes the proxy's container, if there is one; a container of that name
// that isn't the proxy stays, and it's an error.
func (p *Proxy) removeOld(ctx context.Context) error {
	c, err := p.Docker.Container(ctx, p.Container)
	switch {
	case errors.Is(err, docker.ErrNotFound):
		return nil
	case err != nil:
		return docker.Explain("can't look at "+p.Container, err)
	case c.Labels[model.LabelNode] != model.KindProxy:
		return &errs.Error{What: "a container named " + p.Container + " exists and isn't the proxy; not touching it"}
	}
	if err := p.Docker.Remove(ctx, p.Container, false); err != nil {
		return docker.Explain("can't remove the old proxy", err)
	}
	return nil
}

// allows says whether a firewall rule ("PROTO:IP:PORT", PROTO all, IP or PORT empty for
// any) lets proto through to ip:port, as khaos-setup.sh reads them.
func allows(proto, ip, port string, rules []string) bool {
	for _, r := range rules {
		f := strings.SplitN(r, ":", 3)
		for len(f) < 3 {
			f = append(f, "")
		}
		if (f[0] == proto || f[0] == "all") && (f[1] == "" || f[1] == ip) && (f[2] == "" || f[2] == port) {
			return true
		}
	}
	return false
}

// updateNodes writes url into the khaos nodes without a proxy, for their new SSH
// sessions: a container's environment can't change, so it goes into /etc/profile.d
// (kept across restarts). A node's app gets it when the node is recreated.
func (p *Proxy) updateNodes(ctx context.Context, url string) error {
	cs, err := p.Docker.Containers(ctx, model.LabelNode+"="+model.KindKhaos)
	if err != nil {
		return docker.Explain("can't list the khaos nodes", err)
	}
	var b strings.Builder
	b.WriteString("# the edge proxy — set by 'proxy start --update-nodes'\n")
	for _, e := range model.ProxyEnv(url, p.Settings.Domain, p.Settings.KhaosPrefix, p.CtrlPrefix) {
		k, v, _ := strings.Cut(e, "=")
		fmt.Fprintf(&b, "export %s=%s\n", k, util.Quote(v))
	}
	n := 0
	for _, c := range cs {
		name := util.Printable(c.Name)
		cur := ""
		for _, e := range c.Env {
			if v, ok := strings.CutPrefix(e, "HTTPS_PROXY="); ok {
				cur = v
				break
			}
		}
		switch {
		case cur == url:
			continue
		case cur != "":
			p.UI.Warnf("%s keeps its own proxy (%s)", name, util.Printable(cur))
			continue
		}
		if err := p.Docker.CopyFile(ctx, c.Name, profile, []byte(b.String()), 0o644); err != nil {
			p.UI.Warnf("%s: couldn't write %s (an image without /etc/profile.d?)", name, profile)
			continue
		}
		p.UI.Logf("%s: proxy settings for new SSH sessions", name)
		n++
	}
	if n > 0 {
		p.UI.Logf("updated %d node(s). Running processes keep their environment: a node's app gets the proxy when it's recreated ('node add NAME --replace ...')", n)
	} else {
		p.UI.Logf("no khaos nodes needed the proxy settings")
	}
	if p.Settings.NodeProxy == "" {
		p.UI.Warnf("NODE_PROXY is empty in the host's khaos.conf: new nodes won't get the proxy unless you give --proxy")
	}
	return nil
}

// Stop removes the proxy's container: khaos has no way out then.
func (p *Proxy) Stop(ctx context.Context) error {
	c, err := p.Docker.Container(ctx, p.Container)
	switch {
	case errors.Is(err, docker.ErrNotFound):
		p.UI.Warnf("proxy isn't running")
		return nil
	case err != nil:
		return docker.Explain("can't look at "+p.Container, err)
	case c.Labels[model.LabelNode] != model.KindProxy:
		return &errs.Error{What: p.Container + " isn't the proxy; not touching it"}
	}
	if err := p.Docker.Remove(ctx, p.Container, false); err != nil {
		return docker.Explain("can't remove the proxy", err)
	}
	p.UI.Logf("proxy stopped — khaos has no way out now")
	return nil
}

// Logs shows the proxy's last n lines, with control characters escaped: what it logs
// comes from the nodes.
func (p *Proxy) Logs(ctx context.Context, n int) error {
	c, err := p.Docker.Container(ctx, p.Container)
	switch {
	case errors.Is(err, docker.ErrNotFound):
		return &errs.Error{What: "no proxy on this host", Fix: []string{"on the host: sudo khaos proxy start"}}
	case err != nil:
		return docker.Explain("can't look at "+p.Container, err)
	case c.Labels[model.LabelNode] != model.KindProxy:
		return &errs.Error{What: p.Container + " isn't the proxy"}
	}
	out, err := p.Docker.Logs(ctx, p.Container, n)
	if err != nil {
		return docker.Explain("can't read the proxy's logs", err)
	}
	for _, l := range strings.SplitAfter(out, "\n") {
		if l != "" {
			body, nl := strings.CutSuffix(l, "\n")
			p.UI.Printf("%s", util.Printable(body))
			if nl {
				p.UI.Printf("\n")
			}
		}
	}
	return nil
}

// Lets says which of domains the running proxy doesn't let through, and whether it runs
// at all: in open mode, it lets them all.
func (p *Proxy) Lets(ctx context.Context, domains []string) (missing []string, up bool, err error) {
	c, up := p.running(ctx)
	if !up {
		return nil, false, nil
	}
	if slices.Contains(c.Env, "PROXY_MODE=open") {
		return nil, true, nil
	}
	eff, err := store.Read(p.path(listFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, true, p.unusable(err)
	}
	have := localLines(string(eff))
	for _, d := range domains {
		if !slices.ContainsFunc(have, func(e string) bool { return model.Covers(e, d) }) {
			missing = append(missing, d)
		}
	}
	return missing, true, nil
}
