package cred

import (
	"context"
	"fmt"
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

// Creds are a host's credentials, with the outside world they need.
type Creds struct {
	Store    grant.Store
	StateDir string // for the trust groups' lock
	Host     model.HostID
	Client   string // who asks, as the gate says: written as the credential's by=
	Docker   docker.Engine
	UI       ui.UI
	Now      func() time.Time
}

// node is a khaos node, or one whose labels can't be read (Err).
type node struct {
	name  string
	group string // its khaos.trust-group, as is
	*grant.Node
	Err error
}

// nodes are all khaos nodes, stopped ones too, by name.
func (c *Creds) nodes(ctx context.Context) ([]node, error) {
	cs, err := c.Docker.Containers(ctx, model.LabelNode+"="+model.KindKhaos)
	if err != nil {
		return nil, docker.Explain("can't list the khaos nodes", err)
	}
	out := make([]node, 0, len(cs))
	for _, ct := range cs {
		n, err := grant.NodeOf(ct)
		out = append(out, node{name: util.Printable(ct.Name), group: ct.Labels[model.LabelTrustGroup], Node: n, Err: err})
	}
	return out, nil
}

// parsed are the nodes that read as nodes.
func parsed(nodes []node) []*grant.Node {
	var out []*grant.Node
	for _, n := range nodes {
		if n.Err == nil {
			out = append(out, n.Node)
		}
	}
	return out
}

// picked are the nodes the selection picks. One whose labels can't be read is picked
// only when every node is, so it's reported rather than skipped silently.
func picked(nodes []node, sel model.Scope) []node {
	var out []node
	for _, n := range nodes {
		if (n.Err != nil && sel.Tag == (model.Tag{}) && sel.Nodes == nil) || (n.Err == nil && sel.Picks(n.Name, n.Tags)) {
			out = append(out, n)
		}
	}
	return out
}

// lock takes the store's lock.
func (c *Creds) lock() (*store.Lock, error) {
	l, err := c.Store.Lock()
	if err != nil {
		return nil, &errs.Error{
			What:  "can't use " + c.Store.Dir,
			Why:   util.Printable(err.Error()),
			Fix:   []string{"check it on the host: a folder, root's, mode 0700, not a symlink"},
			Cause: err,
		}
	}
	return l, nil
}

func (c *Creds) load() ([]*grant.Entry, error) {
	entries, err := c.Store.Load()
	if err != nil {
		return nil, &errs.Error{What: "can't read " + c.Store.Dir, Why: util.Printable(err.Error()), Cause: err}
	}
	return entries, nil
}

// behind is the error for nodes that aren't up to date after a change or push.
func behind(names []string) error {
	if names == nil {
		return nil
	}
	return &errs.Error{
		What: "not every node is up to date: " + strings.Join(names, ", "),
		Why:  "they're stopped, or couldn't be written to (above)",
		Fix:  []string{fmt.Sprintf("start them, then: cred push --nodes %s", strings.Join(names, ","))},
	}
}
