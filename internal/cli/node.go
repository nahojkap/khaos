package cli

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"regexp"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/node"
)

var netRE = regexp.MustCompile(`\A[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}\z`)

// nodes are the host's nodes, as the node manager sees them. Their trust groups are
// package trust's: info and remove ask it.
func nodes(in *Input) (*node.Nodes, error) {
	cf, a := in.Request.Conf, in.App
	host, err := hostOf(cf)
	if err != nil {
		return nil, err
	}
	n := &node.Nodes{StateDir: in.Request.StateDir, Host: host, UI: a.UI, Now: a.Now, RefreshDNS: a.RefreshDNS}
	for _, v := range []struct {
		to       *string
		name, df string
		re       *regexp.Regexp
	}{
		{&n.KhaosNet, "KHAOS_NET", "khaos", netRE},
		{&n.CtrlNet, "CTRL_NET", "khaos-controller", netRE},
		{&n.CtrlPrefix, "CTRL_PREFIX", "10.21", prefixRE},
		{&n.Domain, "DNS_DOMAIN", "khaos.internal", domainRE},
	} {
		if *v.to, err = confValue(cf, v.name, v.df, v.re); err != nil {
			return nil, err
		}
	}
	if n.Docker, err = a.Docker(); err != nil {
		return nil, docker.Explain("can't use Docker", err)
	}
	t, err := groups(in)
	if err != nil {
		return nil, err
	}
	n.Peers, n.Left = t.Others, t.Left
	return n, nil
}

// refreshDNS has khaos-setup.sh (next to khaos-nodes.sh in the node manager) write the
// DNS records again from the running containers. Its output and failure are dropped,
// as khaos-nodes.sh did: the records follow at the next change, or dns-watch.
func (a *App) refreshDNS(ctx context.Context) {
	cmd := exec.CommandContext(ctx, filepath.Join(filepath.Dir(a.Script), "khaos-setup.sh"), "hosts") // #nosec G204 -- a fixed path
	cmd.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}
	_ = cmd.Run()
}

func nodeName(c string, in *Input) (model.NodeName, error) {
	n, err := model.ParseNodeName(in.Args[0])
	if err != nil {
		return n, usage(c, in, err)
	}
	return n, nil
}

func runNodeList(ctx context.Context, in *Input) error {
	n, err := nodes(in)
	if err != nil {
		return err
	}
	return n.List(ctx)
}

func runNodeStatus(ctx context.Context, in *Input) error {
	var names []model.NodeName
	for _, a := range in.Args {
		name, err := model.ParseNodeName(a)
		if err != nil {
			return usage("node status", in, err)
		}
		names = append(names, name)
	}
	n, err := nodes(in)
	if err != nil {
		return err
	}
	return n.Status(ctx, names)
}

func runNodeInfo(ctx context.Context, in *Input) error {
	name, err := nodeName("node info", in)
	if err != nil {
		return err
	}
	n, err := nodes(in)
	if err != nil {
		return err
	}
	_, machine := in.Options["--machine"]
	return n.Info(ctx, name, machine)
}

func runNodeKeys(ctx context.Context, in *Input) error {
	name, err := nodeName("node keys", in)
	if err != nil {
		return err
	}
	for _, o := range []string{"--key-file", "--github"} {
		if _, ok := in.Options[o]; ok {
			// the host's khaos-nodes.sh reads them and sends --key; a remote one, the gate refuses
			return usage("node keys", in, errors.New(o+" is read where you run khaos, not in the node manager"))
		}
	}
	var k node.KeysChange
	_, k.Clear = in.Options["--clear"]
	_, k.Append = in.Options["--append"]
	for _, text := range in.All["--key"] {
		keys, err := model.ParseKeys(text)
		if err != nil {
			return usage("node keys", in, err)
		}
		k.Keys = append(k.Keys, keys...)
	}
	if f, ok := in.Options["--from"]; ok {
		if k.From, err = model.ParseFrom(f); err != nil {
			return usage("node keys", in, err)
		}
	}
	switch {
	case k.Clear && (k.Keys != nil || k.Append || k.From != ""):
		return usage("node keys", in, errors.New("--clear can't be combined with new keys"))
	case !k.Clear && k.Keys == nil:
		return usage("node keys", in, errors.New("no keys given — use --key, --key-file or --github (or --clear)"))
	}
	n, err := nodes(in)
	if err != nil {
		return err
	}
	return n.Keys(ctx, name, k)
}

func runNodeRemove(ctx context.Context, in *Input) error {
	name, err := nodeName("node remove", in)
	if err != nil {
		return err
	}
	// ctl and nodemgr: the gate refuses them, for the host too
	n, err := nodes(in)
	if err != nil {
		return err
	}
	_, purge := in.Options["--purge"]
	return n.Remove(ctx, name, purge)
}
