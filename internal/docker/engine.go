package docker

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

// engine is the real Engine.
type engine struct{ c *client.Client }

// Connect is the Engine DOCKER_HOST names, or the local one. It doesn't connect yet.
func Connect() (Engine, error) {
	c, err := client.New(client.FromEnv)
	if err != nil {
		return nil, err
	}
	return &engine{c}, nil
}

func (e *engine) APIVersion(ctx context.Context) (string, error) {
	v, err := e.c.ServerVersion(ctx, client.ServerVersionOptions{})
	return v.APIVersion, err
}

func (e *engine) Containers(ctx context.Context, label string) ([]Container, error) {
	return e.list(ctx, "label", label)
}

// list is every container, stopped ones too, that the filter matches, sorted by name.
func (e *engine) list(ctx context.Context, filter, value string) ([]Container, error) {
	res, err := e.c.ContainerList(ctx, client.ContainerListOptions{
		All: true, Filters: make(client.Filters).Add(filter, value),
	})
	if err != nil {
		return nil, err
	}
	out := make([]Container, 0, len(res.Items))
	for _, s := range res.Items {
		c := Container{ID: s.ID, Image: s.ImageID, State: string(s.State), Labels: s.Labels}
		if len(s.Names) > 0 {
			c.Name = strings.TrimPrefix(s.Names[0], "/")
		}
		if s.NetworkSettings != nil {
			c.IPs = ips(s.NetworkSettings.Networks)
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Container) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

func (e *engine) Attached(ctx context.Context, net string) ([]Container, error) {
	return e.list(ctx, "network", net)
}

func (e *engine) Start(ctx context.Context, name string) error {
	_, err := e.c.ContainerStart(ctx, name, client.ContainerStartOptions{})
	return notFound(err)
}

func (e *engine) Pull(ctx context.Context, ref string) error {
	r, err := e.c.ImagePull(ctx, ref, client.ImagePullOptions{})
	if err != nil {
		return notFound(err)
	}
	defer func() { _ = r.Close() }()
	return r.Wait(ctx)
}

func (e *engine) StartAttached(ctx context.Context, name string, t Terminal) (int, error) {
	if _, err := e.Container(ctx, name); err != nil { // the attach would fail with "404"
		return 0, err
	}
	at, err := e.c.ContainerAttach(ctx, name, client.ContainerAttachOptions{Stream: true, Stdin: true, Stdout: true, Stderr: true})
	if err != nil {
		return 0, notFound(err)
	}
	defer at.Close()
	stop := context.AfterFunc(ctx, at.Close)
	defer stop()
	wait := e.c.ContainerWait(ctx, name, client.ContainerWaitOptions{Condition: container.WaitConditionNextExit})
	if _, err := e.c.ContainerStart(ctx, name, client.ContainerStartOptions{}); err != nil {
		return 0, notFound(err)
	}
	resize := func() {
		if t.Size == nil {
			return
		}
		if rows, cols := t.Size(); rows > 0 && cols > 0 {
			_, _ = e.c.ContainerResize(ctx, name, client.ContainerResizeOptions{Height: rows, Width: cols})
		}
	}
	resize()
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case <-t.Resized:
				resize()
			case <-done:
				return
			}
		}
	}()
	if t.In != nil {
		go func() { _, _ = io.Copy(at.Conn, t.In) }()
	}
	_, _ = io.Copy(orDiscard(t.Out), at.Reader) // a terminal: one stream, as it is
	select {
	case r := <-wait.Result:
		if r.Error != nil && r.Error.Message != "" {
			return 0, errors.New(r.Error.Message)
		}
		return int(r.StatusCode), nil
	case err := <-wait.Error:
		return 0, err
	}
}

