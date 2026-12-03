package docker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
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
	res, err := e.c.ContainerList(ctx, client.ContainerListOptions{
		All: true, Filters: make(client.Filters).Add("label", label),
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
