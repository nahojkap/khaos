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
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/util"
)

// The marks of a status line: fine, works but look at it, broken.
const (
	ok = iota
	warn
	bad
)

// report is a status's lines: one per check, and whether one was broken.
type report struct {
	m      *Manager
	broken bool
}

func (r *report) line(level int, what, format string, args ...any) {
	mark := [...]string{"ok", "!!", "xx"}[level]
	if r.m.Color && level != ok {
		mark = [...]string{"", "\x1b[1;33m!!\x1b[0m", "\x1b[1;31mxx\x1b[0m"}[level]
	}
	if level == bad {
		r.broken = true
	}
	r.m.UI.Printf("  %s %-10s %s\n", mark, what, fmt.Sprintf(format, args...))
}

// since is a time as the status shows it, in the host's time zone.
func since(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// Status says whether the node manager runs and is current: its container, image and
// version, khaos.conf and MOUNT_ROOTS, keys, the proxy-domain sync with each peer, and
// its last log entry. An error if anything is broken (the xx lines).
func (m *Manager) Status(ctx context.Context) error {
	r := &report{m: m}
	m.UI.Printf("node manager %s (host %s, %s)\n", Name, m.Host, m.IP())
	c, err := m.Docker.Container(ctx, Name)
	switch {
	case errors.Is(err, docker.ErrNotFound):
		r.line(bad, "container", "none — khaos-nodes.sh manager start --key-file <admin key.pub>")
		return r.done()
	case err != nil:
		return docker.Explain("can't look at "+Name, err)
	case c.Labels[model.LabelNode] != model.KindManager:
		r.line(bad, "container", "%s exists, but isn't the node manager", Name)
		return r.done()
	}
	up := r.container(c)
	r.image(ctx, c, m.Image, "khaos-nodes.sh manager start")
	if up {
		r.version(ctx)
	}
	if have := c.Labels[model.LabelConf]; have == m.Conf {
		r.line(ok, "conf", "%s", m.Conf)
	} else {
		r.line(warn, "conf", "started with %s, not %s — manager start", or(util.Printable(have), "another khaos.conf"), m.Conf)
	}
	want, have := strings.Join(m.Roots, ","), c.Labels[model.LabelMountRoots]
	switch {
	case want != have:
		r.line(warn, "mounts", "MOUNT_ROOTS changed (it has: %s; khaos.conf: %s) — manager start", or(util.Printable(have), "none"), or(want, "none"))
	case want != "":
		r.line(ok, "mounts", "host folders for --mount: %s", strings.Join(m.Roots, " "))
	}
	admins := lines(m.dir("authorized_keys", Name))
	syncs := lines(filepath.Join(m.StateDir, "sync", "authorized_keys"))
	if admins > 0 {
		r.line(ok, "keys", "%d admin key(s), %d sync key(s) (other hosts' managers)", admins, syncs)
	} else {
		r.line(warn, "keys", "no admin keys: only this host can use it — manager start --key-file <admin key.pub>")
	}
	r.sync(up)
	last := "none"
	if l, err := tail(filepath.Join(m.StateDir, LogName), 1); err == nil && len(l) == 1 {
		f, _, _ := strings.Cut(l[0], " ")
		last = util.Printable(f)
		if t, err := time.Parse("2006-01-02T15:04:05-07:00", f); err == nil {
			last = since(t)
		}
	}
	r.line(ok, "log", "%s (last entry: %s) — manager logs", filepath.Join(m.StateDir, LogName), last)
	return r.done()
}

func (r *report) done() error {
	if r.broken {
		return &errs.Error{What: "the node manager isn't all right: the xx lines"}
	}
	return nil
}

// container is the container's state, health, uptime and restarts; whether it runs.
func (r *report) container(c docker.Container) bool {
	more := fmt.Sprintf("restarts: %d", c.Restarts)
	switch {
	case c.State == "running" && c.Health == "unhealthy":
		r.line(bad, "container", "running since %s, unhealthy, %s — docker inspect -f '{{json .State.Health}}' %s", since(c.StartedAt), more, c.Name)
	case c.State == "running" && c.Health == "starting":
		r.line(ok, "container", "running since %s, health check pending, %s", since(c.StartedAt), more)
	case c.State == "running" && c.Health != "":
		r.line(ok, "container", "running since %s, %s, %s", since(c.StartedAt), c.Health, more)
	case c.State == "running":
		r.line(ok, "container", "running since %s, %s", since(c.StartedAt), more)
	case c.State == "exited":
		r.line(bad, "container", "exited (code %d), %s — docker logs %s", c.ExitCode, more, c.Name)
	default:
		r.line(bad, "container", "%s, %s — docker logs %s", util.Printable(c.State), more, c.Name)
	}
	return c.State == "running"
}

// image says whether c runs ref's current build; how is what updates it.
func (r *report) image(ctx context.Context, c docker.Container, ref, how string) {
	have := short(c.Image)
	img, err := r.m.Docker.Image(ctx, ref)
	switch {
	case err != nil:
		r.line(warn, "image", "%s isn't on this host any more (it runs %s)", ref, have)
	case img.ID == c.Image:
		r.line(ok, "image", "%s (%s)", ref, have)
	default:
		r.line(warn, "image", "%s was rebuilt since it started — %s to update", ref, how)
	}
}

// short is an image ID as Docker shows it: 12 digits, without "sha256:".
func short(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	return id[:min(len(id), 12)]
}

// version is the node manager's khaos against this one: the host's commands need the
// same.
func (r *report) version(ctx context.Context) {
	have, err := Version(ctx, r.m.Docker)
	switch {
	case err != nil:
		r.line(bad, "version", "can't ask its khaos for its version (%s) — docker logs %s", util.Printable(err.Error()), Name)
	case have == r.m.Version:
		r.line(ok, "version", "khaos %s, as this khaos", have)
	default:
		r.line(bad, "version", "khaos %s, not this khaos's %s: the host's commands are refused — make images, then manager start", util.Printable(have), r.m.Version)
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
// sync's: a peer it couldn't reach).
func (r *report) sync(up bool) {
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
		r.line(ok, "sync", "no WireGuard peers: nothing to sync")
		return
	case !exists(filepath.Join(m.StateDir, "sync_key")):
		r.line(bad, "sync", "no sync key — khaos-setup.sh wg-keys, and exchange peer lines again")
		return
	}
	for _, id := range ids {
		down, err := os.Stat(filepath.Join(m.StateDir, "sync", ".down-"+id.String()))
		switch {
		case !up:
			r.line(bad, "sync", "host %s: not syncing (the manager isn't running)", id)
		case err == nil:
			r.line(warn, "sync", "host %s: its node manager unreachable since %s — is the tunnel up? its sync key exchanged?", id, since(down.ModTime()))
		default:
			r.line(ok, "sync", "host %s: proxy domains in sync (every %ds)", id, m.Interval)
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
