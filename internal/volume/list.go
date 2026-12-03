package volume

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/util"
)

// Info is one volume, as list shows it.
type Info struct {
	Name   model.VolumeName
	Owner  string // UID:GID of data
	Mode   string // octal, as stat -c %a
	Size   string // as du -sh; "?" if it couldn't be read
	UsedBy []string
}

// List is every volume, sorted by name. A missing Dir is none; entries that aren't a
// volume (a bad name, a symlink, no data folder) aren't listed.
func (v *Volumes) List(ctx context.Context) ([]Info, error) {
	if err := isDir(v.Dir); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, &errs.Error{What: "can't list the volumes", Why: util.Printable(err.Error()), Cause: err}
	}
	entries, err := os.ReadDir(v.Dir) // sorted by name
	if err != nil {
		return nil, &errs.Error{What: "can't list the volumes", Why: util.Printable(err.Error()), Cause: err}
	}
	var out []Info
	for _, e := range entries {
		name, err := model.ParseVolumeName(e.Name())
		if err != nil || !v.exists(name) {
			continue
		}
		info, err := v.info(name)
		if err != nil {
			v.UI.Warnf("volume %s: %s", name, util.Printable(err.Error()))
			continue
		}
		out = append(out, info)
	}
	if len(out) == 0 {
		return nil, nil
	}
	nodes, err := v.nodes(ctx)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].UsedBy = users(nodes, out[i].Name)
	}
	return out, nil
}

func (v *Volumes) info(name model.VolumeName) (Info, error) {
	data := filepath.Join(v.path(name), "data")
	fi, err := os.Lstat(data)
	if err != nil {
		return Info{}, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return Info{}, fmt.Errorf("%s: no stat", data)
	}
	size, err := util.DiskUsage(data)
	sz := util.HumanSize(size)
	if err != nil {
		v.UI.Warnf("volume %s: can't read all of it for its size: %s", name, util.Printable(err.Error()))
		sz = "?"
	}
	return Info{
		Name:  name,
		Owner: fmt.Sprintf("%d:%d", st.Uid, st.Gid),
		Mode:  strconv.FormatUint(uint64(st.Mode&0o7777), 8),
		Size:  sz,
	}, nil
}
