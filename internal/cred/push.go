package cred

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/grant"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/util"
)

// What runs in a node, as its login user ('docker exec' starts with umask 0000). These
// are constant: nothing of the caller's is ever in them, and a value only on stdin.
const (
	// credWrite replaces ~/.config/khaos/creds.env in one step with stdin.
	credWrite = /* #nosec G101 -- a script, not a credential */ `set -e; umask 077; h=$(getent passwd "$(id -u)" | cut -d: -f6); d=$h/.config/khaos
mkdir -p "$d"; cat >"$d/.creds.env.new"; mv -f "$d/.creds.env.new" "$d/creds.env"`
	credClear = /* #nosec G101 -- a script, not a credential */ `h=$(getent passwd "$(id -u)" | cut -d: -f6); rm -f "$h/.config/khaos/creds.env"`
	// Codex takes an API key only from its own login (~/.codex/auth.json), not from the
	// environment. Only where there is a codex.
	codexLogin  = `command -v codex >/dev/null 2>&1 || exit 0; umask 077; codex login --with-api-key >/dev/null 2>&1`
	codexLogout = `command -v codex >/dev/null 2>&1 || exit 0; codex logout >/dev/null 2>&1 || true`
	// claudeSetup is what Claude Code would ask on its first start, answered in
	// ~/.claude.json: onboarding done, a theme (dark, unless one is set) and /workspace
	// trusted (its folders too). The rest of the file is kept; one that isn't a JSON
	// object is left alone (exit 1). Only where there is a node (khaos-node has one).
	claudeSetup = `command -v node >/dev/null 2>&1 || exit 0; umask 077; exec node -e '
const fs = require("fs"), p = require("os").homedir() + "/.claude.json";
let c = {};
try { c = JSON.parse(fs.readFileSync(p, "utf8")); } catch (e) { if (e.code !== "ENOENT") process.exit(1); }
if (c === null || typeof c !== "object" || Array.isArray(c)) process.exit(1);
c.hasCompletedOnboarding = true;
if (typeof c.theme !== "string" || c.theme === "") c.theme = "dark";
if (c.projects === null || typeof c.projects !== "object" || Array.isArray(c.projects)) c.projects = {};
const w = c.projects["/workspace"];
c.projects["/workspace"] = Object.assign(w !== null && typeof w === "object" && !Array.isArray(w) ? w : {}, { hasTrustDialogAccepted: true });
fs.writeFileSync(p + ".khaos-new", JSON.stringify(c, null, 2) + "\n");
fs.renameSync(p + ".khaos-new", p);
'`
)

const fileHeader = "# khaos: credentials, written by the node manager (cred push) — changes here are overwritten\n"

var (
	codex, _  = model.ParseProvider("codex")
	claude, _ = model.ParseProvider("claude")
)

// Push gives the picked nodes what they should have now.
func (c *Creds) Push(ctx context.Context, sel model.Scope) (err error) {
	l, err := c.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, l.Release()) }()
	c.UI.Logf("giving the stored credentials to the nodes:")
	entries, err := c.load()
	if err != nil {
		return err
	}
	nodes, err := c.nodes(ctx)
	if err != nil {
		return err
	}
	return c.push(ctx, sel, entries, nodes)
}

// push gives each picked node what it gets of the entries, a line each. The caller
// holds the lock.
func (c *Creds) push(ctx context.Context, sel model.Scope, entries []*grant.Entry, nodes []node) error {
	ns := picked(nodes, sel)
	if ns == nil {
		c.UI.Printf("  (no khaos nodes%s)\n", selText(sel))
	}
	var failed []string
	for _, n := range ns {
		if !c.pushNode(ctx, n, entries) {
			failed = append(failed, n.name)
		}
	}
	return behind(failed)
}

// selText is the selection, for "(no khaos nodes …)".
func selText(sel model.Scope) string {
	var s string
	if sel.Tag != (model.Tag{}) {
		s += " tagged " + sel.Tag.String()
	}
	if sel.Nodes != nil {
		s += " named " + sel.NodesList()
	}
	return s
}

