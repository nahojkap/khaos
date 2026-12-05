package cli

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/nahojkap/khaos/internal/conf"
	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/gate"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/proxy"
	"github.com/nahojkap/khaos/internal/util"
	"github.com/nahojkap/khaos/internal/version"
)

var containerRE = regexp.MustCompile(`\A[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}\z`)

// syncInterval is SYNC_INTERVAL: seconds between the node manager's syncs.
func syncInterval(cf *conf.Conf) (int, error) {
	v, ok := cf.Scalar("SYNC_INTERVAL")
	if !ok || v == "" {
		return 30, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 86400 {
		return 0, &errs.Error{
			What: "the host's khaos.conf has an invalid SYNC_INTERVAL: '" + util.Printable(v) + "' (seconds, 1-86400)",
			Fix:  []string{"fix it there, then on the host: sudo khaos manager start"},
		}
	}
	return n, nil
}

// proxies are the host's proxy domain lists, as the node manager sees them.
func (a *App) proxies(cf *conf.Conf, stateDir string) (*proxy.Proxy, error) {
	host, err := hostOf(cf)
	if err != nil {
		return nil, err
	}
	p := &proxy.Proxy{StateDir: stateDir, Host: host, UI: a.UI, Now: a.Now, SSH: a.SSH}
	if p.CtrlPrefix, err = confValue(cf, "CTRL_PREFIX", "10.21", prefixRE); err != nil {
		return nil, err
	}
	if p.Container, err = confValue(cf, "PROXY_CONTAINER", "edge-proxy", containerRE); err != nil {
		return nil, err
	}
	if p.Interval, err = syncInterval(cf); err != nil {
		return nil, err
	}
	if p.Peers, err = peers(cf, stateDir); err != nil {
		return nil, err
	}
	if p.Docker, err = a.Docker(); err != nil {
		return nil, docker.Explain("can't use Docker", err)
	}
	return p, nil
}

func requestProxy(in *Input) (*proxy.Proxy, error) {
	return in.App.proxies(in.Request.Conf, in.Request.StateDir)
}

func runProxyList(ctx context.Context, in *Input) error {
	p, err := requestProxy(in)
	if err != nil {
		return err
	}
	return p.List(ctx)
}

func runProxyAdd(ctx context.Context, in *Input) error    { return proxyChange(ctx, in, true) }
func runProxyRemove(ctx context.Context, in *Input) error { return proxyChange(ctx, in, false) }

// proxyChange checks every domain first, so a typo changes nothing.
func proxyChange(ctx context.Context, in *Input, add bool) error {
	path := "proxy domains remove"
	if add {
		path = "proxy domains add"
	}
	domains := make([]string, 0, len(in.Args))
	for _, a := range in.Args {
		d, err := model.ParseDomain(a)
		if err != nil {
			return usage(path, in, err)
		}
		domains = append(domains, d)
	}
	p, err := requestProxy(in)
	if err != nil {
		return err
	}
	_, local := in.Options["--local"]
	return p.Change(ctx, add, local, domains)
}

var (
	ipv4RE = regexp.MustCompile(`\A[0-9]{1,3}(\.[0-9]{1,3}){3}\z`)
	modeRE = regexp.MustCompile(`\A(allowlist|open)\z`)
)

// hostOnly refuses a remote caller: the gate does already.
func hostOnly(in *Input, what string) error {
	if in.Request.Trust != gate.TrustHost {
		return &errs.Error{What: what + ": only on the host itself"}
	}
	return nil
}

// starter is proxies, with proxy start's settings.
func starter(in *Input) (*proxy.Proxy, error) {
	p, err := requestProxy(in)
	if err != nil {
		return nil, err
	}
	cf, st := in.Request.Conf, &p.Settings
	for _, v := range []struct {
		to       *string
		name, df string
		re       *regexp.Regexp
	}{
		{&st.EdgeNet, "EDGE_NET", "khaos-edge", netRE},
		{&st.IP, "PROXY_IP", "", ipv4RE},
		{&st.Mode, "PROXY_MODE", "allowlist", modeRE},
		{&st.Image, "PROXY_IMAGE", version.Image("proxy"), model.ImageRE},
		{&st.KhaosPrefix, "KHAOS_PREFIX", "10.20", prefixRE},
		{&st.Domain, "DNS_DOMAIN", "khaos.internal", domainRE},
		{&st.NodeProxy, "NODE_PROXY", "", model.ProxyRE},
	} {
		if *v.to, err = confValue(cf, v.name, v.df, v.re); err != nil {
			return nil, err
		}
	}
	sub, err := confValue(cf, "EDGE_SUBNET", "10.20.0.0/24", subnetRE)
	if err != nil {
		return nil, err
	}
	if st.EdgeSubnet, err = netip.ParsePrefix(sub); err != nil || !st.EdgeSubnet.Addr().Is4() {
		return nil, &errs.Error{
			What: "the host's khaos.conf has an invalid EDGE_SUBNET: '" + util.Printable(sub) + "'",
			Fix:  []string{"fix it there, then on the host: sudo khaos manager start"},
		}
	}
	st.KhaosToEdge, _ = cf.Array("KHAOS_TO_EDGE")
	return p, nil
}

var subnetRE = regexp.MustCompile(`\A[0-9]{1,3}(\.[0-9]{1,3}){3}/[0-9]{1,2}\z`)

func runProxyStart(ctx context.Context, in *Input) error {
	const c = "proxy start"
	if err := hostOnly(in, c); err != nil {
		return err
	}
	var s proxy.StartSpec
	if v, ok := in.Options["--ip"]; ok {
		if !ipv4RE.MatchString(v) {
			return usage(c, in, fmt.Errorf("--ip: '%s' isn't an IPv4 address", v))
		}
		s.IP = v
	}
	if v, ok := in.Options["--mode"]; ok {
		if !slices.Contains(proxy.Modes, v) {
			return usage(c, in, fmt.Errorf("--mode must be allowlist or open (got '%s')", v))
		}
		s.Mode = v
	}
	if v, ok := in.Options["--image"]; ok {
		img, err := model.ParseImage(v)
		if err != nil {
			return usage(c, in, err)
		}
		s.Image = img
	}
	_, s.UpdateNodes = in.Options["--update-nodes"]
	p, err := starter(in)
	if err != nil {
		return err
	}
	return p.Start(ctx, s)
}

func runProxyStop(ctx context.Context, in *Input) error {
	if err := hostOnly(in, "proxy stop"); err != nil {
		return err
	}
	p, err := requestProxy(in)
	if err != nil {
		return err
	}
	return p.Stop(ctx)
}

func runProxyLogs(ctx context.Context, in *Input) error {
	n := 50
	if len(in.Args) == 1 {
		v, err := strconv.Atoi(in.Args[0])
		if err != nil || !logLinesRE.MatchString(in.Args[0]) {
			return usage("proxy logs", in, fmt.Errorf("the number of lines, N, is 0-99999 (got '%s')", in.Args[0]))
		}
		n = v
	}
	p, err := requestProxy(in)
	if err != nil {
		return err
	}
	return p.Logs(ctx, n)
}

var logLinesRE = regexp.MustCompile(`\A[0-9]{1,5}\z`)

func runProxyState(_ context.Context, in *Input) error {
	p, err := requestProxy(in)
	if err != nil {
		return err
	}
	return p.State()
}

func runProxySync(ctx context.Context, in *Input) error {
	p, err := requestProxy(in)
	if err != nil {
		return err
	}
	return p.Sync(ctx, false)
}

// runSync is the node manager's main process: every SYNC_INTERVAL seconds, the other
// hosts' global lists merged into this host's ('proxy sync', quietly). It reads the
// host's khaos.conf each time, as the gate does; it stops with its context.
func runSync(ctx context.Context, in *Input) error {
	a := in.App
	for first := true; ; first = false {
		wait := 30 * time.Second
		cf, stateDir, err := gate.LoadConf(a.ConfPath)
		if err == nil {
			if first {
				a.syncStarted(stateDir)
			}
			var n int
			if n, err = syncInterval(cf); err == nil {
				wait = time.Duration(n) * time.Second
				var p *proxy.Proxy
				if p, err = a.proxies(cf, stateDir); err == nil {
					err = p.Sync(ctx, true)
				}
			}
		}
		if err != nil && !errors.Is(err, context.Canceled) { // stopping: not a failure
			a.UI.Warnf("khaos sync: failed, trying again in %s", wait)
			a.UI.Errorf("%s", errs.Render(err, false))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

// syncStarted says where the gate's audit log is, and links it where it's easy to find
// in the node manager.
func (a *App) syncStarted(stateDir string) {
	log := filepath.Join(stateDir, gate.LogName)
	if a.LogLink != "" {
		_ = os.Remove(a.LogLink)
		if err := os.Symlink(log, a.LogLink); err != nil {
			a.UI.Warnf("can't link %s: %s", a.LogLink, util.Printable(err.Error()))
		}
	}
	a.UI.Logf("khaos sync: the audit log of the node manager's commands is %s (here also %s; on the host: khaos manager logs)", log, a.LogLink)
	a.UI.Logf("khaos sync: syncing the proxy domains with the other hosts every SYNC_INTERVAL seconds")
}
