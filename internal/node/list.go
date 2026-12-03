package node

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
)

const listRow = "%-24s %-11s %-16s %-10s %-16s %-20s %s\n"

// List shows every container khaos made (nodes, the controller, the node manager, the
// proxy), and warns if the controller isn't running.
func (n *Nodes) List(ctx context.Context) error {
	cs, err := n.Docker.Containers(ctx, model.LabelNode)
	if err != nil {
		return docker.Explain("can't list the nodes", err)
	}
	n.UI.Printf(listRow, "NAME", "ROLE", "IP", "USER", "MOUNTS", "TAGS", "STATUS")
	for _, c := range cs {
		l := c.Labels
		var ips []string
		for _, net := range slices.Sorted(maps.Keys(c.IPs)) {
			if c.IPs[net] != "" {
				ips = append(ips, c.IPs[net])
			}
		}
		tags := l[model.LabelTags]
		if tags == "" {
			tags = "-"
		}
		n.UI.Printf(listRow, clean(c.Name), clean(l[model.LabelNode]), strings.Join(ips, " "), clean(l[model.LabelSSHUser]),
			clean(mountsShort(l)), clean(tags), c.State)
	}
	n.controllerWarning(ctx)
	return nil
}

// mountsShort is a node's mounts in a word: "ws:V +N", "+N" or "-".
func mountsShort(l map[string]string) string {
	k := len(split(l[model.LabelVolumes])) + len(split(l[model.LabelMounts])) + len(split(l[model.LabelTmpfs]))
	var out []string
	if ws := l[model.LabelWorkspace]; ws != "" {
		out = append(out, "ws:"+ws)
	}
	if k > 0 {
		out = append(out, fmt.Sprintf("+%d", k))
	}
	if out == nil {
		return "-"
	}
	return strings.Join(out, " ")
}

// controllerWarning says so if this host's controller is missing or not running.
func (n *Nodes) controllerWarning(ctx context.Context) {
	c, err := n.Docker.Container(ctx, Controller)
	switch {
	case err != nil:
		n.UI.Warnf("this host has no controller — on the host: khaos-nodes.sh controller start")
	case c.State != "running":
		n.UI.Warnf("the controller %s is %s — on the host: khaos-nodes.sh controller start", Controller, c.State)
	}
}

const statusRow = "%-24s %-14s %-10s %-17s %-8s %s\n"

// Status shows how khaos nodes run: these, or all of them. It fails if one isn't
// running, or is unhealthy.
func (n *Nodes) Status(ctx context.Context, names []model.NodeName) error {
	var cs []docker.Container
	for _, name := range names {
		c, err := n.container(ctx, name.String())
		if err != nil {
			return err
		}
		if c.Labels[model.LabelNode] != model.KindKhaos {
			return &errs.Error{
				What: fmt.Sprintf("'%s' isn't a khaos node", name),
				Fix:  []string{"on its host: khaos-nodes.sh controller status / manager status"},
			}
		}
		cs = append(cs, c)
	}
	if names == nil {
		all, err := n.Docker.Containers(ctx, model.LabelNode+"="+model.KindKhaos)
		if err != nil {
			return docker.Explain("can't list the khaos nodes", err)
		}
		for _, c := range all {
			full, err := n.Docker.Container(ctx, c.Name)
			if err != nil {
				return docker.Explain("can't look at "+clean(c.Name), err)
			}
			cs = append(cs, full)
		}
	}
	if cs == nil {
		n.UI.Printf("no khaos nodes on host %s\n", n.Host)
		return nil
	}
	n.UI.Printf(statusRow, "NAME", "STATE", "HEALTH", "SINCE", "RESTARTS", "IMAGE")
	var bad []string
	for _, c := range cs {
		state, health, since := c.State, "-", "-"
		if c.State == "exited" {
			state = fmt.Sprintf("exited (%d)", c.ExitCode)
		}
		if c.State == "running" { // a stopped one keeps its last check's health
			if c.Health != "" {
				health = c.Health
			}
			if !c.StartedAt.IsZero() {
				since = c.StartedAt.Local().Format("2006-01-02 15:04")
			}
		}
		if c.State != "running" || c.Health == "unhealthy" {
			bad = append(bad, clean(c.Name))
		}
		n.UI.Printf(statusRow, clean(c.Name), state, health, since, fmt.Sprint(c.Restarts), n.image(ctx, c))
	}
	if bad != nil {
		return &errs.Error{What: "not running, or unhealthy: " + strings.Join(bad, ", ")}
	}
	return nil
}

// image is what a node runs: its image, and whether that's still the image's build.
func (n *Nodes) image(ctx context.Context, c docker.Container) string {
	ref := clean(c.ImageRef)
	img, err := n.Docker.Image(ctx, c.ImageRef)
	switch {
	case err != nil:
		return ref + " (gone)"
	case img.ID != c.Image:
		return ref + " (rebuilt: node add " + clean(c.Name) + " --replace)"
	}
	return ref
}
