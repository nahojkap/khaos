package sshconfig

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1" // #nosec G505 -- known_hosts hashes names with HMAC-SHA1; read, not made
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/nahojkap/khaos/internal/model"
)

// Files are the user's ssh files.
type Files struct {
	Config     string // ~/.ssh/config
	KnownHosts string // ~/.ssh/known_hosts
}

// Entry is a node's entry.
type Entry struct {
	Node, Host string   // the node and its host's ID: the markers'
	Role       string   // model.KindKhaos, …: the comments
	Short      string   // the Host name: web.h1
	HostName   string   // where ssh connects: its DNS name (a controller: its address)
	User       string   // its login user
	Jump       string   // ProxyJump, [user@]host[:port]; "" for none
	PubPort    string   // its SSH published on this port of its host: a bastion
	Names      []string // its known_hosts names: short, DNS name, address
	HostKey    string   // "TYPE BASE64"
}

// marker is the line before (">>>") or after ("<<<") a node's block. "khaos-nodes" is
// the name the blocks have had from the start: users' files have them.
func marker(side, node, host string) string {
	return fmt.Sprintf("# %s khaos-nodes: %s on host %s", side, node, host)
}

const namesLine = "# known_hosts names: "

// Snippet is the ~/.ssh/config entry for a node. Its comments say how this kind of node
// is reached. Without a jump, never a placeholder ProxyJump: ssh would try to use it.
func Snippet(role, short, hostname, user, jump, pubport string) string {
	from := "The host's controller (ctl) reaches it directly"
	switch role {
	case model.KindController:
		from = "Its host and other hosts' controllers reach it directly (a fixed address)"
	case model.KindManager:
		from = "The host's controller (and other hosts') reaches it directly"
	}
	s := fmt.Sprintf("Host %s\n  HostName %s\n  User %s\n", short, hostname, user)
	switch {
	case pubport != "":
		return s + fmt.Sprintf("  # %s. It publishes SSH on port %s of its host\n  # (it's a bastion): from outside, connect to that port, no jump.\n", from, pubport)
	case jump != "":
		return s + fmt.Sprintf("  # %s; this jump through the bastion is for outside\n  ProxyJump %s\n", from, jump)
	}
	return s + fmt.Sprintf("  # %s. From outside khaos, set KHAOS_JUMP\n"+
		"  # (your bastion controller) where you run khaos --ssh-config\n"+
		"  # (under sudo: --preserve-env=KHAOS_JUMP), or add a ProxyJump line yourself.\n", from)
}

// JumpName is a jump host's known_hosts name: HOST, or [HOST]:PORT.
func JumpName(jump string) string {
	hp := jump
	if i := strings.IndexByte(hp, '@'); i >= 0 {
		hp = hp[i+1:]
	}
	h, port, ok := strings.Cut(hp, ":")
	if !ok || port == "22" {
		return h
	}
	return "[" + h + "]:" + port
}

// Add puts e's block in the config, in place of any it had, and its key in known_hosts
// for its names (dropping every other key for them: Docker reuses addresses). The
// names its old block had are dropped from known_hosts too.
func (f Files) Add(e Entry) error {
	old, err := f.dropBlock(e.Node, e.Host)
	if err != nil {
		return err
	}
	if err := f.Forget(append(old, e.Names...)...); err != nil {
		return err
	}
	if err := appendTo(f.KnownHosts, strings.Join(e.Names, ",")+" "+e.HostKey+"\n"); err != nil {
		return err
	}
	block := marker(">>>", e.Node, e.Host) + "\n" +
		"# managed by khaos --ssh-config — removing " + e.Node + " with --ssh-config removes it\n" +
		namesLine + strings.Join(e.Names, ",") + "\n" +
		Snippet(e.Role, e.Short, e.HostName, e.User, e.Jump, e.PubPort) +
		marker("<<<", e.Node, e.Host) + "\n"
	if err := appendTo(f.Config, block); err != nil {
		return err
	}
	return os.Chmod(f.Config, 0o600)
}

// Pin records key ("TYPE BASE64") for name in known_hosts, in place of any other.
func (f Files) Pin(name, key string) error {
	if err := f.Forget(name); err != nil {
		return err
	}
	return appendTo(f.KnownHosts, name+" "+key+"\n")
}

// Remove takes the node's block out of the config, and its names' keys (and those of
// also, names it may have without a block) out of known_hosts. False if it had no block.
func (f Files) Remove(node, host string, also ...string) (bool, error) {
	old, err := f.dropBlock(node, host)
	if err != nil {
		return false, err
	}
	if old != nil {
		if err := os.Chmod(f.Config, 0o600); err != nil {
			return true, err
		}
	}
	return old != nil, f.Forget(append(old, also...)...)
}

