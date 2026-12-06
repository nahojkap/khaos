package manager

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/report"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/util"
)

// Status says whether the node manager runs and is current: its container, image and
// version, khaos.conf and MOUNT_ROOTS, keys, the proxy-domain sync with each peer, and
// its last log entry. An error if anything is broken (the xx lines).
func (m *Manager) Status(ctx context.Context) error {
	r := &status{Report: report.Report{UI: m.UI, Color: m.Color}, m: m}
	m.UI.Printf("node manager %s (host %s, %s)\n", Name, m.Host, m.IP())
	c, err := m.Docker.Container(ctx, Name)
	switch {
	case errors.Is(err, docker.ErrNotFound):
		r.Line(report.Bad, "container", "none — sudo khaos manager start --key-file <admin key.pub>")
		return r.done()
	case err != nil:
		return docker.Explain("can't look at "+Name, err)
	case c.Labels[model.LabelNode] != model.KindManager:
		r.Line(report.Bad, "container", "%s exists, but isn't the node manager", Name)
		return r.done()
	}
	up := r.Container(c)
	r.Image(ctx, m.Docker, c, m.Image, "sudo khaos manager start")
	if m.Release != "" {
		r.Line(report.Warn, "image", "NODE_MGR_IMAGE in khaos.conf: %s, not this release's %s (development only)", m.Image, m.Release)
	}
	if up {
		r.version(ctx)
	}
	if have := c.Labels[model.LabelConf]; have == m.Conf {
		r.Line(report.OK, "conf", "%s", m.Conf)
	} else {
		r.Line(report.Warn, "conf", "started with %s, not %s — manager start", or(util.Printable(have), "another khaos.conf"), m.Conf)
	}
	want, have := strings.Join(m.Roots, ","), c.Labels[model.LabelMountRoots]
	switch {
	case want != have:
		r.Line(report.Warn, "mounts", "MOUNT_ROOTS changed (it has: %s; khaos.conf: %s) — manager start", or(util.Printable(have), "none"), or(want, "none"))
	case want != "":
		r.Line(report.OK, "mounts", "host folders for --mount: %s", strings.Join(m.Roots, " "))
	}
	admins := lines(m.dir("authorized_keys", Name))
	syncs := lines(filepath.Join(m.StateDir, "sync", "authorized_keys"))
	if admins > 0 {
		r.Line(report.OK, "keys", "%d admin key(s), %d sync key(s) (other hosts' managers)", admins, syncs)
	} else {
		r.Line(report.Warn, "keys", "no admin keys: only this host can use it — manager start --key-file <admin key.pub>")
	}
	if k, err := m.HostKey(); err == nil {
		r.Line(report.OK, "hostkey", "%s — on a client: khaos host add %s (compare it)", k.Fingerprint(), m.Host)
	} else {
		r.Line(report.Warn, "hostkey", "none yet: it's made when the node manager first starts")
	}
	r.sync(up)
	last := "none"
	if l, err := tail(filepath.Join(m.StateDir, LogName), 1); err == nil && len(l) == 1 {
		f, _, _ := strings.Cut(l[0], " ")
		last = util.Printable(f)
		if t, err := time.Parse("2006-01-02T15:04:05-07:00", f); err == nil {
			last = report.Since(t)
		}
	}
	r.Line(report.OK, "log", "%s (last entry: %s) — manager logs", filepath.Join(m.StateDir, LogName), last)
	return r.done()
}

// status is a Report, with what the node manager's lines need.
type status struct {
	report.Report
	m *Manager
}

func (r *status) done() error {
	if r.Broken {
		return &errs.Error{What: "the node manager isn't all right: the xx lines"}
	}
	return nil
}

