package trust

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/util"
)

// Export writes this host's members of g as 'member' lines, after a 'host ID' line, for
// 'trust-group link': public keys, host keys and credential fingerprints only.
func (t *Trust) Export(ctx context.Context, g string) error {
	entries, err := t.entries()
	if err != nil {
		return err
	}
	here, bad, err := t.local(ctx, g, entries)
	if err != nil {
		return err
	}
	for _, b := range bad {
		t.UI.Warnf("%s — not exported", b)
	}
	t.UI.Printf("host %s\n", t.Host)
	for _, m := range here {
		if m.Key.IsZero() || m.HostKey.IsZero() {
			t.UI.Warnf("%s: no trust key or host key yet — not exported", m.Name)
			continue
		}
		t.UI.Printf("member %s\n", m.line())
	}
	return nil
}

// Import replaces host id's snapshot of g with these members, read as Export writes
// them (none: deletes it, 'unlink'), then writes the local members' files. Everything
// is checked here, never trusted from the caller. With dry, it only checks.
func (t *Trust) Import(ctx context.Context, g string, id model.HostID, lines []string, dry bool) (err error) {
	if id == t.Host {
		return usage("--host %s is this host — its members come from their labels", id)
	}
	if !slices.Contains(t.Peers, id) {
		return usage("host %s isn't a WireGuard peer of host %s — trust groups are linked between peers only", id, t.Host)
	}
	if len(lines) > model.TrustMax {
		return usage("%d members from host %s — at most %d per group", len(lines), id, model.TrustMax)
	}
	var news []*member
	for _, line := range lines {
		m, err := parseMember(line, id)
		if err != nil {
			return usage("--member: %s", err.Error())
		}
		if slices.ContainsFunc(news, func(o *member) bool { return o.Name == m.Name }) {
			return usage("--member: %s twice", m.Name)
		}
		news = append(news, m)
	}

	l, err := t.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, l.Release()) }()
	entries, err := t.entries()
	if err != nil {
		return err
	}
	here, bad, err := t.local(ctx, g, entries)
	if err != nil {
		return err
	}
	others, err := t.linked(g, &id)
	if err != nil {
		return &errs.Error{What: "can't read trust group " + g + "'s links", Why: util.Printable(err.Error()), Cause: err}
	}
	if total := len(here) + len(bad) + len(others) + len(news); total > model.TrustMax {
		return &errs.Error{What: fmt.Sprintf("trust group %s would have %d members — at most %d", g, total, model.TrustMax)}
	}
	if news != nil {
		if bad != nil {
			for _, b := range bad {
				t.UI.Warnf("%s", b)
			}
			return &errs.Error{What: fmt.Sprintf("not linked: trust group %s can't be checked", g), Why: "a member's labels can't be read (above)"}
		}
		if v := violations(g, append(slices.Clone(here), news...)); v != nil {
			for _, line := range v {
				t.UI.Warnf("%s", line)
			}
			return &errs.Error{What: fmt.Sprintf("not linked: host %s's members of %s get other credentials", id, g), Why: sameCreds}
		}
	}
	if dry {
		t.UI.Printf("host %s: ok\n", t.Host)
		return nil
	}
	if err := t.save(g, id, news); err != nil {
		return &errs.Error{What: "can't write trust group " + g + "'s link with host " + id.String(), Why: util.Printable(err.Error()), Cause: err}
	}
	if news != nil {
		t.UI.Logf("host %s: trust group %s now trusts host %s's %d member(s) (a snapshot: 'link' again after changes there)", t.Host, g, id, len(news))
	} else {
		t.UI.Logf("host %s: trust group %s no longer trusts host %s's members", t.Host, g, id)
	}
	if err := t.apply(ctx, g); err != nil {
		return notCurrent([]error{err})
	}
	return nil
}

// save writes host id's snapshot of g, or deletes it (and g's folder, once empty).
func (t *Trust) save(g string, id model.HostID, ms []*member) error {
	dir := filepath.Join(t.dir(), g)
	if ms == nil {
		if st, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil || !st.IsDir() { // a symlink too
			return fmt.Errorf("%s isn't a folder", dir)
		}
		if err := os.Remove(t.snapshot(g, id)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		_ = os.Remove(dir) // only if it's empty
		return nil
	}
	if err := store.PrivateDir(dir); err != nil {
		return err
	}
	var b []byte
	for _, m := range ms {
		b = append(b, m.line()+"\n"...)
	}
	return store.Write(t.snapshot(g, id), b, 0o600)
}

func usage(format string, args ...any) error {
	return &errs.Error{What: fmt.Sprintf(format, args...), Exit: errs.ExitUsage}
}
