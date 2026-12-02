package cli

import (
	"context"
	"strings"
)

// Option is one option of a command. The same option has the same Value and Summary in
// every command that has it.
type Option struct {
	Name    string // "--tag", "-H"
	Value   string // "T"; empty for a flag
	Summary string
}

// Command is one entry of the table.
type Command struct {
	Path     string // "version", "cred set"
	Args     string // "PROVIDER", "[TOPIC]"
	Summary  string // one line
	Options  []Option
	Examples []string // at most three
	Topic    string   // more to read: khaos help TOPIC
	MaxArgs  int
	// Run is the Go code; nil for a group khaos-nodes.sh still has.
	Run func(ctx context.Context, in *Input) error
}

// Input is a parsed command line.
type Input struct {
	Args    []string
	Options map[string]string // by name; a flag's value is ""
	Global  Globals
	App     *App
}

// Globals are the options before the command.
type Globals struct {
	Hosts    string // -H
	Identity string // -i
	Jump     string // -J
	Via      string // --via
	Debug    bool   // --debug
}

// globalOptions are the options before the command, as the help shows them.
var globalOptions = []Option{
	{"-H", "ID[,ID]", "the hosts to run it on, through their node managers"},
	{"-i", "FILE", "SSH key for the node manager"},
	{"-J", "JUMP", "SSH jump host, [user@]host[:port]"},
	{"--via", "ADDR", "reach the node manager at ADDR"},
	{"--debug", "", "show the cause of an error (or KHAOS_DEBUG=1)"},
}

// Table is all of khaos's commands.
func Table() []*Command {
	return []*Command{
		{Path: "node", Summary: "khaos nodes: add, remove, keys, info, list, status"},
		{Path: "volume", Summary: "managed volumes that nodes share"},
		{Path: "cred", Summary: "credentials for the coding agents and gh"},
		{Path: "trust-group", Summary: "nodes that may drive each other's terminals"},
		{Path: "proxy", Summary: "the edge proxy and its allowed domains"},
		{Path: "controller", Summary: "this host's controller, ctl"},
		{Path: "manager", Summary: "this host's node manager"},
		{
			Path: "gate", Run: runGate,
			Summary: "The node manager's gate: what an SSH login to it runs.",
		},
		{
			Path: "version", Summary: "The version of this khaos.", Run: runVersion,
			Examples: []string{"khaos version"},
		},
		{
			Path: "help", Args: "[COMMAND]", Summary: "This help, or a command's.", MaxArgs: 2, Run: runHelp,
			Examples: []string{"khaos help", "khaos help node"},
		},
	}
}

// usage is a command's one usage line.
func (c *Command) usage() string {
	parts := []string{"khaos", c.Path}
	if c.Args != "" {
		parts = append(parts, c.Args)
	}
	for _, o := range c.Options {
		parts = append(parts, "["+o.label()+"]")
	}
	return strings.Join(parts, " ")
}

func (o Option) label() string {
	if o.Value == "" {
		return o.Name
	}
	return o.Name + " " + o.Value
}

// find is the option with the name in opts.
func find(opts []Option, name string) (Option, bool) {
	for _, o := range opts {
		if o.Name == name {
			return o, true
		}
	}
	return Option{}, false
}
