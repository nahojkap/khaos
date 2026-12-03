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
	Images map[string]map[string]string
	Err    error // every call fails with it
	// OnExec answers an Exec: its output and exit status. Nil: empty and 0.
	OnExec func(Call) (stdout, stderr string, exit int)
	Calls  []Call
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

// ImageLabels are those of Images.
func (f *Engine) ImageLabels(_ context.Context, ref string) (map[string]string, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	l, ok := f.Images[ref]
	if !ok {
		return nil, fmt.Errorf("image %s: %w", ref, docker.ErrNotFound)
	}
	return l, nil
}
