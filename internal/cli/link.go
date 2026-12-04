package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
)

// trust-group link and unlink run on the client: every pair of the hosts given trusts (or
// no longer trusts) the other's members of the group. Through each host's node manager
// with the caller's own access; the node managers never talk to each other. Each side
// checks the other's members (and their credentials) before anything changes.

func runTrustLink(ctx context.Context, in *Input) error   { return trustLink(ctx, in, true) }
func runTrustUnlink(ctx context.Context, in *Input) error { return trustLink(ctx, in, false) }

func trustLink(ctx context.Context, in *Input, link bool) error {
	a, g := in.App, in.Global
	op := "trust-group unlink"
	if link {
		op = "trust-group link"
	}
	grp, err := model.ParseTrustGroup(in.Args[0])
	if err != nil {
		return usage(op, in, err)
	}
	switch {
	case g.Hosts == "":
		return usage(op, in, errors.New(op+": the hosts to link with -H A,B[,...]"))
	case g.Via != "":
		return usage(op, in, errors.New(op+": no --via (several hosts)"))
	}
	if err := a.checkGlobals(g); err != nil {
		return err
	}
	ids, err := parseHosts(g.Hosts, "-H")
	if err != nil {
		return err
	}
	if len(ids) < 2 {
		return usage(op, in, errors.New(op+": at least two hosts (-H A,B)"))
	}
	G := grp.String()
	if !link {
		for _, id := range ids {
			for _, other := range ids {
				if other == id {
					continue
				}
				if err := a.hostSend(ctx, g, id, []string{"trust-group", "import", G, "--host", other.String()}, outWriter{a.UI}); err != nil {
					return &errs.Error{What: fmt.Sprintf("host %s: not unlinked from host %s", id, other), Cause: err}
				}
			}
		}
		return nil
	}
	members := map[model.HostID][]string{}
	for _, id := range ids {
		var out bytes.Buffer
		if err := a.hostSend(ctx, g, id, []string{"trust-group", "export", G}, &out); err != nil {
			return &errs.Error{What: fmt.Sprintf("host %s: no export of trust group %s", id, G), Cause: err}
		}
		lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
		if lines[0] != "host "+id.String() {
			return &errs.Error{What: fmt.Sprintf("host %s answered for another host: '%s'", id, lines[0])}
		}
		for _, l := range lines[1:] {
			if m, ok := strings.CutPrefix(l, "member "); ok && m != "" {
				members[id] = append(members[id], m)
			}
		}
	}
	for _, dry := range []bool{true, false} { // every check first: nothing linked half-way
		for _, id := range ids {
			for _, other := range ids {
				if other == id {
					continue
				}
				args := []string{"trust-group", "import", G, "--host", other.String()}
				for _, m := range members[other] {
					args = append(args, "--member", m)
				}
				if dry {
					args = append(args, "--dry-run")
				}
				if err := a.hostSend(ctx, g, id, args, io.Discard); err != nil {
					return &errs.Error{What: fmt.Sprintf("host %s refused host %s's members of %s — nothing linked", id, other, G), Cause: err}
				}
				if !dry {
					a.UI.Logf("host %s trusts host %s's members of %s (%d)", id, other, G, len(members[other]))
				}
			}
		}
	}
	return nil
}
