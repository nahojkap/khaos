package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/gate"
	"github.com/nahojkap/khaos/internal/ui"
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
}

// New is the real App.
func New(u ui.UI) *App {
	a := &App{Table: Table(), UI: u, Env: os.Environ(), Script: Script, Exec: syscall.Exec, Stdin: os.Stdin}
	a.Gate = func() *gate.Gate {
		return &gate.Gate{
			Env: a.Env, Stdin: a.Stdin, UI: a.UI, Roles: gate.EngineRoles(docker.Connect),
			Script: a.Script, Exec: a.Exec, Umask: unix.Umask, Now: time.Now,
			Conf: gate.ConfPath, SyncKeys: gate.SyncKeysPath, Console: gate.ConsolePath,
		}
	}
	return a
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
	for _, c := range a.Table {
		if c.Path != rest[0] {
			continue
		}
		if c.Run == nil {
			return a.fallback(append(g.forScript(), rest...))
		}
		return a.runPorted(ctx, c, g, rest[1:])
	}
	return unknown(rest[0])
}

func (a *App) runPorted(ctx context.Context, c *Command, g Globals, args []string) error {
	for _, x := range args {
		if x == "-h" || x == "--help" {
			a.UI.Printf("%s", commandHelp(c))
			return nil
		}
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
