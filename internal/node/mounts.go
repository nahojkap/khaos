package node

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/util"
)

// docs/specs/node-volumes.md. Three kinds of mount on khaos nodes (never on ctl or the
// node manager): managed volumes (at /workspace/data with --workspace, or at
// /mounts/<name> with --volume), tmpfs, and host folders under MOUNT_ROOTS (from the
// host only). The node's labels are the only record of them.

// mountDeny are never mounted, nor anything under them or above them; with $STATE_DIR
// and the folder of khaos.conf.
var mountDeny = []string{
	"/", "/etc", "/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32", "/boot", "/dev",
	"/proc", "/sys", "/run", "/var/run", "/var/lib/docker", "/root",
}

// plan is a node's mounts, as they'll be: checked, with their labels.
type plan struct {
	mounts    []docker.Mount
	labels    map[string]string
	workspace bool         // it has the workspace volume
	release   func() error // releases the volumes' lock, if it's held; once
}

// plan works out the node's mounts — those given, or cleared, or kept from the old
// container — and checks all of them, before anything changes. With volumes it holds the
// volumes' lock until release: a volume can't be removed before the node runs with it.
func (n *Nodes) plan(ctx context.Context, a *AddSpec, old *docker.Container) (_ *plan, err error) {
	p := &plan{labels: map[string]string{}, release: func() error { return nil }}
	defer func() {
		if err != nil {
			_ = p.release()
		}
	}()
	if a.Mounts != nil && len(*a.Mounts) > 0 && !a.Host {
		return nil, &errs.Error{What: "--mount (host folders) only from the host itself"}
	}
	label := func(k string) string {
		if old == nil {
			return ""
		}
		return old.Labels[k]
	}
	ws := ""
	if a.Workspace != nil {
		ws = a.Workspace.String()
	} else {
		ws = label(model.LabelWorkspace)
	}
	vols, err := keep(a.Volumes, label(model.LabelVolumes), model.ParseVolumeMount)
	if err != nil {
		return nil, oldLabel(a.Name, model.LabelVolumes, err)
	}
	tmps, err := keep(a.Tmpfs, label(model.LabelTmpfs), model.ParseTmpfs)
	if err != nil {
		return nil, oldLabel(a.Name, model.LabelTmpfs, err)
	}
	mnts, err := keep(a.Mounts, label(model.LabelMounts), model.ParseHostMount)
	if err != nil {
		return nil, oldLabel(a.Name, model.LabelMounts, err)
	}
	total := len(vols) + len(tmps) + len(mnts)
	if ws != "" {
		total++
	}
	if total > model.MountMax {
		return nil, &errs.Error{What: fmt.Sprintf("%d mounts — at most %d per node", total, model.MountMax)}
	}
	if ws != "" || len(vols) > 0 {
		if err := p.takeLock(n); err != nil {
			return nil, err
		}
	}
	if ws != "" {
		v, err := model.ParseVolumeName(ws)
		if err != nil {
			return nil, oldLabel(a.Name, model.LabelWorkspace, err)
		}
		data, err := n.VolumeData(v)
		if err != nil {
			return nil, &errs.Error{What: err.Error()}
		}
		p.workspace = true
		p.mounts = append(p.mounts, docker.Mount{Source: data, Target: model.WorkspaceTarget})
		p.labels[model.LabelWorkspace] = ws
	}
	var targets []string
	used := func(opt, dst string) error {
		if slices.Contains(targets, dst) {
			return &errs.Error{What: fmt.Sprintf("%s: target %s is used twice", opt, dst)}
		}
		targets = append(targets, dst)
		return nil
	}
	for _, v := range vols {
		data, err := n.VolumeData(v.Volume)
		if err != nil {
			return nil, &errs.Error{What: err.Error()}
		}
		if err := used("--volume", v.Target); err != nil {
			return nil, err
		}
		p.mounts = append(p.mounts, docker.Mount{Source: data, Target: v.Target, ReadOnly: v.ReadOnly})
	}
	if len(tmps) > 0 {
		max, err := model.ParseSize("TMPFS_MAX", n.TmpfsMax)
		if err != nil {
			return nil, &errs.Error{What: "the host's khaos.conf: " + util.Printable(err.Error())}
		}
		for _, t := range tmps {
			if t.Bytes > max {
				return nil, &errs.Error{What: fmt.Sprintf("--tmpfs: %s is more than TMPFS_MAX (%s)", t.Size, n.TmpfsMax)}
			}
			if err := used("--tmpfs", t.Target); err != nil {
				return nil, err
			}
			p.mounts = append(p.mounts, docker.Mount{Target: t.Target, Tmpfs: true, TmpfsSize: t.Bytes})
		}
	}
	if len(mnts) > 0 {
		h, err := n.hostFolders(ctx, a.Name)
		if err != nil {
			return nil, err
		}
		for _, m := range mnts {
			if err := used("--mount", m.Target); err != nil {
				return nil, err
			}
			if err := h.ok(m); err != nil {
				if a.Mounts == nil { // kept from the old container: checked again, all of it
					return nil, &errs.Error{
						What: fmt.Sprintf("%s's host folder %s (kept on --replace) doesn't pass the checks any more", a.Name, m.Source),
						Why:  err.Error(),
						Fix:  []string{"--replace with --no-mounts, or fix it on the host"},
					}
				}
				return nil, err
			}
			p.mounts = append(p.mounts, docker.Mount{Source: m.Source, Target: m.Target, ReadOnly: m.ReadOnly, NonRecursive: true})
		}
	}
	for k, list := range map[string][]string{
		model.LabelVolumes: strs(vols), model.LabelTmpfs: strs(tmps), model.LabelMounts: strs(mnts),
	} {
		if list != nil {
			p.labels[k] = strings.Join(list, ",")
		}
	}
	return p, nil
}

