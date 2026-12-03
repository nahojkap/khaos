package trust

import (
	"context"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/grant"
)

// List shows the groups (only want, if it isn't ""): their members here and linked,
// whether their credentials allow it, and whether each local member's files are current.
func (t *Trust) List(ctx context.Context, want string) error {
	gs, err := t.groups(ctx)
	if err != nil {
		return err
	}
	entries, err := t.entries()
	if err != nil {
		return err
	}
	found := false
	for _, g := range gs {
		if want != "" && g != want {
			continue
		}
		found = true
		if err := t.list(ctx, g, entries); err != nil {
			return err
		}
	}
	if !found {
		named := ""
		if want != "" {
			named = " named " + want
		}
		t.UI.Printf("(no trust groups%s on host %s)\n", named, t.Host)
	}
	return nil
}

const listRow = "  %-24s %-5s %-7s %-10s %-52s %s\n"

func (t *Trust) list(ctx context.Context, g string, entries []*grant.Entry) error {
	all, bad, err := t.members(ctx, g, entries)
	if err != nil {
		return err
	}
	var here []*member
	for _, m := range all {
		if m.node != nil {
			here = append(here, m)
		}
	}
	// the credentials of this host's members; each host checks its own and a link's
	v := violations(g, here)
	creds := "ok"
	switch {
	case v != nil:
		creds = "DIFFER"
	case bad != nil:
		creds = "can't be checked"
	}
	t.UI.Printf("trust group %s: %d member(s); credentials: %s\n", g, len(all)+len(bad), creds)
	for _, l := range v {
		t.UI.Printf("  %s\n", l)
	}
	if v != nil {
		t.UI.Printf("  %s\n", sameCreds)
	}
	t.UI.Printf(listRow, "NAME", "HOST", "ROLE", "USER", "TRUST-KEY", "STATE")
	for _, m := range all {
		fp := "-"
		if !m.Key.IsZero() {
			fp = m.Key.Fingerprint()
		}
		t.UI.Printf(listRow, m.Name, m.Host, m.role(), m.User, fp, t.state(ctx, g, m, all))
	}
	for _, b := range bad {
		t.UI.Printf(listRow, b.name, t.Host.String(), "?", "?", "-", "its labels can't be read")
	}
	return nil
}

// state is a member's in 'list': linked (when), or whether its files are current, it has
// a key, it runs, and it has hc.
func (t *Trust) state(ctx context.Context, g string, m *member, all []*member) string {
	if m.node == nil {
		if m.since.IsZero() {
			return "linked"
		}
		return "linked " + m.since.Local().Format("2006-01-02 15:04")
	}
	st := "ok"
	if stale, err := t.render(g, m, all, true); stale || err != nil {
		st = "stale"
	}
	if m.Key.IsZero() {
		st = "no-key"
	}
	if !m.node.Running {
		return st + ", stopped"
	}
	code, err := t.Docker.Exec(ctx, m.Name, docker.Exec{Dir: "/", Argv: []string{"sh", "-c", "command -v herdr-core"}})
	if err != nil || code != 0 {
		st += ", no-hc"
	}
	return st
}
