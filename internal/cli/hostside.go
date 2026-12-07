package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/nahojkap/khaos/internal/conf"
	"github.com/nahojkap/khaos/internal/controller"
	"github.com/nahojkap/khaos/internal/cred"
	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/grant"
	nodemgr "github.com/nahojkap/khaos/internal/manager"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/util"
	"github.com/nahojkap/khaos/internal/version"
)

// What the host does around a command, which its node manager can't: khaos.conf is
// mounted read-only there, and iptables would only touch its own network namespace. So
// the conf and the firewall are kept in line with what's started here, on the host.

// rootsCurrent: before 'node add --mount', the node manager must have the MOUNT_ROOTS
// khaos.conf has now (its label is what's mounted; its copy of the conf may be newer).
func (a *App) rootsCurrent(ctx context.Context, h *host) error {
	want, _ := h.conf.Array("MOUNT_ROOTS")
	d, err := a.Docker()
	if err != nil {
		return docker.Explain("can't use Docker", err)
	}
	have := ""
	if c, err := d.Container(ctx, nodemgr.Name); err == nil {
		have = c.Labels[model.LabelMountRoots]
	}
	if strings.Join(want, ",") == have {
		return nil
	}
	return &errs.Error{
		What: "MOUNT_ROOTS changed since the node manager started",
		Why:  fmt.Sprintf("it has: %s; %s: %s", or(have, "none"), h.confPath, or(strings.Join(want, ","), "none")),
		Fix:  []string{"restart it: sudo khaos manager start"},
	}
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

var ipRE = regexp.MustCompile(`\A[0-9]{1,3}(\.[0-9]{1,3}){3}\z`)

// proxyConf: before the proxy starts, khaos.conf lets khaos and the controllers reach it
// (KHAOS_TO_EDGE, CTRL_TO_EDGE: then the firewall is applied again), and new nodes use it
// (NODE_PROXY).
func (a *App) proxyConf(ctx context.Context, h *host, in *Input) error {
	cf := h.conf
	edge := scalar(cf, "EDGE_SUBNET", "10.20.0.0/24")
	prefix := edge[:max(strings.LastIndexByte(edge, '.'), 0)]
	ip := scalar(cf, "PROXY_IP", "")
	if ip == "" {
		ip = prefix + ".10"
	}
	if v, ok := in.Options["--ip"]; ok {
		ip = v
	}
	if !ipRE.MatchString(ip) || !strings.HasPrefix(ip, prefix+".") {
		return usage("proxy start", in, errors.New("--ip must be an address in the edge subnet "+edge))
	}
	rule, url := "tcp:"+ip+":3128", "http://"+ip+":3128"
	apply := false
	for _, r := range []struct{ name, why string }{
		{"KHAOS_TO_EDGE", "khaos -> the edge proxy"},
		{"CTRL_TO_EDGE", "controllers -> the edge proxy"},
	} {
		rules, _ := cf.Array(r.name)
		if ruleAllows("tcp", ip, "3128", rules) {
			continue
		}
		if err := conf.Append(h.confReal, r.name, rule, r.why, a.Now()); err != nil {
			return &errs.Error{What: "can't change " + h.confPath, Why: util.Printable(err.Error()), Cause: err}
		}
		a.UI.Logf("%s: %s += \"%s\" (%s)", h.confPath, r.name, rule, r.why)
		apply = true
	}
	if scalar(cf, "NODE_PROXY", "") != url {
		if err := conf.Set(h.confReal, "NODE_PROXY", url, "proxy for new nodes (proxy start)"); err != nil {
			return &errs.Error{What: "can't change " + h.confPath, Why: util.Printable(err.Error()), Cause: err}
		}
		a.UI.Logf("%s: NODE_PROXY=\"%s\" (proxy for new nodes (proxy start))", h.confPath, url)
	} else if !apply {
		a.UI.Logf("%s already matches the proxy at %s", h.confPath, ip)
	}
	if apply {
		return a.apply(ctx, h)
	}
	return nil
}

// ruleAllows: one of rules ("PROTO:IP:PORT", any part empty for any; PROTO all) lets
// proto through to ip:port.
func ruleAllows(proto, ip, port string, rules []string) bool {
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

// apply loads the changed firewall rules: 'khaos-setup.sh apply'.
func (a *App) apply(ctx context.Context, h *host) error {
	if err := a.Apply(ctx, h.confPath); err != nil {
		return &errs.Error{
			What: "'khaos-setup.sh apply' failed", Why: "the rules are in " + h.confPath,
			Fix: []string{"fix them, then run it again: khaos-setup.sh apply"}, Cause: err,
		}
	}
	return nil
}

// setupApply runs the checkout's khaos-setup.sh apply, its output on this terminal.
func (a *App) setupApply(ctx context.Context, confPath string) error {
	cmd := exec.CommandContext(ctx, filepath.Join(a.Home, "khaos-setup.sh"), "apply") // #nosec G204 -- the checkout's, run by its root
	cmd.Env = []string{hostPath, "CONF=" + confPath}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// controllerRules: the firewall follows CONTROLLER_INTERNET and CONTROLLER_TS_PORT; it's
// applied again when they changed since it was ($STATE_DIR/controller.rules, apply's).
func (a *App) controllerRules(ctx context.Context, h *host) error {
	want := fmt.Sprintf("CONTROLLER_INTERNET=%s CONTROLLER_TS_PORT=%s",
		scalar(h.conf, "CONTROLLER_INTERNET", "0"), scalar(h.conf, "CONTROLLER_TS_PORT", ""))
	if b, err := store.Read(filepath.Join(h.stateDir, "controller.rules")); err == nil && strings.TrimRight(string(b), "\n") == want {
		return nil
	}
	a.UI.Logf("the firewall isn't set up for %s yet — applying it", want)
	return a.apply(ctx, h)
}

// ctlSettings are the controller's settings in khaos.conf as it is now.
func ctlSettings(cf *conf.Conf) controller.Settings {
	return controller.Settings{
		User: scalar(cf, "CONTROLLER_USER", "admin"), Sudo: scalar(cf, "CONTROLLER_SUDO", "1"),
		Tailscale: scalar(cf, "CONTROLLER_TAILSCALE", "0"), TSRoutes: scalar(cf, "CONTROLLER_TS_ROUTES", ""),
		TSSSH: scalar(cf, "CONTROLLER_TS_SSH", "0"), TSDNS: scalar(cf, "TS_GATEWAY_DNS", "1.1.1.1 9.9.9.9"),
		WGPort: scalar(cf, "WG_PORT", "51820"), TSPort: scalar(cf, "CONTROLLER_TS_PORT", ""),
		Internet: scalar(cf, "CONTROLLER_INTERNET", "0"), Publish: scalar(cf, "CONTROLLER_PUBLISH", ""),
		Proxy: scalar(cf, "NODE_PROXY", ""), Image: scalar(cf, "CONTROLLER_IMAGE", version.Image("controller")),
	}
}

// runControllerHost is 'controller start' on the host: the settings from khaos.conf,
// checked, the firewall applied if it needs to be, then the node manager makes it.
func runControllerHost(ctx context.Context, in *Input) error {
	a := in.App
	h, err := a.host("controller start")
	if err != nil {
		return err
	}
	cf := h.conf
	s := ctlSettings(cf)
	if s.TSPort != "" {
		if s.TSAddr = scalar(cf, "CONTROLLER_TS_ADDR", ""); s.TSAddr == "" {
			s.TSAddr = a.LANAddr(ctx) // Check says if the other hosts can't reach it
			if s.TSAddr == "" {
				return &errs.Error{What: "CONTROLLER_TS_PORT: this host has no default route to take its LAN address from", Fix: []string{"set CONTROLLER_TS_ADDR in " + h.confPath}}
			}
		}
	}
	nw, err := ctlNetwork(cf, h.stateDir)
	if err != nil {
		return err
	}
	if err := nw.Check(s); err != nil {
		return err
	}
	if s.TSAddr != "" && !slices.Contains(a.Addrs(), s.TSAddr) {
		return &errs.Error{What: "CONTROLLER_TS_ADDR: " + s.TSAddr + " isn't an address of this host"}
	}
	w, err := a.localWhere(ctx, "controller start")
	if err != nil {
		return err
	}
	d, err := a.Docker()
	if err != nil {
		return docker.Explain("can't use Docker", err)
	}
	if err := a.managerReady(ctx, d, h); err != nil { // before the firewall changes
		return err
	}
	if err := a.controllerRules(ctx, h); err != nil {
		return err
	}
	c := a.command("controller start")
	opts, secrets, err := a.resolve(ctx, c, in.Raw)
	if err != nil {
		return err
	}
	if _, ok := in.Options["--ts-authkey-file"]; !ok && s.Tailscale == "1" {
		if k := scalar(cf, "TS_AUTHKEY", ""); k != "" {
			opts = append(opts, "--ts-authkey", k)
			secrets = append(secrets, k)
		}
	}
	args := []string{
		"controller", "start", "--user", s.User, "--sudo", s.Sudo, "--tailscale", s.Tailscale,
		"--ts-routes", s.TSRoutes, "--ts-ssh", s.TSSSH, "--ts-dns", s.TSDNS, "--wg-port", s.WGPort,
		"--ts-port", s.TSPort, "--ts-addr", s.TSAddr, "--internet", s.Internet, "--publish", s.Publish,
		"--proxy", s.Proxy, "--image", s.Image,
	}
	_ = secrets // through docker exec: never in an argv, and the gate redacts its log
	if err := a.toManager(ctx, h, append(args, opts...), outWriter{a.UI}); err != nil {
		return err
	}
	if _, ok := in.Options["--ssh-config"]; ok {
		return a.sshConfig(ctx, in.Global, w, sshEdit{true, controller.Name})
	}
	return nil
}

// hostAddrs are this host's IPv4 addresses.
func hostAddrs() []string {
	addrs, _ := net.InterfaceAddrs()
	var out []string
	for _, x := range addrs {
		if n, ok := x.(*net.IPNet); ok && n.IP.To4() != nil {
			out = append(out, n.IP.String())
		}
	}
	return out
}

// parseTo is --to's hosts: other hosts only.
func parseTo(s string, self model.HostID) ([]model.HostID, error) {
	ids, err := parseHosts(s, "--to")
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if id == self {
			return nil, &errs.Error{What: "--to: " + id.String() + " is this host", Exit: errs.ExitUsage}
		}
	}
	return ids, nil
}

// scopeArgs is the --tag and --nodes given, as the node manager takes them.
func scopeArgs(in *Input) []string {
	var out []string
	for _, o := range []string{"--tag", "--nodes"} {
		if v, ok := in.Options[o]; ok {
			out = append(out, o, v)
		}
	}
	return out
}

// runCredLogin is 'cred login claude' on the host: the login container (the node manager
// makes it) on this terminal, then the token it showed, asked for here; stored and pushed
// here, then sent to the --to hosts' node managers.
func runCredLogin(ctx context.Context, in *Input) error {
	a := in.App
	if in.Args[0] != "claude" {
		return &errs.Error{What: "cred login: only claude — for the others: cred set PROVIDER (a key or token you paste)"}
	}
	w, err := a.localWhere(ctx, "cred login")
	if err != nil {
		return err
	}
	var to []model.HostID
	if v, ok := in.Options["--to"]; ok {
		if to, err = parseTo(v, w.local.id); err != nil {
			return err
		}
	}
	if !a.HaveTerminal() {
		return &errs.Error{What: "cred login needs a terminal", Fix: []string{"or: claude setup-token elsewhere, then cred set claude"}}
	}
	h := w.local
	if err := a.toManager(ctx, h, []string{"cred", "login-create", "claude"}, io.Discard); err != nil {
		return err
	}
	defer func() { _ = a.toManager(context.WithoutCancel(ctx), h, []string{"cred", "login-done"}, io.Discard) }()
	d, err := a.Docker()
	if err != nil {
		return docker.Explain("can't use Docker", err)
	}
	if c, err := d.Container(ctx, cred.LoginName); err != nil || c.Labels[model.LabelNode] != model.KindLogin {
		return &errs.Error{What: cred.LoginName + " isn't the login container"}
	}
	a.UI.Logf("Claude Code: open the URL it shows (in a browser anywhere) and sign in; paste the code the browser then shows (CODE#STATE) into claude's prompt; copy the token it prints (sk-ant-oat01-…) for the next prompt")
	t, done, err := a.Terminal()
	if err != nil {
		return &errs.Error{What: "cred login: can't use the terminal", Why: err.Error(), Cause: err}
	}
	_, err = d.StartAttached(ctx, cred.LoginName, t)
	done()
	if err != nil {
		return docker.Explain("can't start the login container", err)
	}
	v, err := a.Secret("\nThe token (sk-ant-oat01-..., not shown; empty: cancel): ")
	if err != nil {
		return &errs.Error{What: "cred login: can't read the token", Cause: err}
	}
	v = credValue(v)
	if v == "" {
		return &errs.Error{What: "no token — nothing stored"}
	}
	set := append([]string{"cred", "set", "claude", "--value", v}, scopeArgs(in)...)
	failed := a.toManager(ctx, h, set, outWriter{a.UI})
	if to != nil {
		a.UI.Logf("sending it to host(s) %s", in.Options["--to"])
		if err := a.toHosts(ctx, in.Global, &where{hosts: to, onHost: true, ctrlPrefix: h.ctrlPrefx, domain: h.domain}, set, []string{v}, outWriter{a.UI}); err != nil && failed == nil {
			failed = err
		}
	}
	return failed
}

// runCredShare is 'cred share PROVIDER --to ID[,ID]': this host's stored value to other
// hosts' node managers, as 'cred set' there. Their scope is the one it has here, unless
// --tag or --nodes is given: then only those.
func runCredShare(ctx context.Context, in *Input) error {
	a := in.App
	p, err := model.ParseProvider(in.Args[0])
	if err != nil {
		return usage("cred share", in, err)
	}
	v, ok := in.Options["--to"]
	if !ok {
		return usage("cred share", in, errors.New("cred share: --to ID[,ID...] — the hosts to send it to"))
	}
	w, err := a.localWhere(ctx, "cred share")
	if err != nil {
		return err
	}
	h := w.local
	to, err := parseTo(v, h.id)
	if err != nil {
		return err
	}
	entries, err := grant.Store{Dir: filepath.Join(h.stateDir, "creds")}.Load()
	if err != nil {
		return &errs.Error{What: "can't read this host's credentials", Why: util.Printable(err.Error()), Cause: err}
	}
	i := slices.IndexFunc(entries, func(e *grant.Entry) bool { return e.Provider == p })
	if i < 0 {
		return &errs.Error{What: "no " + p.String() + " credentials stored on this host"}
	}
	e := entries[i]
	if !e.Usable() {
		return &errs.Error{What: p.String() + " on this host can't be shared: " + e.Bad, Fix: []string{"cred set " + p.String()}}
	}
	scope := scopeArgs(in)
	if scope == nil {
		if e.Scope.Tag != (model.Tag{}) {
			scope = append(scope, "--tag", e.Scope.Tag.String())
		}
		if len(e.Scope.Nodes) > 0 {
			scope = append(scope, "--nodes", e.Scope.NodesList())
		}
	}
	val := e.Value.Reveal()
	a.UI.Logf("sending %s (%s, fingerprint %s) to host(s) %s", p, e.Var, model.Fingerprint(e.Value), v)
	set := append([]string{"cred", "set", p.String(), "--value", val}, scope...)
	return a.toHosts(ctx, in.Global, &where{hosts: to, onHost: true, ctrlPrefix: h.ctrlPrefx, domain: h.domain}, set, []string{val}, outWriter{a.UI})
}
