package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/gate"
	"github.com/nahojkap/khaos/internal/ssh"
	"github.com/nahojkap/khaos/internal/tty"
	"github.com/nahojkap/khaos/internal/ui"
	"github.com/nahojkap/khaos/internal/util"
	"github.com/nahojkap/khaos/internal/version"
)

// App is khaos, with the outside world it needs.
type App struct {
	Table []*Command
	UI    ui.UI
	Env   []string
	Stdin io.Reader
	// Gate is the node manager's gate ('khaos gate') on this App.
	Gate func() *gate.Gate
	// Docker is the Engine, for the commands that need it; it doesn't connect yet.
	Docker func() (docker.Engine, error)
	// Chown sets a file's owner without following a symlink: os.Lchown.
	Chown func(path string, uid, gid int) error
	Now   func() time.Time
	// SSH sends a command to a node manager: ssh.Runner.Run; HostKey is a node manager's
	// key as ssh sees it, not trusted yet: ssh.Runner.HostKey.
	SSH     func(ctx context.Context, c ssh.Call) error
	HostKey func(ctx context.Context, t ssh.Target, jump, alias string) (string, error)
	// ConfPath is the host's khaos.conf in the node manager (gate.ConfPath), for
	// 'khaos sync'; LogLink is where it links the audit log ("": nowhere).
	ConfPath, LogLink string
	// RefreshDNS writes the DNS records again after a node change (refreshDNS).
	RefreshDNS func(ctx context.Context)

	// On the host itself:
	// Home is the checkout khaos was built in (bin/khaos's folder's parent): its
	// khaos.conf is the default CONF, and its khaos-setup.sh writes the DNS records.
	Home string
	// HostDNS writes the DNS records again, with the host's khaos.conf (hostDNS).
	HostDNS func(ctx context.Context, conf string)
	Euid    func() int
	// OutColor: stdout is a terminal, and NO_COLOR isn't set.
	OutColor bool
	Sleep    func(time.Duration)
	// LANAddr is the host's default route's address (lanAddr); Firewall its KHAOS-FWD
	// chain (firewall).
	LANAddr  func(ctx context.Context) string
	Firewall func(ctx context.Context) (string, error)
	// Addrs are the host's IPv4 addresses (hostAddrs); Apply runs khaos-setup.sh apply
	// with this khaos.conf (setupApply).
	Addrs func() []string
	Apply func(ctx context.Context, conf string) error

	// The client's:
	// User is who runs khaos (not under sudo: SUDO_USER says that); LookupUser finds a
	// user's home.
	User       func() string
	LookupUser func(name string) (*user.User, error)
	// Fetch is a small document from the web (--github's keys).
	Fetch func(ctx context.Context, url string) (string, error)
	// Secret asks on the terminal, without echo (tty.Secret); HaveTerminal: stdin and
	// stdout are one; Terminal is it for a container, and what to do after.
	Secret       func(prompt string) (string, error)
	Ask          func(prompt string) (string, error) // a line, echoed (tty.Line)
	HaveTerminal func() bool
	Terminal     func() (docker.Terminal, func(), error)
}

// New is the real App.
func New(u ui.UI) *App {
	a := &App{
		Table: Table(), UI: u, Env: os.Environ(), Stdin: os.Stdin,
		Docker: docker.Connect, Chown: os.Lchown, Now: time.Now, SSH: ssh.Runner{}.Run,
		ConfPath: gate.ConfPath, LogLink: "/var/log/" + gate.LogName,
	}
	a.RefreshDNS = a.refreshDNS
	a.Home, a.HostDNS, a.Euid, a.Sleep = home(), a.hostDNS, os.Geteuid, time.Sleep
	a.LANAddr, a.Firewall, a.Addrs, a.Apply = lanAddr, firewall, hostAddrs, a.setupApply
	a.User, a.LookupUser, a.Fetch = currentUser, user.Lookup, fetch
	a.Secret, a.HaveTerminal, a.Terminal, a.Ask = tty.Secret, haveTerminal, terminal, tty.Line
	a.HostKey = ssh.Runner{}.HostKey
	if st, err := os.Stdout.Stat(); err == nil && os.Getenv("NO_COLOR") == "" {
		a.OutColor = st.Mode()&os.ModeCharDevice != 0
	}
	a.Gate = func() *gate.Gate {
		return &gate.Gate{
			Env: a.Env, Stdin: a.Stdin, UI: a.UI, Roles: gate.EngineRoles(a.Docker),
			Umask: unix.Umask, Now: time.Now,
			Conf: gate.ConfPath, SyncKeys: gate.SyncKeysPath, Console: gate.ConsolePath,
			Ported: a.Ported, Version: version.Version,
		}
	}
	return a
}