// dropBlock takes the node's block out of the config; the known_hosts names it had (an
// empty, non-nil list for a block without them; nil for no block).
func (f Files) dropBlock(node, host string) ([]string, error) {
	text, err := read(f.Config)
	if err != nil || text == "" {
		return nil, err
	}
	begin, end := marker(">>>", node, host), marker("<<<", node, host)
	var out strings.Builder
	var names []string
	in, found := false, false
	for _, l := range strings.SplitAfter(text, "\n") {
		line := strings.TrimSuffix(l, "\n")
		switch {
		case !in && line == begin:
			in, found = true, true
		case in && line == end:
			in = false
		case in && strings.HasPrefix(line, namesLine):
			for _, n := range strings.Split(strings.TrimPrefix(line, namesLine), ",") {
				if n != "" {
					names = append(names, n)
				}
			}
		case !in:
			out.WriteString(l)
		}
	}
	if !found {
		return nil, nil
	}
	if names == nil {
		names = []string{}
	}
	return names, write(f.Config, out.String())
}

// Forget drops every known_hosts line for these names, hashed ones too; a line that has
// other names as well loses only these.
func (f Files) Forget(names ...string) error {
	text, err := read(f.KnownHosts)
	if err != nil || text == "" {
		return err
	}
	var out strings.Builder
	changed := false
	for _, l := range strings.SplitAfter(text, "\n") {
		kept, ok := forget(l, names)
		changed = changed || !ok
		out.WriteString(kept)
	}
	if !changed {
		return nil
	}
	return write(f.KnownHosts, out.String())
}

// forget is the line without names; false if it changed.
func forget(l string, names []string) (string, bool) {
	fields := strings.Fields(l)
	if len(fields) < 3 || strings.HasPrefix(fields[0], "#") || strings.HasPrefix(fields[0], "@") {
		return l, true // a comment, a marker line (@cert-authority, @revoked): not ours
	}
	hosts := strings.Split(fields[0], ",")
	keep := slices.DeleteFunc(slices.Clone(hosts), func(h string) bool {
		return slices.ContainsFunc(names, func(n string) bool { return n != "" && matches(h, n) })
	})
	switch {
	case len(keep) == len(hosts):
		return l, true
	case len(keep) == 0:
		return "", false
	}
	return strings.Join(keep, ",") + l[len(fields[0]):], false
}

// matches: the known_hosts host field h is name, plainly or hashed (|1|SALT|HASH).
func matches(h, name string) bool {
	rest, ok := strings.CutPrefix(h, "|1|")
	if !ok {
		return h == name
	}
	s, hash, ok := strings.Cut(rest, "|")
	salt, err1 := base64.StdEncoding.DecodeString(s)
	want, err2 := base64.StdEncoding.DecodeString(hash)
	if !ok || err1 != nil || err2 != nil {
		return false
	}
	m := hmac.New(sha1.New, salt)
	m.Write([]byte(name))
	return hmac.Equal(m.Sum(nil), want)
}

// Known says whether known_hosts has a key for name.
func (f Files) Known(name string) bool {
	text, _ := read(f.KnownHosts)
	for _, l := range strings.Split(text, "\n") {
		if _, ok := forget(l, []string{name}); !ok {
			return true
		}
	}
	return false
}

// Entries are known_hosts' plain (not hashed) names and their keys ("TYPE BASE64"), in
// the file's order; a line with several names gives each.
func (f Files) Entries() [][2]string {
	text, _ := read(f.KnownHosts)
	var out [][2]string
	for _, l := range strings.Split(text, "\n") {
		fields := strings.Fields(l)
		if len(fields) < 3 || strings.HasPrefix(fields[0], "#") || strings.HasPrefix(fields[0], "@") {
			continue
		}
		for _, h := range strings.Split(fields[0], ",") {
			if !strings.HasPrefix(h, "|") {
				out = append(out, [2]string{h, fields[1] + " " + fields[2]})
			}
		}
	}
	return out
}

// Lookup is the key known_hosts has for a plain name.
func (f Files) Lookup(name string) (string, bool) {
	for _, e := range f.Entries() {
		if e[0] == name {
			return e[1], true
		}
	}
	return "", false
}

// read is a file's text; "" if it isn't there.
func read(path string) (string, error) {
	b, err := os.ReadFile(path) // #nosec G304 -- the user's own ssh files
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

// write replaces a file's text in place: it keeps its owner, mode and any symlink, as the
// user has them.
func write(path, text string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0) // #nosec G304 G302 -- as above
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	return errors.Join(err, f.Close())
}

// appendTo adds text at the end of a file (made private if new, its folder too), after
// a newline if its last line has none.
func appendTo(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600) // #nosec G304 -- as above
	if err != nil {
		return err
	}
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, st.Size()-1); err == nil && !bytes.Equal(last, []byte("\n")) {
			text = "\n" + text
		}
	}
	_, err = f.WriteString(text)
	return errors.Join(err, f.Close())
}

// Own gives the files (and their folders up to home) to uid:gid, as they'd be had the
// user made them: under sudo, khaos runs as root. Only what's under home, and never
// through a symlink.
func Own(home string, uid, gid int, paths ...string) error {
	for _, p := range paths {
		for d := p; strings.HasPrefix(d, home+"/"); d = filepath.Dir(d) {
			st, err := os.Lstat(d)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) == uid && int(sys.Gid) == gid {
				continue
			}
			if err := os.Lchown(d, uid, gid); err != nil {
				return err
			}
		}
	}
	return nil
}
