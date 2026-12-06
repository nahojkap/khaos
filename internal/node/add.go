package node

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/grant"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/util"
	"github.com/nahojkap/khaos/internal/version"
)

// AddSpec is what 'node add' asks for. The options a --replace keeps unless they're
// given are pointers: nil keeps the old container's (a new node: none, or all
// credentials); set, they're these — empty to clear them.
type AddSpec struct {
	Name    model.NodeName
	Keys    []string // model.ParseKeys's; none: the node's keys are kept
	From    string   // model.ParseFrom's, for Keys
	User    model.UserName
	NoSudo  bool
	IP      string           // its address on khaos; "": Docker picks one
	Aliases []model.NodeName // more DNS names
	Proxy   *string          // nil: NODE_PROXY; "": none
	Env     []string         // model.ParseEnv's
	RunAs   string           // the user CMD runs as; "": root
	Image   string           // "": NODE_IMAGE
	Cmd     []string         // the app to run; none: the image's
	Replace bool
	Host    bool // the host itself asks (KHAOS_TRUST=host): it may mount host folders

	Tags      *[]model.Tag
	Creds     *model.Wants
	Trust     *model.TrustLabel // the zero TrustLabel: in none
	Workspace *model.VolumeName // the zero VolumeName: none
	Volumes   *[]model.VolumeMount
	Mounts    *[]model.HostMount
	Tmpfs     *[]model.Tmpfs
}

// How long a new node gets to make its host key, and its name to resolve.
const (
	startWait = 15 * time.Second
	dnsWait   = 10 * time.Second
	tick      = 500 * time.Millisecond
)

// trustProbe asks an image whether it can be in a trust group: its sshd reads
// /etc/ssh/trust/%u and its ssh the trust Host entries (built FROM khaos-node,
// docs/adr/0001); hc is needed for anything to use them. Constant.
const trustProbe = `k=$(mktemp -u); ssh-keygen -q -t ed25519 -N "" -f "$k" >/dev/null 2>&1 || exit 0
/usr/sbin/sshd -T -h "$k" 2>/dev/null | grep -i "^authorizedkeysfile "
grep -qx "Include /etc/ssh/trust/ssh_config" /etc/ssh/ssh_config.d/khaos-trust.conf 2>/dev/null && echo ssh-include
command -v herdr-core >/dev/null && echo hc`

var (
	trustAKF = regexp.MustCompile(`(?im)^authorizedkeysfile .* /etc/ssh/trust/%u( |$)`)
	probeHas = func(out, line string) bool { return slices.Contains(strings.Split(out, "\n"), line) }
)

