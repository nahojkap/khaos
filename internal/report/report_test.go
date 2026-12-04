package report

import (
	"context"
	"testing"
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/ui/uitest"
)

func TestLines(t *testing.T) {
	u := &uitest.Recorder{}
	r := &Report{UI: u}
	r.Line(OK, "a", "fine %d", 1)
	r.Line(Warn, "b", "look")
	if r.Broken {
		t.Error("broken without a Bad line")
	}
	r.Color = true
	r.Line(Bad, "container", "down")
	r.Line(OK, "c", "still plain")
	want := "  ok a          fine 1\n  !! b          look\n  \x1b[1;31mxx\x1b[0m container  down\n  ok c          still plain\n"
	if got := u.Stdout(); got != want || !r.Broken {
		t.Errorf("%q %v", got, r.Broken)
	}
}

func TestContainer(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 0, 0, time.Local)
	for _, c := range []struct {
		c    docker.Container
		want string
		up   bool
	}{
		{docker.Container{Name: "x", State: "running", StartedAt: at}, "  ok container  running since 2026-01-02 03:04, restarts: 0\n", true},
		{docker.Container{Name: "x", State: "running", StartedAt: at, Health: "healthy", Restarts: 2}, "  ok container  running since 2026-01-02 03:04, healthy, restarts: 2\n", true},
		{docker.Container{Name: "x", State: "running", StartedAt: at, Health: "starting"}, "  ok container  running since 2026-01-02 03:04, health check pending, restarts: 0\n", true},
		{docker.Container{Name: "x", State: "running", StartedAt: at, Health: "unhealthy"}, "  xx container  running since 2026-01-02 03:04, unhealthy, restarts: 0 — docker inspect -f '{{json .State.Health}}' x\n", true},
		{docker.Container{Name: "x", State: "exited", ExitCode: 137}, "  xx container  exited (code 137), restarts: 0 — docker logs x\n", false},
		{docker.Container{Name: "x", State: "dead\x1b"}, "  xx container  dead\\x1b, restarts: 0 — docker logs x\n", false},
	} {
		u := &uitest.Recorder{}
		if up := (&Report{UI: u}).Container(c.c); up != c.up || u.Stdout() != c.want {
			t.Errorf("%v %q", up, u.Stdout())
		}
	}
}

func TestImage(t *testing.T) {
	d := &dockertest.Engine{Images: map[string]docker.Image{"i:1": {ID: "sha256:0123456789abcdef"}}}
	for _, c := range []struct {
		ref, runs, want string
	}{
		{"i:1", "sha256:0123456789abcdef", "  ok image      i:1 (0123456789ab)\n"},
		{"i:1", "sha256:fedcba", "  !! image      i:1 was rebuilt since it started — fix it to update\n"},
		{"i:2", "sha256:fedcba", "  !! image      i:2 isn't on this host any more (it runs fedcba)\n"},
	} {
		u := &uitest.Recorder{}
		(&Report{UI: u}).Image(context.Background(), d, docker.Container{Image: c.runs}, c.ref, "fix it")
		if u.Stdout() != c.want {
			t.Errorf("%q", u.Stdout())
		}
	}
}
