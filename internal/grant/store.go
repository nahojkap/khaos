package grant

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/util"
)

// Store is the credential store in Dir, $STATE_DIR/creds.
type Store struct{ Dir string }

// Entry is a stored credential.
type Entry struct {
	Provider model.Provider
	Var      string // the environment variable it goes into
	Value    model.Secret
	Set, By  string // when it was set (date -Is), and by whom (the gate's caller)
	Scope    model.Scope
	// Bad says why the entry can't be used, if it can't: then no node gets it.
	Bad string
}

// Usable says whether nodes may get it.
func (e *Entry) Usable() bool { return e.Bad == "" }

// Lock makes the store if it's missing and takes its lock.
func (s Store) Lock() (*store.Lock, error) {
	if err := store.PrivateDir(s.Dir); err != nil {
		return nil, err
	}
	if err := store.PrivateDir(filepath.Join(s.Dir, "nodes")); err != nil {
		return nil, err
	}
	return store.Acquire(filepath.Join(s.Dir, ".lock"))
}

// TrustLock takes the trust groups' lock, in stateDir/trust. It comes first: whoever
// holds both took this one before the store's (node add does too).
func TrustLock(stateDir string) (*store.Lock, error) {
	dir := filepath.Join(stateDir, "trust")
	if err := store.PrivateDir(dir); err != nil {
		return nil, err
	}
	return store.Acquire(filepath.Join(dir, ".lock"))
}

// Load is every stored credential, in the providers' order. A damaged entry is there,
// with Bad set; only an unreadable store is an error.
func (s Store) Load() ([]*Entry, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	var out []*Entry
	for _, p := range model.Providers() {
		data, err := store.Read(filepath.Join(s.Dir, p.String()))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			out = append(out, &Entry{Provider: p, Bad: "its file can't be read: set it again"})
			continue
		}
		e := &Entry{Provider: p}
		e.Var, e.Value, err = parseValue(p, string(data))
		if err != nil {
			e.Bad = "its file is damaged: set it again"
		}
		meta, err := store.Read(filepath.Join(s.Dir, p.String()+".meta"))
		if err == nil {
			err = e.parseMeta(string(meta))
		}
		if err != nil && e.Bad == "" {
			e.Bad = "its scope can't be read: set it again"
		}
		out = append(out, e)
	}
	return out, nil
}

// check refuses a store that's a symlink or not a folder; one that's missing is empty.
func (s Store) check() error {
	st, err := os.Lstat(s.Dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case !st.IsDir(): // a symlink too
		return fmt.Errorf("%s isn't a folder", s.Dir)
	}
	return nil
}

// parseValue reads "VAR=value\n": the whole rest of the line is the value, a trailing
// '=' too.
func parseValue(p model.Provider, data string) (string, model.Secret, error) {
	line, rest, _ := strings.Cut(data, "\n")
	name, v, ok := strings.Cut(line, "=")
	value := model.NewSecret(v)
	if !ok || rest != "" {
		return "", model.Secret{}, errors.New("not one VAR=value line")
	}
	if want, err := model.CredVar(p, value); err != nil || want != name {
		return "", model.Secret{}, errors.New("not a value for the provider")
	}
	return name, value, nil
}

// parseMeta reads P.meta: set=, by=, tag=, nodes=, once each. Any other line (such as
// the re= of the old --applies-to) makes it unreadable.
func (e *Entry) parseMeta(data string) error {
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSuffix(data, "\n"), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok || seen[k] {
			return fmt.Errorf("bad line '%s'", line)
		}
		seen[k] = true
		var err error
		switch k {
		case "set":
			e.Set = v
		case "by":
			e.By = v
		case "tag":
			if v != "" {
				e.Scope.Tag, err = model.ParseTag(v)
			}
		case "nodes":
			if v != "" {
				e.Scope.Nodes, err = model.ParseNodeGlobs(v)
			}
		default:
			return fmt.Errorf("unknown key '%s'", k)
		}
		if err != nil {
			return err
		}
	}
	if !seen["tag"] || !seen["nodes"] {
		return errors.New("no scope")
	}
	return nil
}

// Put stores a credential: its value, then its meta. A crash in between leaves the new
// value with the old scope, which was checked too, or a value without a scope, which no
// node gets. The caller holds the lock.
func (s Store) Put(e *Entry) error {
	// Invariant: secrets never in an argv, a log or output — only into this 0600 file.
	value := e.Var + "=" + e.Value.Reveal() + "\n"
	if err := store.Write(filepath.Join(s.Dir, e.Provider.String()), []byte(value), 0o600); err != nil {
		return err
	}
	meta := fmt.Sprintf("set=%s\nby=%s\ntag=%s\nnodes=%s\n",
		util.Printable(e.Set), util.Printable(e.By), e.Scope.Tag, e.Scope.NodesList())
	return store.Write(filepath.Join(s.Dir, e.Provider.String()+".meta"), []byte(meta), 0o600)
}

// Delete removes a credential from the store. The caller holds the lock.
func (s Store) Delete(p model.Provider) error {
	for _, f := range []string{p.String(), p.String() + ".meta"} {
		if err := os.Remove(filepath.Join(s.Dir, f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Exists says whether a provider is stored, usable or not.
func (s Store) Exists(p model.Provider) bool {
	_, err := os.Lstat(filepath.Join(s.Dir, p.String()))
	return err == nil
}

// Record is what a node was last given: fingerprints by provider. None: an empty one.
func (s Store) Record(n model.NodeName) (map[string]string, error) {
	data, err := store.Read(s.recordPath(n))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			out[f[0]] = f[1]
		}
	}
	return out, nil
}

// SetRecord writes what a node was given; nothing deletes the record. The caller holds
// the lock.
func (s Store) SetRecord(n model.NodeName, got []*Entry) error {
	if len(got) == 0 {
		if err := os.Remove(s.recordPath(n)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	var b strings.Builder
	for _, e := range got {
		fmt.Fprintf(&b, "%s %s\n", e.Provider, model.Fingerprint(e.Value))
	}
	return store.Write(s.recordPath(n), []byte(b.String()), 0o600)
}

func (s Store) recordPath(n model.NodeName) string { return filepath.Join(s.Dir, "nodes", n.String()) }

// With is the entries with e in place of its provider's, in the providers' order.
func With(entries []*Entry, e *Entry) []*Entry {
	var out []*Entry
	for _, p := range model.Providers() {
		if p == e.Provider {
			out = append(out, e)
			continue
		}
		for _, x := range entries {
			if x.Provider == p {
				out = append(out, x)
			}
		}
	}
	return out
}
