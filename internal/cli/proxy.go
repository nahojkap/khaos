package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/nahojkap/khaos/internal/conf"
	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/gate"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/proxy"
	"github.com/nahojkap/khaos/internal/util"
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
			Fix:  []string{"fix it there, then on the host: khaos-nodes.sh manager start"},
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
	a.UI.Logf("khaos sync: the audit log of the node manager's commands is %s (here also %s; on the host: khaos-nodes.sh manager logs)", log, a.LogLink)
	a.UI.Logf("khaos sync: syncing the proxy domains with the other hosts every SYNC_INTERVAL seconds")
}