func (p *plan) takeLock(n *Nodes) error {
	l, err := n.VolumeLock()
	if err != nil {
		return err
	}
	done := false
	p.release = func() error {
		if done {
			return nil
		}
		done = true
		return l.Release()
	}
	return nil
}

// keep is the mounts of one kind: those given (set), or else the old container's label's.
func keep[T any](set *[]T, label string, parse func(string) (T, error)) ([]T, error) {
	if set != nil {
		return *set, nil
	}
	var out []T
	for _, e := range split(label) {
		m, err := parse(e)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func strs[T fmt.Stringer](ms []T) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.String())
	}
	return out
}

func oldLabel(name model.NodeName, label string, err error) error {
	return &errs.Error{
		What: fmt.Sprintf("%s's %s label can't be read: %s", name, label, util.Printable(err.Error())),
		Fix:  []string{"give that kind of mount again with --replace, or clear it (--no-…)"},
	}
}

// hostFolders is what a host folder is checked against.
type hostFolders struct {
	roots  []string // MOUNT_ROOTS, as the node manager has them (its label)
	deny   []string
	others map[string][]model.HostMount // the other khaos nodes' host folders, by node
}

// hostFolders reads the node manager's labels and the other nodes' mounts.
func (n *Nodes) hostFolders(ctx context.Context, name model.NodeName) (*hostFolders, error) {
	h := &hostFolders{others: map[string][]model.HostMount{}}
	mgr, err := n.Docker.Container(ctx, Manager)
	if err != nil {
		return nil, docker.Explain("can't look at the node manager", err)
	}
	h.roots = split(mgr.Labels[model.LabelMountRoots])
	h.deny = append(slices.Clone(mountDeny), n.StateDir)
	if real, err := filepath.EvalSymlinks(n.StateDir); err == nil {
		h.deny = append(h.deny, real)
	}
	if c := mgr.Labels[model.LabelConf]; c != "" {
		h.deny = append(h.deny, filepath.Dir(c))
	}
	cs, err := n.Docker.Containers(ctx, model.LabelNode+"="+model.KindKhaos)
	if err != nil {
		return nil, docker.Explain("can't list the khaos nodes", err)
	}
	for _, c := range cs {
		if c.Name == name.String() {
			continue
		}
		for _, e := range split(c.Labels[model.LabelMounts]) {
			if m, err := model.ParseHostMount(e); err == nil {
				h.others[c.Name] = append(h.others[c.Name], m)
			}
		}
	}
	return h, nil
}

