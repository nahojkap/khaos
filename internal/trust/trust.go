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
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/grant"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/ui"
	"github.com/nahojkap/khaos/internal/util"
)

// Trust is a host's trust groups, with the outside world they need.
type Trust struct {
	StateDir string
	Host     model.HostID
	Prefix   string         // KHAOS_PREFIX: the khaos networks are Prefix.ID.0/24
	Domain   string         // DNS_DOMAIN
	Peers    []model.HostID // the WireGuard peers: the hosts a group may be linked with
	Docker   docker.Engine
	UI       ui.UI
}

// member is a member of a group: on this host (node set), or linked from another.
type member struct {
	grant.Member
	User    string
	Key     model.SSHKey // its trust key; zero if there's none yet
	HostKey model.SSHKey // its ed25519 host key; zero if there's none
	node    *grant.Node  // on this host
	since   time.Time    // linked: when the snapshot was written
}

func (m *member) id() string { return m.Name + ".h" + m.Host }

func (m *member) role() string {
	if m.Lead {
		return "lead"
	}
	return "member"
}

// broken is a container whose label puts it in a group but whose labels can't be read.
type broken struct {
	name string         // printable
	node model.NodeName // zero if the name isn't a node's
	err  error
}

func (b broken) String() string {
	return fmt.Sprintf("%s: its labels can't be read (%s)", b.name, util.Printable(b.err.Error()))
}

func (t *Trust) dir() string                { return filepath.Join(t.StateDir, "trust") }
func (t *Trust) nodeDir(name string) string { return filepath.Join(t.StateDir, "nodes", name) }

// lock takes the trust groups' lock.
func (t *Trust) lock() (*store.Lock, error) {
	l, err := grant.TrustLock(t.StateDir)
	if err != nil {
		return nil, &errs.Error{
			What:  "can't use " + t.dir(),
			Why:   util.Printable(err.Error()),
			Fix:   []string{"check it on the host: a folder, root's, mode 0700, not a symlink"},
			Cause: err,
		}
	}
	return l, nil
}

// entries are the stored credentials, for what the members get.
func (t *Trust) entries() ([]*grant.Entry, error) {
	s := grant.Store{Dir: filepath.Join(t.StateDir, "creds")}
	e, err := s.Load()
	if err != nil {
		return nil, &errs.Error{What: "can't read " + s.Dir, Why: util.Printable(err.Error()), Cause: err}
	}
	return e, nil
}

// containers are the khaos nodes with a trust group label, by name.
func (t *Trust) containers(ctx context.Context) ([]docker.Container, error) {
	cs, err := t.Docker.Containers(ctx, model.LabelTrustGroup)
	if err != nil {
		return nil, docker.Explain("can't list the khaos nodes", err)
	}
	return slices.DeleteFunc(cs, func(c docker.Container) bool { return c.Labels[model.LabelNode] != model.KindKhaos }), nil
}

// groupOf is the group a label names, as it says; "" for none.
func groupOf(label string) string {
	g, _, _ := strings.Cut(label, ":")
	return g
}

// local are this host's members of g, running or stopped, with what they get of the
// entries, and those whose labels can't be read.
func (t *Trust) local(ctx context.Context, g string, entries []*grant.Entry) ([]*member, []broken, error) {
	cs, err := t.containers(ctx)
	if err != nil {
		return nil, nil, err
	}
	var out []*member
	var bad []broken
	for _, c := range cs {
		if groupOf(c.Labels[model.LabelTrustGroup]) != g {
			continue
		}
		n, err := grant.NodeOf(c)
		if err != nil {
			nn, _ := model.ParseNodeName(c.Name)
			bad = append(bad, broken{name: util.Printable(c.Name), node: nn, err: err})
			continue
		}
		m := &member{Member: *grant.LocalMember(n, t.Host, entries), User: n.User.String(), node: n}
		m.Key = t.readKey(filepath.Join(t.nodeDir(m.Name), "trust-key.pub"))
		m.HostKey = t.readKey(filepath.Join(t.nodeDir(m.Name), "hostkeys", "ssh_host_ed25519_key.pub"))
		out = append(out, m)
	}
	return out, bad, nil
}

// readKey is the key in a .pub file ("type base64 [comment]"); zero if there's none.
func (t *Trust) readKey(path string) model.SSHKey {
	data, err := store.Read(path)
	if err != nil {
		return model.SSHKey{}
	}
	f := strings.Fields(string(data))
	if len(f) < 2 {
		return model.SSHKey{}
	}
	k, err := model.ParseSSHKey(f[0] + " " + f[1])
	if err != nil {
		return model.SSHKey{}
	}
	return k
}

// snapshot is where host id's members of g are.
func (t *Trust) snapshot(g string, id model.HostID) string {
	return filepath.Join(t.dir(), g, "h"+id.String())
}