// home is the checkout this khaos is in: its executable is CHECKOUT/bin/khaos.
func home() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return filepath.Dir(filepath.Dir(exe))
}

// Main runs a command line (without the program's name) and gives the exit code.
func (a *App) Main(ctx context.Context, args []string) int {
	g, rest, err := parseGlobals(args)
	debug := g.Debug || a.env("KHAOS_DEBUG") == "1"
	if err == nil {
		err = a.run(ctx, g, rest)
	}
	if err != nil {
		a.UI.Errorf("%s", errs.Render(err, debug))
	}
	return errs.ExitCode(err)
}

func (a *App) run(ctx context.Context, g Globals, rest []string) error {
	if len(rest) == 0 {
		return errs.Usagef(overviewUsage, "no command (see khaos help)")
	}
	if rest[0] == "-h" || rest[0] == "--help" {
		g, rest = Globals{Debug: g.Debug}, []string{"help"}
	}
	c, n := a.match(rest)
	switch {
	case c == nil:
		return unknown(rest[0])
	case c.Run != nil:
		return a.runPorted(ctx, c, g, rest[n:])
	case c.Manager != nil:
		return a.client(ctx, c, g, rest[n:])
	}
	// a group: its help, and with anything but --help, a usage error
	args := rest[n:]
	if a.wantsHelp(c, args) {
		return nil
	}
	if len(args) > 0 {
		// the first word of commands of their own ('proxy domains'): which of them
		var more []string
		for _, s := range subcommands(c, a.Table) {
			if rest, ok := strings.CutPrefix(s, args[0]+" "); ok {
				more = append(more, rest)
			}
		}
		if more != nil {
			p := c.Path + " " + args[0]
			return errs.Usagef("khaos "+p+" "+strings.Join(more, "|")+" …", "%s: which command? (%s)", p, strings.Join(more, ", "))
		}
		return errs.Usagef(c.usage()+" "+strings.Join(subcommands(c, a.Table), "|")+" …", "%s: no command '%s' (see khaos help %s)", c.Path, util.Printable(args[0]), c.Path)
	}
	a.UI.Printf("%s", a.help(c))
	return &errs.Error{What: c.Path + ": which command?", Exit: errs.ExitUsage, Shown: true}
}

// match is the command of the table that args start with (the longest), and its number
// of words.
func (a *App) match(args []string) (*Command, int) {
	var c *Command
	n := 0
	for _, x := range a.Table {
		words := strings.Fields(x.Path)
		if len(words) > n && len(args) >= len(words) && slices.Equal(args[:len(words)], words) {
			c, n = x, len(words)
		}
	}
	return c, n
}

// subcommands are a group's commands, by their words after the group's.
func subcommands(g *Command, table []*Command) []string {
	var out []string
	for _, c := range table {
		if rest, ok := strings.CutPrefix(c.Path, g.Path+" "); ok {
			out = append(out, rest)
		}
	}
	return out
}

// command is the table's command at path.
func (a *App) command(path string) *Command {
	for _, c := range a.Table {
		if c.Path == path {
			return c
		}
	}
	return nil
}

