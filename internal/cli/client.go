package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nahojkap/khaos/internal/conf"
	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	nodemgr "github.com/nahojkap/khaos/internal/manager"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/ssh"
	"github.com/nahojkap/khaos/internal/ui"
	"github.com/nahojkap/khaos/internal/util"
	"github.com/nahojkap/khaos/internal/version"
)

// The client: a command from a command line always goes to a node manager — this host's
// with 'docker exec' into its gate, as the host's caller, another host's over SSH. What
// the node manager can't read (the caller's files, downloads, the terminal) is read here
// first, and what's done to the caller's own files (--ssh-config) is done here after.

// where is where a command line's command runs.
type where struct {
	local  *host          // this host, through its node manager
	hosts  []model.HostID // or these hosts', over SSH
	onHost bool           // this is a khaos host: other hosts' node managers by their address
	// for the node managers' addresses, and the names --ssh-config forgets
	ctrlPrefix, domain string
}

var (
	hostsRE = regexp.MustCompile(`\A[0-9]{1,3}(,[0-9]{1,3})*\z`)
	jumpRE  = regexp.MustCompile(`\A([a-z_][a-z0-9_.-]{0,31}@)?[A-Za-z0-9][A-Za-z0-9.-]{0,252}(:[0-9]{1,5})?\z`)
	viaRE   = regexp.MustCompile(`\A[A-Za-z0-9][A-Za-z0-9.:-]{0,252}\z`)
	// GitHub's user names
	githubRE = regexp.MustCompile(`\A[A-Za-z0-9](-?[A-Za-z0-9]){0,38}\z`)
)

