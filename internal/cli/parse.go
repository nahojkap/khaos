package cli

import (
	"slices"
	"strings"

	"github.com/nahojkap/khaos/internal/errs"
)

// parseGlobals takes the options before the command off args.
func parseGlobals(args []string) (Globals, []string, error) {
	var g Globals
	for len(args) > 0 {
		o, ok := find(globalOptions, args[0])
		if !ok {
			if strings.HasPrefix(args[0], "-") && args[0] != "-h" && args[0] != "--help" {
				return g, nil, errs.Usagef(overviewUsage, "unknown option '%s'", args[0])
			}
			return g, args, nil
		}
		if o.Value == "" { // --debug, the only flag
			g.Debug = true
			args = args[1:]
			continue
		}
		if len(args) < 2 || args[1] == "" {
			return g, nil, errs.Usagef(overviewUsage, "%s needs a value (%s)", o.Name, o.Value)
		}
		switch o.Name {
		case "-H":
			g.Hosts = args[1]
		case "-i":
			g.Identity = args[1]
		case "-J":
			g.Jump = args[1]
		case "--via":
			g.Via = args[1]
		}
		args = args[2:]
	}
	return g, nil, nil
}

// forScript is the globals as khaos-nodes.sh takes them; it doesn't know --debug.
func (g Globals) forScript() []string {
	var out []string
	for _, o := range [][2]string{{"-H", g.Hosts}, {"-i", g.Identity}, {"-J", g.Jump}, {"--via", g.Via}} {
		if o[1] != "" {
			out = append(out, o[0], o[1])
		}
	}
	return out
}

// parse reads a ported command's arguments. After "--" everything is an argument.
func parse(c *Command, args []string) (*Input, error) {
	in := &Input{Options: map[string]string{}, All: map[string][]string{}}
	for len(args) > 0 {
		a := args[0]
		args = args[1:]
		if a == "--" {
			in.Args = append(in.Args, args...)
			in.Tail = args
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			in.Args = append(in.Args, a)
			continue
		}
		o, ok := find(c.Options, a)
		if !ok {
			// only the name: "--value=…" could be a secret
			name, _, _ := strings.Cut(a, "=")
			return nil, errs.Usagef(c.usage(), "%s: unknown option '%s'", c.Path, name)
		}
		many := slices.Contains(c.Many, o.Name)
		if _, twice := in.Options[o.Name]; twice {
			return nil, errs.Usagef(c.usage(), "%s: %s given twice", c.Path, o.Name)
		}
		if o.Value == "" {
			in.Options[o.Name] = ""
			continue
		}
		if len(args) == 0 {
			return nil, errs.Usagef(c.usage(), "%s: %s needs a value (%s)", c.Path, o.Name, o.Value)
		}
		if many {
			in.All[o.Name] = append(in.All[o.Name], args[0])
		} else {
			in.Options[o.Name] = args[0]
		}
		args = args[1:]
	}
	if len(in.Args) > c.MaxArgs {
		return nil, errs.Usagef(c.usage(), "%s: too many arguments", c.Path)
	}
	if len(in.Args) < c.MinArgs {
		return nil, errs.Usagef(c.usage(), "%s: missing %s", c.Path, c.Args)
	}
	return in, nil
}