func (e *engine) Container(ctx context.Context, name string) (Container, error) {
	res, err := e.c.ContainerInspect(ctx, name, client.ContainerInspectOptions{})
	if err != nil {
		return Container{}, notFound(err)
	}
	r := res.Container
	c := Container{ID: r.ID, Name: strings.TrimPrefix(r.Name, "/"), Image: r.Image, Restarts: r.RestartCount}
	if r.State != nil {
		c.State, c.ExitCode = string(r.State.Status), r.State.ExitCode
		if r.State.Health != nil {
			c.Health = string(r.State.Health.Status)
		}
		if t, err := time.Parse(time.RFC3339Nano, r.State.StartedAt); err == nil && t.Year() > 1 {
			c.StartedAt = t
		}
	}
	if r.Config != nil {
		c.Labels, c.Env, c.ImageRef = r.Config.Labels, r.Config.Env, r.Config.Image
	}
	if r.NetworkSettings != nil {
		c.IPs = ips(r.NetworkSettings.Networks)
	}
	if r.HostConfig != nil {
		for _, b := range r.HostConfig.PortBindings[network.MustParsePort("22/tcp")] {
			c.SSHPorts = append(c.SSHPorts, b.HostPort)
		}
		for p, bs := range r.HostConfig.PortBindings {
			for _, b := range bs {
				ip := "0.0.0.0"
				if b.HostIP.IsValid() {
					ip = b.HostIP.String()
				}
				if c.Published == nil {
					c.Published = map[string][]string{}
				}
				c.Published[p.String()] = append(c.Published[p.String()], ip+":"+b.HostPort)
			}
		}
	}
	// Docker also finds a container by an ID's prefix, which a node name can look like
	if c.Name != name {
		return Container{}, fmt.Errorf("container %s: %w", name, ErrNotFound)
	}
	return c, nil
}

func (e *engine) Exec(ctx context.Context, name string, x Exec) (int, error) {
	created, err := e.c.ExecCreate(ctx, name, client.ExecCreateOptions{
		User: x.User, WorkingDir: x.Dir, Cmd: x.Argv, Env: x.Env,
		AttachStdin: x.Stdin != nil, AttachStdout: true, AttachStderr: true,
	})
	if err != nil {
		return 0, notFound(err)
	}
	at, err := e.c.ExecAttach(ctx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return 0, err
	}
	defer at.Close()
	// the hijacked connection doesn't follow ctx by itself
	stop := context.AfterFunc(ctx, at.Close)
	defer stop()

	sent := make(chan error, 1)
	if x.Stdin == nil {
		sent <- nil
	} else {
		go func() {
			_, err := io.Copy(at.Conn, x.Stdin)
			sent <- errors.Join(err, at.CloseWrite())
		}()
	}
	_, err = stdcopy.StdCopy(orDiscard(x.Stdout), orDiscard(x.Stderr), at.Reader)
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if err != nil {
		return 0, err
	}
	res, err := e.c.ExecInspect(ctx, created.ID, client.ExecInspectOptions{})
	if err != nil {
		return 0, err
	}
	// A command may end without reading its stdin: not an error. But one that "succeeded"
	// on a part of it did the wrong thing.
	if res.ExitCode == 0 {
		select {
		case err := <-sent:
			if err != nil {
				return 0, fmt.Errorf("sending the command its input: %w", err)
			}
		default:
		}
	}
	return res.ExitCode, nil
}

func (e *engine) Remove(ctx context.Context, name string, volumes bool) error {
	_, err := e.c.ContainerRemove(ctx, name, client.ContainerRemoveOptions{Force: true, RemoveVolumes: volumes})
	return notFound(err)
}

func (e *engine) Image(ctx context.Context, ref string) (Image, error) {
	res, err := e.c.ImageInspect(ctx, ref)
	if err != nil {
		return Image{}, notFound(err)
	}
	img := Image{ID: res.ID}
	if res.Config != nil {
		img.Labels = res.Config.Labels
	}
	return img, nil
}

