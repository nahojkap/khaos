package trust

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/util"
)

// file is one of a member's rendered files.
type file struct{ name, body string }

// fileNames are the rendered files besides the user's.
var fileNames = []string{"known_hosts", "ssh_config", "peers"}

// files are me's rendered files, in order, from all of g's members (me among them).
// khaos-nodes.sh's trust_files writes the same bytes, until node add is ported.
func (t *Trust) files(g string, me *member, all []*member) ([]file, error) {
	if slices.Contains(fileNames, me.User) {
		return nil, fmt.Errorf("its user %s has the name of one of the trust files", me.User)
	}
	head := "# khaos trust group " + g + " — written by the node manager (trust-group apply); changes here are overwritten"
	keys, hosts, conf, peers := []string{head}, []string{head}, []string{head}, []string{head}
	for _, m := range all {
		if m.id() == me.id() {
			continue
		}
		// it accepts the trust keys of those who reach it: everyone, if it's a member
		if !me.Lead && !m.Key.IsZero() {
			keys = append(keys, fmt.Sprintf(`from="%s.%s.0/24",restrict,command="herdr-core connect" %s khaos-trust:%s`,
				t.Prefix, m.Host, m.Key, m.id()))
		}
		// it reaches the members (a lead too), never a lead
		if !m.Lead && !m.HostKey.IsZero() {
			fq := m.id() + "." + t.Domain
			hosts = append(hosts, fq+" "+m.HostKey.String())
			conf = append(conf, "Host "+m.id(), "  HostName "+fq, "  User "+m.User, "  HostKeyAlias "+fq,
				"  IdentityFile ~/.ssh/khaos_trust_ed25519", "  IdentitiesOnly yes",
				"  GlobalKnownHostsFile /etc/ssh/trust/known_hosts", "  UserKnownHostsFile /dev/null",
				"  StrictHostKeyChecking yes", "  BatchMode yes", "  ConnectTimeout 5")
			peers = append(peers, m.id())
		}
	}
	body := func(lines []string) string { return strings.Join(lines, "\n") + "\n" }
	return []file{
		{me.User, body(keys)}, {"known_hosts", body(hosts)}, {"ssh_config", body(conf)}, {"peers", body(peers)},
	}, nil
}

// render writes me's files where they differ (0644, each replaced in one step) and
// deletes anything else in its folder. With check, it only says whether any differ.
func (t *Trust) render(g string, me *member, all []*member, check bool) (stale bool, err error) {
	files, err := t.files(g, me, all)
	if err != nil {
		return true, err
	}
	dir := filepath.Join(t.nodeDir(me.Name), "trust")
	if !check {
		if err := t.mkdir(me.Name); err != nil {
			return true, err
		}
	}
	for _, f := range files {
		have, err := store.Read(filepath.Join(dir, f.name))
		if err == nil && string(have) == f.body {
			continue
		}
		stale = true
		if !check {
			if err := store.Write(filepath.Join(dir, f.name), []byte(f.body), 0o644); err != nil {
				return true, err
			}
		}
	}
	// what isn't rendered: a renamed user's file, a temporary file left behind
	extra, err := t.extra(dir, files)
	if err != nil {
		return true, err
	}
	for _, x := range extra {
		stale = true
		if !check {
			if err := os.RemoveAll(filepath.Join(dir, x)); err != nil {
				return true, err
			}
		}
	}
	return stale, nil
}

// extra are the names in dir that aren't files; none if dir is missing.
func (t *Trust) extra(dir string, files []file) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !slices.ContainsFunc(files, func(f file) bool { return f.name == e.Name() }) {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// mkdir makes the node's folder and its trust folder if they're missing, 0755 (the node
// reads them); a symlink is refused.
func (t *Trust) mkdir(name string) error {
	for _, d := range []string{t.nodeDir(name), filepath.Join(t.nodeDir(name), "trust")} {
		// #nosec G301 -- the node reads its trust files: the mount is read-only, root's
		if err := os.Mkdir(d, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		st, err := os.Lstat(d)
		switch {
		case err != nil:
			return err
		case !st.IsDir(): // a symlink too
			return fmt.Errorf("%s isn't a folder", d)
		}
		if err := os.Chmod(d, 0o755); err != nil { // #nosec G302 -- as above
			return err
		}
	}
	return nil
}

// empty deletes what's in the node's trust folder: it accepts and reaches nobody.
func (t *Trust) empty(n model.NodeName) error {
	if n == (model.NodeName{}) {
		return nil // not a node's name: it has no folder of ours
	}
	dir := filepath.Join(t.nodeDir(n.String()), "trust")
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return nil // nothing there, or nothing of ours
	}
	extra, err := t.extra(dir, nil)
	if err != nil {
		return err
	}
	for _, x := range extra {
		if err := os.RemoveAll(filepath.Join(dir, x)); err != nil {
			return err
		}
	}
	return nil
}

// apply renders every local member's files of g. The caller holds the lock. A member
// that can't be read, or whose files can't be written, is said and left out; the error
// names them.
func (t *Trust) apply(ctx context.Context, g string) error {
	all, bad, err := t.members(ctx, g, nil)
	if err != nil {
		return err
	}
	var failed []string
	for _, b := range bad {
		failed = append(failed, b.name)
		t.UI.Warnf("%s — left out of trust group %s", b, g)
		if err := t.empty(b.node); err != nil {
			t.UI.Warnf("%s: its trust files can't be deleted (%s)", b.name, util.Printable(err.Error()))
		}
	}
	for _, m := range all {
		if m.node == nil {
			continue
		}
		if _, err := t.render(g, m, all, false); err != nil {
			failed = append(failed, m.Name)
			t.UI.Warnf("%s: its trust files can't be written (%s)", m.Name, util.Printable(err.Error()))
		}
	}
	if failed != nil {
		return fmt.Errorf("trust group %s: not every member's files are current: %s", g, strings.Join(failed, ", "))
	}
	return nil
}
