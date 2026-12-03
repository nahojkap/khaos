package proxy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/ssh"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/ui"
	"github.com/nahojkap/khaos/internal/util"
)

// Proxy is a host's proxy domain lists, with the outside world they need.
type Proxy struct {
	StateDir   string
	Host       model.HostID
	CtrlPrefix string         // CTRL_PREFIX: a host's node manager is at CtrlPrefix.ID.4
	Peers      []model.HostID // the WireGuard peers: the hosts the global list is synced with
	Interval   int            // SYNC_INTERVAL, in seconds: for the messages
	Container  string         // the proxy's container
	Docker     docker.Engine
	UI         ui.UI
	Now        func() time.Time
	// SSH sends a command to another host's node manager: ssh.Runner.Run.
	SSH func(ctx context.Context, c ssh.Call) error
	// Settings are for proxy start only.
	Settings Settings
}

// The files, in $STATE_DIR/proxy (mounted read-only in the proxy at /etc/squid/allow).
const (
	listFile  = "allowed-domains" // the effective list: what the proxy reads
	stateFile = "domains.state"   // the global list's state, synced between hosts
	localFile = "local-domains"   // this host only
)

func (p *Proxy) dir() string             { return filepath.Join(p.StateDir, "proxy") }
func (p *Proxy) path(name string) string { return filepath.Join(p.dir(), name) }

// lists are what the files hold.
type lists struct {
	state []Change // merged
	local []string // its lines that aren't blank, as they are
	// the files as they were, to go back to
	stateText, localText string
}

// files makes the folder and the files if they're missing: the folder 0755, the files
// 0644 (the proxy reads them). A symlink is refused.
func (p *Proxy) files() error {
	// #nosec G302 -- as khaos-nodes.sh's proxy start, which keeps this until it's ported
	if err := os.Chmod(p.StateDir, 0o755); err != nil {
		return err
	}
	// #nosec G301 -- the proxy reads it
	if err := os.Mkdir(p.dir(), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if err := regular(p.dir(), true); err != nil {
		return err
	}
	if err := os.Chmod(p.dir(), 0o755); err != nil { // #nosec G302 -- as above
		return err
	}
	for _, f := range []string{listFile, stateFile, localFile} {
		path := p.path(f)
		err := regular(path, false)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			err = store.Write(path, nil, 0o644)
		case err == nil:
			err = os.Chmod(path, 0o644) // #nosec G302 -- the proxy reads it
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// regular checks that path is a folder (dir) or a file, not a symlink.
func regular(path string, dir bool) error {
	st, err := os.Lstat(path)
	switch {
	case err != nil:
		return err
	case dir && !st.IsDir(), !dir && !st.Mode().IsRegular():
		return fmt.Errorf("%s: not a regular file or folder (a symlink?)", path)
	}
	return nil
}

// unusable is the error for a proxy folder that can't be used.
func (p *Proxy) unusable(err error) error {
	return &errs.Error{
		What:  "can't use " + p.dir(),
		Why:   util.Printable(err.Error()),
		Fix:   []string{"check it on the host: a folder, root's, its files not symlinks"},
		Cause: err,
	}
}

// lock makes the files if they're missing and takes their lock.
func (p *Proxy) lock() (*store.Lock, error) {
	if err := p.files(); err != nil {
		return nil, p.unusable(err)
	}
	l, err := store.Acquire(p.path(".lock"))
	if err != nil {
		return nil, p.unusable(err)
	}
	return l, nil
}

// read reads the state and the local list.
func (p *Proxy) read() (*lists, error) {
	s, err := store.Read(p.path(stateFile))
	if err != nil {
		return nil, p.unusable(err)
	}
	l, err := store.Read(p.path(localFile))
	if err != nil {
		return nil, p.unusable(err)
	}
	out := &lists{state: Merge(ParseState(string(s), "")), stateText: string(s), localText: string(l)}
	out.local = localLines(string(l))
	return out, nil
}

func localLines(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

func lines(ls []string) string {
	var b strings.Builder
	for _, l := range ls {
		b.WriteString(l + "\n")
	}
	return b.String()
}

// effective is the list the proxy should read now.
func (l *lists) effective() []string { return Effective(Global(l.state), l.local) }

// write writes the state and the local list, as they are now.
func (p *Proxy) write(l *lists) error {
	if err := store.Write(p.path(stateFile), []byte(Format(l.state)), 0o644); err != nil {
		return err
	}
	return store.Write(p.path(localFile), []byte(lines(l.local)), 0o644)
}

// apply writes the effective list where it differs, and has a running proxy read it. If
// the proxy rejects it, the files go back to what was before (was), and it's an error.
// The caller holds the lock and has written l.
func (p *Proxy) apply(ctx context.Context, l, was *lists) error {
	want := lines(l.effective())
	have, err := store.Read(p.path(listFile))
	if err == nil && string(have) == want {
		return nil
	}
	if err := store.Write(p.path(listFile), []byte(want), 0o644); err != nil {
		return p.unusable(err)
	}
	if err := p.reload(ctx); err == nil {
		return nil
	}
	p.UI.Warnf("the proxy rejected the new list — restoring the previous one")
	restore := []struct{ file, text string }{
		{stateFile, was.stateText}, {localFile, was.localText}, {listFile, lines(was.effective())},
	}
	for _, r := range restore {
		if err := store.Write(p.path(r.file), []byte(r.text), 0o644); err != nil {
			return p.unusable(err)
		}
	}
	_ = p.reload(ctx)
	return &errs.Error{What: "list not changed", Why: "the proxy rejected it", Fix: []string{"its log: proxy logs"}}
}

// running is the proxy's container if it runs; its mode is PROXY_MODE in its environment.
func (p *Proxy) running(ctx context.Context) (c docker.Container, up bool) {
	c, err := p.Docker.Container(ctx, p.Container)
	if err != nil || c.Labels[model.LabelNode] != model.KindProxy {
		return docker.Container{}, false
	}
	return c, c.State == "running"
}

// reload has a running proxy check the list and read it.
func (p *Proxy) reload(ctx context.Context) error {
	if _, up := p.running(ctx); !up {
		p.UI.Logf("proxy not running on this host — the list is used when it starts")
		return nil
	}
	for _, verb := range []string{"parse", "reconfigure"} {
		code, err := p.Docker.Exec(ctx, p.Container, docker.Exec{Argv: []string{"squid", "-k", verb, "-f", "/etc/squid/squid.conf"}})
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("squid -k %s: exit %d", verb, code)
		}
	}
	return nil
}