// linked are the members of g on other hosts, from the snapshots, except host except's
// (nil: none). A line that doesn't read is left out, with a warning.
func (t *Trust) linked(g string, except *model.HostID) ([]*member, error) {
	dir := filepath.Join(t.dir(), g)
	st, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, err
	case !st.IsDir(): // a symlink too
		return nil, fmt.Errorf("%s isn't a folder", dir)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []*member
	for _, f := range files {
		id, err := model.ParseHostID(strings.TrimPrefix(f.Name(), "h"))
		if err != nil || f.Name() != "h"+id.String() || except != nil && id == *except {
			continue
		}
		path := filepath.Join(dir, f.Name())
		data, err := store.Read(path)
		if err != nil {
			t.UI.Warnf("%s: can't be read (%s) — its members are left out", path, util.Printable(err.Error()))
			continue
		}
		var since time.Time
		if info, err := f.Info(); err == nil {
			since = info.ModTime()
		}
		for i, line := range strings.Split(string(data), "\n") {
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			m, err := parseMember(line, id)
			if err != nil {
				t.UI.Warnf("%s, line %d: %s — left out", path, i+1, util.Printable(err.Error()))
				continue
			}
			m.since = since
			out = append(out, m)
		}
	}
	return out, nil
}

// parseMember reads a member on host id, as 'trust-group export' writes it:
// "NAME ROLE USER KEYTYPE KEY HOSTKEYTYPE HOSTKEY CREDS".
func parseMember(line string, id model.HostID) (*member, error) {
	if strings.ContainsAny(line, "\n\x00") {
		return nil, errors.New("one line")
	}
	f := strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == '\t' })
	if len(f) != 8 {
		short := []rune(line)
		if len(short) > 80 {
			short = short[:80]
		}
		return nil, fmt.Errorf("NAME ROLE USER KEYTYPE KEY HOSTKEYTYPE HOSTKEY CREDS, got '%s'", string(short))
	}
	name, err := model.ParseNodeName(f[0])
	if err != nil {
		return nil, err
	}
	if f[0] == "ctl" || f[0] == "nodemgr" {
		return nil, fmt.Errorf("'%s' is never a khaos node", f[0])
	}
	m := &member{Member: grant.Member{Name: name.String(), Host: id.String()}}
	switch f[1] {
	case "member":
	case "lead":
		m.Lead = true
	default:
		return nil, fmt.Errorf("%s: role member or lead, got '%s'", f[0], f[1])
	}
	u, err := model.ParseUserName(f[2])
	if err != nil {
		return nil, fmt.Errorf("%s: %w", f[0], err)
	}
	m.User = u.String()
	if m.Key, err = model.ParseSSHKey(f[3] + " " + f[4]); err != nil {
		return nil, fmt.Errorf("%s: the trust key must be one ssh-ed25519 key", f[0])
	}
	if m.HostKey, err = model.ParseSSHKey(f[5] + " " + f[6]); err != nil {
		return nil, fmt.Errorf("%s: the host key must be one ssh-ed25519 key", f[0])
	}
	if m.Creds, err = model.ParseCredsList(f[7]); err != nil {
		return nil, fmt.Errorf("%s: %w", f[0], err)
	}
	return m, nil
}

// line is the member as parseMember reads it.
func (m *member) line() string {
	return strings.Join([]string{m.Name, m.role(), m.User, m.Key.String(), m.HostKey.String(), model.CredsList(m.Creds)}, " ")
}

// groups are the groups with a member here or a snapshot, sorted.
func (t *Trust) groups(ctx context.Context) ([]string, error) {
	cs, err := t.containers(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range cs {
		out = append(out, groupOf(c.Labels[model.LabelTrustGroup]))
	}
	dirs, err := os.ReadDir(t.dir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, &errs.Error{What: "can't read " + t.dir(), Why: util.Printable(err.Error()), Cause: err}
	}
	for _, d := range dirs {
		if d.IsDir() { // not a symlink
			out = append(out, d.Name())
		}
	}
	out = slices.DeleteFunc(out, func(g string) bool { _, err := model.ParseTrustGroup(g); return err != nil })
	slices.Sort(out)
	return slices.Compact(out), nil
}

// members are g's members, this host's first, and this host's that can't be read.
func (t *Trust) members(ctx context.Context, g string, entries []*grant.Entry) ([]*member, []broken, error) {
	here, bad, err := t.local(ctx, g, entries)
	if err != nil {
		return nil, nil, err
	}
	there, err := t.linked(g, nil)
	if err != nil {
		return nil, nil, &errs.Error{What: "can't read trust group " + g + "'s links", Why: util.Printable(err.Error()), Cause: err}
	}
	return append(here, there...), bad, nil
}

// violations are the ways members would gain credentials through trust.
func violations(g string, ms []*member) []string {
	gm := make([]*grant.Member, len(ms))
	for i, m := range ms {
		gm[i] = &m.Member
	}
	return grant.Violations(g, gm)
}

// sameCreds is the rule violations break, in words.
const sameCreds = /* #nosec G101 -- words, not a credential */ "members of a group must get the same credentials, a lead at least theirs"
