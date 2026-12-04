package cli

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/nahojkap/khaos/internal/cred"
	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/gate"
	"github.com/nahojkap/khaos/internal/grant"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/node"
)

// creds are the host's credentials, as the node manager sees them.
func creds(in *Input) (*cred.Creds, error) {
	host, err := hostID(in)
	if err != nil {
		return nil, err
	}
	e, err := in.App.Docker()
	if err != nil {
		return nil, docker.Explain("can't use Docker", err)
	}
	return &cred.Creds{
		Store:    grant.Store{Dir: filepath.Join(in.Request.StateDir, "creds")},
		StateDir: in.Request.StateDir, Host: host, Client: in.Request.Client,
		Docker: e, UI: in.App.UI, Now: in.App.Now,
	}, nil
}

// provider is the PROVIDER argument; an unknown one is a usage error.
func provider(c string, in *Input) (model.Provider, error) {
	p, err := model.ParseProvider(in.Args[0])
	if err != nil {
		return p, usage(c, in, err)
	}
	return p, nil
}

// scope is --tag and --nodes: on 'cred set' the provider's scope, on push and clear the
// nodes acted on now.
func scope(c string, in *Input) (model.Scope, error) {
	var s model.Scope
	var err error
	if v, ok := in.Options["--tag"]; ok {
		if s.Tag, err = model.ParseTag(v); err != nil {
			return s, usage(c, in, err)
		}
	}
	if v, ok := in.Options["--nodes"]; ok {
		if s.Nodes, err = model.ParseNodeGlobs(v); err != nil {
			return s, usage(c, in, err)
		}
	}
	return s, nil
}

func runCredSet(ctx context.Context, in *Input) error {
	p, err := provider("cred set", in)
	if err != nil {
		return err
	}
	if _, ok := in.Options["--value-file"]; ok {
		// the host's khaos reads it and sends the value; a remote one, the gate refuses
		return usage("cred set", in, errors.New("--value-file is read where you run khaos, not in the node manager"))
	}
	sc, err := scope("cred set", in)
	if err != nil {
		return err
	}
	// Invariant: secrets never in an argv — the gate took --value off the arguments.
	value, ok := in.Request.Secrets[gate.EnvCredValue]
	if !ok || value.Reveal() == "" {
		return &errs.Error{
			What: "no value",
			Fix:  []string{"give it at the prompt, or with --value-file FILE (- for stdin)"},
		}
	}
	c, err := creds(in)
	if err != nil {
		return err
	}
	return c.Set(ctx, p, value, sc)
}

func runCredRemove(ctx context.Context, in *Input) error {
	p, err := provider("cred remove", in)
	if err != nil {
		return err
	}
	c, err := creds(in)
	if err != nil {
		return err
	}
	return c.Remove(ctx, p)
}

func runCredList(ctx context.Context, in *Input) error {
	c, err := creds(in)
	if err != nil {
		return err
	}
	stored, held, err := c.List(ctx)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(stored))
	for _, s := range stored {
		rows = append(rows, []string{s.Provider, s.Var, s.Fingerprint, s.Set, s.By, s.For})
	}
	if err := in.App.UI.Table([]string{"PROVIDER", "VARIABLE", "FINGERPRINT", "SET", "BY", "FOR"}, rows); err != nil {
		return err
	}
	in.App.UI.Printf("\n")
	rows = make([][]string, 0, len(held))
	for _, h := range held {
		has := "-"
		if h.Has != nil {
			has = strings.Join(h.Has, " ")
		}
		rows = append(rows, []string{h.Node, h.Creds, has})
	}
	return in.App.UI.Table([]string{"NODE", "CREDS", "HAS"}, rows)
}

func runCredPush(ctx context.Context, in *Input) error {
	sc, err := scope("cred push", in)
	if err != nil {
		return err
	}
	c, err := creds(in)
	if err != nil {
		return err
	}
	return c.Push(ctx, sc)
}

func runCredClear(ctx context.Context, in *Input) error {
	sc, err := scope("cred clear", in)
	if err != nil {
		return err
	}
	c, err := creds(in)
	if err != nil {
		return err
	}
	return c.Clear(ctx, sc)
}

func runCredLoginCreate(ctx context.Context, in *Input) error {
	if err := hostOnly(in, "cred login"); err != nil {
		return err
	}
	p, err := provider("cred login-create", in)
	if err != nil {
		return err
	}
	c, err := creds(in)
	if err != nil {
		return err
	}
	l, err := loginSettings(in, c.Docker)
	if err != nil {
		return err
	}
	return c.LoginCreate(ctx, p, l)
}

// loginSettings are the host's settings the login container needs, with node's image
// check and the proxy's domains.
func loginSettings(in *Input, e docker.Engine) (*cred.Login, error) {
	cf := in.Request.Conf
	n := &node.Nodes{Docker: e, UI: in.App.UI} // its UI says when it pulls the image
	if err := addSettings(in, n); err != nil {
		return nil, err
	}
	l := &cred.Login{Image: n.CheckImage, NodeProxy: n.NodeProxy, KhaosPrefix: n.KhaosPrefix}
	var err error
	if l.KhaosNet, err = confValue(cf, "KHAOS_NET", "khaos", netRE); err != nil {
		return nil, err
	}
	if l.CtrlPrefix, err = confValue(cf, "CTRL_PREFIX", "10.21", prefixRE); err != nil {
		return nil, err
	}
	if l.Domain, err = confValue(cf, "DNS_DOMAIN", "khaos.internal", domainRE); err != nil {
		return nil, err
	}
	p, err := requestProxy(in)
	if err != nil {
		return nil, err
	}
	l.Lets = p.Lets
	return l, nil
}

func runCredLoginDone(ctx context.Context, in *Input) error {
	if err := hostOnly(in, "cred login"); err != nil {
		return err
	}
	c, err := creds(in)
	if err != nil {
		return err
	}
	return c.LoginDone(ctx)
}