// Add creates a khaos node, or with Replace recreates one: its host key, home and
// /workspace are kept, and its keys unless new ones are given. Everything is checked
// before the old container goes.
func (n *Nodes) Add(ctx context.Context, a AddSpec) (err error) {
	name := a.Name.String()
	if err := n.addChecks(ctx, &a); err != nil {
		return err
	}
	img, err := n.CheckImage(ctx, a.Image)
	if err != nil {
		return err
	}
	var old *docker.Container
	switch c, err := n.Docker.Container(ctx, name); {
	case err == nil:
		if !a.Replace {
			return &errs.Error{What: "container '" + name + "' exists — use --replace to recreate it"}
		}
		role := c.Labels[model.LabelNode]
		if role == "" {
			return &errs.Error{What: "'" + name + "' exists but wasn't created by khaos; not touching it"}
		}
		if role != model.KindKhaos {
			return &errs.Error{What: fmt.Sprintf("'%s' is a %s node, not a khaos node", name, clean(role))}
		}
		old = &c
	case !errors.Is(err, docker.ErrNotFound):
		return docker.Explain("can't look at "+name, err)
	}

	// mounts, then labels, trust: all checked before the old container goes
	p, err := n.plan(ctx, &a, old)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, p.release()) }()
	tags, wants, trust, oldTrust, err := kept(&a, old)
	if err != nil {
		return err
	}
	if trust.Group != (model.TrustGroup{}) || oldTrust != "" {
		// until the members' files follow: the groups can't change in between
		l, lerr := grant.TrustLock(n.StateDir)
		if lerr != nil {
			return &errs.Error{What: "can't use " + filepath.Join(n.StateDir, "trust"), Why: util.Printable(lerr.Error()), Cause: lerr}
		}
		defer func() { err = errors.Join(err, l.Release()) }()
	}
	if trust.Group != (model.TrustGroup{}) {
		if err := n.trustImage(ctx, img); err != nil {
			return err
		}
		if err := n.TrustCheck(ctx, &grant.Node{
			Name: a.Name, Tags: tags, Wants: wants, User: a.User, Group: trust.Group.String(), Lead: trust.Lead,
		}); err != nil {
			return err
		}
	}
	dir, data := n.dir(name), filepath.Join(n.dir(name), "data")
	if p.workspace {
		if err := n.wsGuard(data, false); err != nil {
			return err
		}
	}

	// from here on, it changes things
	if old != nil {
		n.UI.Logf("removing existing %s", name)
		if err := n.Docker.Remove(ctx, name, false); err != nil {
			return docker.Explain("can't remove "+name, err)
		}
	}
	if err := n.PrepareKeys(a.Name, a.User.String(), a.Keys, a.From); err != nil {
		return err
	}
	// home and /workspace live on the host, so they survive --replace and image
	// updates; root-only there (the files inside belong to the node's user)
	if err := n.dataDirs(data); err != nil {
		return err
	}
	s := n.spec(&a, img, tags, wants, trust, p)
	if trust.Group != (model.TrustGroup{}) {
		if err := publicDir(dir); err != nil {
			return n.cantWrite(dir, err)
		}
		if err := publicDir(filepath.Join(dir, "trust")); err != nil {
			return n.cantWrite(filepath.Join(dir, "trust"), err)
		}
		s.Mounts = append(s.Mounts, docker.Mount{Source: filepath.Join(dir, "trust"), Target: "/etc/ssh/trust", ReadOnly: true})
	} else if n.Left != nil {
		// left its group (or never was in one): nothing of it stays, and the group's
		// members no longer accept or reach it
		if err := n.Left(ctx, name, oldTrust); err != nil {
			return err
		}
	}
	s.Mounts = append(s.Mounts, p.mounts...)
	// the old node is gone now, so its mount point can't change any more: once more
	if p.workspace {
		if err := n.wsGuard(data, true); err != nil {
			return err
		}
	}

	n.UI.Logf("starting khaos node %s", name)
	if err := n.Docker.Run(ctx, s); err != nil {
		return &errs.Error{What: "can't start " + name, Why: util.Printable(err.Error()), Cause: err}
	}
	if err := p.release(); err != nil { // the node's labels record its volumes now
		return err
	}
	if err := n.Started(ctx, name); err != nil {
		return err
	}
	n.UI.Printf("\n")
	if err := n.Info(ctx, a.Name, false); err != nil {
		return err
	}
	if trust.Group != (model.TrustGroup{}) {
		n.UI.Printf("\n")
		if err := n.TrustJoined(ctx, a.Name); err != nil {
			return err
		}
		if oldTrust != "" && oldTrust != trust.Group.String() {
			if err := n.TrustRewrite(ctx, oldTrust); err != nil {
				return err
			}
			n.UI.Logf("%s left trust group %s", name, oldTrust)
		}
	}
	if n.Creds != nil {
		if err := n.Creds(ctx, a.Name); err != nil {
			n.UI.Warnf("%s: credentials not updated (%s) — 'cred push --nodes %s'", name, util.Printable(err.Error()), name)
		}
	}
	return nil
}

// addChecks are the checks of what's asked, with nothing looked up yet but the
// controller.
func (n *Nodes) addChecks(ctx context.Context, a *AddSpec) error {
	switch a.Name.String() {
	case Manager:
		return &errs.Error{What: "'" + Manager + "' is reserved for the node manager — use 'khaos manager start'"}
	case Controller:
		return &errs.Error{What: "'" + Controller + "' is this host's controller — use 'khaos controller start'"}
	}
	for _, al := range a.Aliases {
		if s := al.String(); s == Controller || s == Manager {
			return &errs.Error{What: "--alias: '" + s + "' is reserved"}
		}
	}
	if a.User == (model.UserName{}) {
		return errors.New("no login user")
	}
	if a.IP != "" && !n.ipOK(a.IP) {
		return &errs.Error{What: fmt.Sprintf("--ip must be %[1]s.%[2]s.3 - %[1]s.%[2]s.127 on this host's khaos network", n.KhaosPrefix, n.Host)}
	}
	// never khaos nodes without the controller
	if _, err := n.Docker.Container(ctx, Controller); errors.Is(err, docker.ErrNotFound) {
		return &errs.Error{What: "this host has no controller yet — create it first, on the host: sudo khaos controller start --key-file <admin key.pub>"}
	} else if err != nil {
		return docker.Explain("can't look at "+Controller, err)
	}
	return nil
}

