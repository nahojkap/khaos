package docker

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"syscall"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	"github.com/nahojkap/khaos/internal/errs"
)

// Container is what khaos reads of a container.
type Container struct {
	ID     string
	Name   string // without the leading slash
	Image  string // the image's ID
	State  string // running, exited, …
	Labels map[string]string
	IPs    map[string]string // by network: its address there ("" if it has none yet)

	// Only from Container:
	Env       []string  // its configured environment ("NAME=value")
	ImageRef  string    // what it was created from ("khaos-node:latest")
	Health    string    // starting, healthy, unhealthy; "" without a health check
	StartedAt time.Time // zero if it never started
	Restarts  int
	ExitCode  int      // its last
	SSHPorts  []string // the host ports its 22/tcp is published on
}

// Image is what khaos reads of an image.
type Image struct {
	ID     string
	Labels map[string]string
}

// Exec is a command to run in a container.
type Exec struct {
	User   string
	Dir    string // the working directory; "" the image's
	Argv   []string
	Env    []string
	Stdin  io.Reader // nil: none
	Stdout io.Writer // nil: dropped
	Stderr io.Writer // nil: dropped
}

// Engine is the Docker Engine. A container that doesn't exist is ErrNotFound.
type Engine interface {
	// APIVersion is the newest API version the daemon has; it fails if it can't be reached.
	APIVersion(ctx context.Context) (string, error)
	// Containers lists all containers, stopped ones too, with the label ("key" or
	// "key=value"), sorted by name.
	Containers(ctx context.Context, label string) ([]Container, error)
	// Container is one container, by name.
	Container(ctx context.Context, name string) (Container, error)
	// Exec runs a command in a container and gives its exit status.
	Exec(ctx context.Context, name string, e Exec) (int, error)
	// Remove removes a container, running or not, and with volumes its anonymous ones.
	Remove(ctx context.Context, name string, volumes bool) error
	// Image is an image, by reference or ID.
	Image(ctx context.Context, ref string) (Image, error)
}

// ErrNotFound is a container or image that doesn't exist.
var ErrNotFound = errors.New("not found")

// Explain is the error for a failed call, with a reason and a fix where they're known.
func Explain(what string, err error) error {
	if err == nil {
		return nil
	}
	e := &errs.Error{What: what, Cause: err}
	switch {
	case errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EACCES) || errdefs.IsPermissionDenied(err):
		e.Why = "you may not use the Docker socket"
		e.Fix = []string{"run it as root: sudo khaos …", "join the docker group (it's root-equivalent)"}
	case errors.Is(err, ErrNotFound):
		e.Why = "there's no such container or image"
	case client.IsErrConnectionFailed(err):
		e.Why = "the Docker daemon isn't reachable"
		e.Fix = []string{"start it: sudo systemctl start docker"}
	default:
		e.Why = err.Error()
	}
	return e
}