func (e *engine) Run(ctx context.Context, s Spec) error {
	id, err := e.create(ctx, s)
	if err != nil {
		return err
	}
	if _, err := e.c.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		// not left behind, created: the name stays free for the next try
		_, rm := e.c.ContainerRemove(context.WithoutCancel(ctx), id, client.ContainerRemoveOptions{Force: true})
		return errors.Join(err, rm)
	}
	return nil
}

func (e *engine) Output(ctx context.Context, s Spec) (string, int, error) {
	id, err := e.create(ctx, s)
	if err != nil {
		return "", 0, err
	}
	defer func() {
		_, _ = e.c.ContainerRemove(context.WithoutCancel(ctx), id, client.ContainerRemoveOptions{Force: true})
	}()
	wait := e.c.ContainerWait(ctx, id, client.ContainerWaitOptions{Condition: container.WaitConditionNextExit})
	if _, err := e.c.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return "", 0, err
	}
	var code int
	select {
	case r := <-wait.Result:
		if r.Error != nil && r.Error.Message != "" {
			return "", 0, errors.New(r.Error.Message)
		}
		code = int(r.StatusCode)
	case err := <-wait.Error:
		return "", 0, err
	}
	logs, err := e.c.ContainerLogs(ctx, id, client.ContainerLogsOptions{ShowStdout: true})
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = logs.Close() }()
	out := &capped{max: maxOutput}
	if _, err := stdcopy.StdCopy(out, io.Discard, logs); err != nil {
		return "", 0, err
	}
	return out.b.String(), code, nil
}

func (e *engine) Logs(ctx context.Context, name string, tail int) (string, error) {
	res, err := e.c.ContainerInspect(ctx, name, client.ContainerInspectOptions{})
	if err != nil {
		return "", notFound(err)
	}
	logs, err := e.c.ContainerLogs(ctx, name, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true, Tail: strconv.Itoa(tail)})
	if err != nil {
		return "", notFound(err)
	}
	defer func() { _ = logs.Close() }()
	out := &capped{max: maxOutput}
	if res.Container.Config != nil && res.Container.Config.Tty { // one stream, as the terminal had it
		_, err = io.Copy(out, logs)
	} else {
		_, err = stdcopy.StdCopy(out, out, logs)
	}
	return out.b.String(), err
}

func (e *engine) Create(ctx context.Context, s Spec) error {
	_, err := e.create(ctx, s)
	return err
}

func (e *engine) CopyFile(ctx context.Context, name, file string, data []byte, mode fs.FileMode) error {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	h := &tar.Header{Name: path.Base(file), Mode: int64(mode.Perm()), Size: int64(len(data)), Typeflag: tar.TypeReg, ModTime: time.Now()}
	if err := tw.WriteHeader(h); err != nil {
		return err
	}
	if _, err := tw.Write(data); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	_, err := e.c.CopyToContainer(ctx, name, client.CopyToContainerOptions{DestinationPath: path.Dir(file), Content: &b})
	return notFound(err)
}

func (e *engine) Network(ctx context.Context, name string) error {
	_, err := e.c.NetworkInspect(ctx, name, client.NetworkInspectOptions{})
	return notFound(err)
}

