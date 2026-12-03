package docker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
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
	c := Container{ID: r.ID, Name: strings.TrimPrefix(r.Name, "/"), Image: r.Image}
	if r.State != nil {
		c.State = string(r.State.Status)
	}
	if r.Config != nil {
		c.Labels, c.Env = r.Config.Labels, r.Config.Env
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

func (e *engine) ImageLabels(ctx context.Context, ref string) (map[string]string, error) {
	res, err := e.c.ImageInspect(ctx, ref)
	if err != nil {
		return nil, notFound(err)
	}
	if res.Config == nil {
		return nil, nil
	}
	return res.Config.Labels, nil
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
