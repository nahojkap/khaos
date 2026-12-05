package manager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/ui"
	"github.com/nahojkap/khaos/internal/util"
	"github.com/nahojkap/khaos/internal/version"
)

// Name is the node manager's container, its host name and its login user.
const Name = "nodemgr"

// LogName is the audit log of the commands it ran, in $STATE_DIR (gate.LogName).
const LogName = "khaos-nodemgr.log"

// Binary is khaos in the node manager.
const Binary = "/usr/local/bin/khaos"

// Manager is the host's node manager, with what it needs of the host.
type Manager struct {
	// Release is the image a release build of khaos runs, when khaos.conf names another
	// (NODE_MGR_IMAGE: development); "" otherwise. Status says so.
	Release    string
	StateDir   string
	Host       model.HostID
	CtrlNet    string // CTRL_NET: the controller network
	CtrlPrefix string // CTRL_PREFIX: it's at CtrlPrefix.ID.4
	Domain     string // DNS_DOMAIN
	Image      string // NODE_MGR_IMAGE
	// Conf is khaos.conf's real path on the host: mounted read-only, and its label.
	Conf     string
	Roots    []string       // MOUNT_ROOTS
	Peers    []model.HostID // the WireGuard peers, for status
	Interval int            // SYNC_INTERVAL, for status
	Version  string         // this khaos's: the node manager's image must be the same
	Docker   docker.Engine
	UI       ui.UI
	Color    bool // status marks in colour (stdout is a terminal)
	// WriteKeys writes its login keys, each with from="from" ("": none), in place of
	// those there (node.Nodes.WriteKeys).
	WriteKeys func(keys []string, from string) error
	// RefreshDNS writes the DNS records again; WaitDNS waits until a container resolves
	// its own name (node.Nodes.WaitDNS).
	RefreshDNS func(ctx context.Context)
	WaitDNS    func(ctx context.Context, name, fqdn string)
	// Info shows it, as 'node info nodemgr' does.
	Info  func(ctx context.Context) error
	Now   func() time.Time
	Sleep func(time.Duration)
}

// IP is its address: always .4.
func (m *Manager) IP() string { return fmt.Sprintf("%s.%s.4", m.CtrlPrefix, m.Host) }

func (m *Manager) dir(parts ...string) string {
	return filepath.Join(append([]string{m.StateDir, "nodes", Name}, parts...)...)
}

// StartSpec is what 'manager start' was given.
type StartSpec struct {
	Keys  []string // model.ParseKeys's: its login keys from now on; none keeps those there
	From  string   // model.ParseFrom's, on each new key; "" for none
	Image string   // "": NODE_MGR_IMAGE
}

