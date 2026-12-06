package docker_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"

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
	realRun(ctx, t, e, c.ImageRef)
	realCopy(ctx, t, e, name)
}

// realRun: Run, Output and Logs, with containers of its own (khaos-unit-*).
func realRun(ctx context.Context, t *testing.T, e docker.Engine, image string) {
	t.Helper()
	// Output: stdout only, the exit status; nothing left behind
	got, code, err := e.Output(ctx, docker.Spec{
		Image: image, Network: "none", User: "0", Labels: map[string]string{"khaos.test": "3"},
		Entrypoint: []string{"/bin/sh"}, Cmd: []string{"-c", "echo out; echo err >&2; exit 3"},
	})
	if err != nil || code != 3 || got != "out\n" {
		t.Errorf("output: %q %d %v", got, code, err)
	}
	if left, err := e.Containers(ctx, "khaos.test=3"); err != nil || len(left) != 0 {
		t.Errorf("output left %v %v", left, err)
	}
	if _, _, err := e.Output(ctx, docker.Spec{Image: "khaos-none:latest", Network: "none"}); !errors.Is(err, docker.ErrNotFound) {
		t.Errorf("output, no image: %v", err)
	}

	// Run: its settings and mounts, in the running container
	const name = "khaos-unit-run"
	t.Cleanup(func() { _ = e.Remove(context.WithoutCancel(ctx), name, true) })
	err = e.Run(ctx, docker.Spec{
		Name: name, Hostname: "h1", Image: image, Network: "none", Restart: "unless-stopped",
		Env: []string{"X=a b"}, Labels: map[string]string{"khaos.test": "4"},
		Cmd: []string{"sh", "-c", "echo hello; exec sleep 120"},
		Mounts: []docker.Mount{
			{Source: "/tmp", Target: "/mnt/b", ReadOnly: true, NonRecursive: true},
			{Target: "/mnt/t", Tmpfs: true, TmpfsSize: 1 << 20},
		},
		WorkingDir: "/mnt", Interactive: true, ReadOnly: true, CapDrop: []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"}, PidsLimit: 64,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	c, err := e.Container(ctx, name)
	if err != nil || c.State != "running" || c.Labels["khaos.test"] != "4" || !slices.Contains(c.Env, "X=a b") || c.ImageRef != image {
		t.Errorf("run: %+v %v", c, err)
	}
	var out bytes.Buffer
	if _, err := e.Exec(ctx, name, docker.Exec{Argv: []string{"sh", "-c", "hostname; stat -c %a /mnt/t; grep -E ' /mnt/(b|t) ' /proc/mounts"}, Stdout: &out}); err != nil {
		t.Error(err)
	}
	m := out.String()
	if !strings.HasPrefix(m, "h1\n1777\n") || !regexp.MustCompile(`(?m)^\S+ /mnt/b \S+ ro[, ]`).MatchString(m) ||
		!regexp.MustCompile(`(?m)^tmpfs /mnt/t tmpfs \S*size=1024k`).MatchString(m) {
		t.Errorf("mounts:\n%s", m)
	}
	// the rest of its settings: as the login container has them
	out.Reset()
	if _, err := e.Exec(ctx, name, docker.Exec{Argv: []string{"sh", "-c", `pwd; touch /x 2>/dev/null && echo rw || echo ro
grep -E '^(CapEff|NoNewPrivs):' /proc/1/status; cat /sys/fs/cgroup/pids.max; readlink /proc/1/fd/0`}, Stdout: &out}); err != nil {
		t.Error(err)
	}
	if got := regexp.MustCompile(`[ \t]+`).ReplaceAllString(out.String(), " "); got != "/mnt\nro\nCapEff: 0000000000000000\nNoNewPrivs: 1\n64\n/dev/pts/0\n" {
		t.Errorf("settings:\n%s", got)
	}
	var logs string
	for range 50 {
		if logs, err = e.Logs(ctx, name, 5); err != nil || logs != "" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil || logs != "hello\r\n" { // as its terminal had it
		t.Errorf("logs: %q %v", logs, err)
	}
	if _, err := e.Logs(ctx, "khaos-none", 5); !errors.Is(err, docker.ErrNotFound) {
		t.Errorf("logs, no container: %v", err)
	}
	if err := e.Run(ctx, docker.Spec{Name: name, Image: image, Network: "none"}); err == nil {
		t.Error("run: the name twice")
	}
	// no published ports is {}, as with the docker CLI, not null: a docker inspect template
	// like '{{index .HostConfig.PortBindings "22/tcp"}}' fails on null
	raw, err := client.New(client.FromEnv)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := raw.ContainerInspect(ctx, name, client.ContainerInspectOptions{}); err != nil || res.Container.HostConfig.PortBindings == nil {
		t.Errorf("port bindings: %v (nil: null)", err)
	}

	// one that can't start isn't left behind
	const bad = "khaos-unit-bad"
	t.Cleanup(func() { _ = e.Remove(context.WithoutCancel(ctx), bad, true) })
	if err := e.Run(ctx, docker.Spec{Name: bad, Image: image, Network: "none", Cmd: []string{"/nonexistent"}}); err == nil {
		t.Error("run: /nonexistent started")
	}
	if _, err := e.Container(ctx, bad); !errors.Is(err, docker.ErrNotFound) {
		t.Errorf("a failed start left %s: %v", bad, err)
	}
	if err := e.Run(ctx, docker.Spec{Name: bad, Image: "khaos-none:latest", Network: "none"}); !errors.Is(err, docker.ErrNotFound) {
		t.Errorf("run, no image: %v", err)
	}

	// Create: there, not started
	const created = "khaos-unit-new"
	t.Cleanup(func() { _ = e.Remove(context.WithoutCancel(ctx), created, true) })
	if err := e.Create(ctx, docker.Spec{Name: created, Image: image, Network: "none", Labels: map[string]string{"khaos.test": "5"}}); err != nil {
		t.Fatal(err)
	}
	if c, err := e.Container(ctx, created); err != nil || c.State != "created" || c.Labels["khaos.test"] != "5" {
		t.Errorf("create: %+v %v", c, err)
	}
	if err := e.Create(ctx, docker.Spec{Name: created, Image: image, Network: "none"}); err == nil {
		t.Error("create: the name twice")
	}
	if err := e.Create(ctx, docker.Spec{Name: "khaos-unit-none", Image: "khaos-none:latest", Network: "none"}); !errors.Is(err, docker.ErrNotFound) {
		t.Errorf("create, no image: %v", err)
	}

	// Logs without a terminal: stdout and stderr
	if err := e.Remove(ctx, created, true); err != nil {
		t.Fatal(err)
	}
	if err := e.Run(ctx, docker.Spec{Name: created, Image: image, Network: "none", Cmd: []string{"sh", "-c", "echo out; echo err >&2; exec sleep 120"}}); err != nil {
		t.Fatal(err)
	}
	for range 50 {
		if logs, err = e.Logs(ctx, created, 5); err != nil || strings.Count(logs, "\n") == 2 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil || (logs != "out\nerr\n" && logs != "err\nout\n") {
		t.Errorf("logs, no terminal: %q %v", logs, err)
	}

	// Network
	if err := e.Network(ctx, "none"); err != nil {
		t.Errorf("network none: %v", err)
	}
	if err := e.Network(ctx, "khaos-none"); !errors.Is(err, docker.ErrNotFound) {
		t.Errorf("network, missing: %v", err)
	}
	realGateway(ctx, t, e, image)
	realAttach(ctx, t, e, image)
	realPull(ctx, t, e)
}

// realPull: an image from its registry, and one that isn't there
func realPull(ctx context.Context, t *testing.T, e docker.Engine) {
	t.Helper()
	const ref = "hello-world:latest"
	if err := e.Pull(ctx, ref); err != nil {
		t.Fatalf("pull %s: %v", ref, err)
	}
	if img, err := e.Image(ctx, ref); err != nil || img.ID == "" {
		t.Errorf("after the pull: %+v %v", img, err)
	}
	if err := e.Pull(ctx, "ghcr.io/nahojkap/khaos-none:x"); err == nil {
		t.Error("pulled an image that isn't there")
	}
}

// realAttach: a container made with a terminal, started with one ('cred login').
func realAttach(ctx context.Context, t *testing.T, e docker.Engine, image string) {
	t.Helper()
	const name = "khaos-unit-tty"
	t.Cleanup(func() { _ = e.Remove(context.WithoutCancel(ctx), name, true) })
	err := e.Create(ctx, docker.Spec{
		Name: name, Image: image, Network: "none", Interactive: true,
		Cmd: []string{"sh", "-c", `sleep 0.3; stty size; IFS= read -r x; printf 'got [%s]\n' "$x"; exit 3`},
	})
	if err != nil {
		t.Fatal(err)
	}
	resized := make(chan struct{})
	pr, pw := io.Pipe()
	var out bytes.Buffer
	go func() {
		time.Sleep(800 * time.Millisecond)
		_, _ = pw.Write([]byte("hello\r"))
	}()
	code, err := e.StartAttached(ctx, name, docker.Terminal{
		In: pr, Out: &out, Size: func() (uint, uint) { return 33, 101 }, Resized: resized,
	})
	_ = pw.Close()
	if err != nil || code != 3 {
		t.Fatalf("%d %v: %q", code, err, out.String())
	}
	got := strings.ReplaceAll(out.String(), "\r", "")
	if !strings.Contains(got, "33 101\n") || !strings.Contains(got, "got [hello]\n") {
		t.Errorf("the terminal showed %q", got)
	}
	if c, err := e.Container(ctx, name); err != nil || c.State != "exited" {
		t.Errorf("after: %+v %v", c, err)
	}
	if _, err := e.StartAttached(ctx, "khaos-none", docker.Terminal{}); !errors.Is(err, docker.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
}

// realGateway: what the controller as a Tailscale gateway is made with — capabilities, a
// device, a sysctl, published ports — created, then started, and on its network.
func realGateway(ctx context.Context, t *testing.T, e docker.Engine, image string) {
	t.Helper()
	const name = "khaos-unit-gw"
	t.Cleanup(func() { _ = e.Remove(context.WithoutCancel(ctx), name, true) })
	s := docker.Spec{
		Name: name, Image: image, Network: "bridge", Cmd: []string{"sleep", "120"},
		CapAdd: []string{"NET_ADMIN"}, Sysctls: map[string]string{"net.ipv4.ip_forward": "1"},
		Ports: []docker.Port{{HostPort: "47222", Port: "22/tcp"}, {HostIP: "127.0.0.1", HostPort: "47641", Port: "47641/udp"}},
	}
	tun := false
	if st, err := os.Stat("/dev/net/tun"); err == nil && st.Mode()&fs.ModeCharDevice != 0 {
		s.Devices, tun = []string{"/dev/net/tun"}, true
	}
	if err := e.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	c, err := e.Container(ctx, name)
	if err != nil || !slices.Equal(c.SSHPorts, []string{"47222"}) || !slices.Equal(c.Published["22/tcp"], []string{"0.0.0.0:47222"}) ||
		!slices.Equal(c.Published["47641/udp"], []string{"127.0.0.1:47641"}) || len(c.Published) != 2 {
		t.Errorf("ports: %+v %v", c, err)
	}
	if err := e.Start(ctx, name); err != nil {
		t.Fatal(err)
	}
	if c, err := e.Container(ctx, name); err != nil || c.State != "running" {
		t.Errorf("started: %+v %v", c, err)
	}
	if err := e.Start(ctx, "khaos-none"); !errors.Is(err, docker.ErrNotFound) {
		t.Errorf("start, missing: %v", err)
	}
	var out bytes.Buffer
	if _, err := e.Exec(ctx, name, docker.Exec{Argv: []string{"sh", "-c", "cat /proc/sys/net/ipv4/ip_forward; grep ^CapEff: /proc/1/status; test -c /dev/net/tun && echo tun || echo no-tun"}, Stdout: &out}); err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(out.String())
	if len(f) != 4 || f[0] != "1" {
		t.Fatalf("%q", out.String())
	}
	var capEff uint64
	if _, err := fmt.Sscanf(f[2], "%x", &capEff); err != nil || capEff&(1<<12) == 0 { // CAP_NET_ADMIN is 12
		t.Errorf("no NET_ADMIN: %s %v", f[2], err)
	}
	if want := map[bool]string{true: "tun", false: "no-tun"}[tun]; f[3] != want {
		t.Errorf("device: %s, want %s", f[3], want)
	}
	on, err := e.Attached(ctx, "bridge")
	if err != nil || !slices.ContainsFunc(on, func(c docker.Container) bool { return c.Name == name }) {
		t.Errorf("attached: %+v %v", on, err)
	}
	if on, err := e.Attached(ctx, "khaos-none"); err != nil || len(on) != 0 {
		t.Errorf("attached, no such network: %+v %v", on, err)
	}
}

// realCopy: CopyFile into a running container (not a read-only one: 'docker cp' can't).
func realCopy(ctx context.Context, t *testing.T, e docker.Engine, name string) {
	t.Helper()
	if err := e.CopyFile(ctx, name, "/tmp/khaos-copy.sh", []byte("a b\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := e.Exec(ctx, name, docker.Exec{Argv: []string{"sh", "-c", "stat -c '%a %u %g' /tmp/khaos-copy.sh; cat /tmp/khaos-copy.sh"}, Stdout: &out}); err != nil {
		t.Error(err)
	}
	if out.String() != "640 0 0\na b\n" {
		t.Errorf("copied: %q", out.String())
	}
	if err := e.CopyFile(ctx, name, "/nonexistent/x", []byte("x"), 0o644); err == nil {
		t.Error("copied into a missing folder")
	}
	if err := e.CopyFile(ctx, "khaos-none", "/tmp/x", []byte("x"), 0o644); !errors.Is(err, docker.ErrNotFound) {
		t.Errorf("copy, no container: %v", err)
	}
}

func TestFakeRun(t *testing.T) {
	ctx := context.Background()
	f := &dockertest.Engine{Images: map[string]docker.Image{"img": {ID: "sha256:1"}}, Logged: map[string]string{"web": "x\n"}}
	s := docker.Spec{Name: "web", Image: "img", Network: "khaos", IP: "10.20.1.5", Labels: map[string]string{"k": "v"}, Env: []string{"A=1"}}
	if err := f.Run(ctx, s); err != nil {
		t.Fatal(err)
	}
	c, err := f.Container(ctx, "web")
	if err != nil || c.State != "running" || c.Image != "sha256:1" || c.ImageRef != "img" || c.IPs["khaos"] != "10.20.1.5" || c.Labels["k"] != "v" {
		t.Errorf("%+v %v", c, err)
	}
	if err := f.Run(ctx, s); err == nil {
		t.Error("the name twice")
	}
	if l, err := f.Logs(ctx, "web", 5); err != nil || l != "x\n" {
		t.Errorf("logs %q %v", l, err)
	}
	f.OnRun = func(docker.Spec) error { return errors.New("no") }
	if err := f.Run(ctx, docker.Spec{Name: "api"}); err == nil || len(f.Ran) != 3 {
		t.Errorf("%v %d", err, len(f.Ran))
	}
	if _, err := f.Container(ctx, "api"); !errors.Is(err, docker.ErrNotFound) {
		t.Error("a failed run is there")
	}
	if err := f.Create(ctx, docker.Spec{Name: "login", Image: "img"}); err != nil || len(f.Created) != 1 {
		t.Errorf("create: %v", err)
	}
	if c, err := f.Container(ctx, "login"); err != nil || c.State != "created" {
		t.Errorf("created: %+v %v", c, err)
	}
	if err := f.CopyFile(ctx, "web", "/etc/x", []byte("d"), 0o644); err != nil || len(f.Copies) != 1 || f.Copies[0] != (dockertest.Copy{Container: "web", Path: "/etc/x", Data: "d", Mode: 0o644}) {
		t.Errorf("copy: %v %+v", err, f.Copies)
	}
	if err := f.CopyFile(ctx, "nope", "/etc/x", nil, 0o644); !errors.Is(err, docker.ErrNotFound) {
		t.Errorf("copy, no container: %v", err)
	}
	f.OnCopy = func(dockertest.Copy) error { return errors.New("no") }
	if err := f.CopyFile(ctx, "web", "/etc/y", nil, 0o644); err == nil || len(f.Copies) != 1 {
		t.Errorf("copy refused: %v", err)
	}
	f.Networks = []string{"khaos"}
	if f.Network(ctx, "khaos") != nil || !errors.Is(f.Network(ctx, "edge"), docker.ErrNotFound) {
		t.Error("networks")
	}
	f.OnOutput = func(s docker.Spec) (string, int, error) { return s.Image, 2, nil }
	if out, code, err := f.Output(ctx, docker.Spec{Image: "i"}); out != "i" || code != 2 || err != nil || len(f.Outputs) != 1 {
		t.Errorf("%q %d %v", out, code, err)
	}
}

func TestEnsure(t *testing.T) {
	for ref, want := range map[string]bool{
		"ghcr.io/o/khaos-node:latest": true, "ghcr.io/o/khaos-nodemgr@sha256:aa": true, "localhost:5000/x": true,
		"reg.example:443/x:1": true, "khaos-node:latest": false, "alpine:3": false, "library/alpine": false, "o/img": false,
	} {
		if docker.FromRegistry(ref) != want {
			t.Errorf("FromRegistry(%s) != %v", ref, want)
		}
	}
	ctx := context.Background()
	e := &dockertest.Engine{
		Images:   map[string]docker.Image{"here:1": {ID: "sha256:here"}},
		Pullable: map[string]docker.Image{"ghcr.io/o/x:1": {ID: "sha256:x"}},
	}
	var said []string
	say := func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) }
	if img, err := docker.Ensure(ctx, e, "here:1", say); err != nil || img.ID != "sha256:here" || e.Pulled != nil {
		t.Errorf("here: %+v %v %q", img, err, e.Pulled)
	}
	if img, err := docker.Ensure(ctx, e, "ghcr.io/o/x:1", say); err != nil || img.ID != "sha256:x" || !slices.Equal(said, []string{"pulling ghcr.io/o/x:1"}) {
		t.Errorf("pulled: %+v %v %q", img, err, said)
	}
	// not from a registry: never pulled; from one but not there: the pull's error
	if _, err := docker.Ensure(ctx, e, "khaos-none:x", say); !errors.Is(err, docker.ErrNotFound) || len(e.Pulled) != 1 {
		t.Errorf("local: %v %q", err, e.Pulled)
	}
	if _, err := docker.Ensure(ctx, e, "ghcr.io/o/none:1", say); err == nil || !strings.Contains(err.Error(), "can't pull ghcr.io/o/none:1") {
		t.Errorf("not in the registry: %v", err)
	}
	// a tag that's here isn't pulled again; latest is, every time, and a failed pull of
	// one that's here uses it
	e.Pulled, said = nil, nil
	if img, err := docker.Ensure(ctx, e, "ghcr.io/o/x:1", say); err != nil || img.ID != "sha256:x" || e.Pulled != nil {
		t.Errorf("tag here: %+v %v %q", img, err, e.Pulled)
	}
	e.Images["ghcr.io/o/x:latest"] = docker.Image{ID: "sha256:old"}
	e.Pullable["ghcr.io/o/x:latest"] = docker.Image{ID: "sha256:new"}
	for range 2 {
		if img, err := docker.Ensure(ctx, e, "ghcr.io/o/x:latest", say); err != nil || img.ID != "sha256:new" {
			t.Errorf("latest: %+v %v", img, err)
		}
	}
	if !slices.Equal(e.Pulled, []string{"ghcr.io/o/x:latest", "ghcr.io/o/x:latest"}) {
		t.Errorf("latest pulled %q", e.Pulled)
	}
	e.Images["ghcr.io/o/y"] = docker.Image{ID: "sha256:y"}
	said = nil
	if img, err := docker.Ensure(ctx, e, "ghcr.io/o/y", say); err != nil || img.ID != "sha256:y" || len(said) != 2 || !strings.HasPrefix(said[1], "can't pull ghcr.io/o/y (") || !strings.HasSuffix(said[1], "): using the one here") {
		t.Errorf("latest, offline: %+v %v %q", img, err, said)
	}
	e.Images["khaos-node:latest"] = docker.Image{ID: "sha256:local"}
	e.Pulled = nil
	if img, err := docker.Ensure(ctx, e, "khaos-node:latest", say); err != nil || img.ID != "sha256:local" || e.Pulled != nil {
		t.Errorf("local latest: %+v %v %q", img, err, e.Pulled)
	}
}

func TestRepository(t *testing.T) {
	for ref, want := range map[string]string{
		"ghcr.io/o/x:1": "ghcr.io/o/x", "ghcr.io/o/x@sha256:aa": "ghcr.io/o/x", "ghcr.io/o/x:1@sha256:aa": "ghcr.io/o/x",
		"ghcr.io/o/x": "ghcr.io/o/x", "localhost:5000/x": "localhost:5000/x", "localhost:5000/x:2": "localhost:5000/x",
		"khaos-nodemgr:latest": "khaos-nodemgr", "khaos-nodemgr": "khaos-nodemgr",
	} {
		if got := docker.Repository(ref); got != want {
			t.Errorf("Repository(%s) = %s, want %s", ref, got, want)
		}
	}
}

func TestLatest(t *testing.T) {
	for ref, want := range map[string]bool{
		"ghcr.io/o/khaos-node:latest": true, "ghcr.io/o/khaos-node": true, "localhost:5000/x": true, "x": true,
		"reg.example:443/x:latest": true, "reg.example:443/x": true, "reg.example:443/x:1": false,
		"ghcr.io/o/khaos-node:2026.12.04": false, "ghcr.io/o/x@sha256:aa": false, "ghcr.io/o/x:latest@sha256:aa": false,
	} {
		if docker.Latest(ref) != want {
			t.Errorf("Latest(%s) != %v", ref, want)
		}
	}
}