// ipOK: an address on this host's khaos network that Docker doesn't hand out (it starts
// at .128), not the gateway's (.1) or CoreDNS's (.2).
func (n *Nodes) ipOK(ip string) bool {
	re := regexp.MustCompile(`\A` + regexp.QuoteMeta(n.KhaosPrefix+"."+n.Host.String()+".") + `(0|[1-9][0-9]{0,2})\z`)
	m := re.FindStringSubmatch(ip)
	if m == nil {
		return false
	}
	i, _ := strconv.Atoi(m[1])
	return i >= 3 && i <= 127
}

// CheckImage is a node's image ("": NODE_IMAGE): one that's here, and not the
// controller's or the node manager's (by what it is, not only its name): none of their
// repositories, whatever its tag or digest (refused before a pull), nor the image of
// one of them, by ID: a Reserved one that's here, or the one ctl or the node manager
// runs. The login container's too ('cred login').
func (n *Nodes) CheckImage(ctx context.Context, ref string) (string, error) {
	if ref == "" {
		ref = n.NodeImage
	}
	reserved := &errs.Error{What: ref + " is for the controller or the node manager only — never run it on khaos"}
	for _, r := range n.Reserved {
		if docker.Repository(r) == docker.Repository(ref) {
			return "", reserved
		}
	}
	img, err := docker.Ensure(ctx, n.Docker, ref, n.UI.Logf)
	if errors.Is(err, docker.ErrNotFound) {
		return "", &errs.Error{What: "image '" + ref + "' not found", Fix: version.ImageFix(ref, "NODE_IMAGE (or --image)", "build it: make images, or docker build -t "+ref+" (custom images: docs/guides/custom-images.md)")}
	} else if err != nil {
		return "", docker.Explain("can't look at image "+ref, err)
	}
	for _, r := range n.Reserved {
		if ri, err := n.Docker.Image(ctx, r); err == nil && ri.ID == img.ID {
			return "", reserved
		}
	}
	cs, err := n.Docker.Containers(ctx, model.LabelNode)
	if err != nil {
		return "", docker.Explain("can't list the containers", err)
	}
	for _, c := range cs {
		if k := c.Labels[model.LabelNode]; (k == model.KindController || k == model.KindManager) && c.Image == img.ID {
			return "", reserved
		}
	}
	// what khaos relies on in the node: an interface this khaos knows
	if have := img.Labels[model.LabelNodeInterface]; !slices.Contains(model.NodeInterfaces, have) {
		why := "it has no " + model.LabelNodeInterface + " label: it isn't built FROM khaos-node (or khaos-base)"
		if have != "" {
			why = fmt.Sprintf("its node interface is %s; this khaos runs %s", util.Printable(have), strings.Join(model.NodeInterfaces, ", "))
		}
		return "", &errs.Error{
			What: "image '" + ref + "' isn't a khaos node image this khaos can run",
			Why:  why,
			Fix:  []string{"rebuild it FROM a current khaos-node, or use one: docker pull ghcr.io/nahojkap/khaos-node:latest (or make images)"},
		}
	}
	return ref, nil
}

// kept are the labels a --replace keeps unless they're given: tags, credentials, trust
// group; and the old trust group ("" for none).
func kept(a *AddSpec, old *docker.Container) (tags []model.Tag, wants model.Wants, trust model.TrustLabel, oldTrust string, err error) {
	label := func(k string) string {
		if old == nil {
			return ""
		}
		return old.Labels[k]
	}
	if a.Tags != nil {
		tags = *a.Tags
	} else if tags, err = model.TagsLabel(label(model.LabelTags)); err != nil {
		return nil, wants, trust, "", oldLabel(a.Name, model.LabelTags, err)
	}
	if a.Creds != nil {
		wants = *a.Creds
	} else if wants, err = model.WantsLabel(label(model.LabelCreds)); err != nil {
		return nil, wants, trust, "", oldLabel(a.Name, model.LabelCreds, err)
	}
	if l := label(model.LabelTrustGroup); l != "" {
		t, err := model.ParseTrustLabel(l)
		if err != nil {
			return nil, wants, trust, "", oldLabel(a.Name, model.LabelTrustGroup, err)
		}
		oldTrust = t.Group.String()
		trust = t
	}
	if a.Trust != nil {
		trust = *a.Trust
	}
	return tags, wants, trust, oldTrust, nil
}

