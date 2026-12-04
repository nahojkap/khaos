package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/gate"
	"github.com/nahojkap/khaos/internal/ssh"
	"github.com/nahojkap/khaos/internal/ui"
	"github.com/nahojkap/khaos/internal/util"
	"github.com/nahojkap/khaos/internal/version"
)

// Script is what runs the groups that aren't ported yet. The path is fixed: an override
// from the environment would let a caller choose what the node manager runs.
const Script = "/opt/khaos/khaos-nodes.sh"

// App is khaos, with the outside world it needs.
type App struct {
	Table  []*Command
	UI     ui.UI
	Env    []string
	Script string
	// Exec replaces this process; it returns only if it fails.
	Exec  func(path string, argv, env []string) error
	Stdin io.Reader
	// Gate is the node manager's gate ('khaos gate') on this App.
	Gate func() *gate.Gate
	// Docker is the Engine, for the commands that need it; it doesn't connect yet.
	Docker func() (docker.Engine, error)
	// Chown sets a file's owner without following a symlink: os.Lchown.
	Chown func(path string, uid, gid int) error
	Now   func() time.Time
	// SSH sends a command to a node manager: ssh.Runner.Run.
	SSH func(ctx context.Context, c ssh.Call) error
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
}

// New is the real App.
func New(u ui.UI) *App {
	a := &App{
		Table: Table(), UI: u, Env: os.Environ(), Script: Script, Exec: syscall.Exec, Stdin: os.Stdin,
		Docker: docker.Connect, Chown: os.Lchown, Now: time.Now, SSH: ssh.Runner{}.Run,
		ConfPath: gate.ConfPath, LogLink: "/var/log/" + gate.LogName,
	}
	a.RefreshDNS = a.refreshDNS
	a.Home, a.HostDNS, a.Euid, a.Sleep = home(), a.hostDNS, os.Geteuid, time.Sleep
	a.LANAddr, a.Firewall = lanAddr, firewall
	if st, err := os.Stdout.Stat(); err == nil && os.Getenv("NO_COLOR") == "" {
		a.OutColor = st.Mode()&os.ModeCharDevice != 0
	}
	a.Gate = func() *gate.Gate {
		return &gate.Gate{
			Env: a.Env, Stdin: a.Stdin, UI: a.UI, Roles: gate.EngineRoles(a.Docker),
			Script: a.Script, Exec: a.Exec, Umask: unix.Umask, Now: time.Now,
			Conf: gate.ConfPath, SyncKeys: gate.SyncKeysPath, Console: gate.ConsolePath,
			Ported: a.Ported,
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
	}
	if subs := a.local(rest[0]); subs != nil {
		// a group with commands that run here: the script has none of it
		if a.wantsHelp(c, rest[n:]) {
			return nil
		}
		if c.Manager != nil {
			return &errs.Error{
				What: c.Path + ": runs in the node manager",
				Fix:  []string{"on the host: khaos-nodes.sh " + c.Path + " …"},
			}
		}
		return errs.Usagef(fmt.Sprintf("khaos %s %s …", rest[0], strings.Join(subs, "|")), "%s: %s", rest[0], strings.Join(subs, ", "))
	}
	return a.fallback(append(g.forScript(), rest...))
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

// local are the commands of a group with one that runs here (Run), by their last
// words; nil for a group without any.
func (a *App) local(group string) []string {
	var out []string
	here := false
	for _, x := range a.Table {
		if words := strings.Fields(x.Path); len(words) > 1 && words[0] == group {
			out = append(out, strings.Join(words[1:], " "))
			here = here || x.Run != nil
		}
	}
	if !here {
		return nil
	}
	return out
}

func (a *App) runPorted(ctx context.Context, c *Command, g Globals, args []string) error {
	if a.wantsHelp(c, args) {
		return nil
	}
	if g.Hosts != "" || g.Identity != "" || g.Jump != "" || g.Via != "" {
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

// help is a command's help, or a group's: its commands.
func (a *App) help(c *Command) string {
	if c.Run != nil || c.Manager != nil {
		return commandHelp(c)
	}
	return groupHelp(c, a.Table)
}

// Ported is the gate's question: the Go code for an allowed command, or nil if
// khaos-nodes.sh still runs it. A group with Manager commands is all Go: an unknown
// subcommand of it is a usage error here, not the script's.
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
		in, err := parse(c, rest)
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

// fallback hands the command to khaos-nodes.sh: the same arguments and environment, no
// shell in between.
func (a *App) fallback(args []string) error {
	err := a.Exec(a.Script, append([]string{a.Script}, args...), a.Env)
	return &errs.Error{
		What:  fmt.Sprintf("'%s' isn't in this khaos yet", strings.Join(firstWord(args), " ")),
		Why:   "it still needs " + a.Script + ", which can't be run here",
		Fix:   []string{"run khaos-nodes.sh from the khaos repository"},
		Cause: err,
	}
}

// firstWord is the command among the script's arguments, for a message: never the rest,
// which can hold secrets.
func firstWord(args []string) []string {
	_, rest, err := parseGlobals(args)
	if err != nil || len(rest) == 0 {
		return nil
	}
	return rest[:1]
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
	in.App.UI.Printf("khaos %s\n", version.Version)
	return nil
}
