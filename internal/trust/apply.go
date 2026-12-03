package trust

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/grant"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/util"
)

// keygen runs in the node as its login user: it makes the node's trust key once ($1
// "new": a new one) and prints the public half. Constant: nothing of the caller's is in
// it. khaos-nodes.sh's TRUST_KEYGEN is the same, until node add is ported.
const keygen = `set -e; umask 077; h=$(getent passwd "$(id -u)" | cut -d: -f6); k=$h/.ssh/khaos_trust_ed25519
mkdir -p "$h/.ssh"; if [ "${1:-}" = new ]; then rm -f "$k" "$k.pub"; fi
[ -f "$k" ] || ssh-keygen -q -t ed25519 -N "" -C khaos-trust -f "$k" </dev/null >/dev/null
[ -f "$k.pub" ] || ssh-keygen -y -f "$k" >"$k.pub"
cut -d" " -f1,2 "$k.pub"`

// Apply writes the members' files again from the records: every group's, or want's.
func (t *Trust) Apply(ctx context.Context, want string) (err error) {
	l, err := t.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, l.Release()) }()
	gs, err := t.groups(ctx)
	if err != nil {
		return err
	}
	found := false
	var failed []error
	for _, g := range gs {
		if want != "" && g != want {
			continue
		}
		found = true
		if err := t.apply(ctx, g); err != nil {
			failed = append(failed, err)
			continue
		}
		t.UI.Logf("trust group %s: files written", g)
	}
	if !found && want != "" {
		t.UI.Printf("(no trust groups named %s on host %s)\n", want, t.Host)
	}
	return notCurrent(failed)
}

// notCurrent is the error for groups whose files apply couldn't all write.
func notCurrent(failed []error) error {
	if failed == nil {
		return nil
	}
	var why []string
	for _, e := range failed {
		why = append(why, e.Error())
	}
	return &errs.Error{
		What: "not every trust file is current",
		Why:  strings.Join(why, "; "),
		Fix:  []string{"fix what's above, then: trust-group apply"},
	}
}

// Rekey makes the node a new trust key, in it, and gives the group's members the new one.
func (t *Trust) Rekey(ctx context.Context, name model.NodeName) (err error) {
	c, err := t.Docker.Container(ctx, name.String())
	if errors.Is(err, docker.ErrNotFound) || err == nil && c.Labels[model.LabelNode] != model.KindKhaos {
		return &errs.Error{What: "no khaos node named " + name.String()}
	}
	if err != nil {
		return docker.Explain("can't look at "+name.String(), err)
	}
	if c.Labels[model.LabelTrustGroup] == "" {
		return &errs.Error{What: name.String() + " isn't in a trust group"}
	}
	n, err := grant.NodeOf(c)
	if err != nil {
		return &errs.Error{What: name.String() + ": its labels can't be read", Why: util.Printable(err.Error()), Cause: err}
	}
	if !n.Running {
		return &errs.Error{What: name.String() + " isn't running", Why: "its key is made in it", Fix: []string{"start it, then: trust-group rekey " + name.String()}}
	}
	l, err := t.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, l.Release()) }()
	if err := t.collect(ctx, n, true); err != nil {
		return &errs.Error{What: name.String() + ": no new trust key", Why: util.Printable(err.Error()), Cause: err}
	}
	if err := t.apply(ctx, n.Group); err != nil {
		return notCurrent([]error{err})
	}
	t.UI.Logf("%s has a new trust key; on other hosts linked to %s: 'trust-group link' again", name, n.Group)
	return nil
}

// collect makes the node's trust key in it (new: a new one) and keeps the public half as
// its record.
func (t *Trust) collect(ctx context.Context, n *grant.Node, renew bool) error {
	arg := ""
	if renew {
		arg = "new"
	}
	var out bytes.Buffer
	code, err := t.Docker.Exec(ctx, n.Name.String(), docker.Exec{
		User: n.User.String(), Dir: "/", Argv: []string{"sh", "-c", keygen, "sh", arg}, Stdout: &out,
	})
	switch {
	case err != nil:
		return err
	case code != 0:
		return fmt.Errorf("making it failed (exit %d)", code)
	}
	k, err := model.ParseSSHKey(strings.TrimRight(out.String(), "\n"))
	if err != nil {
		return fmt.Errorf("what it made isn't one ed25519 public key")
	}
	if err := t.mkdir(n.Name.String()); err != nil {
		return err
	}
	return store.Write(filepath.Join(t.nodeDir(n.Name.String()), "trust-key.pub"), []byte(k.String()+"\n"), 0o644)
}

// Left takes a node that's gone, or left its group, out of trust: its trust key's record
// and its rendered files go, and group's members (if any) get their files again without
// it. The caller holds the trust groups' lock (grant.TrustLock).
func (t *Trust) Left(ctx context.Context, name, group string) error {
	if err := os.Remove(filepath.Join(t.nodeDir(name), "trust-key.pub")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return &errs.Error{What: name + ": its trust key's record can't be deleted", Why: util.Printable(err.Error()), Cause: err}
	}
	if err := os.RemoveAll(filepath.Join(t.nodeDir(name), "trust")); err != nil {
		return &errs.Error{What: name + ": its trust files can't be deleted", Why: util.Printable(err.Error()), Cause: err}
	}
	if group == "" {
		return nil
	}
	if err := t.apply(ctx, group); err != nil {
		return notCurrent([]error{err})
	}
	t.UI.Logf("%s left trust group %s", name, group)
	return nil
}

// Others are g's members but name, here and linked, as 'node info' shows them:
// "ub.h1", "ul.h1 (lead)".
func (t *Trust) Others(ctx context.Context, name, g string) ([]string, error) {
	all, _, err := t.members(ctx, g, nil)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range all {
		if m.Name == name && m.Host == t.Host.String() {
			continue
		}
		s := m.id()
		if m.Lead {
			s += " (lead)"
		}
		out = append(out, s)
	}
	return out, nil
}
