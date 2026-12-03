package proxy

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/nahojkap/khaos/internal/model"
)

// Change is one line of the global list's state: the domain's latest change.
type Change struct {
	Domain string
	Add    bool   // add, or del
	Time   string // 20 digits: nanoseconds since 1970, zero-padded
	Host   model.HostID
}

var timeRE = regexp.MustCompile(`\A[0-9]{20}\z`)

// Stamp is a time as a Change has it.
func Stamp(ns int64) string { return fmt.Sprintf("%020d", ns) }

func (c Change) String() string {
	op := "del"
	if c.Add {
		op = "add"
	}
	return c.Domain + "\t" + op + "\t" + c.Time + "\t" + c.Host.String()
}

// newer says whether c wins over o: a later time, or the same time from a higher host.
func (c Change) newer(o Change) bool {
	return c.Time > o.Time || c.Time == o.Time && c.Host.Int() > o.Host.Int()
}

// ParseState reads state lines, "domain<TAB>add|del<TAB>time<TAB>host"; a line that
// doesn't read is left out, as is one dated after notAfter if that isn't "".
func ParseState(text, notAfter string) []Change {
	var out []Change
	for _, line := range strings.Split(text, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 || f[1] != "add" && f[1] != "del" || !timeRE.MatchString(f[2]) || notAfter != "" && f[2] > notAfter {
			continue
		}
		d, err := model.ParseDomain(f[0])
		if err != nil || d != f[0] {
			continue
		}
		h, err := model.ParseHostID(f[3])
		if err != nil || h.String() != f[3] {
			continue
		}
		out = append(out, Change{Domain: d, Add: f[1] == "add", Time: f[2], Host: h})
	}
	return out
}

// Merge keeps each domain's newest change (on a tie, the first), sorted by domain: every
// host ends with the same state whatever order the changes came in, and deletions stick.
func Merge(changes ...[]Change) []Change {
	latest := map[string]Change{}
	for _, cs := range changes {
		for _, c := range cs {
			if o, ok := latest[c.Domain]; !ok || c.newer(o) {
				latest[c.Domain] = c
			}
		}
	}
	out := make([]Change, 0, len(latest))
	for _, c := range latest {
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Change) int { return strings.Compare(a.Domain, b.Domain) })
	return out
}

// Format is the state as its file holds it.
func Format(state []Change) string {
	var b strings.Builder
	for _, c := range state {
		b.WriteString(c.String() + "\n")
	}
	return b.String()
}

// Global are the domains a merged state allows.
func Global(state []Change) []string {
	var out []string
	for _, c := range state {
		if c.Add {
			out = append(out, c.Domain)
		}
	}
	return out
}

// Effective is the list the proxy reads: the domains, each once, sorted, without those a
// broader entry covers.
func Effective(domains ...[]string) []string {
	var all []string
	for _, ds := range domains {
		all = append(all, ds...)
	}
	slices.Sort(all)
	all = slices.Compact(all)
	var out []string
	for _, d := range all {
		if !slices.ContainsFunc(all, func(e string) bool { return e != d && model.Covers(e, d) }) {
			out = append(out, d)
		}
	}
	return out
}