func (a *App) runPorted(ctx context.Context, c *Command, g Globals, args []string) error {
	if a.wantsHelp(c, args) {
		return nil
	}
	if !c.Hosts && (g.Hosts != "" || g.Identity != "" || g.Jump != "" || g.Via != "") {
		return errs.Usagef(c.usage(), "%s: runs here, without -H, -i, -J and --via", c.Path)
	}
	in, err := parse(c, args)
	if err != nil {
		return err
	}
	in.Global, in.App = g, a
	return c.Run(ctx, in)
}

// wantsHelp prints the command's help (a group's, for a group) if args ask for it.
func (a *App) wantsHelp(c *Command, args []string) bool {
	for _, x := range args {
		if x == "--" {
			break
		}
		if x == "-h" || x == "--help" {
			a.UI.Printf("%s", a.help(c))
			return true
		}
	}
	return false
}

// help is a command's help, or a group's: its commands, then its topic.
func (a *App) help(c *Command) string {
	if c.Run != nil || c.Manager != nil {
		return commandHelp(c)
	}
	h := groupHelp(c, a.Table)
	if t, ok := topic(c.Path); ok {
		h += "\n" + t
	}
	return h
}

// Ported is the gate's question: the Go code for an allowed command, or nil if khaos
// has none. An unknown subcommand of a group is a usage error.
func (a *App) Ported(args []string) gate.Handler {
	if len(args) == 0 {
		return nil
	}
	var c *Command
	var group []string
	for _, x := range a.Table {
		words := strings.Fields(x.Path)
		if x.Manager == nil || words[0] != args[0] {
			continue
		}
		group = append(group, strings.Join(words[1:], " "))
		if len(args) >= len(words) && slices.Equal(args[:len(words)], words) && (c == nil || len(words) > len(strings.Fields(c.Path))) {
			c = x
		}
	}
	switch {
	case group == nil:
		return nil
	case c == nil:
		return func(context.Context, *gate.Request) error {
			return errs.Usagef(fmt.Sprintf("khaos %s %s …", args[0], strings.Join(group, "|")),
				"%s: %s", args[0], strings.Join(group, ", "))
		}
	}
	return func(ctx context.Context, r *gate.Request) error {
		rest := r.Args[len(strings.Fields(c.Path)):]
		if a.wantsHelp(c, rest) {
			return nil
		}
		in, err := parseWith(c, c.gateOptions(), rest)
		if err == nil {
			in.App, in.Request = a, r
			err = c.Manager(ctx, in)
		}
		return printable(err)
	}
}

// printable is err with control characters escaped in what the caller sees: messages
// quote the caller's arguments, and a remote caller's text mustn't reach the host's
// terminal or forge a line of the message.
func printable(err error) error {
	if err == nil {
		return nil
	}
	var e *errs.Error
	if !errors.As(err, &e) {
		return &errs.Error{What: util.Printable(err.Error()), Cause: err}
	}
	out := *e
	out.What, out.Why, out.Usage = util.Printable(e.What), util.Printable(e.Why), util.Printable(e.Usage)
	out.Fix = make([]string, len(e.Fix))
	for i, f := range e.Fix {
		out.Fix[i] = util.Printable(f)
	}
	return &out
}

func (a *App) env(name string) string {
	for _, e := range a.Env {
		if v, ok := strings.CutPrefix(e, name+"="); ok {
			return v
		}
	}
	return ""
}

func unknown(name string) error {
	return errs.Usagef(overviewUsage, "unknown command '%s' (see khaos help)", name)
}

func runGate(ctx context.Context, in *Input) error { return in.App.Gate().Run(ctx) }

func runVersion(_ context.Context, in *Input) error {
	if _, ok := in.Options["--images"]; ok {
		// what khaos runs, for khaos-setup.sh (the WireGuard image) and the curious
		for _, name := range version.Infrastructure {
			in.App.UI.Printf("%s=%s\n", name, version.Image(name))
		}
		in.App.UI.Printf("node=%s\n", version.NodeImage())
		return nil
	}
	in.App.UI.Printf("khaos %s\n", version.Version)
	return nil
}
