package cli

import (
	"context"
	"errors"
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
	b.WriteString("\nMore: khaos help COMMAND; which host: khaos help hosts\n")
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
	if _, ok := in.Options["--markdown"]; ok {
		if len(in.Args) > 0 {
			return usage("help", in, errors.New("help --markdown: every command, no COMMAND"))
		}
		in.App.UI.Printf("%s", markdown(in.App.Table))
		return nil
	}
	if len(in.Args) == 0 {
		in.App.UI.Printf("%s", overview(in.App.Table))
		return nil
	}
	path := strings.Join(in.Args, " ")
	if c := in.App.command(path); c != nil {
		in.App.UI.Printf("%s", in.App.help(c))
		return nil
	}
	if t, ok := topic(path); ok {
		in.App.UI.Printf("%s", t)
		return nil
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

// markdown is every command's help as one Markdown page, docs/reference/commands.md:
// from the table, as 'khaos help' has it, so the two can't drift ('make docs'; lint
// checks it's current).
func markdown(table []*Command) string {
	var b strings.Builder
	b.WriteString("# Command reference\n\n")
	b.WriteString("Every khaos command, its options and examples: generated from khaos's command\n")
	b.WriteString("table (`make docs`, which runs `khaos help --markdown`), so it says what `khaos help`\n")
	b.WriteString("says. Don't edit it by hand. How `-H` and the rest choose a host:\n")
	b.WriteString("[`khaos help hosts`](#which-host).\n\n")
	b.WriteString("Usage: `" + overviewUsage + "`\n\n")
	options(&b, globalOptions)
	var groups, others []*Command
	for _, c := range table {
		switch {
		case !strings.Contains(c.Path, " ") && c.Run == nil && c.Manager == nil:
			groups = append(groups, c)
		case !strings.Contains(c.Path, " "):
			others = append(others, c)
		}
	}
	for _, g := range groups {
		summary := g.Summary
		if !strings.HasPrefix(summary, "khaos") { // khaos is lowercase, even first
			summary = strings.ToUpper(summary[:1]) + summary[1:]
		}
		fmt.Fprintf(&b, "## %s\n\n%s.\n\n", g.Path, summary)
		if t, ok := topic(g.Path); ok {
			fmt.Fprintf(&b, "```text\n%s```\n\n", t)
		}
		for _, c := range table {
			if strings.HasPrefix(c.Path, g.Path+" ") {
				command(&b, c)
			}
		}
	}
	b.WriteString("## Other commands\n\n")
	for _, c := range others {
		command(&b, c)
	}
	if t, ok := topic("hosts"); ok {
		fmt.Fprintf(&b, "## Which host\n\n```\n%s```\n", t)
	}
	return b.String()
}

// command is one command's section of the reference.
func command(b *strings.Builder, c *Command) {
	parts := []string{"khaos", c.Path}
	if c.Args != "" {
		parts = append(parts, c.Args)
	}
	if len(c.Options) > 0 {
		parts = append(parts, "[OPTIONS]")
	}
	fmt.Fprintf(b, "### khaos %s\n\n`%s`\n\n%s\n\n", c.Path, strings.Join(parts, " "), c.Summary)
	options(b, c.Options)
	if len(c.Examples) > 0 {
		b.WriteString("```sh\n")
		for _, e := range c.Examples {
			b.WriteString(e + "\n")
		}
		b.WriteString("```\n\n")
	}
}

// options is an options table; nothing for none.
func options(b *strings.Builder, opts []Option) {
	if len(opts) == 0 {
		return
	}
	b.WriteString("| Option | |\n|---|---|\n")
	for _, o := range opts {
		fmt.Fprintf(b, "| `%s` | %s |\n", o.label(), strings.ReplaceAll(o.Summary, "|", `\|`))
	}
	b.WriteString("\n")
}
