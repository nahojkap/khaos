package node

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/grant"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/ui"
	"github.com/nahojkap/khaos/internal/util"
)

// Nodes are a host's nodes, with the outside world they need.
type Nodes struct {
	StateDir   string
	Host       model.HostID
	KhaosNet   string // KHAOS_NET: the khaos network
	CtrlNet    string // CTRL_NET: the controller network
	CtrlPrefix string // CTRL_PREFIX: ctl is at CtrlPrefix.ID.3
	Domain     string // DNS_DOMAIN
	Docker     docker.Engine
	UI         ui.UI
	Now        func() time.Time
	// Peers are the others in a node's trust group, for 'info' ("ub.h1, ul.h1 (lead)").
	Peers func(ctx context.Context, name, group string) ([]string, error)
	// Left takes a removed node out of its trust group (group "": none): its records
	// go, and the others' files are written again. The trust groups' lock is held.
	Left func(ctx context.Context, name, group string) error
	// RefreshDNS writes the DNS records again, from the running containers.
	RefreshDNS func(ctx context.Context)

	// For 'node add':
	KhaosPrefix  string   // KHAOS_PREFIX: khaos is KhaosPrefix.ID.0/24
	DNSContainer string   // DNS_CONTAINER: CoreDNS
	NodeImage    string   // NODE_IMAGE: the default image
	NodeProxy    string   // NODE_PROXY: the default HTTP(S) proxy; "" none
	Reserved     []string // CONTROLLER_IMAGE, NODE_MGR_IMAGE: never on khaos
	TmpfsMax     string   // TMPFS_MAX: the largest tmpfs, as 1g
	// VolumeLock takes the volumes' lock; VolumeData is a volume's folder to mount, or
	// an error if there's no such volume (package volume's).
	VolumeLock func() (*store.Lock, error)
	VolumeData func(model.VolumeName) (string, error)
	// TrustCheck says whether a node with these labels may be in its group; TrustJoined
	// is one that runs in it now; TrustRewrite writes a group's files again (package
	// trust's). The trust groups' lock is held.
	TrustCheck   func(ctx context.Context, n *grant.Node) error
	TrustJoined  func(ctx context.Context, name model.NodeName) error
	TrustRewrite func(ctx context.Context, group string) error
	// Creds gives a new node its credentials (package cred's).
	Creds func(ctx context.Context, name model.NodeName) error
	// Sleep is time.Sleep, but for tests.
	Sleep func(time.Duration)
}

// The names that are never a khaos node's.
const (
	Controller = "ctl"     // this host's controller
	Manager    = "nodemgr" // this host's node manager
)

func (n *Nodes) dir(name string) string { return filepath.Join(n.StateDir, "nodes", name) }

// container is a container that khaos made (any role), or an error that says so.
func (n *Nodes) container(ctx context.Context, name string) (docker.Container, error) {
	c, err := n.Docker.Container(ctx, name)
	switch {
	case errors.Is(err, docker.ErrNotFound):
		return c, &errs.Error{What: "no container named " + name, Cause: err}
	case err != nil:
		return c, docker.Explain("can't look at "+name, err)
	case c.Labels[model.LabelNode] == "":
		return c, &errs.Error{What: "'" + name + "' wasn't created by khaos; not touching it"}
	}
	return c, nil
}

// split is a comma-separated label as its parts; none for "".
func split(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

// keyCount is the number of non-blank lines in a key file; 0 if it can't be read.
func keyCount(text string) int {
	n := 0
	for _, l := range strings.Split(text, "\n") {
		if l != "" {
			n++
		}
	}
	return n
}

// clean is a label's value for the terminal.
func clean(s string) string { return util.Printable(s) }