// trustImage says whether the image can be in a trust group: an error if it can't, a
// warning if it can but has no hc.
func (n *Nodes) trustImage(ctx context.Context, img string) error {
	out, _, err := n.Docker.Output(ctx, docker.Spec{
		Image: img, Network: "none", User: "0", Entrypoint: []string{"/bin/sh"}, Cmd: []string{"-c", trustProbe},
	})
	if err != nil {
		return &errs.Error{What: "can't check image '" + img + "' for a trust group", Why: util.Printable(err.Error()), Cause: err}
	}
	if !trustAKF.MatchString(out) || !probeHas(out, "ssh-include") {
		return &errs.Error{
			What: "image '" + img + "' can't be in a trust group",
			Why:  "its sshd doesn't read /etc/ssh/trust/%u, or its ssh doesn't include /etc/ssh/trust/ssh_config",
			Fix:  []string{"rebuild it (FROM khaos-node)"},
		}
	}
	if !probeHas(out, "hc") {
		n.UI.Warnf("image '%s' has no hc (herdr-core): the trust group's keys only work with hc", img)
	}
	return nil
}

// PrepareKeys writes a node's login keys for user (keys, each with from="from" if it isn't
// ""; with none, the existing file, renamed if the login user changed), and makes its
// host-key folder. The controller's too.
func (n *Nodes) PrepareKeys(name model.NodeName, user string, keys []string, from string) error {
	akdir := filepath.Join(n.dir(name.String()), "authorized_keys")
	if keys != nil {
		lines := make([]string, len(keys))
		for i, k := range keys {
			lines[i] = k
			if from != "" {
				lines[i] = fmt.Sprintf("from=\"%s\" %s", from, k)
			}
		}
		if err := n.writeKeys(name, user, lines, false); err != nil {
			return n.cantWrite(filepath.Join(akdir, user), err)
		}
		// another user's file: a login user that changed
		entries, err := os.ReadDir(akdir)
		if err != nil {
			return n.cantWrite(akdir, err)
		}
		for _, e := range entries {
			if e.Name() != user && !strings.HasPrefix(e.Name(), ".") && e.Type().IsRegular() {
				if err := os.Remove(filepath.Join(akdir, e.Name())); err != nil {
					return n.cantWrite(akdir, err)
				}
			}
		}
	} else {
		existing := ""
		if st, err := os.Lstat(akdir); err == nil && st.IsDir() {
			if us := n.keyFiles(name); us != nil {
				existing = us[0]
			}
		}
		if existing == "" {
			return &errs.Error{What: "no SSH keys given — use --key, --key-file or --github"}
		}
		if from != "" {
			n.UI.Warnf("--from only applies to keys given in this command; existing keys unchanged")
		}
		if existing != user {
			if err := os.Rename(filepath.Join(akdir, existing), filepath.Join(akdir, user)); err != nil {
				return n.cantWrite(filepath.Join(akdir, user), err)
			}
		}
		n.UI.Logf("keeping existing keys")
	}
	hk := filepath.Join(n.dir(name.String()), "hostkeys")
	if err := store.PrivateDir(hk); err != nil {
		return n.cantWrite(hk, err)
	}
	return nil
}

// dataDirs makes the node's data folder (root-only) with its home and workspace.
func (n *Nodes) dataDirs(data string) error {
	if err := store.PrivateDir(data); err != nil {
		return n.cantWrite(data, err)
	}
	for _, d := range []string{"home", "workspace"} {
		p := filepath.Join(data, d)
		// #nosec G301 -- inside the root-only data folder; the node chowns it to its user
		if err := os.Mkdir(p, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return n.cantWrite(p, err)
		}
		if st, err := os.Lstat(p); err != nil || !st.IsDir() {
			return &errs.Error{What: p + " isn't a folder (a symlink?)", Fix: []string{"fix it on the host"}}
		}
	}
	return nil
}

