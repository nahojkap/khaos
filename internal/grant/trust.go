package grant

import (
	"fmt"
	"slices"
	"strings"

	"github.com/nahojkap/khaos/internal/model"
)

// Member is a member of a trust group, on this host or (linked) on another.
type Member struct {
	Name, Host string
	Lead       bool
	Creds      []string // "provider:fingerprint", what it gets
}

func (m *Member) id() string { return m.Name + ".h" + m.Host }

// Violations are the ways members of the group would gain credentials through trust:
// a member reaches every other member and a lead reaches the members, so each must get
// every credential the members it reaches get. One line each; none: it's fine.
func Violations(group string, members []*Member) []string {
	var out []string
	for _, x := range members {
		for _, y := range members {
			if y.Lead || x.id() == y.id() {
				continue // nobody reaches a lead
			}
			var missing []string
			for _, c := range y.Creds {
				if !slices.Contains(x.Creds, c) {
					p, _, _ := strings.Cut(c, ":")
					missing = append(missing, p)
				}
			}
			if missing != nil {
				role := "member"
				if x.Lead {
					role = "lead"
				}
				out = append(out, fmt.Sprintf("trust group %s: %s (%s) reaches %s, which gets credentials it does not: %s",
					group, x.id(), role, y.id(), strings.Join(missing, " ")))
			}
		}
	}
	return out
}

// LocalMember is the node as a member of its group on this host, with what it gets of
// the entries.
func LocalMember(n *Node, host model.HostID, entries []*Entry) *Member {
	m := &Member{Name: n.Name.String(), Host: host.String(), Lead: n.Lead}
	for _, e := range n.Gets(entries) {
		m.Creds = append(m.Creds, e.Provider.String()+":"+model.Fingerprint(e.Value))
	}
	return m
}

// CheckLocal is the violations in every trust group with members among the nodes,
// those on this host: what the store's entries would give them.
func CheckLocal(nodes []*Node, host model.HostID, entries []*Entry) []string {
	groups := map[string][]*Member{}
	var names []string
	for _, n := range nodes {
		if n.Group == "" {
			continue
		}
		if groups[n.Group] == nil {
			names = append(names, n.Group)
		}
		groups[n.Group] = append(groups[n.Group], LocalMember(n, host, entries))
	}
	slices.Sort(names)
	var out []string
	for _, g := range names {
		out = append(out, Violations(g, groups[g])...)
	}
	return out
}
