package docker

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"strings"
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
	// Published is where its ports are published, by "PORT/PROTO": "ADDR:PORT" each
	// (ADDR 0.0.0.0 for every address), as 'docker port' shows them.
	Published map[string][]string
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
	// Run creates a container and starts it ('docker run -d'). One that can't start is
	// removed again.
	Run(ctx context.Context, s Spec) error
	// Output runs a container to its end and gives what it wrote to stdout (at most
	// maxOutput bytes) and its exit status; the container is removed after.
	Output(ctx context.Context, s Spec) (stdout string, exit int, err error)
	// Logs are a container's last lines of output, stdout and stderr together.
	Logs(ctx context.Context, name string, tail int) (string, error)
	// Create creates a container and doesn't start it ('docker create').
	Create(ctx context.Context, s Spec) error
	// CopyFile writes a file into a container, running or not, as root's with mode
	// ('docker cp'). Its folder must be there.
	CopyFile(ctx context.Context, name, file string, data []byte, mode fs.FileMode) error
	// Network is nil if the network is there, ErrNotFound if it isn't.
	Network(ctx context.Context, name string) error
	// Attached are the containers on a network, stopped ones too, sorted by name.
	Attached(ctx context.Context, network string) ([]Container, error)
	// Start starts a container that's there and stopped.
	Start(ctx context.Context, name string) error
	// Pull pulls an image from its registry, until it's there.
	Pull(ctx context.Context, ref string) error
	// StartAttached starts a container that's there and stopped, made Interactive, with
	// t as its terminal ('docker start -ai'), and gives its exit status once it ends.
	StartAttached(ctx context.Context, name string, t Terminal) (int, error)
}

// Terminal is a container's terminal: what's typed goes to it, its output to Out.
type Terminal struct {
	In  io.Reader // the caller closes it after, which must end a Read waiting on it
	Out io.Writer
	// Size is the terminal's rows and columns (zeros: unknown); Resized says when they
	// changed. Either may be nil.
	Size    func() (rows, cols uint)
	Resized <-chan struct{}
}

// Spec is a container to create.
type Spec struct {
	Name       string // "": Docker picks one
	Hostname   string
	Image      string
	Entrypoint []string // nil: the image's
	Cmd        []string // nil: the image's
	User       string   // "": the image's
	Env        []string // "NAME=value"
	Labels     map[string]string
	Network    string // its one network; "none" for none
	IP         string // its address there; "": Docker picks one
	DNS        []string
	DNSSearch  []string
	Mounts     []Mount
	Restart    string // a restart policy, e.g. "unless-stopped"; "": none
	WorkingDir string // "": the image's
	// Interactive: a terminal, and stdin open for one attach ('docker create -it').
	Interactive bool
	ReadOnly    bool     // its root filesystem
	CapDrop     []string // capabilities taken away ("ALL")
	SecurityOpt []string // e.g. "no-new-privileges"
	PidsLimit   int64    // 0: none
	CapAdd      []string // capabilities given ("NET_ADMIN")
	Devices     []string // host devices, at the same path, rwm ("/dev/net/tun")
	Sysctls     map[string]string
	Ports       []Port // published
}

// Port is a container's port published on the host: HostIP "" is every address.
type Port struct {
	HostIP, HostPort string
	Port             string // "22/tcp", "41641/udp"
}

// Mount is a bind mount (Source a host path) or, with Tmpfs, a tmpfs.
type Mount struct {
	Source, Target string
	ReadOnly       bool
	// NonRecursive: the bind doesn't bring the mounts under Source (bind-recursive=disabled).
	NonRecursive bool
	// Tmpfs is a tmpfs of TmpfsSize bytes, mode 1777; Source is unused.
	Tmpfs     bool
	TmpfsSize int64
}

// maxOutput is the most of a container's output Output keeps.
const maxOutput = 1 << 20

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

// FromRegistry says whether ref names its registry ("ghcr.io/o/khaos-node:x",
// "localhost:5000/x"), as Docker reads it: one that doesn't is local (khaos-node:latest)
// or Docker Hub's, which khaos never pulls.
func FromRegistry(ref string) bool {
	host, _, ok := strings.Cut(ref, "/")
	return ok && (strings.ContainsAny(host, ".:") || host == "localhost")
}

// Repository is ref without its tag or digest ("ghcr.io/o/x" of "ghcr.io/o/x:1@sha256:…").
func Repository(ref string) string {
	ref, _, _ = strings.Cut(ref, "@")
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref = ref[:i]
	}
	return ref
}

// Latest says whether ref names the latest tag ("x:latest", or no tag and no digest
// "x"), which a registry moves.
func Latest(ref string) bool {
	if strings.Contains(ref, "@") {
		return false
	}
	name := ref[strings.LastIndex(ref, "/")+1:]
	_, tag, ok := strings.Cut(name, ":")
	return !ok || tag == "latest"
}

// Ensure is the image ref, pulled first if it isn't here and FromRegistry; say is told
// before a pull. A registry's latest is pulled every time, so it's the newest; if that
// pull fails, the copy here is used, and say is told.
func Ensure(ctx context.Context, e Engine, ref string, say func(format string, args ...any)) (Image, error) {
	img, err := e.Image(ctx, ref)
	here := err == nil
	if !FromRegistry(ref) || !here && !errors.Is(err, ErrNotFound) || here && !Latest(ref) {
		return img, err
	}
	say("pulling %s", ref)
	if err := e.Pull(ctx, ref); err != nil && here {
		say("can't pull %s (%v): using the one here", ref, err)
		return img, nil
	} else if err != nil {
		// not ErrNotFound for the caller: its "build it" doesn't apply to a registry's
		return Image{}, &errs.Error{
			What: "can't pull " + ref, Why: err.Error(), Cause: errors.New(err.Error()),
			Fix: []string{"is this host online, and the image in the registry? docker pull " + ref + " says more"},
		}
	}
	return e.Image(ctx, ref)
}
