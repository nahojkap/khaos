package cli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/gate"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/node"
	"github.com/nahojkap/khaos/internal/version"
	"github.com/nahojkap/khaos/internal/volume"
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
	n.TrustCheck, n.TrustJoined, n.TrustRewrite = t.CheckJoin, t.Joined, t.Rewrite
	return n, nil
}

// adder is nodes, with what node add needs besides: the host's settings for it, the
// volumes, and the credentials.
func adder(in *Input) (*node.Nodes, error) {
	n, err := nodes(in)
	if err != nil {
		return nil, err
	}
	if err := addSettings(in, n); err != nil {
		return nil, err
	}
	v := &volume.Volumes{Dir: filepath.Join(in.Request.StateDir, "volumes"), Docker: n.Docker, UI: in.App.UI, Chown: in.App.Chown}
	n.VolumeLock, n.VolumeData = v.Lock, v.Data
	cr, err := creds(in)
	if err != nil {
		return nil, err
	}
	n.Creds = cr.Given
	return n, nil
}

// addSettings are the host's settings node add reads.
func addSettings(in *Input, n *node.Nodes) error {
	cf := in.Request.Conf
	var err error
	if n.KhaosPrefix, err = confValue(cf, "KHAOS_PREFIX", "10.20", prefixRE); err != nil {
		return err
	}
	if n.DNSContainer, err = confValue(cf, "DNS_CONTAINER", "khaos-coredns", netRE); err != nil {
		return err
	}
	if n.TmpfsMax, err = confValue(cf, "TMPFS_MAX", "1g", model.SizeRE); err != nil {
		return err
	}
	images := []struct {
		to       *string
		name, df string
	}{
		{&n.NodeImage, "NODE_IMAGE", version.NodeImage()},
		{new(string), "CONTROLLER_IMAGE", version.Image("controller")},
		{new(string), "NODE_MGR_IMAGE", version.Image("nodemgr")},
	}
	for _, v := range images {
		if *v.to, err = confValue(cf, v.name, v.df, model.ImageRE); err != nil {
			return err
		}
	}
	n.Reserved = []string{*images[1].to, *images[2].to}
	n.NodeProxy, err = confValue(cf, "NODE_PROXY", "", model.ProxyRE)
	return err
}

// SetupScript is khaos-setup.sh in the node manager: it writes the DNS records.
const SetupScript = "/opt/khaos/khaos-setup.sh"

