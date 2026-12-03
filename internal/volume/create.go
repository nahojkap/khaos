package volume

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/util"
)

// The owner and mode of a new volume's data: the login user, and setgid so files made
// by any node stay in its group.
var (
	DefaultOwner = model.Owner{UID: 1000, GID: 1000}
	DefaultMode  = mustMode("2770")
)

func mustMode(s string) model.DirMode {
	m, err := model.ParseDirMode(s)
	if err != nil {
		panic(err)
	}
	return m
}

// Create makes a volume. One that exists is refused: its owner and mode aren't changed.
func (v *Volumes) Create(name model.VolumeName, owner model.Owner, mode model.DirMode) (err error) {
	l, err := v.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, l.Release()) }()

	dir := v.path(name)
	switch _, err := os.Lstat(dir); {
	case err == nil:
		return &errs.Error{
			What: fmt.Sprintf("volume '%s' exists", name),
			Why:  "a volume's owner and mode aren't changed once it's made",
			Fix:  []string{fmt.Sprintf("remove it (and its data) and create it again: volume remove %s", name)},
		}
	case !errors.Is(err, fs.ErrNotExist):
		return &errs.Error{What: fmt.Sprintf("can't create volume '%s'", name), Why: util.Printable(err.Error()), Cause: err}
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		// not ours, so not removed
		return &errs.Error{What: fmt.Sprintf("couldn't create volume '%s'", name), Why: util.Printable(err.Error()), Cause: err}
	}
	if err := v.fill(dir, owner, mode); err != nil {
		_ = os.RemoveAll(dir) // nothing half-made stays behind
		return &errs.Error{What: fmt.Sprintf("couldn't create volume '%s'", name), Why: util.Printable(err.Error()), Cause: err}
	}
	v.UI.Logf("volume %s: %s (%s, %s) — on a node: --workspace %s, or --volume %s:/mounts/<name>",
		name, filepath.Join(dir, "data"), owner, mode, name, name)
	return nil
}

// fill sets the new folder's mode, then makes data with its owner and mode, in that
// order: chown clears the setgid bit.
func (v *Volumes) fill(dir string, owner model.Owner, mode model.DirMode) error {
	data := filepath.Join(dir, "data")
	chown := v.Chown
	if chown == nil {
		chown = os.Lchown
	}
	for _, step := range []func() error{
		func() error { return unix.Chmod(dir, 0o700) }, // whatever the umask
		func() error { return os.Mkdir(data, 0o700) },
		func() error { return chown(data, int(owner.UID), int(owner.GID)) },
		func() error { return unix.Chmod(data, mode.Bits()) },
	} {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}
