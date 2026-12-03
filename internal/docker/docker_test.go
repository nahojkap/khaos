package docker_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/errs"
)

func TestExplain(t *testing.T) {
	if docker.Explain("x", nil) != nil {
		t.Error("nil")
	}
	for _, c := range []struct {
		err      error
		why, fix string
	}{
		{fmt.Errorf("dial: %w", fs.ErrPermission), "may not use", "sudo khaos"},
		{fmt.Errorf("x: %w", docker.ErrNotFound), "no such", ""},
		{errors.New("odd"), "odd", ""},
	} {
		var e *errs.Error
		if err := docker.Explain("can't list the nodes", c.err); !errors.As(err, &e) ||
			!strings.Contains(e.Why, c.why) || !strings.Contains(strings.Join(e.Fix, " "), c.fix) || !errors.Is(err, c.err) {
			t.Errorf("%v: %+v", c.err, e)
		}
	}
}

func TestUnreachable(t *testing.T) {
	t.Setenv("DOCKER_HOST", "unix:///nonexistent/docker.sock")
	e, err := docker.Connect()
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.APIVersion(context.Background())
	if err == nil || !strings.Contains(docker.Explain("x", err).Error(), "isn't reachable") {
		t.Errorf("%v", docker.Explain("x", err))
	}
}

func TestFake(t *testing.T) {
	ctx := context.Background()
	f := &dockertest.Engine{All: []docker.Container{
		{Name: "web", Labels: map[string]string{"khaos.node": "khaos"}},
		{Name: "ctl", Labels: map[string]string{"khaos.node": "controller"}},
		{Name: "api", Labels: map[string]string{"khaos.node": "khaos"}},
	}}
	got, err := f.Containers(ctx, "khaos.node=khaos")
	if err != nil || len(got) != 2 || got[0].Name != "api" {
		t.Errorf("%v %v", got, err)
	}
	if got, _ := f.Containers(ctx, "khaos.node"); len(got) != 3 {
		t.Errorf("by key: %v", got)
	}
	if _, err := f.Container(ctx, "none"); !errors.Is(err, docker.ErrNotFound) {
		t.Error(err)
	}
	f.OnExec = func(c dockertest.Call) (string, string, int) { return c.Stdin + "!", "", 3 }
	var out bytes.Buffer
	n, err := f.Exec(ctx, "web", docker.Exec{User: "admin", Argv: []string{"cat"}, Stdin: strings.NewReader("in"), Stdout: &out})
	if err != nil || n != 3 || out.String() != "in!" || f.Calls[0].User != "admin" {
		t.Errorf("%d %v %q %+v", n, err, out.String(), f.Calls)
	}
}

// TestRealEngine runs against Docker where there's one to use: make unit sets this to
// a running container's name.
func TestRealEngine(t *testing.T) {
	name := os.Getenv("KHAOS_TEST_CONTAINER")
	if name == "" {
		t.Skip("no KHAOS_TEST_CONTAINER")
	}
	ctx := context.Background()
	e, err := docker.Connect()
	if err != nil {
		t.Fatal(err)
	}
	if v, err := e.APIVersion(ctx); err != nil || v == "" {
		t.Fatalf("%q %v", v, err)
	}
	c, err := e.Container(ctx, name)
	if err != nil || c.State != "running" || c.Labels["khaos.test"] != "1" {
		t.Fatalf("%+v %v", c, err)
	}
	if !slices.ContainsFunc(c.Env, func(e string) bool { return strings.HasPrefix(e, "PATH=") }) {
		t.Errorf("no environment: %q", c.Env)
	}
	list, err := e.Containers(ctx, "khaos.test=1")
	if err != nil || len(list) != 1 || list[0].Name != name || list[0].Image != c.Image {
		t.Errorf("%+v %v", list, err)
	}
	if _, err := e.Container(ctx, c.ID[:12]); !errors.Is(err, docker.ErrNotFound) {
		t.Errorf("found by ID: %v", err)
	}
	if _, err := e.Container(ctx, "khaos-none"); !errors.Is(err, docker.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	if c.ImageRef != os.Getenv("KHAOS_TEST_IMAGE") || c.StartedAt.IsZero() || c.Restarts != 0 || c.Health != "" ||
		c.SSHPorts != nil || len(c.IPs) != 1 || c.IPs["none"] != "" {
		t.Errorf("inspect: %+v", c)
	}
	if img, err := e.Image(ctx, c.ImageRef); err != nil || img.ID != c.Image {
		t.Errorf("%+v %v", img, err)
	}
	if _, err := e.Image(ctx, "khaos-none:latest"); !errors.Is(err, docker.ErrNotFound) {
		t.Errorf("missing image: %v", err)
	}
	// Remove: a running one, with its volumes; then it's gone
	if gone := os.Getenv("KHAOS_TEST_REMOVE"); gone != "" {
		if err := e.Remove(ctx, gone, true); err != nil {
			t.Error(err)
		}
		if _, err := e.Container(ctx, gone); !errors.Is(err, docker.ErrNotFound) {
			t.Errorf("removed: %v", err)
		}
		if err := e.Remove(ctx, gone, false); !errors.Is(err, docker.ErrNotFound) {
			t.Errorf("removed twice: %v", err)
		}
	} else {
		t.Error("no KHAOS_TEST_REMOVE")
	}
	var out, errOut bytes.Buffer
	in := strings.Repeat("0123456789", 100_000)
	n, err := e.Exec(ctx, name, docker.Exec{
		User: "nobody", Argv: []string{"sh", "-c", `id -un >&2; echo "$X" >&2; cat; exit 4`},
		Env: []string{"X=$(id)"}, Stdin: strings.NewReader(in), Stdout: &out, Stderr: &errOut,
	})
	if err != nil || n != 4 || out.String() != in || errOut.String() != "nobody\n$(id)\n" {
		t.Errorf("exec: %d %v, %d bytes, %q", n, err, out.Len(), errOut.String())
	}
	if n, err := e.Exec(ctx, name, docker.Exec{Argv: []string{"false"}}); err != nil || n != 1 {
		t.Errorf("false: %d %v", n, err)
	}
	out.Reset()
	if n, err := e.Exec(ctx, name, docker.Exec{Dir: "/tmp", Argv: []string{"pwd"}, Stdout: &out}); err != nil || n != 0 || out.String() != "/tmp\n" {
		t.Errorf("pwd in /tmp: %d %v %q", n, err, out.String())
	}
}
