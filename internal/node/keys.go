package node

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/util"
)

// KeysChange is what 'node keys' does to a node's login keys.
type KeysChange struct {
	Keys   []string // model.ParseKeys's; none with Clear
	From   string   // model.ParseFrom's: from="..." on each new key; "" for none
	Append bool     // add them to the ones there; else replace those
	Clear  bool     // remove every key: nobody can log in
}

// Keys changes a node's login keys; sshd reads them at once. The node may be gone: its
// keys are still there (and 'node add' keeps them).
func (n *Nodes) Keys(ctx context.Context, name model.NodeName, k KeysChange) error {
	user, err := n.keysUser(ctx, name)
	if err != nil {
		return err
	}
	file := filepath.Join(n.dir(name.String()), "authorized_keys", user)
	if k.Clear {
		if err := n.writeKeys(name, user, nil, false); err != nil {
			return n.cantWrite(file, err)
		}
		n.UI.Logf("%s: all keys removed for %s — nobody can log in", name, user)
		return nil
	}
	if err := n.WriteKeys(name, user, k); err != nil {
		return n.cantWrite(file, err)
	}
	b, _ := store.Read(file)
	n.UI.Logf("%s: %d key(s) for %s (active immediately)", name, keyCount(string(b)), user)
	return nil
}

func (n *Nodes) cantWrite(file string, err error) error {
	return &errs.Error{What: "can't write " + file, Why: util.Printable(err.Error()), Cause: err}
}

// keysUser is the node's login user: its label, or with the container gone, its key file's.
func (n *Nodes) keysUser(ctx context.Context, name model.NodeName) (string, error) {
	c, err := n.Docker.Container(ctx, name.String())
	switch {
	case err == nil && c.Labels[model.LabelNode] == "":
		return "", &errs.Error{What: "'" + name.String() + "' wasn't created by khaos; not touching it"}
	case err == nil:
		u, err := model.ParseUserName(c.Labels[model.LabelSSHUser])
		if err != nil {
			return "", &errs.Error{What: name.String() + ": its login user can't be read", Why: util.Printable(err.Error())}
		}
		return u.String(), nil
	case !errors.Is(err, docker.ErrNotFound):
		return "", docker.Explain("can't look at "+name.String(), err)
	}
	if u := n.keyFiles(name); u != nil {
		return u[0], nil
	}
	return "", &errs.Error{What: "unknown node '" + name.String() + "'"}
}

// keyFiles are the users with a key file in the node's authorized_keys, sorted.
func (n *Nodes) keyFiles(name model.NodeName) []string {
	entries, err := os.ReadDir(filepath.Join(n.dir(name.String()), "authorized_keys"))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if _, err := model.ParseUserName(e.Name()); err == nil && e.Type().IsRegular() {
			out = append(out, e.Name())
		}
	}
	return out
}

// WriteKeys writes k's keys into the key file of name's user: each with from="k.From",
// after those there with k.Append. The node manager's too ('manager start').
func (n *Nodes) WriteKeys(name model.NodeName, user string, k KeysChange) error {
	lines := make([]string, len(k.Keys))
	for i, key := range k.Keys {
		lines[i] = key
		if k.From != "" {
			lines[i] = fmt.Sprintf("from=\"%s\" %s", k.From, key)
		}
	}
	return n.writeKeys(name, user, lines, k.Append)
}

// writeKeys writes the node's key file for user (0644: sshd reads it as the user, in the
// node, from a read-only mount): lines, after those there with append; each once, in
// order.
func (n *Nodes) writeKeys(name model.NodeName, user string, lines []string, appendTo bool) error {
	dir := filepath.Join(n.dir(name.String()), "authorized_keys")
	for _, d := range []string{n.StateDir, filepath.Dir(n.dir(name.String())), n.dir(name.String()), dir} {
		if err := publicDir(d); err != nil {
			return err
		}
	}
	file := filepath.Join(dir, user)
	var all []string
	if appendTo {
		b, err := store.Read(file)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		all = strings.Split(string(b), "\n")
	}
	var out []string
	for _, l := range append(all, lines...) {
		if strings.TrimSpace(l) != "" && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	text := strings.Join(out, "\n")
	if text != "" {
		text += "\n"
	}
	return store.Write(file, []byte(text), 0o644)
}

// publicDir makes path a folder others may read (0755) if it's missing; a symlink, or
// anything but a folder, is refused.
func publicDir(path string) error {
	// #nosec G301 -- sshd in the node reads the keys from a read-only mount
	if err := os.Mkdir(path, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	st, err := os.Lstat(path)
	switch {
	case err != nil:
		return err
	case !st.IsDir():
		return fmt.Errorf("%s isn't a folder (a symlink?)", path)
	}
	return os.Chmod(path, 0o755) // #nosec G302 -- as above
}

func isDir(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.IsDir()
}
