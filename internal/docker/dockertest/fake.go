// Package dockertest has a fake docker.Engine for unit tests.
package dockertest

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"io/fs"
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
	Created  []docker.Spec     // the Creates, in order
	Networks []string          // the networks there are
	// OnCopy answers a CopyFile before it's recorded. Nil: it's copied.
	OnCopy func(Copy) error
	Copies []Copy
	// Started are the Starts, in order: the container then runs.
	Started []string
	// Pullable are the images a Pull gets, by reference; Pulled the Pulls, in order.
	Pullable map[string]docker.Image
	Pulled   []string
	// OnAttach is what a StartAttached container does with its input: its output and
	// exit status.
	OnAttach func(name, in string) (out string, exit int)
}

// Copy is a CopyFile the fake was asked for.
type Copy struct {
	Container, Path, Data string
	Mode                  fs.FileMode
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
	return f.add(s, "running")
}

// Create records the spec and adds a created container to All, as Run does.
func (f *Engine) Create(_ context.Context, s docker.Spec) error {
	if f.Err != nil {
		return f.Err
	}
	f.Created = append(f.Created, s)
	return f.add(s, "created")
}

func (f *Engine) add(s docker.Spec, state string) error {
	if slices.ContainsFunc(f.All, func(c docker.Container) bool { return c.Name == s.Name }) {
		return fmt.Errorf("container %s: already there", s.Name)
	}
	img := s.Image
	if i, ok := f.Images[s.Image]; ok {
		img = i.ID
	}
	c := docker.Container{
		ID: "id-" + s.Name, Name: s.Name, Image: img, ImageRef: s.Image, State: state,
		Labels: s.Labels, Env: s.Env, IPs: map[string]string{s.Network: s.IP},
	}
	for _, p := range s.Ports {
		ip := cmp.Or(p.HostIP, "0.0.0.0")
		if c.Published == nil {
			c.Published = map[string][]string{}
		}
		c.Published[p.Port] = append(c.Published[p.Port], ip+":"+p.HostPort)
		if p.Port == "22/tcp" {
			c.SSHPorts = append(c.SSHPorts, p.HostPort)
		}
	}
	f.All = append(f.All, c)
	return nil
}

// Attached are the containers of All with an address on the network (an empty one too).
func (f *Engine) Attached(_ context.Context, net string) ([]docker.Container, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	var out []docker.Container
	for _, c := range f.All {
		if _, ok := c.IPs[net]; ok {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b docker.Container) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

// Start records the start and makes the container running.
func (f *Engine) Start(_ context.Context, name string) error {
	if f.Err != nil {
		return f.Err
	}
	for i := range f.All {
		if f.All[i].Name == name {
			f.All[i].State = "running"
			f.Started = append(f.Started, name)
			return nil
		}
	}
	return fmt.Errorf("container %s: %w", name, docker.ErrNotFound)
}

// StartAttached starts a container of All as Start does, then runs OnAttach with what In
// gives (all of it) and writes its output to Out; the container has ended after.
func (f *Engine) StartAttached(ctx context.Context, name string, t docker.Terminal) (int, error) {
	if err := f.Start(ctx, name); err != nil {
		return 0, err
	}
	in := ""
	if t.In != nil {
		b, err := io.ReadAll(t.In)
		if err != nil {
			return 0, err
		}
		in = string(b)
	}
	out, exit := "", 0
	if f.OnAttach != nil {
		out, exit = f.OnAttach(name, in)
	}
	if t.Out != nil {
		_, _ = io.WriteString(t.Out, out)
	}
	for i := range f.All {
		if f.All[i].Name == name {
			f.All[i].State = "exited"
		}
	}
	return exit, nil
}

// Pull records the pull and, unless OnPull fails, has the image: Images[ref] from
// Pullable[ref] (missing there: not found).
func (f *Engine) Pull(_ context.Context, ref string) error {
	if f.Err != nil {
		return f.Err
	}
	f.Pulled = append(f.Pulled, ref)
	img, ok := f.Pullable[ref]
	if !ok {
		return fmt.Errorf("pull %s: %w", ref, docker.ErrNotFound)
	}
	if f.Images == nil {
		f.Images = map[string]docker.Image{}
	}
	f.Images[ref] = img
	return nil
}

// CopyFile records the copy into a container of All, unless OnCopy fails.
func (f *Engine) CopyFile(ctx context.Context, name, file string, data []byte, mode fs.FileMode) error {
	if _, err := f.Container(ctx, name); err != nil {
		return err
	}
	c := Copy{Container: name, Path: file, Data: string(data), Mode: mode}
	if f.OnCopy != nil {
		if err := f.OnCopy(c); err != nil {
			return err
		}
	}
	f.Copies = append(f.Copies, c)
	return nil
}

// Network is nil for one of Networks.
func (f *Engine) Network(_ context.Context, name string) error {
	if f.Err != nil {
		return f.Err
	}
	if !slices.Contains(f.Networks, name) {
		return fmt.Errorf("network %s: %w", name, docker.ErrNotFound)
	}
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
