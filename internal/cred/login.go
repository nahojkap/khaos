package cred

import (
	"context"
	"errors"
	"strings"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
)

// The login container ('cred login', host only): the node image's claude, nothing else —
// no mounts, a read-only root, no capabilities, an unprivileged user, on khaos with the
// proxy like a node. The node manager creates it; the host's khaos attaches
// the terminal to it ('docker start -ai') and asks for the token it shows; then the
// node manager removes it.

// LoginName is the login container's name.
const LoginName = "khaos-cred-login"

// loginDomains are what claude's login reaches.
var loginDomains = []string{"claude.ai", "platform.claude.com", "api.anthropic.com"}

// Login is what the login container needs of the host.
type Login struct {
	// Image is the node image, checked: there, and not the controller's or the node
	// manager's ("" asks for NODE_IMAGE). node.Nodes.CheckImage.
	Image func(ctx context.Context, ref string) (string, error)
	// Lets is which of the domains the running proxy doesn't let through, and whether it
	// runs. proxy.Proxy.Lets.
	Lets                                      func(ctx context.Context, domains []string) (missing []string, up bool, err error)
	NodeProxy                                 string // NODE_PROXY
	KhaosNet, KhaosPrefix, CtrlPrefix, Domain string
}

// LoginCreate creates the login container for p (claude only), and prints its name.
func (c *Creds) LoginCreate(ctx context.Context, p model.Provider, l *Login) error {
	if p.String() != "claude" {
		return &errs.Error{What: "cred login: only claude — for the others: cred set PROVIDER (a key or token you paste)"}
	}
	if l.NodeProxy == "" {
		return &errs.Error{What: "no proxy for khaos nodes (NODE_PROXY): the login needs it", Fix: []string{"on the host: sudo khaos proxy start"}}
	}
	img, err := l.Image(ctx, "")
	if err != nil {
		return err
	}
	if err := c.LoginDone(ctx); err != nil {
		return err
	}
	missing, up, err := l.Lets(ctx, loginDomains)
	switch {
	case err != nil:
		return err
	case !up:
		c.UI.Warnf("the edge proxy isn't running on this host — the login can't reach claude.ai")
	case missing != nil:
		ms := strings.Join(missing, " ")
		c.UI.Warnf("the proxy doesn't allow %s — the login needs them: proxy domains add %s", ms, ms)
	}
	env := append([]string{"HOME=/tmp", "DISABLE_AUTOUPDATER=1"}, model.ProxyEnv(l.NodeProxy, l.Domain, l.KhaosPrefix, l.CtrlPrefix)...)
	err = c.Docker.Create(ctx, docker.Spec{
		Name: LoginName, Image: img, Labels: map[string]string{model.LabelNode: model.KindLogin},
		Network: l.KhaosNet, DNS: []string{l.KhaosPrefix + "." + c.Host.String() + ".2"},
		DNSSearch: []string{"h" + c.Host.String() + "." + l.Domain, l.Domain},
		User:      "1000:1000", Env: env, WorkingDir: "/tmp",
		Entrypoint: []string{"/usr/local/bin/claude"}, Cmd: []string{"setup-token"},
		Interactive: true, ReadOnly: true, CapDrop: []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"}, PidsLimit: 256,
		Mounts: []docker.Mount{{Target: "/tmp", Tmpfs: true, TmpfsSize: 64 << 20}},
	})
	if err != nil {
		return docker.Explain("can't create the login container", err)
	}
	c.UI.Printf("%s\n", LoginName)
	return nil
}

// LoginDone removes the login container, if there is one and it's really the login
// container, with its anonymous volumes (the image's /etc/ssh/keys).
func (c *Creds) LoginDone(ctx context.Context) error {
	ct, err := c.Docker.Container(ctx, LoginName)
	switch {
	case errors.Is(err, docker.ErrNotFound):
		return nil
	case err != nil:
		return docker.Explain("can't look at "+LoginName, err)
	case ct.Labels[model.LabelNode] != model.KindLogin:
		return &errs.Error{What: "a container named " + LoginName + " exists that isn't the login container; not touching it"}
	}
	if err := c.Docker.Remove(ctx, LoginName, true); err != nil {
		return docker.Explain("can't remove the login container", err)
	}
	return nil
}