// spec is the node's container, but for its trust folder and other mounts.
func (n *Nodes) spec(a *AddSpec, img string, tags []model.Tag, wants model.Wants, trust model.TrustLabel, p *plan) docker.Spec {
	name, user := a.Name.String(), a.User.String()
	dir, data := n.dir(name), filepath.Join(n.dir(name), "data")
	sudo := "1"
	if a.NoSudo {
		sudo = "0"
	}
	env := []string{"SSH_USER=" + user, "SSH_SUDO=" + sudo}
	if a.RunAs != "" {
		env = append(env, "RUN_AS="+a.RunAs)
	}
	proxy := n.NodeProxy
	if a.Proxy != nil {
		proxy = *a.Proxy
	}
	if proxy != "" {
		env = append(env, model.ProxyEnv(proxy, n.Domain, n.KhaosPrefix, n.CtrlPrefix)...)
	}
	env = append(env, a.Env...)
	labels := map[string]string{
		model.LabelNode: model.KindKhaos, model.LabelSSHUser: user, model.LabelCreds: wants.String(),
	}
	if a.Aliases != nil {
		al := make([]string, len(a.Aliases))
		for i, x := range a.Aliases {
			al[i] = x.String()
		}
		labels[model.LabelDNS] = strings.Join(al, ",")
	}
	if tags != nil {
		labels[model.LabelTags] = model.TagsString(tags)
	}
	if trust.Group != (model.TrustGroup{}) {
		labels[model.LabelTrustGroup] = trust.String()
	}
	for k, v := range p.labels {
		labels[k] = v
	}
	return docker.Spec{
		Name: name, Hostname: name, Image: img, Cmd: a.Cmd, Env: env, Labels: labels,
		Network: n.KhaosNet, IP: a.IP, Restart: "unless-stopped",
		DNS:       []string{n.KhaosPrefix + "." + n.Host.String() + ".2"},
		DNSSearch: []string{"h" + n.Host.String() + "." + n.Domain, n.Domain},
		Mounts: []docker.Mount{
			{Source: filepath.Join(dir, "hostkeys"), Target: "/etc/ssh/keys"},
			{Source: filepath.Join(dir, "authorized_keys"), Target: "/etc/ssh/authorized_keys", ReadOnly: true},
			{Source: filepath.Join(data, "home"), Target: "/home/" + user},
			{Source: filepath.Join(data, "workspace"), Target: "/workspace"},
		},
	}
}

// Started waits for a new node's host key, then for its name (NAME.h<ID>, the
// controller's too) to resolve.
func (n *Nodes) Started(ctx context.Context, name string) error {
	pub := filepath.Join(n.dir(name), "hostkeys", "ssh_host_ed25519_key.pub")
	ok := false
	for i := time.Duration(0); i < startWait; i += tick {
		if _, err := os.Stat(pub); err == nil {
			ok = true
			break
		}
		if c, err := n.Docker.Container(ctx, name); err == nil && c.State != "running" {
			logs, _ := n.Docker.Logs(ctx, name, 20)
			return &errs.Error{
				What: name + " stopped during start-up",
				Why:  "its last lines: " + strings.TrimSpace(util.Printable(logs)),
				Fix:  []string{"docker logs " + name},
			}
		}
		n.sleep(tick)
	}
	if !ok {
		n.UI.Warnf("host key not generated yet — check 'docker logs %s'", name)
	}
	if n.RefreshDNS != nil {
		n.RefreshDNS(ctx)
	}
	n.WaitDNS(ctx, name, name+".h"+n.Host.String()+"."+n.Domain)
	return nil
}

// WaitDNS waits until the container name resolves fqdn, its own name: CoreDNS reads
// the records every few seconds, and what runs next (ssh) needs it. Not with DNS off,
// nor for an image without getent.
func (n *Nodes) WaitDNS(ctx context.Context, name, fqdn string) {
	if c, err := n.Docker.Container(ctx, n.DNSContainer); err != nil || c.State != "running" {
		return
	}
	for i := time.Duration(0); i < dnsWait; i += tick {
		code, err := n.Docker.Exec(ctx, name, docker.Exec{Argv: []string{"getent", "hosts", fqdn}, Stdout: &bytes.Buffer{}})
		if err == nil && code == 0 || code == 126 || code == 127 {
			return
		}
		n.sleep(tick)
	}
	n.UI.Warnf("%s doesn't resolve yet — check the %s container", fqdn, n.DNSContainer)
}

func (n *Nodes) sleep(d time.Duration) {
	if n.Sleep != nil {
		n.Sleep(d)
		return
	}
	time.Sleep(d)
}
