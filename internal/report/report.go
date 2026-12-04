// Package report is the lines of a status: one per check, each ok, !! (works, but look at
// it) or xx (broken), as 'manager status' and 'controller status' print them. It knows
// containers and images (their state, health, uptime, and whether an image was rebuilt)
// and nothing of any command group.
package report

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/ui"
	"github.com/nahojkap/khaos/internal/util"
)

// The levels of a line.
const (
	OK   = iota // fine
	Warn        // works, but look at it
	Bad         // broken
)

// Report prints a status's lines.
type Report struct {
	UI     ui.UI
	Color  bool // the marks in colour (stdout is a terminal)
	Broken bool // a Bad line was printed
}

// Line prints one check: "  ok what       text".
func (r *Report) Line(level int, what, format string, args ...any) {
	mark := [...]string{"ok", "!!", "xx"}[level]
	if r.Color && level != OK {
		mark = [...]string{"", "\x1b[1;33m!!\x1b[0m", "\x1b[1;31mxx\x1b[0m"}[level]
	}
	if level == Bad {
		r.Broken = true
	}
	r.UI.Printf("  %s %-10s %s\n", mark, what, fmt.Sprintf(format, args...))
}

// Since is a time as a status shows it, in the host's time zone.
func Since(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// Short is an image ID as Docker shows it: 12 digits, without "sha256:".
func Short(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	return id[:min(len(id), 12)]
}

// Container is the container's line: state, health, uptime, restarts. Whether it runs.
func (r *Report) Container(c docker.Container) bool {
	more := fmt.Sprintf("restarts: %d", c.Restarts)
	switch {
	case c.State == "running" && c.Health == "unhealthy":
		r.Line(Bad, "container", "running since %s, unhealthy, %s — docker inspect -f '{{json .State.Health}}' %s", Since(c.StartedAt), more, c.Name)
	case c.State == "running" && c.Health == "starting":
		r.Line(OK, "container", "running since %s, health check pending, %s", Since(c.StartedAt), more)
	case c.State == "running" && c.Health != "":
		r.Line(OK, "container", "running since %s, %s, %s", Since(c.StartedAt), c.Health, more)
	case c.State == "running":
		r.Line(OK, "container", "running since %s, %s", Since(c.StartedAt), more)
	case c.State == "exited":
		r.Line(Bad, "container", "exited (code %d), %s — docker logs %s", c.ExitCode, more, c.Name)
	default:
		r.Line(Bad, "container", "%s, %s — docker logs %s", util.Printable(c.State), more, c.Name)
	}
	return c.State == "running"
}

// Image is whether c runs ref's current build; how is what updates it.
func (r *Report) Image(ctx context.Context, d docker.Engine, c docker.Container, ref, how string) {
	have := Short(c.Image)
	img, err := d.Image(ctx, ref)
	switch {
	case err != nil:
		r.Line(Warn, "image", "%s isn't on this host any more (it runs %s)", ref, have)
	case img.ID == c.Image:
		r.Line(OK, "image", "%s (%s)", ref, have)
	default:
		r.Line(Warn, "image", "%s was rebuilt since it started — %s to update", ref, how)
	}
}
