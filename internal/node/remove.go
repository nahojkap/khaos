package node

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/grant"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/util"
)

// Remove removes a node's container and takes it out of its trust group. Its keys, host
// key, home and /workspace stay for a later 'node add' — with purge they go too.
func (n *Nodes) Remove(ctx context.Context, name model.NodeName, purge bool) (err error) {
	// the trust groups' lock first: the others' files change with the container
	l, err := grant.TrustLock(n.StateDir)
	if err != nil {
		return &errs.Error{What: "can't use " + filepath.Join(n.StateDir, "trust"), Why: util.Printable(err.Error()), Cause: err}
	}
	defer func() { err = errors.Join(err, l.Release()) }()
	group := ""
	c, cerr := n.container(ctx, name.String())
	switch {
	case cerr == nil:
		group, _, _ = strings.Cut(c.Labels[model.LabelTrustGroup], ":")
		n.UI.Logf("removing %s", name)
		if err := n.Docker.Remove(ctx, name.String(), false); err != nil {
			return docker.Explain("can't remove "+name.String(), err)
		}
	case errors.Is(cerr, docker.ErrNotFound):
		n.UI.Warnf("no container named %s", name)
	default:
		return cerr
	}
	// out of its group: no records, the others no longer accept or reach it. A node
	// added later under this name isn't in the group without --trust-group.
	if n.Left != nil && (group != "" || isDir(n.dir(name.String()))) {
		if err := n.Left(ctx, name.String(), group); err != nil {
			return err
		}
	}
	dir, data := n.dir(name.String()), filepath.Join(n.dir(name.String()), "data")
	switch {
	case purge && isDir(dir):
		n.UI.Logf("deleting %s (keys, host key, home and /workspace)", dir)
		if err := os.RemoveAll(dir); err != nil {
			return &errs.Error{What: "can't delete " + dir, Why: util.Printable(err.Error()), Cause: err}
		}
		s := grant.Store{Dir: filepath.Join(n.StateDir, "creds")}
		if err := s.SetRecord(name, nil); err != nil {
			n.UI.Warnf("%s: its credentials record can't be deleted (%s)", name, util.Printable(err.Error()))
		}
	case !purge && isDir(data):
		n.UI.Logf("kept %s (home and /workspace; --purge deletes it)", data)
	}
	if n.RefreshDNS != nil {
		n.RefreshDNS(ctx)
	}
	return nil
}