// version is the node manager's khaos against this one: the host's commands need the
// same.
func (r *status) version(ctx context.Context) {
	have, err := Version(ctx, r.m.Docker)
	switch {
	case err != nil:
		r.Line(report.Bad, "version", "can't ask its khaos for its version (%s) — docker logs %s", util.Printable(err.Error()), Name)
	case have == r.m.Version:
		r.Line(report.OK, "version", "khaos %s, as this khaos", have)
	default:
		r.Line(report.Bad, "version", "khaos %s, not this khaos's %s: the host's commands are refused — make images, then manager start", util.Printable(have), r.m.Version)
	}
}

// Version is the node manager's khaos version, asked in it.
func Version(ctx context.Context, d docker.Engine) (string, error) {
	var out, errOut bytes.Buffer
	code, err := d.Exec(ctx, Name, docker.Exec{Argv: []string{Binary, "version"}, Stdout: &out, Stderr: &errOut})
	if err != nil {
		return "", err
	}
	v, found := strings.CutPrefix(strings.TrimSpace(out.String()), "khaos ")
	if code != 0 || !found || v == "" {
		return "", fmt.Errorf("'khaos version' gave %q, exit %d", strings.TrimSpace(out.String()+errOut.String()), code)
	}
	return v, nil
}

// sync is the proxy-domain sync with each peer host (the .down-ID marks are khaos
// sync's: a peer it couldn't reach, since the file's time, and why).
func (r *status) sync(up bool) {
	m := r.m
	var ids []model.HostID
	for _, id := range m.Peers {
		if id != m.Host && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b model.HostID) int {
		x, y := a.String(), b.String()
		return cmp.Or(cmp.Compare(len(x), len(y)), strings.Compare(x, y)) // as numbers
	})
	switch {
	case ids == nil:
		r.Line(report.OK, "sync", "no WireGuard peers: nothing to sync")
		return
	case !exists(filepath.Join(m.StateDir, "sync_key")):
		r.Line(report.Bad, "sync", "no sync key — khaos-setup.sh wg-keys, and exchange peer lines again")
		return
	}
	for _, id := range ids {
		down, err := os.Stat(filepath.Join(m.StateDir, "sync", ".down-"+id.String()))
		switch {
		case !up:
			r.Line(report.Bad, "sync", "host %s: not syncing (the manager isn't running)", id)
		case err == nil:
			why := "is the tunnel up? its sync key exchanged?" // a mark without a reason
			if b, err := store.Read(filepath.Join(m.StateDir, "sync", ".down-"+id.String())); err == nil && strings.TrimSpace(string(b)) != "" {
				why = util.Printable(strings.TrimSpace(string(b)))
			}
			r.Line(report.Warn, "sync", "host %s: its node manager unreachable since %s: %s", id, report.Since(down.ModTime()), why)
		default:
			r.Line(report.OK, "sync", "host %s: proxy domains in sync (every %ds)", id, m.Interval)
		}
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// lines is the number of non-blank lines of a file; 0 if it can't be read.
func lines(path string) int {
	b, err := store.Read(path)
	if err != nil {
		return 0
	}
	n := 0
	for _, l := range strings.Split(string(b), "\n") {
		if l != "" {
			n++
		}
	}
	return n
}

// HostKey is the node manager's ed25519 host key.
func (m *Manager) HostKey() (model.SSHKey, error) {
	b, err := store.Read(m.dir("hostkeys", "ssh_host_ed25519_key.pub"))
	if err != nil {
		return model.SSHKey{}, err
	}
	f := strings.Fields(string(b))
	if len(f) < 2 {
		return model.SSHKey{}, errors.New("its host key file is empty")
	}
	return model.ParseSSHKey(f[0] + " " + f[1])
}

// Machine is what a client records of this host's node manager ('khaos host import'):
// key=value lines.
func (m *Manager) Machine() error {
	k, err := m.HostKey()
	if err != nil {
		return &errs.Error{What: "the node manager has no host key yet", Fix: []string{"sudo khaos manager start"}, Cause: err}
	}
	m.UI.Printf("host=%s\naddress=%s\nhostkey=%s\nfingerprint=%s\n", m.Host, m.IP(), k, k.Fingerprint())
	return nil
}
