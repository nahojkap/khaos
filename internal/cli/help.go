package cli

import (
	"context"
	"fmt"
	"strings"
)

const overviewUsage = "khaos [-H ID[,ID]] [-i FILE] [-J JUMP] [--via ADDR] [--debug] COMMAND …"

// overview is the help without a command.
func overview(table []*Command) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Usage: khaos [OPTIONS] COMMAND …\n\nCommands:\n")
	var rows [][2]string
	for _, c := range table {
		if !strings.Contains(c.Path, " ") { // groups; their commands are in the group's help
			rows = append(rows, [2]string{c.Path, strings.TrimSuffix(c.Summary, ".")})
		}
	}
	columns(&b, rows)
	b.WriteString("\nOptions, before the command:\n")
	columns(&b, optionRows(globalOptions))
	b.WriteString("\nMore: khaos help COMMAND\n")
	return b.String()
}

// commandHelp is a ported command's help; every command's has this layout.
func commandHelp(c *Command) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Usage: %s\n\n%s\n", c.usage(), c.Summary)
	if len(c.Options) > 0 {
		b.WriteString("\nOptions:\n")
		columns(&b, optionRows(c.Options))
	}
	if len(c.Examples) > 0 {
		b.WriteString("\nExamples:\n")
		for _, e := range c.Examples {
			fmt.Fprintf(&b, "  %s\n", e)
		}
	}
	if c.Topic != "" {
		fmt.Fprintf(&b, "\nMore: khaos help %s\n", c.Topic)
	}
	return b.String()
}

func optionRows(opts []Option) [][2]string {
	var rows [][2]string
	for _, o := range opts {
		rows = append(rows, [2]string{o.label(), o.Summary})
	}
	return rows
}

// columns writes two aligned columns, indented.
func columns(b *strings.Builder, rows [][2]string) {
	width := 0
	for _, r := range rows {
		width = max(width, len(r[0]))
	}
	for _, r := range rows {
		fmt.Fprintf(b, "  %-*s   %s\n", width, r[0], r[1])
	}
}

func runHelp(_ context.Context, in *Input) error {
	if len(in.Args) == 0 {
		in.App.UI.Printf("%s", overview(in.App.Table))
		return nil
	}
	path := strings.Join(in.Args, " ")
	for _, c := range in.App.Table {
		switch {
		case c.Path == path && (c.Run != nil || c.Manager != nil || in.App.local(path) != nil):
			in.App.UI.Printf("%s", in.App.help(c))
			return nil
		case c.Path == path:
			return in.App.fallback([]string{path, "--help"})
		}
	}
	return unknown(path)
}

// groupHelp is a group's help: its commands, each with its summary.
func groupHelp(g *Command, table []*Command) string {
	var b strings.Builder
	var rows [][2]string
	var subs []string
	for _, c := range table {
		if rest, ok := strings.CutPrefix(c.Path, g.Path+" "); ok {
			rows = append(rows, [2]string{rest, strings.TrimSuffix(c.Summary, ".")})
			subs = append(subs, rest)
		}
	}
	summary := strings.ToUpper(g.Summary[:1]) + g.Summary[1:] + "."
	fmt.Fprintf(&b, "Usage: khaos %s %s …\n\n%s\n\nCommands:\n", g.Path, strings.Join(subs, "|"), summary)
	columns(&b, rows)
	fmt.Fprintf(&b, "\nMore: khaos help %s COMMAND\n", g.Path)
	return b.String()
}