// create creates the container s describes; its ID.
func (e *engine) create(ctx context.Context, s Spec) (string, error) {
	cfg := &container.Config{
		Hostname: s.Hostname, Image: s.Image, Entrypoint: s.Entrypoint, Cmd: s.Cmd,
		User: s.User, Env: s.Env, Labels: s.Labels, WorkingDir: s.WorkingDir,
	}
	if s.Interactive { // as 'docker create -it' sets it
		cfg.Tty, cfg.OpenStdin, cfg.StdinOnce = true, true, true
		cfg.AttachStdin, cfg.AttachStdout, cfg.AttachStderr = true, true, true
	}
	hc := &container.HostConfig{
		NetworkMode:    container.NetworkMode(s.Network),
		DNSSearch:      s.DNSSearch,
		RestartPolicy:  container.RestartPolicy{Name: container.RestartPolicyMode(s.Restart)},
		ReadonlyRootfs: s.ReadOnly,
		CapDrop:        s.CapDrop,
		SecurityOpt:    s.SecurityOpt,
		// {} as the docker CLI sends it: some daemons keep a nil map as null, and
		// '{{index .HostConfig.PortBindings …}}' on null fails in docker inspect templates
		PortBindings: network.PortMap{},
		CapAdd:       s.CapAdd,
		Sysctls:      s.Sysctls,
	}
	for _, d := range s.Devices {
		hc.Devices = append(hc.Devices, container.DeviceMapping{PathOnHost: d, PathInContainer: d, CgroupPermissions: "rwm"})
	}
	for _, p := range s.Ports {
		port, err := network.ParsePort(p.Port)
		if err != nil {
			return "", fmt.Errorf("port %q: %w", p.Port, err)
		}
		b := network.PortBinding{HostPort: p.HostPort}
		if p.HostIP != "" {
			if b.HostIP, err = netip.ParseAddr(p.HostIP); err != nil {
				return "", fmt.Errorf("address %q: %w", p.HostIP, err)
			}
		}
		if cfg.ExposedPorts == nil {
			cfg.ExposedPorts = network.PortSet{}
		}
		cfg.ExposedPorts[port] = struct{}{}
		hc.PortBindings[port] = append(hc.PortBindings[port], b)
	}
	if s.PidsLimit > 0 {
		hc.PidsLimit = &s.PidsLimit
	}
	for _, d := range s.DNS {
		a, err := netip.ParseAddr(d)
		if err != nil {
			return "", fmt.Errorf("DNS server %q: %w", d, err)
		}
		hc.DNS = append(hc.DNS, a)
	}
	for _, m := range s.Mounts {
		hc.Mounts = append(hc.Mounts, mountOf(m))
	}
	var nc *network.NetworkingConfig
	if s.Network != "" && s.Network != "none" {
		es := &network.EndpointSettings{}
		if s.IP != "" {
			a, err := netip.ParseAddr(s.IP)
			if err != nil {
				return "", fmt.Errorf("address %q: %w", s.IP, err)
			}
			es.IPAMConfig = &network.EndpointIPAMConfig{IPv4Address: a}
		}
		nc = &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{s.Network: es}}
	}
	res, err := e.c.ContainerCreate(ctx, client.ContainerCreateOptions{Config: cfg, HostConfig: hc, NetworkingConfig: nc, Name: s.Name})
	if err != nil {
		return "", notFound(err)
	}
	return res.ID, nil
}

// mountOf is the Engine's form of a Mount: a bind never propagates mounts either way.
func mountOf(m Mount) mount.Mount {
	if m.Tmpfs {
		// the mode as the CLI's tmpfs-mode=1777 sends it: the octal number, not Go's ModeSticky
		return mount.Mount{Type: mount.TypeTmpfs, Target: m.Target, TmpfsOptions: &mount.TmpfsOptions{SizeBytes: m.TmpfsSize, Mode: 0o1777}}
	}
	return mount.Mount{
		Type: mount.TypeBind, Source: m.Source, Target: m.Target, ReadOnly: m.ReadOnly,
		BindOptions: &mount.BindOptions{Propagation: mount.PropagationRPrivate, NonRecursive: m.NonRecursive},
	}
}

// capped keeps the first max bytes written to it and drops the rest.
type capped struct {
	b   strings.Builder
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.b.Len(); room > 0 {
		c.b.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// ips are a container's addresses, by network.
func ips(nets map[string]*network.EndpointSettings) map[string]string {
	out := make(map[string]string, len(nets))
	for name, n := range nets {
		if n != nil && n.IPAddress.IsValid() {
			out[name] = n.IPAddress.String()
		} else {
			out[name] = ""
		}
	}
	return out
}

func notFound(err error) error {
	if errdefs.IsNotFound(err) {
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	return err
}

func orDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}
