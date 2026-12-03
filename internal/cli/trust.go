package cli

import (
	"context"
	"errors"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/trust"
)

// groups are the host's trust groups, as the node manager sees them.
func groups(in *Input) (*trust.Trust, error) {
	host, err := hostID(in)
	if err != nil {
		return nil, err
	}
	t := &trust.Trust{StateDir: in.Request.StateDir, Host: host, UI: in.App.UI}
	if t.Prefix, err = confValue(in.Request.Conf, "KHAOS_PREFIX", "10.20", prefixRE); err != nil {
		return nil, err
	}
	if t.Domain, err = confValue(in.Request.Conf, "DNS_DOMAIN", "khaos.internal", domainRE); err != nil {
		return nil, err
	}
	if t.Peers, err = peers(in.Request.Conf, in.Request.StateDir); err != nil {
		return nil, err
	}
	if t.Docker, err = in.App.Docker(); err != nil {
		return nil, docker.Explain("can't use Docker", err)
	}
	return t, nil
}

// group is the G argument, if there is one; a bad one is a usage error.
func group(c string, in *Input) (string, error) {
	if len(in.Args) == 0 {
		return "", nil
	}
	g, err := model.ParseTrustGroup(in.Args[0])
	if err != nil {
		return "", usage(c, in, err)
	}
	return g.String(), nil
}

func runTrustList(ctx context.Context, in *Input) error {
	g, err := group("trust-group list", in)
	if err != nil {
		return err
	}
	t, err := groups(in)
	if err != nil {
		return err
	}
	return t.List(ctx, g)
}

func runTrustApply(ctx context.Context, in *Input) error {
	g, err := group("trust-group apply", in)
	if err != nil {
		return err
	}
	t, err := groups(in)
	if err != nil {
		return err
	}
	return t.Apply(ctx, g)
}

func runTrustRekey(ctx context.Context, in *Input) error {
	n, err := model.ParseNodeName(in.Args[0])
	if err != nil {
		return usage("trust-group rekey", in, err)
	}
	t, err := groups(in)
	if err != nil {
		return err
	}
	return t.Rekey(ctx, n)
}

func runTrustExport(ctx context.Context, in *Input) error {
	g, err := group("trust-group export", in)
	if err != nil {
		return err
	}
	t, err := groups(in)
	if err != nil {
		return err
	}
	return t.Export(ctx, g)
}

func runTrustImport(ctx context.Context, in *Input) error {
	g, err := group("trust-group import", in)
	if err != nil {
		return err
	}
	h, ok := in.Options["--host"]
	if !ok {
		return usage("trust-group import", in, errors.New("--host: the host whose members these are"))
	}
	id, err := model.ParseHostID(h)
	if err != nil {
		return usage("trust-group import", in, errors.New("--host: "+err.Error()))
	}
	t, err := groups(in)
	if err != nil {
		return err
	}
	_, dry := in.Options["--dry-run"]
	return t.Import(ctx, g, id, in.All["--member"], dry)
}