// ok says whether the node may have the host folder: under MOUNT_ROOTS, a real folder
// with no symlink on the way, nothing protected, and no nesting with another node's
// host folder where either is read-write.
func (h *hostFolders) ok(m model.HostMount) error {
	src := m.Source
	if len(h.roots) == 0 {
		return &errs.Error{What: "--mount: no host folders on this host (MOUNT_ROOTS in khaos.conf is empty, or the node manager hasn't been restarted since)"}
	}
	if real, err := filepath.EvalSymlinks(src); err != nil || real != src {
		return &errs.Error{What: fmt.Sprintf("--mount: '%s' doesn't exist, or there's a symlink in its path — give the real path", src)}
	}
	if !slices.ContainsFunc(h.roots, func(r string) bool { return src == r || strings.HasPrefix(src, r+"/") }) {
		return &errs.Error{What: fmt.Sprintf("--mount: '%s' isn't under MOUNT_ROOTS (%s)", src, strings.Join(h.roots, " "))}
	}
	if st, err := os.Lstat(src); err != nil || !st.IsDir() {
		return &errs.Error{What: fmt.Sprintf("--mount: '%s' isn't a folder (only folders: no files, sockets, devices or FIFOs)", src)}
	}
	for _, e := range h.deny {
		if e != "/" {
			e = strings.TrimSuffix(e, "/")
		}
		if model.Nests(src, e) {
			return &errs.Error{What: fmt.Sprintf("--mount: '%s' is, is under or contains %s — never mounted", src, e)}
		}
	}
	nodes := make([]string, 0, len(h.others))
	for o := range h.others {
		nodes = append(nodes, o)
	}
	slices.Sort(nodes)
	for _, o := range nodes {
		for _, om := range h.others[o] {
			if model.Nests(src, om.Source) && (!om.ReadOnly || !m.ReadOnly) {
				return &errs.Error{What: fmt.Sprintf("--mount: '%s' (%s) nests with %s's host folder %s (%s) — a folder that's mounted rw can't be inside or above another mount",
					src, rw(m.ReadOnly), util.Printable(o), om.Source, rw(om.ReadOnly))}
			}
		}
	}
	return nil
}

func rw(ro bool) string {
	if ro {
		return "ro"
	}
	return "rw"
}

// wsGuard: Docker makes the workspace volume's mount point in the node's own workspace
// folder, DATA/workspace/data, which the node controls. It must be a real folder, or
// not there. Before anything changed: an error. After the old container is gone (it
// could have changed it in between): moved aside, so the node doesn't stay down.
func (n *Nodes) wsGuard(data string, move bool) error {
	p := filepath.Join(data, "workspace", "data")
	st, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) || err == nil && st.IsDir() {
		return nil
	}
	if !move {
		return &errs.Error{
			What: p + " is a symlink or not a folder — the workspace volume's mount point must be a folder",
			Fix:  []string{"fix it in the node (rm /workspace/data) or on the host"},
		}
	}
	moved := p + ".moved-" + n.now().Format("20060102150405")
	if err := os.Rename(p, moved); err != nil {
		return &errs.Error{What: "can't move " + p + " aside", Why: util.Printable(err.Error()), Cause: err}
	}
	n.UI.Warnf("%s was a symlink or not a folder: moved it to %s", p, moved)
	return nil
}

func (n *Nodes) now() time.Time {
	if n.Now == nil {
		return time.Now()
	}
	return n.Now()
}
