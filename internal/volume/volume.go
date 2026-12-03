package volume

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/ui"
	"github.com/nahojkap/khaos/internal/util"
)

// Volumes are the managed volumes in Dir, with the outside world they need.
type Volumes struct {
	Dir    string // $STATE_DIR/volumes
	Docker docker.Engine
	UI     ui.UI
	// Chown sets a new folder's owner; os.Lchown, but for tests.
	Chown func(path string, uid, gid int) error
}

// lockName is the lock file in Dir.
const lockName = ".lock"

// path is a volume's folder; data is what gets mounted.
func (v *Volumes) path(name model.VolumeName) string { return filepath.Join(v.Dir, name.String()) }

// Lock makes Dir if it's missing (root-only, never a symlink), then takes the lock. node
// add holds it from its checks until its container runs: a volume it mounts can't go in
// between.
func (v *Volumes) Lock() (*store.Lock, error) {
	// $STATE_DIR, its parent, is the host's, mounted into the node manager: never made here
	if err := store.PrivateDir(v.Dir); err != nil {
		return nil, &errs.Error{
			What:  "can't use " + v.Dir,
			Why:   util.Printable(err.Error()),
			Fix:   []string{"check it on the host: a folder, root's, mode 0700, not a symlink"},
			Cause: err,
		}
	}
	l, err := store.Acquire(filepath.Join(v.Dir, lockName))
	if err != nil {
		return nil, &errs.Error{What: "can't lock " + v.Dir, Why: util.Printable(err.Error()), Cause: err}
	}
	return l, nil
}

// isDir: a real folder, not a symlink to one.
func isDir(path string) error {
	st, err := os.Lstat(path)
	switch {
	case err != nil:
		return err
	case st.Mode()&fs.ModeSymlink != 0:
		return fmt.Errorf("%s is a symlink", path)
	case !st.IsDir():
		return fmt.Errorf("%s isn't a folder", path)
	}
	return nil
}

// exists: the volume's folder and its data are real folders, as node add checks.
func (v *Volumes) exists(name model.VolumeName) bool {
	return isDir(v.Dir) == nil && isDir(v.path(name)) == nil && isDir(filepath.Join(v.path(name), "data")) == nil
}

// Data is the folder a node mounts for the volume; an error if the volume doesn't exist.
func (v *Volumes) Data(name model.VolumeName) (string, error) {
	if !v.exists(name) {
		return "", fmt.Errorf("no volume '%s' — create it first: volume create %s", name, name)
	}
	return filepath.Join(v.path(name), "data"), nil
}

// nodes are all khaos nodes, stopped ones too: their labels say which volumes they use.
func (v *Volumes) nodes(ctx context.Context) ([]docker.Container, error) {
	cs, err := v.Docker.Containers(ctx, model.LabelNode+"="+model.KindKhaos)
	if err != nil {
		return nil, docker.Explain("can't list the khaos nodes", err)
	}
	return cs, nil
}

// users are the nodes that use the volume, by name; "a(ws)" for one whose workspace it is.
func users(nodes []docker.Container, name model.VolumeName) []string {
	var out []string
	for _, n := range nodes {
		if n.Labels[model.LabelWorkspace] == name.String() {
			out = append(out, n.Name+"(ws)")
			continue
		}
		for _, e := range strings.Split(n.Labels[model.LabelVolumes], ",") {
			if strings.HasPrefix(e, name.String()+":") {
				out = append(out, n.Name)
				break
			}
		}
	}
	return out
}