// Start (re)creates the node manager. Everything is checked before the old one goes.
func (m *Manager) Start(ctx context.Context, s StartSpec) error {
	image := s.Image
	if image == "" {
		image = m.Image
	}
	if st, err := os.Stat(m.Conf); err != nil || !st.Mode().IsRegular() {
		return &errs.Error{What: "the node manager needs " + m.Conf + ": it reads this host's settings there"}
	}
	if err := m.Docker.Network(ctx, m.CtrlNet); errors.Is(err, docker.ErrNotFound) {
		return &errs.Error{What: "network '" + m.CtrlNet + "' missing", Fix: []string{"on the host: sudo khaos-setup.sh up"}}
	} else if err != nil {
		return docker.Explain("can't look at network "+m.CtrlNet, err)
	}
	img, err := docker.Ensure(ctx, m.Docker, image, m.UI.Logf)
	if errors.Is(err, docker.ErrNotFound) {
		return &errs.Error{What: "image '" + image + "' not found", Fix: version.ImageFix(image, "NODE_MGR_IMAGE (or --image)", "build it: make images")}
	} else if err != nil {
		return docker.Explain("can't look at image "+image, err)
	}
	if v := img.Labels[model.LabelImageVersion]; v != m.Version {
		return &errs.Error{
			What: fmt.Sprintf("image '%s' is khaos %s, not this khaos's %s: this khaos couldn't use it", image, util.Printable(or(v, "(no version)")), m.Version),
			Fix:  version.ImageFix("", "NODE_MGR_IMAGE (or --image)", "build both from one checkout: make images"),
		}
	}
	roots, err := m.roots(ctx)
	if err != nil {
		return err
	}
	keyFile := m.dir("authorized_keys", Name)
	if len(s.Keys) == 0 {
		if b, err := store.Read(keyFile); err != nil || strings.TrimSpace(string(b)) == "" {
			return &errs.Error{
				What: "no SSH keys given",
				Why:  "they're the keys of the people and controllers allowed to manage this host's nodes",
				Fix:  []string{"sudo khaos manager start --key-file KEY.pub (or --key, --github)"},
			}
		}
	}

	if err := m.removeOld(ctx); err != nil {
		return err
	}
	if len(s.Keys) > 0 {
		if err := m.WriteKeys(s.Keys, s.From); err != nil {
			return cantWrite(keyFile, err)
		}
	} else {
		m.UI.Logf("keeping its keys")
	}
	if err := m.dirs(); err != nil {
		return err
	}
	labels := map[string]string{model.LabelNode: model.KindManager, model.LabelSSHUser: Name, model.LabelConf: m.Conf}
	if len(m.Roots) > 0 {
		labels[model.LabelMountRoots] = strings.Join(m.Roots, ",")
	}
	host := m.Host.String()
	m.UI.Logf("starting node manager at %s", m.IP())
	err = m.Docker.Run(ctx, docker.Spec{
		Name: Name, Hostname: Name, Image: image, Restart: "unless-stopped",
		Network: m.CtrlNet, IP: m.IP(), DNS: []string{m.CtrlPrefix + "." + host + ".2"},
		DNSSearch: []string{"ctl.h" + host + "." + m.Domain, "h" + host + "." + m.Domain, m.Domain},
		Labels:    labels,
		Env:       []string{"SSH_USER=" + Name, "SSH_SUDO=0"},
		Mounts: append([]docker.Mount{
			{Source: "/var/run/docker.sock", Target: "/var/run/docker.sock"},
			{Source: m.StateDir, Target: m.StateDir},
			{Source: m.Conf, Target: "/opt/khaos/khaos.conf", ReadOnly: true},
			{Source: m.dir("hostkeys"), Target: "/etc/ssh/keys"},
			{Source: m.dir("authorized_keys"), Target: "/etc/ssh/authorized_keys", ReadOnly: true},
			{Source: filepath.Join(m.StateDir, "sync"), Target: "/etc/ssh/sync_keys", ReadOnly: true},
		}, roots...),
	})
	if err != nil {
		return docker.Explain("can't start the node manager", err)
	}
	if len(m.Roots) > 0 {
		m.UI.Logf("host folders for --mount (read-only in the manager): %s", strings.Join(m.Roots, " "))
	}
	// its host key, made as it starts: 'node info' shows it
	pub := m.dir("hostkeys", "ssh_host_ed25519_key.pub")
	for range 30 {
		if _, err := os.Stat(pub); err == nil {
			break
		}
		m.Sleep(500 * time.Millisecond)
	}
	m.RefreshDNS(ctx)
	m.WaitDNS(ctx, Name, Name+".ctl.h"+host+"."+m.Domain)
	m.UI.Printf("\n")
	if err := m.Info(ctx); err != nil {
		return err
	}
	m.UI.Printf("\n")
	if k, err := m.HostKey(); err == nil {
		m.UI.Logf("its host key: %s — on a client: khaos host add %s (compare it), or: khaos manager status --machine | khaos host import -", k.Fingerprint(), host)
	}
	m.UI.Logf("from any controller:  khaos -H %s node list", host)
	return nil
}

