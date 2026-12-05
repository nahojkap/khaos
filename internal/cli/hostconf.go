package cli

import (
	"errors"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nahojkap/khaos/internal/conf"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/util"
)

// The host's settings, as the node manager reads them from its khaos.conf.

var (
	prefixRE = regexp.MustCompile(`\A[0-9]{1,3}\.[0-9]{1,3}\z`)
	domainRE = regexp.MustCompile(`\A[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?\z`)
)

// hostID is the host's HOST_ID, from its khaos.conf.
func hostID(in *Input) (model.HostID, error) { return hostOf(in.Request.Conf) }

func hostOf(cf *conf.Conf) (model.HostID, error) {
	id, _ := cf.Scalar("HOST_ID")
	host, err := model.ParseHostID(id)
	if err != nil {
		return host, &errs.Error{
			What: "the host's khaos.conf has no HOST_ID (1-254)",
			Fix:  []string{"on the host: sudo khaos-setup.sh up (it asks for one)"},
		}
	}
	return host, nil
}

// confValue is a setting of the host's khaos.conf, def if it isn't set; one that doesn't
// match re is an error.
func confValue(cf *conf.Conf, name, def string, re *regexp.Regexp) (string, error) {
	v, ok := cf.Scalar(name)
	if !ok || v == "" {
		return def, nil
	}
	if !re.MatchString(v) {
		return "", &errs.Error{
			What: "the host's khaos.conf has an invalid " + name + ": '" + util.Printable(v) + "'",
			Fix:  []string{"fix it there, then on the host: sudo khaos manager start"},
		}
	}
	return v, nil
}

// peerLines are the host's WireGuard peers' lines: WG_PEERS in khaos.conf, and those
// 'peer add' keeps in $STATE_DIR/peers ("ID|pubkey|endpoint|synckey"), split at '|'.
func peerLines(cf *conf.Conf, stateDir string) ([][]string, error) {
	lines, _ := cf.Array("WG_PEERS")
	path := filepath.Join(stateDir, "peers")
	data, err := store.Read(path)
	switch {
	case err == nil:
		lines = append(lines, strings.Split(string(data), "\n")...)
	case !errors.Is(err, fs.ErrNotExist):
		return nil, &errs.Error{What: "can't read " + path, Why: util.Printable(err.Error()), Cause: err}
	}
	var out [][]string
	for _, l := range lines {
		if l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, strings.Split(l, "|"))
		}
	}
	return out, nil
}

// peers are the host's WireGuard peers' IDs.
func peers(cf *conf.Conf, stateDir string) ([]model.HostID, error) {
	lines, err := peerLines(cf, stateDir)
	var out []model.HostID
	for _, f := range lines {
		if id, err := model.ParseHostID(f[0]); err == nil {
			out = append(out, id)
		}
	}
	return out, err
}

// gateways are the WireGuard peers' Tailscale gateways, by host ID: their tailnet
// address, the peer line's endpoint without its port. This host's is left out.
func gateways(cf *conf.Conf, stateDir string, self model.HostID) (map[model.HostID]string, error) {
	lines, err := peerLines(cf, stateDir)
	out := map[model.HostID]string{}
	for _, f := range lines {
		id, perr := model.ParseHostID(f[0])
		if perr != nil || id == self || len(f) < 3 {
			continue
		}
		ep := f[2]
		if i := strings.LastIndex(ep, ":"); i >= 0 {
			ep = ep[:i]
		}
		if _, seen := out[id]; !seen {
			out[id] = ep
		}
	}
	return out, err
}
