// Package dockertest has a fake docker.Engine for unit tests.
package dockertest

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/nahojkap/khaos/internal/docker"
)

// Call is an Exec the fake was asked for.
type Call struct {
	Container string
	User      string
	Dir       string
	Argv      []string
	Env       []string
	Stdin     string
}

// Engine is a fake: set what's there, then look at Calls.
type Engine struct {
	API    string
	All    []docker.Container
	Images map[string]docker.Image // by reference
	Err    error                   // every call fails with it
	// OnExec answers an Exec: its output and exit status. Nil: empty and 0.
	OnExec  func(Call) (stdout, stderr string, exit int)
	Calls   []Call
	Removed []Removal
	// OnRun answers a Run before the container is there: an error, and it isn't. Nil: it runs.
	OnRun func(docker.Spec) error
	Ran   []docker.Spec // the Runs, in order
	// OnOutput answers an Output. Nil: no output, exit status 0.
	OnOutput func(docker.Spec) (stdout string, exit int, err error)
	Outputs  []docker.Spec     // the Outputs, in order
	Logged   map[string]string // what Logs gives, by container
}

var _ docker.Engine = (*Engine)(nil)

// APIVersion is API.
func (f *Engine) APIVersion(context.Context) (string, error) { return f.API, f.Err }

// Containers are those of All with the label.
func (f *Engine) Containers(_ context.Context, label string) ([]docker.Container, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	k, v, hasValue := strings.Cut(label, "=")
	var out []docker.Container
	for _, c := range f.All {
		if got, ok := c.Labels[k]; ok && (!hasValue || got == v) {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b docker.Container) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

// Container is the one of All with the name.
func (f *Engine) Container(_ context.Context, name string) (docker.Container, error) {
	if f.Err != nil {
		return docker.Container{}, f.Err
	}
	for _, c := range f.All {
		if c.Name == name {
			return c, nil
		}
	}
	return docker.Container{}, fmt.Errorf("container %s: %w", name, docker.ErrNotFound)
}

// Exec records the call and answers with OnExec.
func (f *Engine) Exec(ctx context.Context, name string, e docker.Exec) (int, error) {
	if _, err := f.Container(ctx, name); err != nil {
		return 0, err
	}
	call := Call{Container: name, User: e.User, Dir: e.Dir, Argv: e.Argv, Env: e.Env}
	if e.Stdin != nil {
		in, err := io.ReadAll(e.Stdin)
		if err != nil {
			return 0, err
		}
		call.Stdin = string(in)
	}
	f.Calls = append(f.Calls, call)
	if f.OnExec == nil {
		return 0, nil
	}
	stdout, stderr, exit := f.OnExec(call)
	if e.Stdout != nil {
		_, _ = io.WriteString(e.Stdout, stdout)
	}
	if e.Stderr != nil {
		_, _ = io.WriteString(e.Stderr, stderr)
	}
	return exit, nil
}

// Remove takes the container out of All, and records it in Removed.
func (f *Engine) Remove(_ context.Context, name string, volumes bool) error {
	if f.Err != nil {
		return f.Err
	}
	i := slices.IndexFunc(f.All, func(c docker.Container) bool { return c.Name == name })
	if i < 0 {
		return fmt.Errorf("container %s: %w", name, docker.ErrNotFound)
	}
	f.All = slices.Delete(f.All, i, i+1)
	f.Removed = append(f.Removed, Removal{Name: name, Volumes: volumes})
	return nil
}

// Removal is a Remove the fake was asked for.
type Removal struct {
	Name    string
	Volumes bool
}

// Image is the one of Images with the reference.
func (f *Engine) Image(_ context.Context, ref string) (docker.Image, error) {
	if f.Err != nil {
		return docker.Image{}, f.Err
	}
	img, ok := f.Images[ref]
	if !ok {
		return docker.Image{}, fmt.Errorf("image %s: %w", ref, docker.ErrNotFound)
	}
	return img, nil
}

// Run records the spec and, unless OnRun fails, adds a running container to All with
// its name, labels, environment, image and address.
func (f *Engine) Run(_ context.Context, s docker.Spec) error {
	if f.Err != nil {
		return f.Err
	}
	f.Ran = append(f.Ran, s)
	if f.OnRun != nil {
		if err := f.OnRun(s); err != nil {
			return err
		}
	}
	if slices.ContainsFunc(f.All, func(c docker.Container) bool { return c.Name == s.Name }) {
		return fmt.Errorf("container %s: already there", s.Name)
	}
	img := s.Image
	if i, ok := f.Images[s.Image]; ok {
		img = i.ID
	}
	f.All = append(f.All, docker.Container{
		ID: "id-" + s.Name, Name: s.Name, Image: img, ImageRef: s.Image, State: "running",
		Labels: s.Labels, Env: s.Env, IPs: map[string]string{s.Network: s.IP},
	})
	return nil
}

// Output records the spec and answers with OnOutput.
func (f *Engine) Output(_ context.Context, s docker.Spec) (string, int, error) {
	if f.Err != nil {
		return "", 0, f.Err
	}
	f.Outputs = append(f.Outputs, s)
	if f.OnOutput == nil {
		return "", 0, nil
	}
	return f.OnOutput(s)
}

// Logs is Logged's, for a container in All.
func (f *Engine) Logs(ctx context.Context, name string, _ int) (string, error) {
	if _, err := f.Container(ctx, name); err != nil {
		return "", err
	}
	return f.Logged[name], nil
}