// removeOld removes the node manager there is; a container of its name that isn't the
// node manager stays, and it's an error.
func (m *Manager) removeOld(ctx context.Context) error {
	c, err := m.Docker.Container(ctx, Name)
	switch {
	case errors.Is(err, docker.ErrNotFound):
		return nil
	case err != nil:
		return docker.Explain("can't look at "+Name, err)
	case c.Labels[model.LabelNode] != model.KindManager:
		return &errs.Error{What: "a container named " + Name + " exists and isn't the node manager; not touching it"}
	}
	m.UI.Logf("replacing the running %s", Name)
	if err := m.Docker.Remove(ctx, Name, false); err != nil {
		return docker.Explain("can't remove the old node manager", err)
	}
	return nil
}

// dirs makes the folders it mounts: its host keys (root's), and the sync keys (public:
// sshd reads them as nodemgr).
func (m *Manager) dirs() error {
	hk := m.dir("hostkeys")
	if err := os.MkdirAll(hk, 0o700); err != nil {
		return cantWrite(hk, err)
	}
	if err := os.Chmod(hk, 0o700); err != nil { // #nosec G302 -- a folder, root's only
		return cantWrite(hk, err)
	}
	sync := filepath.Join(m.StateDir, "sync")
	// #nosec G301 -- the other hosts' public sync keys: sshd reads them as nodemgr
	if err := os.MkdirAll(sync, 0o755); err != nil {
		return cantWrite(sync, err)
	}
	if err := os.Chmod(sync, 0o755); err != nil { // #nosec G302 -- as above
		return cantWrite(sync, err)
	}
	keys := filepath.Join(sync, "authorized_keys")
	st, err := os.Lstat(keys)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		err = store.Write(keys, nil, 0o644)
	case err == nil && !st.Mode().IsRegular():
		err = fmt.Errorf("%s isn't a file (a symlink?)", keys)
	case err == nil:
		err = os.Chmod(keys, 0o644) // #nosec G302 -- as above
	}
	if err != nil {
		return cantWrite(keys, err)
	}
	return nil
}

// Stop removes the node manager; its keys and host key stay.
func (m *Manager) Stop(ctx context.Context) error {
	c, err := m.Docker.Container(ctx, Name)
	switch {
	case errors.Is(err, docker.ErrNotFound):
		m.UI.Warnf("node manager isn't running")
		return nil
	case err != nil:
		return docker.Explain("can't look at "+Name, err)
	case c.Labels[model.LabelNode] != model.KindManager:
		return &errs.Error{What: Name + " isn't the node manager; not touching it"}
	}
	if err := m.Docker.Remove(ctx, Name, false); err != nil {
		return docker.Explain("can't remove the node manager", err)
	}
	m.UI.Logf("node manager stopped (keys kept; 'manager start' brings it back)")
	m.RefreshDNS(ctx)
	return nil
}

// Logs shows the last n lines of the audit log: what the node manager was asked to run,
// by whom, and what it refused.
func (m *Manager) Logs(n int) error {
	path := filepath.Join(m.StateDir, LogName)
	lines, err := tail(path, n)
	if errors.Is(err, fs.ErrNotExist) {
		return &errs.Error{What: "no audit log yet (" + path + ")"}
	} else if err != nil {
		return &errs.Error{What: "can't read " + path, Why: util.Printable(err.Error()), Cause: err}
	}
	for _, l := range lines {
		m.UI.Printf("%s\n", util.Printable(l))
	}
	return nil
}

// tail is the last n lines of a file, read from its end.
func tail(path string, n int) ([]string, error) {
	f, err := os.Open(path) // #nosec G304 -- the audit log, in $STATE_DIR
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s isn't a file", path)
	}
	const chunk = 64 << 10
	var buf []byte
	end := st.Size()
	for end > 0 && bytes.Count(bytes.TrimSuffix(buf, []byte("\n")), []byte("\n")) < n {
		start := max(end-chunk, 0)
		b := make([]byte, end-start)
		if _, err := f.ReadAt(b, start); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		buf, end = append(b, buf...), start
	}
	text := strings.TrimSuffix(string(buf), "\n")
	if text == "" || n == 0 {
		return nil, nil
	}
	lines := strings.Split(text, "\n")
	return lines[max(len(lines)-n, 0):], nil
}

func cantWrite(path string, err error) error {
	return &errs.Error{What: "can't write " + path, Why: util.Printable(err.Error()), Cause: err}
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
