package grant

import (
	"fmt"
	"strings"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/util"
)

// Node is a khaos node, as its labels describe it.
type Node struct {
	Name    model.NodeName
	Tags    []model.Tag
	Wants   model.Wants
	User    model.UserName
	Running bool
	// Group is its trust group, and Lead its role there; Group is "" for none.
	Group string
	Lead  bool
}

// NodeOf reads a container's labels. One that doesn't read as a node gets nothing.
func NodeOf(c docker.Container) (*Node, error) {
	n := &Node{Running: c.State == "running"}
	var err error
	if n.Name, err = model.ParseNodeName(c.Name); err != nil {
		return nil, err
	}
	if n.Tags, err = model.TagsLabel(c.Labels[model.LabelTags]); err != nil {
		return nil, fmt.Errorf("%s: %s: %w", model.LabelTags, util.Printable(c.Labels[model.LabelTags]), err)
	}
	if n.Wants, err = model.WantsLabel(c.Labels[model.LabelCreds]); err != nil {
		return nil, fmt.Errorf("%s: %w", model.LabelCreds, err)
	}
	if n.User, err = model.ParseUserName(c.Labels[model.LabelSSHUser]); err != nil {
		return nil, fmt.Errorf("%s: %w", model.LabelSSHUser, err)
	}
	if g := c.Labels[model.LabelTrustGroup]; g != "" {
		name, role, _ := strings.Cut(g, ":")
		if _, err := model.ParseTrustGroup(name); err != nil || (role != "" && role != "lead") {
			return nil, fmt.Errorf("%s: '%s' (G or G:lead)", model.LabelTrustGroup, util.Printable(g))
		}
		n.Group, n.Lead = name, role == "lead"
	}
	return n, nil
}

// Gets is what the node gets of the entries: those it wants that are usable and have it
// in their scope, in the entries' order.
func (n *Node) Gets(entries []*Entry) []*Entry {
	var out []*Entry
	for _, e := range entries {
		if e.Usable() && n.Wants.Has(e.Provider) && e.Scope.Picks(n.Name, n.Tags) {
			out = append(out, e)
		}
	}
	return out
}
