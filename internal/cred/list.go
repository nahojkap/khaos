package cred

import (
	"context"
	"slices"
	"strings"

	"github.com/nahojkap/khaos/internal/grant"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/util"
)

// Stored is a stored credential as 'cred list' shows it: never its value.
type Stored struct {
	Provider, Var, Fingerprint, Set, By string
	For                                 string // its scope, in words
}

// Held is what a node has, as 'cred list' shows it.
type Held struct {
	Node  string
	Creds string // its khaos.creds
	// Has are its providers: p, p(old) for an older value, p(missing) for one it should
	// have but wasn't given (stopped, or added before), p(removed) for one no longer
	// meant for it.
	Has []string
}

// List is what's stored, and what each node has.
func (c *Creds) List(ctx context.Context) ([]Stored, []Held, error) {
	entries, err := c.load()
	if err != nil {
		return nil, nil, err
	}
	nodes, err := c.nodes(ctx)
	if err != nil {
		return nil, nil, err
	}
	stored := make([]Stored, 0, len(entries))
	for _, e := range entries {
		s := Stored{Provider: e.Provider.String(), Var: "?", Fingerprint: "?", Set: or(e.Set), By: or(e.By), For: "no node (" + e.Bad + ")"}
		if e.Var != "" {
			s.Var, s.Fingerprint = e.Var, model.Fingerprint(e.Value)
		}
		if e.Usable() {
			s.For = e.Scope.String()
		}
		s.Set, s.By = util.Printable(s.Set), util.Printable(s.By)
		stored = append(stored, s)
	}
	held := make([]Held, 0, len(nodes))
	for _, n := range nodes {
		if n.Err != nil {
			held = append(held, Held{Node: n.name, Creds: "?", Has: []string{"? (its labels can't be read)"}})
			continue
		}
		had, err := c.Store.Record(n.Name)
		if err != nil {
			held = append(held, Held{Node: n.name, Creds: n.Wants.String(), Has: []string{"? (its record can't be read)"}})
			continue
		}
		held = append(held, Held{Node: n.name, Creds: n.Wants.String(), Has: has(n.Gets(entries), had)})
	}
	return stored, held, nil
}

// has compares what a node should have with what it was given, in the providers' order.
func has(should []*grant.Entry, had map[string]string) []string {
	var out []string
	for _, p := range model.Providers() {
		i := slices.IndexFunc(should, func(e *grant.Entry) bool { return e.Provider == p })
		fp, given := had[p.String()]
		switch {
		case i >= 0 && given && fp == model.Fingerprint(should[i].Value):
			out = append(out, p.String())
		case i >= 0 && given:
			out = append(out, p.String()+"(old)")
		case i >= 0:
			out = append(out, p.String()+"(missing)")
		case given:
			out = append(out, p.String()+"(removed)")
		}
	}
	return out
}

func or(s string) string {
	if strings.TrimSpace(s) == "" {
		return "?"
	}
	return s
}
