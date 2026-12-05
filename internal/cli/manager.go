package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/nahojkap/khaos/internal/conf"
	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	nodemgr "github.com/nahojkap/khaos/internal/manager"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/node"
	"github.com/nahojkap/khaos/internal/util"
	"github.com/nahojkap/khaos/internal/version"
)

// The node manager, from the host: khaos runs there as root, from the checkout it was
// built in (bin/khaos), and reads the host's khaos.conf itself.

// host is what a command on the host itself reads: khaos.conf (CONF, or the checkout's)
// and its real path, $STATE_DIR and HOST_ID. Never in the node manager, and only as root.
type host struct {
	conf      *conf.Conf
	confPath  string // as given
	confReal  string // its real path: the node manager's label and mount
	stateDir  string
	id        model.HostID
	ctrlNet   string
	ctrlPrefx string
	domain    string
}

func (a *App) host(what string) (*host, error) {
	if a.env("NODEMGR") != "" {
		return nil, &errs.Error{What: "'" + what + "' runs on the host itself, not in the node manager"}
	}
	h := &host{confPath: a.confPath()}
	if _, err := os.Stat(h.confPath); err != nil && a.env("KHAOS_HOST") != "" { // a controller
		return nil, &errs.Error{What: "'" + what + "' runs on the host itself, not in a controller"}
	}
	if a.Euid() != 0 {
		return nil, &errs.Error{What: what + ": run as root", Fix: []string{"sudo khaos " + what + " …"}}
	}
	if !filepath.IsAbs(h.confPath) {
		return nil, &errs.Error{What: "CONF must be an absolute path (got '" + util.Printable(h.confPath) + "')"}
	}
	h.confReal = h.confPath
	if r, err := filepath.EvalSymlinks(h.confPath); err == nil {
		h.confReal = r
	}
	cf, err := conf.Load(h.confReal) // the file a symlink names, as the scripts read it
	if err != nil {
		return nil, &errs.Error{What: "can't read " + h.confPath, Why: util.Printable(err.Error()), Cause: err}
	}
	h.conf = cf
	if h.stateDir, err = cf.StateDir(); err != nil {
		return nil, &errs.Error{What: h.confPath + ": " + err.Error()}
	}
	if h.id, err = hostOf(cf); err != nil {
		return nil, &errs.Error{What: h.confPath + " has no HOST_ID (1-254)", Fix: []string{"sudo khaos-setup.sh up (it asks for one)"}}
	}
	for _, v := range []struct {
		to       *string
		name, df string
		re       *regexp.Regexp
	}{
		{&h.ctrlNet, "CTRL_NET", "khaos-controller", netRE},
		{&h.ctrlPrefx, "CTRL_PREFIX", "10.21", prefixRE},
		{&h.domain, "DNS_DOMAIN", "khaos.internal", domainRE},
	} {
		if *v.to, err = confValue(cf, v.name, v.df, v.re); err != nil {
			return nil, err
		}
	}
	return h, nil
}

// mgr is the host's node manager, for the command path on the host.
func mgr(in *Input, path string) (*nodemgr.Manager, error) {
	a := in.App
	h, err := a.host(path)
	if err != nil {
		return nil, err
	}
	m := &nodemgr.Manager{
		StateDir: h.stateDir, Host: h.id, CtrlNet: h.ctrlNet, CtrlPrefix: h.ctrlPrefx, Domain: h.domain,
		Conf: h.confReal, Version: version.Version, UI: a.UI, Color: a.OutColor, Now: a.Now, Sleep: a.Sleep,
	}
	if m.Image, err = confValue(h.conf, "NODE_MGR_IMAGE", version.Image("nodemgr"), model.ImageRE); err != nil {
		return nil, err
	}
	if version.Released() && m.Image != version.Image("nodemgr") {
		m.Release = version.Image("nodemgr")
	}
	m.Roots, _ = h.conf.Array("MOUNT_ROOTS")
	if m.Interval, err = syncInterval(h.conf); err != nil {
		return nil, err
	}
	if m.Peers, err = peers(h.conf, h.stateDir); err != nil {
		return nil, err
	}
	if m.Docker, err = a.Docker(); err != nil {
		return nil, docker.Explain("can't use Docker", err)
	}
	n := &node.Nodes{
		StateDir: h.stateDir, Host: h.id, CtrlNet: h.ctrlNet, CtrlPrefix: h.ctrlPrefx, Domain: h.domain,
		Docker: m.Docker, UI: a.UI, Now: a.Now, Sleep: a.Sleep,
	}
	if n.KhaosNet, err = confValue(h.conf, "KHAOS_NET", "khaos", netRE); err != nil {
		return nil, err
	}
	if n.DNSContainer, err = confValue(h.conf, "DNS_CONTAINER", "khaos-coredns", netRE); err != nil {
		return nil, err
	}
	name, _ := model.ParseNodeName(nodemgr.Name)
	m.WriteKeys = func(keys []string, from string) error {
		return n.WriteKeys(name, nodemgr.Name, node.KeysChange{Keys: keys, From: from})
	}
	m.WaitDNS = n.WaitDNS
	m.Info = func(ctx context.Context) error { return n.Info(ctx, name, false) }
	m.RefreshDNS = func(ctx context.Context) { a.HostDNS(ctx, h.confPath) }
	return m, nil
}

