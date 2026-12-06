package proxy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/ssh"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/util"
	"github.com/nahojkap/khaos/internal/version"
)

const (
	syncTimeout = 20 * time.Second // per host
	maxAhead    = 5 * time.Minute  // a change dated later than this from now is refused
	maxState    = 4 << 20          // bytes of a host's state
)

// State writes the global list's state, merged: what other hosts' node managers read
// (the only thing a sync key may run).
func (p *Proxy) State() error {
	if err := p.files(); err != nil {
		return p.unusable(err)
	}
	l, err := p.read()
	if err != nil {
		return err
	}
	p.UI.Printf("%s", Format(l.state))
	return nil
}

// Sync reads every peer's state with this host's sync key (needed only with peers),
// merges it into this host's, and applies the result. Quiet (the node manager's own loop) says only what changed,
// and a host that can't be reached only the first time.
func (p *Proxy) Sync(ctx context.Context, quiet bool) (err error) {
	ids := slices.DeleteFunc(slices.Clone(p.Peers), func(h model.HostID) bool { return h == p.Host })
	slices.SortFunc(ids, func(a, b model.HostID) int { return a.Int() - b.Int() })
	ids = slices.Compact(ids)
	key := filepath.Join(p.StateDir, "sync_key")
	if len(ids) > 0 && regular(key, false) != nil { // no peers: nothing to read, no key needed
		return &errs.Error{
			What: "no sync key",
			Fix:  []string{"on this host: khaos-setup.sh wg-keys, then exchange the peer lines again"},
		}
	}
	dir := filepath.Join(p.StateDir, "sync")
	// #nosec G301 -- the host's sync folder: the other hosts' public sync keys, known_hosts
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return p.unusable(err)
	}
	l, err := p.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, l.Release()) }()
	was, err := p.read()
	if err != nil {
		return err
	}
	notAfter := Stamp(p.Now().Add(maxAhead).UnixNano())
	var incoming []Change
	ok, failed := 0, 0
	for _, id := range ids {
		addr := fmt.Sprintf("%s.%s.4", p.CtrlPrefix, id)
		down := filepath.Join(dir, ".down-"+id.String())
		text, err := p.read1(ctx, id, addr, key, filepath.Join(dir, "known_hosts"))
		if err != nil {
			failed++
			why := Reason(err)
			had, seen := store.Read(down)
			if !quiet || seen != nil || string(had) != why+"\n" {
				p.UI.Warnf("host %s: can't read its list from %s: %s", id, addr, why)
			}
			if seen != nil || string(had) != why+"\n" {
				p.markDown(down, why, seen == nil)
			}
			continue
		}
		ok++
		incoming = append(incoming, ParseState(text, notAfter)...)
		if err := os.Remove(down); err != nil && !errors.Is(err, fs.ErrNotExist) {
			p.UI.Warnf("%s: %s", down, util.Printable(err.Error()))
		}
	}
	now := *was
	now.state = Merge(was.state, incoming)
	if Format(now.state) == Format(was.state) {
		if !quiet {
			unreachable := ""
			if failed > 0 {
				unreachable = fmt.Sprintf(", %d unreachable", failed)
			}
			p.UI.Logf("in sync with %d host(s)%s", ok, unreachable)
		}
		return nil
	}
	if err := p.write(&now); err != nil {
		return p.unusable(err)
	}
	if err := p.apply(ctx, &now, was); err != nil {
		return err
	}
	p.UI.Logf("synced from %d host(s): %d domain(s) in effect", ok, len(now.effective()))
	return nil
}

// markDown records why a host can't be read in its .down-ID file ('manager status' shows
// it); the file's time is since when, kept from the first failure.
func (p *Proxy) markDown(down, why string, existed bool) {
	var since time.Time
	if existed {
		if st, err := os.Lstat(down); err == nil {
			since = st.ModTime()
		}
	}
	err := store.Write(down, []byte(why+"\n"), 0o644)
	if err == nil && !since.IsZero() {
		err = os.Chtimes(down, since, since)
	}
	if err != nil {
		p.UI.Warnf("%s: %s", down, util.Printable(err.Error()))
	}
}

// maxReason is how much of why a host can't be read is kept.
const maxReason = 300

// Reason is why a host's state couldn't be read, on one printable line: what its node
// manager or ssh said.
func Reason(err error) string {
	var why string
	var e *errs.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		why = fmt.Sprintf("no answer within %s: the tunnel, the tailnet or the host is down", syncTimeout)
	case errors.As(err, &e) && e.Why != "":
		why = e.Why
	default:
		why = err.Error()
	}
	why = util.Printable(strings.Join(strings.Fields(why), " "))
	if r := []rune(why); len(r) > maxReason {
		why = string(r[:maxReason]) + "…"
	}
	if why == "" {
		why = "it failed without saying why"
	}
	return why
}

// read1 is a host's state, read over SSH from its node manager with the sync key.
func (p *Proxy) read1(ctx context.Context, id model.HostID, addr, key, knownHosts string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()
	out := &capped{max: maxState}
	err := p.SSH(ctx, ssh.Call{
		Target:   ssh.Target{Host: id.String(), Addr: "nodemgr@" + addr},
		Identity: key,
		Options:  []string{"BatchMode=yes", "StrictHostKeyChecking=accept-new", "UserKnownHostsFile=" + knownHosts},
		Args:     version.Stated([]string{"proxy", "state"}),
		Stdout:   out,
	})
	if err == nil && out.over {
		err = errors.New("its state is too big")
	}
	return string(out.b), err
}

// capped keeps up to max bytes, and fails past them.
type capped struct {
	b    []byte
	max  int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if len(c.b)+len(p) > c.max {
		c.over = true
		return 0, errors.New("too much")
	}
	c.b = append(c.b, p...)
	return len(p), nil
}
