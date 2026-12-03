package trust

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/grant"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/util"
)

// For 'node add'. The caller holds the trust groups' lock (grant.TrustLock) from before
// CheckJoin until the node runs and Joined (or Rewrite) is done.

// CheckJoin says whether n, a node about to be added (or replaced) with these labels,
// may be in its group n.Group: the group's size, and nobody gaining credentials through
// trust with what n would get. Like 'cred set', it weighs this host's members: a linked
// host checks its own when it imports the group.
func (t *Trust) CheckJoin(ctx context.Context, n *grant.Node) error {
	entries, err := t.entries()
	if err != nil {
		return err
	}
	all, _, err := t.members(ctx, n.Group, entries)
	if err != nil {
		return err
	}
	others := slices.DeleteFunc(all, func(m *member) bool { return m.Name == n.Name.String() && m.Host == t.Host.String() })
	if total := len(others) + 1; total > model.TrustMax {
		return &errs.Error{What: fmt.Sprintf("trust group %s would have %d members — at most %d", n.Group, total, model.TrustMax)}
	}
	var ms []*grant.Member
	for _, m := range others {
		if m.node != nil {
			ms = append(ms, &m.Member)
		}
	}
	ms = append(ms, grant.LocalMember(n, t.Host, entries))
	if v := grant.Violations(n.Group, ms); v != nil {
		return &errs.Error{
			What: fmt.Sprintf("%s can't be in trust group %s with these credentials (--creds, --tag, or the scopes in 'cred list')", n.Name, n.Group),
			Why:  strings.Join(v, "; "),
			Fix:  []string{sameCreds},
		}
	}
	return nil
}

// Joined is a node that runs in its group now: its trust key is made in it (unless it
// has one) and kept, every member here gets its files again, and the others are listed.
func (t *Trust) Joined(ctx context.Context, name model.NodeName) error {
	c, err := t.Docker.Container(ctx, name.String())
	if err != nil {
		return docker.Explain("can't look at "+name.String(), err)
	}
	n, err := grant.NodeOf(c)
	if err != nil {
		return &errs.Error{What: name.String() + ": its labels can't be read", Why: util.Printable(err.Error()), Cause: err}
	}
	if n.Group == "" {
		return errors.New(name.String() + " isn't in a trust group")
	}
	as := ""
	if n.Lead {
		as = " (as its lead)"
	}
	t.UI.Logf("trust group %s%s:", n.Group, as)
	if err := t.collect(ctx, n, false); err != nil {
		t.UI.Warnf("%s: couldn't make or read its trust key (%s) — 'trust-group rekey %s' once it runs", name, util.Printable(err.Error()), name)
	}
	if err := t.apply(ctx, n.Group); err != nil {
		return notCurrent([]error{err})
	}
	all, _, err := t.members(ctx, n.Group, nil)
	if err != nil {
		return err
	}
	for _, m := range all {
		if m.Name != name.String() || m.Host != t.Host.String() {
			t.UI.Printf("  %s (%s)\n", m.id(), m.role())
		}
	}
	return nil
}

// Rewrite writes the files of g's members here again: after a node left it for another.
func (t *Trust) Rewrite(ctx context.Context, g string) error {
	if err := t.apply(ctx, g); err != nil {
		return notCurrent([]error{err})
	}
	return nil
}
