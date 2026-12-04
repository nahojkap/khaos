package cli

import (
	"context"
	"errors"
	"fmt"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/ssh"
	"github.com/nahojkap/khaos/internal/sshconfig"
	"github.com/nahojkap/khaos/internal/util"
)

// The node managers' host keys this client trusts: recorded by an explicit step ('host
// add', with the fingerprint shown or given; 'host import'), never on first use. In the
// known_hosts of khaos's own, ~/.config/khaos/known_hosts of the user who runs khaos
// (under sudo, the user who ran it), one line per host under the name khaos-h<ID>: ssh
// checks a node manager's key under that name, whichever way it reaches it (its DNS
// name, its address, --via).

// pins are a user's recorded node manager keys.
type pins struct {
	files    sshconfig.Files
	home     string
	uid, gid int
	owned    bool // uid and gid are known
}

func pinAlias(id model.HostID) string { return "khaos-h" + id.String() }

// owner is the user whose files khaos changes: under sudo, the one who ran it.
func (a *App) owner() (*user.User, error) {
	name := a.env("SUDO_USER")
	if name == "" {
		name = a.User()
	}
	u, err := a.LookupUser(name)
	if err != nil || u.HomeDir == "" {
		return nil, &errs.Error{What: "can't find the home folder of " + util.Printable(name), Cause: err}
	}
	return u, nil
}

func (a *App) pins() (*pins, error) {
	u, err := a.owner()
	if err != nil {
		return nil, err
	}
	p := &pins{home: u.HomeDir, files: sshconfig.Files{KnownHosts: filepath.Join(u.HomeDir, ".config", "khaos", "known_hosts")}}
	p.uid, p.gid, p.owned = ids(u)
	return p, nil
}

// options are what makes ssh check host id's node manager against its pinned key, and
// only that.
func (p *pins) options(id model.HostID) []string {
	return []string{
		"StrictHostKeyChecking=yes", "UserKnownHostsFile=" + p.files.KnownHosts, "GlobalKnownHostsFile=/dev/null",
		"HostKeyAlias=" + pinAlias(id), "CheckHostIP=no",
	}
}

// known: a key is recorded for host id.
func (p *pins) known(id model.HostID) bool {
	_, ok := p.files.Lookup(pinAlias(id))
	return ok
}

// unknown is the error for a host without a recorded key: nothing is sent.
func notPinned(id model.HostID, addr string) error {
	return &errs.Error{
		What: fmt.Sprintf("can't reach the node manager of host %s (nodemgr@%s)", id, addr),
		Why:  "khaos doesn't know its host key yet",
		Fix:  []string{"khaos host add " + id.String() + "   (or, from that host: khaos manager status --machine | khaos host import -)"},
	}
}

// record pins k for host id, after confirm (nil: no question); a different key already
// there only with replace.
func (a *App) record(p *pins, id model.HostID, k model.SSHKey, replace bool, confirm func() error) error {
	alias := pinAlias(id)
	old, had := p.files.Lookup(alias)
	if had && old == k.String() {
		a.UI.Logf("host %s: %s is already recorded", id, k.Fingerprint())
		return nil
	}
	oldFP := ""
	if had {
		if ok, err := model.ParseSSHKey(old); err == nil {
			oldFP = ok.Fingerprint()
		} else {
			oldFP = "a key khaos can't read"
		}
		if !replace {
			return &errs.Error{
				What: fmt.Sprintf("host %s has another key recorded", id),
				Why:  fmt.Sprintf("recorded: %s; now: %s", oldFP, k.Fingerprint()),
				Fix:  []string{fmt.Sprintf("if host %s was set up again (compare on it: khaos manager status): khaos host add %s --replace", id, id), "otherwise someone may be in between: don't"},
			}
		}
	}
	if confirm != nil {
		if err := confirm(); err != nil {
			return err
		}
	}
	if err := p.files.Pin(alias, k.String()); err != nil {
		return &errs.Error{What: "can't change " + p.files.KnownHosts, Why: err.Error(), Cause: err}
	}
	if a.Euid() == 0 && p.owned && p.uid != 0 {
		if err := sshconfig.Own(p.home, p.uid, p.gid, p.files.KnownHosts); err != nil {
			return &errs.Error{What: "can't give " + p.files.KnownHosts + " back to its user", Why: err.Error(), Cause: err}
		}
	}
	if had {
		a.UI.Logf("%s: host %s's node manager is %s now (was %s)", p.files.KnownHosts, id, k.Fingerprint(), oldFP)
	} else {
		a.UI.Logf("%s: host %s's node manager is %s", p.files.KnownHosts, id, k.Fingerprint())
	}
	return nil
}

var fingerprintRE = regexp.MustCompile(`\ASHA256:[A-Za-z0-9+/]{43}\z`)

func hostArg(c string, in *Input) (model.HostID, error) {
	id, err := model.ParseHostID(in.Args[0])
	if err != nil {
		return id, usage(c, in, fmt.Errorf("not a host id (1-254): '%s'", util.Printable(in.Args[0])))
	}
	return id, nil
}

