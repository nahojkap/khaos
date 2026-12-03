package cli

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/volume"
)

// volumes are the host's volumes, as the node manager sees them: the same path as on the
// host ($STATE_DIR is mounted at its own path).
func volumes(in *Input) (*volume.Volumes, error) {
	e, err := in.App.Docker()
	if err != nil {
		return nil, docker.Explain("can't use Docker", err)
	}
	return &volume.Volumes{
		Dir: filepath.Join(in.Request.StateDir, "volumes"), Docker: e, UI: in.App.UI, Chown: in.App.Chown,
	}, nil
}

// volumeName is the NAME argument; a bad one is a usage error.
func volumeName(c string, in *Input) (model.VolumeName, error) {
	n, err := model.ParseVolumeName(in.Args[0])
	if err != nil {
		return n, usage(c, in, err)
	}
	return n, nil
}

func usage(path string, in *Input, err error) error {
	for _, c := range in.App.Table {
		if c.Path == path {
			return errs.Usagef(c.usage(), "%s", err.Error())
		}
	}
	return errs.Usagef(path, "%s", err.Error())
}

func runVolumeCreate(_ context.Context, in *Input) error {
	n, err := volumeName("volume create", in)
	if err != nil {
		return err
	}
	owner, mode := volume.DefaultOwner, volume.DefaultMode
	if s, ok := in.Options["--owner"]; ok {
		if owner, err = model.ParseOwner(s); err != nil {
			return usage("volume create", in, err)
		}
	}
	if s, ok := in.Options["--mode"]; ok {
		if mode, err = model.ParseDirMode(s); err != nil {
			return usage("volume create", in, err)
		}
	}
	v, err := volumes(in)
	if err != nil {
		return err
	}
	return v.Create(n, owner, mode)
}

func runVolumeList(ctx context.Context, in *Input) error {
	v, err := volumes(in)
	if err != nil {
		return err
	}
	list, err := v.List(ctx)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(list))
	for _, i := range list {
		used := "-"
		if len(i.UsedBy) > 0 {
			used = strings.Join(i.UsedBy, ",")
		}
		rows = append(rows, []string{i.Name.String(), i.Owner, i.Mode, i.Size, used})
	}
	return in.App.UI.Table([]string{"NAME", "OWNER", "MODE", "SIZE", "USED-BY"}, rows)
}

func runVolumeRemove(ctx context.Context, in *Input) error {
	n, err := volumeName("volume remove", in)
	if err != nil {
		return err
	}
	v, err := volumes(in)
	if err != nil {
		return err
	}
	return v.Remove(ctx, n)
}
