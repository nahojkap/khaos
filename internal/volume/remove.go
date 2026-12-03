package volume

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/util"
)

// Remove deletes a volume and its data; refused while any node, running or stopped, uses
// it.
func (v *Volumes) Remove(ctx context.Context, name model.VolumeName) (err error) {
	l, err := v.Lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, l.Release()) }()

	dir := v.path(name)
	if isDir(dir) != nil { // missing, or a symlink: never followed to delete
		return &errs.Error{
			What: fmt.Sprintf("no volume '%s'", name),
			Fix:  []string{"see which there are: volume list"},
		}
	}
	nodes, err := v.nodes(ctx)
	if err != nil {
		return err
	}
	if u := users(nodes, name); len(u) > 0 {
		return &errs.Error{
			What: fmt.Sprintf("volume '%s' is used by %s (running or stopped)", name, strings.Join(u, ", ")),
			Why:  "a node's mounts can't change while it exists",
			Fix: []string{
				"remove those nodes: node remove NAME",
				"or replace them without it: node add NAME --replace --no-workspace / --no-volumes",
			},
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return &errs.Error{What: fmt.Sprintf("couldn't remove volume '%s'", name), Why: util.Printable(err.Error()), Cause: err}
	}
	v.UI.Logf("volume %s removed, with its data", name)
	return nil
}