// runHostAdd fetches host ID's node manager's key over the route khaos would take, shows
// its fingerprint, and records it once confirmed (or with --fingerprint, if it matches).
func runHostAdd(ctx context.Context, in *Input) error {
	a, g := in.App, in.Global
	id, err := hostArg("host add", in)
	if err != nil {
		return err
	}
	fp, given := in.Options["--fingerprint"]
	if given && !fingerprintRE.MatchString(fp) {
		return usage("host add", in, fmt.Errorf("--fingerprint: SHA256:… as ssh-keygen -l shows it, got '%s'", util.Printable(fp)))
	}
	if v, ok := in.Options["--via"]; ok {
		g.Via = v
	}
	if g.Hosts != "" {
		return usage("host add", in, errors.New("host add: the host is its ID, not -H"))
	}
	if err := a.checkGlobals(g); err != nil {
		return err
	}
	p, err := a.pins()
	if err != nil {
		return err
	}
	w, err := a.where(ctx, Globals{Hosts: id.String(), Via: g.Via}, "host add")
	if err != nil {
		return err
	}
	addr := w.addr(g, id)
	key, err := a.HostKey(ctx, ssh.Target{Host: id.String(), Addr: "nodemgr@" + addr}, a.jump(g, false, w.onHost), pinAlias(id))
	if err != nil {
		return err
	}
	k, err := model.ParseSSHKey(key)
	if err != nil {
		return &errs.Error{What: fmt.Sprintf("host %s's node manager showed a key khaos can't read", id), Cause: err}
	}
	confirm := func() error {
		if given {
			if fp != k.Fingerprint() {
				return &errs.Error{
					What: fmt.Sprintf("host %s's node manager (nodemgr@%s) has another key than the fingerprint given — nothing recorded", id, addr),
					Why:  "given: " + fp + "; it has: " + k.Fingerprint(),
				}
			}
			return nil
		}
		a.UI.Printf("host %s's node manager (nodemgr@%s): ssh-ed25519 key %s\n", id, addr, k.Fingerprint())
		answer, err := a.Ask("compare it with 'khaos manager status' on that host; record it? [y/N] ")
		if err != nil {
			return &errs.Error{What: "no terminal to confirm on", Fix: []string{fmt.Sprintf("khaos host add %s --fingerprint SHA256:…   (as 'khaos manager status' on that host shows it)", id)}, Cause: err}
		}
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			return &errs.Error{What: "not recorded"}
		}
		return nil
	}
	_, replace := in.Options["--replace"]
	return a.record(p, id, k, replace, confirm)
}

// runHostImport records what another host's 'khaos manager status --machine' says, read
// from a file (or stdin) the caller got over a channel they trust.
func runHostImport(_ context.Context, in *Input) error {
	a := in.App
	text, err := a.readArg(in.Args[0], true)
	if err != nil {
		return err
	}
	f := map[string]string{}
	for _, l := range strings.Split(text, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			f[k] = v
		}
	}
	bad := func(why string) error {
		return &errs.Error{What: "host import: " + why, Fix: []string{"give it what 'khaos manager status --machine' writes on that host"}}
	}
	id, err := model.ParseHostID(f["host"])
	if err != nil {
		return bad("no host=ID line")
	}
	k, err := model.ParseSSHKey(f["hostkey"])
	if err != nil {
		return bad("no hostkey=ssh-ed25519 … line")
	}
	if fp := f["fingerprint"]; fp != "" && fp != k.Fingerprint() {
		return bad("its fingerprint isn't its key's")
	}
	p, err := a.pins()
	if err != nil {
		return err
	}
	a.UI.Printf("host %s's node manager (%s): ssh-ed25519 key %s\n", id, util.Printable(or(f["address"], "no address given")), k.Fingerprint())
	_, replace := in.Options["--replace"]
	return a.record(p, id, k, replace, nil)
}

func runHostList(_ context.Context, in *Input) error {
	a := in.App
	p, err := a.pins()
	if err != nil {
		return err
	}
	var rows [][]string
	for _, e := range p.files.Entries() {
		n, ok := strings.CutPrefix(e[0], "khaos-h")
		if !ok {
			continue
		}
		fp := "a key khaos can't read"
		if k, err := model.ParseSSHKey(e[1]); err == nil {
			fp = k.Fingerprint()
		}
		rows = append(rows, []string{util.Printable(n), fp})
	}
	if rows == nil {
		a.UI.Printf("no node manager keys recorded (%s) — khaos host add ID\n", p.files.KnownHosts)
		return nil
	}
	return a.UI.Table([]string{"HOST", "FINGERPRINT"}, rows)
}

func runHostRemove(_ context.Context, in *Input) error {
	a := in.App
	id, err := hostArg("host remove", in)
	if err != nil {
		return err
	}
	p, err := a.pins()
	if err != nil {
		return err
	}
	if !p.known(id) {
		return &errs.Error{What: fmt.Sprintf("host %s: no key recorded", id)}
	}
	if err := p.files.Forget(pinAlias(id)); err != nil {
		return &errs.Error{What: "can't change " + p.files.KnownHosts, Why: err.Error(), Cause: err}
	}
	a.UI.Logf("%s: host %s's key removed — khaos reaches it no more until 'khaos host add %s'", p.files.KnownHosts, id, id)
	return nil
}
