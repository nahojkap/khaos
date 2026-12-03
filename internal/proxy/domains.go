package proxy

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
)

// List shows the global and local domains, and which of them a broader one covers.
func (p *Proxy) List(ctx context.Context) error {
	if err := p.files(); err != nil {
		return p.unusable(err)
	}
	l, err := p.read()
	if err != nil {
		return err
	}
	eff, err := store.Read(p.path(listFile))
	if err != nil {
		return p.unusable(err)
	}
	effective := localLines(string(eff))
	c, up := p.running(ctx)
	mode := "?"
	for _, e := range c.Env {
		if m, ok := strings.CutPrefix(e, "PROXY_MODE="); ok {
			mode = m
			break
		}
	}
	state := ""
	if !up {
		state = ", not running"
	}
	p.UI.Printf("# host %s proxy: %s mode%s\n", p.Host, mode, state)
	p.UI.Printf("# global = synced to all hosts, local = this host only\n")
	var rows []string
	for _, d := range Global(l.state) {
		rows = append(rows, d+"\tglobal")
	}
	for _, d := range l.local {
		rows = append(rows, d+"\tlocal")
	}
	slices.Sort(rows)
	for _, r := range slices.Compact(rows) {
		d, scope, _ := strings.Cut(r, "\t")
		by := ""
		if !slices.Contains(effective, d) {
			for _, e := range effective {
				if model.Covers(e, d) {
					by = " (covered by " + e + ")"
					break
				}
			}
		}
		p.UI.Printf("%-40s %-6s%s\n", d, scope, by)
	}
	return nil
}

// Change adds the domains to a list or removes them from it: the global list (synced to
// every host) or this host's. They're checked already: ParseDomain's form.
func (p *Proxy) Change(ctx context.Context, add, local bool, domains []string) (err error) {
	l, err := p.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, l.Release()) }()
	was, err := p.read()
	if err != nil {
		return err
	}
	now, err := p.read()
	if err != nil {
		return err
	}
	stamp := Stamp(p.Now().UnixNano())
	changed := false
	for _, d := range domains {
		if p.change(now, d, add, local, stamp) {
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if err := p.write(now); err != nil {
		return p.unusable(err)
	}
	if err := p.apply(ctx, now, was); err != nil {
		return err
	}
	p.UI.Logf("%d domain(s) in effect on host %s", len(now.effective()), p.Host)
	if !local {
		p.UI.Logf("other hosts pick this up within %ds (or now: proxy sync on them)", p.Interval)
	}
	return nil
}

// change makes one change to l, and says so; false if there was nothing to change.
func (p *Proxy) change(l *lists, d string, add, local bool, stamp string) bool {
	switch {
	case local && add:
		if slices.Contains(l.local, d) {
			p.UI.Logf("%s is already in the local list", d)
			return false
		}
		l.local = append(l.local, d)
		p.UI.Logf("allowed on this host only: %s", d)
	case local:
		if !slices.Contains(l.local, d) {
			p.UI.Warnf("%s isn't in the local list", d)
			return false
		}
		l.local = slices.DeleteFunc(l.local, func(x string) bool { return x == d })
		p.UI.Logf("removed from the local list: %s", d)
	default:
		i := slices.IndexFunc(l.state, func(c Change) bool { return c.Domain == d })
		listed := i >= 0 && l.state[i].Add
		switch {
		case add && listed:
			p.UI.Logf("%s is already in the global list", d)
			return false
		case !add && !listed && slices.Contains(l.local, d):
			p.UI.Warnf("%s is in the local list — use: proxy domains remove --local %s", d, d)
			return false
		case !add && !listed:
			p.UI.Warnf("%s isn't in the global list", d)
			return false
		}
		// a change from a host whose clock is ahead (at most 5 minutes: sync takes no
		// more) mustn't make this one lose
		t := stamp
		if i >= 0 && l.state[i].Time >= t {
			t = after(l.state[i].Time)
		}
		l.state = Merge(l.state, []Change{{Domain: d, Add: add, Time: t, Host: p.Host}})
		if add {
			p.UI.Logf("allowed on all hosts: %s", d)
		} else {
			p.UI.Logf("removed from all hosts: %s", d)
		}
	}
	return true
}

// after is the time a nanosecond after t.
func after(t string) string {
	n, err := strconv.ParseInt(t, 10, 64)
	if err != nil {
		return t // 20 digits past int64: can't be, the clock would be centuries ahead
	}
	return Stamp(n + 1)
}
