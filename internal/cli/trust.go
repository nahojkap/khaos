package cli

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/trust"
	"github.com/nahojkap/khaos/internal/util"
)

var (
	prefixRE = regexp.MustCompile(`\A[0-9]{1,3}\.[0-9]{1,3}\z`)
	domainRE = regexp.MustCompile(`\A[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?\z`)
)

// hostID is the host's HOST_ID, from its khaos.conf.
func hostID(in *Input) (model.HostID, error) {
	id, _ := in.Request.Conf.Scalar("HOST_ID")
	host, err := model.ParseHostID(id)
	if err != nil {
		return host, &errs.Error{
			What: "the host's khaos.conf has no HOST_ID (1-254)",
			Fix:  []string{"on the host: khaos-setup.sh up (it asks for one)"},
		}
	}
	return host, nil
}

// confValue is a setting of the host's khaos.conf, def if it isn't set; one that doesn't
// match re is an error.
func confValue(in *Input, name, def string, re *regexp.Regexp) (string, error) {
	v, ok := in.Request.Conf.Scalar(name)
	if !ok || v == "" {
		return def, nil
	}
	if !re.MatchString(v) {
		return "", &errs.Error{
			What: "the host's khaos.conf has an invalid " + name + ": '" + util.Printable(v) + "'",
			Fix:  []string{"fix it there, then on the host: khaos-nodes.sh manager start"},
		}
	}
	return v, nil
}

// peers are the host's WireGuard peers: WG_PEERS in khaos.conf, and those 'peer add'
// keeps in $STATE_DIR/peers ("ID|pubkey|endpoint|synckey" lines).
func peers(in *Input) ([]model.HostID, error) {
	lines, _ := in.Request.Conf.Array("WG_PEERS")
	path := filepath.Join(in.Request.StateDir, "peers")
	data, err := store.Read(path)
	switch {
	case err == nil:
		lines = append(lines, strings.Split(string(data), "\n")...)
	case !errors.Is(err, fs.ErrNotExist):
		return nil, &errs.Error{What: "can't read " + path, Why: util.Printable(err.Error()), Cause: err}
	}
	var out []model.HostID
	for _, l := range lines {
		if strings.HasPrefix(l, "#") {
			continue
		}
		f, _, _ := strings.Cut(l, "|")
		if id, err := model.ParseHostID(f); err == nil {
			out = append(out, id)
		}
	}
	return out, nil
}

// groups are the host's trust groups, as the node manager sees them.
func groups(in *Input) (*trust.Trust, error) {
	host, err := hostID(in)
	if err != nil {
		return nil, err
	}
	t := &trust.Trust{StateDir: in.Request.StateDir, Host: host, UI: in.App.UI}
	if t.Prefix, err = confValue(in, "KHAOS_PREFIX", "10.20", prefixRE); err != nil {
		return nil, err
	}
	if t.Domain, err = confValue(in, "DNS_DOMAIN", "khaos.internal", domainRE); err != nil {
		return nil, err
	}
	if t.Peers, err = peers(in); err != nil {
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