// hostDNS has the checkout's khaos-setup.sh write the DNS records again. Its output and
// failure are dropped, as in the node manager (refreshDNS).
func (a *App) hostDNS(ctx context.Context, confPath string) {
	cmd := exec.CommandContext(ctx, filepath.Join(a.Home, "khaos-setup.sh"), "hosts") // #nosec G204 -- the checkout's, run by its root
	cmd.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "CONF=" + confPath}
	_ = cmd.Run()
}

func runManagerStart(ctx context.Context, in *Input) error {
	var s nodemgr.StartSpec
	texts := in.All["--key"]
	for _, u := range in.All["--github"] {
		keys, err := in.App.github(ctx, u)
		if err != nil {
			return err
		}
		texts = append(texts, keys)
	}
	for _, f := range in.All["--key-file"] {
		b, err := os.ReadFile(f) // #nosec G304 -- the caller's own file, on their host
		if err != nil {
			return &errs.Error{What: "can't read " + util.Printable(f), Why: util.Printable(err.Error()), Cause: err}
		}
		texts = append(texts, string(b))
	}
	for _, t := range texts {
		keys, err := model.ParseKeys(t)
		if err != nil {
			return usage("manager start", in, err)
		}
		s.Keys = append(s.Keys, keys...)
	}
	if f, ok := in.Options["--from"]; ok {
		var err error
		if s.From, err = model.ParseFrom(f); err != nil {
			return usage("manager start", in, err)
		}
		if s.Keys == nil {
			return usage("manager start", in, errors.New("--from is for the keys given: --key or --key-file"))
		}
	}
	if img, ok := in.Options["--image"]; ok {
		if !model.ImageRE.MatchString(img) {
			return usage("manager start", in, errors.New("--image: '"+util.Printable(img)+"' isn't an image reference"))
		}
		s.Image = img
	}
	m, err := mgr(in, "manager start")
	if err != nil {
		return err
	}
	if err := m.Start(ctx, s); err != nil {
		return err
	}
	return managerSSHConfig(ctx, in, true)
}

func runManagerStop(ctx context.Context, in *Input) error {
	m, err := mgr(in, "manager stop")
	if err != nil {
		return err
	}
	if err := m.Stop(ctx); err != nil {
		return err
	}
	return managerSSHConfig(ctx, in, false)
}

// managerSSHConfig is --ssh-config for the node manager, after it started or stopped.
func managerSSHConfig(ctx context.Context, in *Input, add bool) error {
	if _, ok := in.Options["--ssh-config"]; !ok {
		return nil
	}
	w, err := in.App.localWhere(ctx, "manager")
	if err != nil {
		return err
	}
	return in.App.sshConfig(ctx, in.Global, w, sshEdit{add, nodemgr.Name})
}

func runManagerLogs(_ context.Context, in *Input) error {
	n := 50
	if len(in.Args) == 1 {
		if !logLinesRE.MatchString(in.Args[0]) {
			return usage("manager logs", in, errors.New("the number of lines, N, is 0-99999 (got '"+util.Printable(in.Args[0])+"')"))
		}
		n, _ = strconv.Atoi(in.Args[0])
	}
	m, err := mgr(in, "manager logs")
	if err != nil {
		return err
	}
	return m.Logs(n)
}

func runManagerStatus(ctx context.Context, in *Input) error {
	m, err := mgr(in, "manager status")
	if err != nil {
		return err
	}
	if _, ok := in.Options["--machine"]; ok {
		return m.Machine()
	}
	return m.Status(ctx)
}