// refreshDNS has the node manager's khaos-setup.sh write the DNS records again from the
// running containers. Its output and failure are dropped: the records follow at the
// next change, or dns-watch.
func (a *App) refreshDNS(ctx context.Context) {
	cmd := exec.CommandContext(ctx, SetupScript, "hosts") // #nosec G204 -- a fixed path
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
			// the host's khaos reads them and sends --key; a remote one, the gate refuses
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

// maxCmd is how many arguments node add takes, CMD's with its NAME.
const maxCmd = 256

func runNodeAdd(ctx context.Context, in *Input) error {
	const c = "node add"
	if len(in.Args)-len(in.Tail) != 1 {
		return usage(c, in, errors.New("one NAME, then options; the app's command after --"))
	}
	name, err := nodeName(c, in)
	if err != nil {
		return err
	}
	for _, o := range []string{"--key-file", "--github"} {
		if _, ok := in.All[o]; ok {
			return usage(c, in, errors.New(o+" is read where you run khaos, not in the node manager"))
		}
	}
	// before anything else is read: the gate's own check stops at a "--" that's an
	// option's value (--env --), where the parser goes on
	host := in.Request.Trust == gate.TrustHost
	if in.All["--mount"] != nil && !host {
		return usage(c, in, errors.New("--mount (host folders) only from the host itself"))
	}
	a, err := addSpec(in)
	if err != nil {
		return usage(c, in, err)
	}
	a.Name, a.Host = name, host
	n, err := adder(in)
	if err != nil {
		return err
	}
	return n.Add(ctx, a)
}

// addSpec reads node add's options.
func addSpec(in *Input) (node.AddSpec, error) {
	a := node.AddSpec{User: mustUser("admin")}
	if len(in.Tail) > 0 {
		a.Cmd = in.Tail
	}
	opt := func(o string) (string, bool) { v, ok := in.Options[o]; return v, ok }
	var err error
	for _, text := range in.All["--key"] {
		keys, err := model.ParseKeys(text)
		if err != nil {
			return a, err
		}
		a.Keys = append(a.Keys, keys...)
	}
	if v, ok := opt("--from"); ok {
		if a.From, err = model.ParseFrom(v); err != nil {
			return a, err
		}
	}
	if v, ok := opt("--user"); ok {
		if a.User, err = model.ParseUserName(v); err != nil {
			return a, err
		}
	}
	_, a.NoSudo = opt("--no-sudo")
	a.IP, _ = opt("--ip")
	if v, ok := opt("--alias"); ok {
		for _, s := range strings.Split(v, ",") {
			al, err := model.ParseNodeName(s)
			if err != nil {
				return a, fmt.Errorf("--alias: %w", err)
			}
			a.Aliases = append(a.Aliases, al)
		}
	}
	if v, ok := opt("--proxy"); ok {
		p, err := model.ParseProxyURL(v)
		if err != nil {
			return a, err
		}
		a.Proxy = &p
	}
	for _, v := range in.All["--env"] {
		e, err := model.ParseEnv(v)
		if err != nil {
			return a, err
		}
		a.Env = append(a.Env, e)
	}
	if v, ok := opt("--run-as"); ok {
		u, err := model.ParseUserName(v)
		if err != nil {
			return a, fmt.Errorf("--run-as: %w", err)
		}
		a.RunAs = u.String()
	}
	if v, ok := opt("--image"); ok {
		if a.Image, err = model.ParseImage(v); err != nil {
			return a, err
		}
	}
	_, a.Replace = opt("--replace")
	if v, ok := opt("--creds"); ok {
		w, err := model.ParseWants(v)
		if err != nil {
			return a, err
		}
		a.Creds = &w
	}
	if err := kinds(in, &a); err != nil {
		return a, err
	}
	return a, nil
}

// kinds reads the options a --replace keeps unless they're given or cleared (--no-…).
func kinds(in *Input, a *node.AddSpec) error {
	set := func(give, clear string) (given, cleared bool, err error) {
		_, cleared = in.Options[clear]
		_, one := in.Options[give]
		given = one || in.All[give] != nil
		switch {
		case given && cleared:
			return false, false, fmt.Errorf("%s and %s can't be used together", give, clear)
		case cleared && !a.Replace:
			return false, false, fmt.Errorf("%s only with --replace", clear)
		}
		return given, cleared, nil
	}
	if g, c, err := set("--tag", "--no-tags"); err != nil {
		return err
	} else if g || c {
		tags, err := model.ParseTags(in.All["--tag"])
		if err != nil {
			return err
		}
		a.Tags = &tags
	}
	if g, c, err := set("--trust-group", "--no-trust-group"); err != nil {
		return err
	} else if g || c {
		var l model.TrustLabel
		if g {
			if l, err = model.ParseTrustLabel(in.Options["--trust-group"]); err != nil {
				return err
			}
		}
		a.Trust = &l
	}
	if g, c, err := set("--workspace", "--no-workspace"); err != nil {
		return err
	} else if g || c {
		var v model.VolumeName
		if g {
			if v, err = model.ParseVolumeName(in.Options["--workspace"]); err != nil {
				return fmt.Errorf("--workspace: %w", err)
			}
		}
		a.Workspace = &v
	}
	var err error
	if a.Volumes, err = many(in, set, "--volume", "--no-volumes", model.ParseVolumeMount); err != nil {
		return err
	}
	if a.Mounts, err = many(in, set, "--mount", "--no-mounts", model.ParseHostMount); err != nil {
		return err
	}
	a.Tmpfs, err = many(in, set, "--tmpfs", "--no-tmpfs", model.ParseTmpfs)
	return err
}

// many is a repeatable mount option: nil if neither it nor its --no-… is given.
func many[T any](in *Input, set func(give, clear string) (bool, bool, error), give, clear string, parse func(string) (T, error)) (*[]T, error) {
	g, c, err := set(give, clear)
	if err != nil || !g && !c {
		return nil, err
	}
	out := []T{}
	for _, v := range in.All[give] {
		m, err := parse(v)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return &out, nil
}

func mustUser(s string) model.UserName {
	u, err := model.ParseUserName(s)
	if err != nil {
		panic(err)
	}
	return u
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