// parseHosts is -H's list (or KHAOS_HOST's); nil for "".
func parseHosts(s, what string) ([]model.HostID, error) {
	if s == "" {
		return nil, nil
	}
	bad := errs.Usagef(overviewUsage, "%s: host ids, e.g. 2 or 1,2 (got '%s')", what, util.Printable(s))
	if !hostsRE.MatchString(s) {
		return nil, bad
	}
	var ids []model.HostID
	for _, x := range strings.Split(s, ",") {
		id, err := model.ParseHostID(x)
		if err != nil {
			return nil, bad
		}
		if slices.Contains(ids, id) {
			return nil, errs.Usagef(overviewUsage, "%s: host %s twice", what, id)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// checkGlobals refuses a jump host or address that isn't one: they end up in ssh's
// arguments and in ~/.ssh/config.
func (a *App) checkGlobals(g Globals) error {
	for what, j := range map[string]string{"-J": g.Jump, "KHAOS_JUMP": a.env("KHAOS_JUMP")} {
		if j != "" && !jumpRE.MatchString(j) {
			return errs.Usagef(overviewUsage, "%s: a jump host is [user@]host[:port], got '%s'", what, util.Printable(j))
		}
	}
	if g.Via != "" && !viaRE.MatchString(g.Via) {
		return errs.Usagef(overviewUsage, "--via: an address or host name, got '%s'", util.Printable(g.Via))
	}
	return nil
}

// confPath is khaos.conf here: CONF, or the checkout's.
func (a *App) confPath() string {
	if p := a.env("CONF"); p != "" {
		return p
	}
	return filepath.Join(a.Home, "khaos.conf")
}

// here is this host, if khaos runs on one: its khaos.conf, as root, with Docker and the
// khaos network. Otherwise the error says why not.
func (a *App) here(ctx context.Context, what string) (*host, error) {
	other := "use -H <host-id> to go through a node manager"
	p := a.confPath()
	if _, err := os.Stat(p); err != nil {
		if a.env("KHAOS_HOST") != "" {
			return nil, &errs.Error{What: "'" + what + "' runs on the host itself, not in a controller"}
		}
		return nil, &errs.Error{What: "no " + util.Printable(p) + " here, so this isn't a khaos host", Fix: []string{other}}
	}
	if a.Euid() != 0 {
		return nil, &errs.Error{What: what + ": run as root", Fix: []string{"sudo khaos " + what + " …", "or " + other}}
	}
	h, err := a.host(what)
	if err != nil {
		return nil, err
	}
	net, err := confValue(h.conf, "KHAOS_NET", "khaos", netRE)
	if err != nil {
		return nil, err
	}
	d, err := a.Docker()
	if err == nil {
		err = d.Network(ctx, net)
	}
	if err != nil {
		return nil, &errs.Error{
			What:  "Docker or the '" + net + "' network isn't available",
			Fix:   []string{"sudo khaos-setup.sh up first", "or " + other},
			Cause: err,
		}
	}
	return h, nil
}

// where works out where a command goes: -H's hosts (or, in a controller, KHAOS_HOST's),
// this host's own node manager if that's one of them, or this host's without them.
func (a *App) where(ctx context.Context, g Globals, what string) (*where, error) {
	list, explicit, from := g.Hosts, true, "-H"
	if list == "" {
		list, explicit, from = a.env("KHAOS_HOST"), false, "KHAOS_HOST"
	}
	ids, err := parseHosts(list, from)
	if err != nil {
		return nil, err
	}
	h, notHere := a.here(ctx, what)
	w := &where{onHost: h != nil, ctrlPrefix: "10.21", domain: "khaos.internal"}
	if h != nil {
		w.ctrlPrefix, w.domain = h.ctrlPrefx, h.domain
	} else if cf, err := conf.Load(a.confPath()); err == nil {
		// a client with a khaos.conf, not as root: its prefix and domain all the same
		w.ctrlPrefix, _ = confValue(cf, "CTRL_PREFIX", w.ctrlPrefix, prefixRE)
		w.domain, _ = confValue(cf, "DNS_DOMAIN", w.domain, domainRE)
		if w.ctrlPrefix == "" || w.domain == "" {
			w.ctrlPrefix, w.domain = "10.21", "khaos.internal"
		}
	}
	switch {
	case len(ids) == 0 && h == nil:
		return nil, notHere
	case len(ids) == 0,
		h != nil && g.Via == "" && len(ids) == 1 && ids[0] == h.id,
		h != nil && !explicit: // KHAOS_HOST, but on a host: its own
		w.local = h
		return w, nil
	case g.Via != "" && len(ids) > 1:
		return nil, errs.Usagef(overviewUsage, "--via only works with a single -H")
	}
	w.hosts = ids
	return w, nil
}

// addr is where ssh reaches host id's node manager: --via, else its address from a host
// (a host doesn't resolve khaos names; the tunnel carries it), else its DNS name.
func (w *where) addr(g Globals, id model.HostID) string {
	switch {
	case g.Via != "":
		return g.Via
	case w.onHost:
		return fmt.Sprintf("%s.%s.4", w.ctrlPrefix, id)
	}
	return fmt.Sprintf("nodemgr.ctl.h%s.%s", id, w.domain)
}

// id is the one host a command goes to.
func (w *where) id() model.HostID {
	if w.local != nil {
		return w.local.id
	}
	return w.hosts[0]
}

// jump is the jump host for this client: -J, else KHAOS_JUMP, never in a controller (it
// reaches node managers and nodes directly). For node managers not on a host either: the
// tunnel goes there. For --ssh-config's ProxyJump on a host too: the user's own ssh there
// doesn't resolve khaos names, so it needs the bastion like any outside client.
func (a *App) jump(g Globals, forSSHConfig, onHost bool) string {
	if g.Jump != "" {
		return g.Jump
	}
	j := a.env("KHAOS_JUMP")
	if j == "" || a.env("KHAOS_HOST") != "" || !forSSHConfig && onHost {
		return ""
	}
	return j
}

// client runs a node manager's command from a command line.
func (a *App) client(ctx context.Context, c *Command, g Globals, args []string) error {
	if a.env("NODEMGR") != "" {
		return &errs.Error{What: c.Path + ": comes to the node manager through its gate (khaos gate)"}
	}
	if a.wantsHelp(c, args) {
		return nil
	}
	in, err := parse(c, args)
	if err != nil {
		return err
	}
	in.Global, in.App = g, a
	if err := a.checkGlobals(g); err != nil {
		return err
	}
	_, sshCfg := in.Options["--ssh-config"]
	if sshCfg && strings.Contains(g.Hosts, ",") {
		return errs.Usagef(c.usage(), "--ssh-config needs a single host (-H ID)")
	}
	w, err := a.where(ctx, g, c.Path)
	if err != nil {
		return err
	}
	if w.local == nil {
		switch {
		case c.HostOnly:
			return &errs.Error{What: fmt.Sprintf("'%s' runs on the host itself (without -H)", c.Path)}
		case c.OneHost && len(w.hosts) > 1:
			return errs.Usagef(c.usage(), "%s: one host at a time (got -H %s)", c.Path, g.Hosts)
		case in.All["--mount"] != nil:
			return &errs.Error{What: "--mount: a host folder only means something on its own host", Fix: []string{"run it there, without -H"}}
		}
	} else if err := a.beforeOnHost(ctx, c, in, w.local); err != nil {
		return err
	}
	send, secrets, err := a.resolve(ctx, c, args)
	if err != nil {
		return err
	}
	if err := a.send(ctx, g, w, append(strings.Fields(c.Path), send...), secrets, outWriter{a.UI}); err != nil {
		return err
	}
	if sshCfg {
		return a.sshConfig(ctx, g, w, sshConfigOf(c.Path, in))
	}
	return nil
}

// beforeOnHost is what a command needs of the host before its node manager runs it.
func (a *App) beforeOnHost(ctx context.Context, c *Command, in *Input, h *host) error {
	switch {
	case c.Path == "node add" && in.All["--mount"] != nil:
		return a.rootsCurrent(ctx, h)
	case c.Path == "proxy start":
		return a.proxyConf(ctx, h, in)
	}
	return nil
}

// resolve is args as the node manager takes them: files and downloads read here
// (--key-file, --github, --value-file, --ts-authkey-file), the client's own options
// (--ssh-config) taken off, and for 'cred set' without a file the value asked for. The
// secrets are what the result carries that no output may show.
func (a *App) resolve(ctx context.Context, c *Command, args []string) (out, secrets []string, err error) {
	asked := false
	for i := 0; i < len(args); i++ {
		x := args[i]
		if x == "--" {
			out = append(out, args[i:]...)
			break
		}
		o, ok := find(c.Options, x)
		switch {
		case ok && x == "--ssh-config":
			continue
		case !ok || o.Value == "":
			out = append(out, x)
			continue
		}
		i++
		v := args[i] // parse has seen it there
		switch x {
		case "--key-file":
			text, err := a.readArg(v, false)
			if err != nil {
				return nil, nil, err
			}
			out = append(out, "--key", text)
		case "--github":
			keys, err := a.github(ctx, v)
			if err != nil {
				return nil, nil, err
			}
			out = append(out, "--key", keys)
		case "--value-file", "--ts-authkey-file":
			s, err := a.readArg(v, x == "--value-file")
			if err != nil {
				return nil, nil, err
			}
			if x == "--value-file" {
				s = credValue(s)
			}
			out = append(out, strings.TrimSuffix(x, "-file"), s)
			secrets = append(secrets, s)
			asked = true
		default:
			out = append(out, x, v)
		}
	}
	if c.Path == "cred set" && !asked {
		v, err := a.ask(args[0] + " token or key (not shown): ")
		if err != nil {
			return nil, nil, &errs.Error{What: "cred set: no terminal to ask on", Fix: []string{"give it in a file: --value-file FILE (- for stdin)"}, Cause: err}
		}
		v = credValue(v)
		out = append(out, "--value", v)
		secrets = append(secrets, v)
	}
	return out, secrets, nil
}

// readArg is a file's text without its last line ends (as $(<FILE) has it); with
// stdin, "-" is stdin, and carriage returns are dropped (a value pasted on Windows).
func (a *App) readArg(path string, stdin bool) (string, error) {
	var b []byte
	var err error
	if stdin && path == "-" {
		b, err = io.ReadAll(io.LimitReader(a.Stdin, 1<<20))
	} else {
		b, err = os.ReadFile(path) // #nosec G304 -- the caller's own file, read for them
	}
	if err != nil {
		return "", &errs.Error{What: "can't read " + util.Printable(path), Why: util.Printable(errors.Unwrap(err).Error()), Cause: err}
	}
	s := string(b)
	if stdin {
		s = strings.ReplaceAll(s, "\r", "")
	}
	return strings.TrimRight(s, "\n"), nil
}

// credValue is a credential as given, without what copying and pasting it adds: spaces
// and line breaks (a long token wrapped where it was copied, a file's line ends) and a
// terminal's bracketed-paste markers. A value never has any of them (model.CredVar).
func credValue(s string) string {
	s = strings.NewReplacer("\x1b[200~", "", "\x1b[201~", "").Replace(s)
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune("\r\n\t ", r) {
			return -1
		}
		return r
	}, s)
}

// ask asks for a secret on the terminal.
func (a *App) ask(prompt string) (string, error) { return a.Secret(prompt) }

// github is a GitHub user's public keys.
func (a *App) github(ctx context.Context, user string) (string, error) {
	if !githubRE.MatchString(user) {
		return "", &errs.Error{What: "--github: '" + util.Printable(user) + "' isn't a GitHub user name", Exit: errs.ExitUsage}
	}
	keys, err := a.Fetch(ctx, "https://github.com/"+user+".keys")
	if err != nil {
		return "", &errs.Error{
			What: "could not fetch the keys of GitHub user '" + user + "'", Why: util.Printable(err.Error()),
			Fix: []string{"no internet here? give the keys with --key-file"}, Cause: err,
		}
	}
	keys = strings.TrimRight(keys, "\n")
	if strings.TrimSpace(keys) == "" {
		return "", &errs.Error{What: "GitHub user '" + user + "' has no public keys"}
	}
	return keys, nil
}

// fetch is a small document from the web.
func fetch(ctx context.Context, url string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	res, err := http.DefaultClient.Do(req) // #nosec G704 -- github.com, a checked user name
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return "", errors.New(res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	return string(b), err
}

// send runs args in w's node managers; their output to out.
func (a *App) send(ctx context.Context, g Globals, w *where, args, secrets []string, out io.Writer) error {
	if w.local != nil {
		return a.toManager(ctx, w.local, args, out)
	}
	return a.toHosts(ctx, g, w, args, secrets, out)
}

// toManager runs args in this host's node manager, through its gate, as the host's caller.
func (a *App) toManager(ctx context.Context, h *host, args []string, out io.Writer) error {
	d, err := a.Docker()
	if err != nil {
		return docker.Explain("can't use Docker", err)
	}
	if err := a.managerReady(ctx, d, h); err != nil {
		return err
	}
	code, err := d.Exec(ctx, nodemgr.Name, docker.Exec{
		Argv: []string{nodemgr.Binary, "gate"}, Env: []string{"KHAOS_CALLER=host:" + a.caller()},
		Stdin: strings.NewReader(nulJoin(version.Stated(args))), Stdout: out, Stderr: errWriter{a.UI},
	})
	switch {
	case err != nil:
		return docker.Explain("can't reach the node manager", err)
	case code != 0: // it said why
		return &errs.Error{What: "the node manager refused or failed the command", Exit: code, Shown: true}
	}
	return nil
}

// managerReady is nil if the node manager runs, with this khaos's version: the same
// commands and options.
func (a *App) managerReady(ctx context.Context, d docker.Engine, h *host) error {
	c, err := d.Container(ctx, nodemgr.Name)
	switch {
	case errors.Is(err, docker.ErrNotFound) || err == nil && c.Labels[model.LabelNode] != model.KindManager:
		return &errs.Error{
			What: "the node manager isn't running, and all node changes go through it",
			Fix:  []string{"start it: sudo khaos manager start --key-file <admin key.pub>"},
		}
	case err != nil:
		return docker.Explain("can't look at the node manager", err)
	case c.State != "running":
		return &errs.Error{What: "the node manager (nodemgr) isn't running", Fix: []string{"docker logs nodemgr", "sudo khaos manager start"}}
	}
	theirs, err := nodemgr.Version(ctx, d)
	if err == nil && theirs == version.Version {
		return nil
	}
	if theirs == "" {
		theirs = "an unknown version"
	}
	what := fmt.Sprintf("the node manager runs khaos %s, not this khaos's %s", theirs, version.Version)
	want, _ := confValue(h.conf, "NODE_MGR_IMAGE", version.Image("nodemgr"), model.ImageRE)
	if img, err := d.Image(ctx, want); err != nil || img.ID != c.Image {
		return &errs.Error{What: what, Why: "it was made from an older image than " + want, Fix: []string{"recreate it: sudo khaos manager start"}}
	}
	fix := version.ImageFix("", "NODE_MGR_IMAGE", "build both in one go: cd "+a.Home+" && make images")
	for i := range fix {
		fix[i] += ", then: sudo khaos manager start"
	}
	return &errs.Error{What: what, Fix: fix}
}

// caller is who runs khaos on the host, for the audit log: under sudo, the user who ran it.
func (a *App) caller() string {
	ok := regexp.MustCompile(`\A[A-Za-z0-9._-]{1,64}\z`)
	if u := a.env("SUDO_USER"); ok.MatchString(u) {
		return u
	}
	if u := a.User(); ok.MatchString(u) {
		return u
	}
	return "uid-" + strconv.Itoa(a.Euid())
}

func currentUser() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return u.Username
}

// toHosts runs args in node managers over SSH; several hosts one after the other, each
// under a heading, all of them even if one fails.
func (a *App) toHosts(ctx context.Context, g Globals, w *where, args, secrets []string, out io.Writer) error {
	sudo := a.env("SUDO_USER") != "" && a.env("SSH_AUTH_SOCK") == "" && g.Identity == ""
	if sudo {
		// sudo drops SSH_AUTH_SOCK: ssh as root can't use the caller's agent. Root may have
		// keys of its own, so it's only a warning.
		a.UI.Warnf("running under sudo without your SSH agent — if the node manager says 'Permission denied',")
		a.UI.Warnf("run: sudo --preserve-env=SSH_AUTH_SOCK khaos …   (or give your key with -i)")
	}
	p, err := a.pins()
	if err != nil {
		return err
	}
	var failed []string
	for _, id := range w.hosts {
		if len(w.hosts) > 1 {
			_, _ = fmt.Fprintf(out, "\n### host %s\n", id)
		}
		addr := w.addr(g, id)
		err := notPinned(id, addr)
		if p.known(id) { // only to the key recorded for it
			err = a.SSH(ctx, ssh.Call{
				Target:   ssh.Target{Host: id.String(), Addr: "nodemgr@" + addr, Sudo: sudo},
				Identity: g.Identity, Jump: a.jump(g, false, w.onHost), Options: p.options(id),
				Args: version.Stated(args), Secrets: secrets, Stdout: out, Stderr: errWriter{a.UI},
			})
		}
		if err == nil {
			continue
		}
		if len(w.hosts) == 1 {
			return err
		}
		a.UI.Errorf("%s", errs.Render(err, g.Debug || a.env("KHAOS_DEBUG") == "1"))
		failed = append(failed, id.String())
	}
	if failed != nil {
		return &errs.Error{What: "failed on host(s) " + strings.Join(failed, ", ")}
	}
	return nil
}

// hostSend runs args in host id's node manager: this host's directly if it's this one,
// else over SSH. For a client command that goes to several hosts in turn.
func (a *App) hostSend(ctx context.Context, g Globals, id model.HostID, args []string, out io.Writer) error {
	w, err := a.where(ctx, Globals{Hosts: id.String(), Identity: g.Identity, Jump: g.Jump, Debug: g.Debug}, args[0])
	if err != nil {
		return err
	}
	return a.send(ctx, g, w, args, nil, out)
}

func nulJoin(args []string) string {
	var b strings.Builder
	for _, x := range args {
		b.WriteString(x)
		b.WriteByte(0)
	}
	return b.String()
}

// outWriter and errWriter pass a node manager's output on to the UI as it comes.
type outWriter struct{ ui ui.UI }

func (w outWriter) Write(p []byte) (int, error) { w.ui.Printf("%s", p); return len(p), nil }

type errWriter struct{ ui ui.UI }

func (w errWriter) Write(p []byte) (int, error) { w.ui.Errorf("%s", p); return len(p), nil }

// facts are 'node info NAME --machine”s lines, from w's node manager.
func (a *App) facts(ctx context.Context, g Globals, w *where, name string) (map[string]string, error) {
	var out bytes.Buffer
	if err := a.send(ctx, g, w, []string{"node", "info", name, "--machine"}, nil, &out); err != nil {
		return nil, err
	}
	f := map[string]string{}
	for _, l := range strings.Split(out.String(), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok && k != "" {
			f[k] = v
		}
	}
	return f, nil
}