// pushNode gives a running node what it gets and says so in a line; false if it didn't
// get it.
func (c *Creds) pushNode(ctx context.Context, n node, entries []*grant.Entry) bool {
	if !c.ready(n) {
		return false
	}
	had, err := c.Store.Record(n.Name)
	if err != nil {
		c.UI.Printf("  %s: its record can't be read (%s)\n", n.name, util.Printable(err.Error()))
		return false
	}
	got := n.Gets(entries)
	if got != nil {
		var b strings.Builder
		b.WriteString(fileHeader)
		for _, e := range got {
			// Invariant: secrets never in an argv — the value goes on stdin. The value's
			// characters need no quoting (model.CredVar).
			fmt.Fprintf(&b, "export %s='%s'\n", e.Var, e.Value.Reveal())
		}
		if !c.run(ctx, n, credWrite, b.String()) {
			c.UI.Printf("  %s: failed to write ~/.config/khaos/creds.env\n", n.name)
			return false
		}
	} else if !c.run(ctx, n, credClear, "") {
		c.UI.Printf("  %s: failed to remove ~/.config/khaos/creds.env\n", n.name)
		return false
	}
	if i := slices.IndexFunc(got, func(e *grant.Entry) bool { return e.Provider == codex }); i >= 0 {
		if !c.run(ctx, n, codexLogin, got[i].Value.Reveal()+"\n") {
			c.UI.Printf("  %s: 'codex login --with-api-key' failed\n", n.name)
			return false
		}
	} else if _, ok := had[codex.String()]; ok {
		c.run(ctx, n, codexLogout, "") // only a login khaos made; failing, it stays logged in
	}
	// not a credential: a failure is said, and the node has its credentials all the same
	if slices.ContainsFunc(got, func(e *grant.Entry) bool { return e.Provider == claude }) && !c.run(ctx, n, claudeSetup, "") {
		c.UI.Printf("  %s: claude's first-start settings (theme, /workspace trusted) not written: is ~/.claude.json JSON?\n", n.name)
	}
	if err := c.Store.SetRecord(n.Name, got); err != nil {
		c.UI.Printf("  %s: given, but its record can't be written (%s)\n", n.name, util.Printable(err.Error()))
		return false
	}
	switch {
	case got != nil:
		names := make([]string, len(got))
		for i, e := range got {
			names[i] = e.Provider.String()
		}
		c.UI.Printf("  %s: %s\n", n.name, strings.Join(names, " "))
	case n.Wants.IsNone():
		c.UI.Printf("  %s: none (--creds none)\n", n.name)
	default:
		c.UI.Printf("  %s: none\n", n.name)
	}
	return true
}

// ready says whether the node can be written to, with a line if it can't.
func (c *Creds) ready(n node) bool {
	switch {
	case n.Err != nil:
		c.UI.Printf("  %s: its labels can't be read (%s) — skipped\n", n.name, util.Printable(n.Err.Error()))
		return false
	case !n.Running:
		c.UI.Printf("  %s: not running — skipped\n", n.name)
		return false
	}
	return true
}

// run runs a snippet in the node as its login user, with stdin if given; true if it
// succeeded.
func (c *Creds) run(ctx context.Context, n node, script, stdin string) bool {
	x := docker.Exec{User: n.User.String(), Dir: "/", Argv: []string{"sh", "-c", script}}
	if stdin != "" {
		x.Stdin = strings.NewReader(stdin)
	}
	code, err := c.Docker.Exec(ctx, n.Name.String(), x)
	return err == nil && code == 0
}

// Clear deletes the credentials file from the picked nodes (and codex's login, where
// khaos made one). The store stays: 'cred push' brings them back.
func (c *Creds) Clear(ctx context.Context, sel model.Scope) (err error) {
	l, err := c.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, l.Release()) }()
	c.UI.Logf("removing credentials from the nodes:")
	nodes, err := c.nodes(ctx)
	if err != nil {
		return err
	}
	ns := picked(nodes, sel)
	if ns == nil {
		c.UI.Printf("  (no khaos nodes%s)\n", selText(sel))
	}
	var failed []string
	for _, n := range ns {
		if !c.clearNode(ctx, n) {
			failed = append(failed, n.name)
		}
	}
	return behind(failed)
}

func (c *Creds) clearNode(ctx context.Context, n node) bool {
	if !c.ready(n) {
		return false
	}
	had, err := c.Store.Record(n.Name)
	if err != nil {
		c.UI.Printf("  %s: its record can't be read (%s)\n", n.name, util.Printable(err.Error()))
		return false
	}
	if !c.run(ctx, n, credClear, "") {
		c.UI.Printf("  %s: failed to remove ~/.config/khaos/creds.env\n", n.name)
		return false
	}
	if _, ok := had[codex.String()]; ok {
		c.run(ctx, n, codexLogout, "")
	}
	if err := c.Store.SetRecord(n.Name, nil); err != nil {
		c.UI.Printf("  %s: cleared, but its record can't be removed (%s)\n", n.name, util.Printable(err.Error()))
		return false
	}
	c.UI.Printf("  %s: cleared\n", n.name)
	return true
}

// Given gives a node that was just added (or replaced) what it gets of the store, as
// 'cred push' does — if anything is stored, or it was given something before.
func (c *Creds) Given(ctx context.Context, name model.NodeName) (err error) {
	l, err := c.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, l.Release()) }()
	entries, err := c.load()
	if err != nil {
		return err
	}
	if had, err := c.Store.Record(name); err == nil && len(had) == 0 && len(entries) == 0 {
		return nil
	}
	c.UI.Logf("credentials:")
	nodes, err := c.nodes(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(nodes, func(n node) bool { return n.name == name.String() })
	if i < 0 {
		return fmt.Errorf("no khaos node named %s", name)
	}
	if !c.pushNode(ctx, nodes[i], entries) {
		return behind([]string{nodes[i].name})
	}
	return nil
}
