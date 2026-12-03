package cred

import (
	"context"
	"errors"
	"fmt"

	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/grant"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/util"
)

// Set stores a credential with its scope, the nodes that get it, then gives every node
// what it should have now: the new scope may also take it away from some.
func (c *Creds) Set(ctx context.Context, p model.Provider, value model.Secret, scope model.Scope) (err error) {
	name, err := model.CredVar(p, value)
	if err != nil {
		return &errs.Error{What: err.Error(), Fix: []string{"check what you pasted: " + p.String() + " takes " + takes(p)}}
	}
	// this order everywhere: node add holds the trust lock, then takes the store's
	tl, err := grant.TrustLock(c.StateDir)
	if err != nil {
		return &errs.Error{What: "can't lock the trust groups", Why: util.Printable(err.Error()), Cause: err}
	}
	defer func() { err = errors.Join(err, tl.Release()) }()
	l, err := c.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, l.Release()) }()

	entries, err := c.load()
	if err != nil {
		return err
	}
	nodes, err := c.nodes(ctx)
	if err != nil {
		return err
	}
	e := &grant.Entry{
		Provider: p, Var: name, Value: value, Scope: scope,
		Set: c.Now().Format("2006-01-02T15:04:05-07:00"), By: c.Client,
	}
	entries = grant.With(entries, e)
	// Invariant: no node may gain credentials through trust.
	if err := c.checkTrust(nodes, entries); err != nil {
		return &errs.Error{
			What: fmt.Sprintf("%s not stored: with %s it would give members of a trust group different credentials", p, scope),
			Why:  err.Error(),
			Fix:  []string{"a scope with all of the group's members, or none of them (--tag, --nodes)", "or change the members' --creds (node add NAME --replace --creds …)"},
		}
	}
	if err := c.Store.Put(e); err != nil {
		return &errs.Error{What: fmt.Sprintf("couldn't store %s", p), Why: util.Printable(err.Error()), Cause: err}
	}
	c.UI.Logf("%s stored on host %s (%s, fingerprint %s, for %s); the nodes now have:",
		p, c.Host, name, model.Fingerprint(value), scope)
	return c.push(ctx, model.Scope{}, entries, nodes)
}

// checkTrust says what's wrong with the trust groups if nodes got the entries: each
// violation as a warning, and an error that sums them up.
func (c *Creds) checkTrust(nodes []node, entries []*grant.Entry) error {
	for _, n := range nodes {
		// its group can't be checked without it
		if n.Err != nil && n.group != "" {
			return fmt.Errorf("%s's labels can't be read (%s), so its trust group can't be checked", n.name, util.Printable(n.Err.Error()))
		}
	}
	v := grant.CheckLocal(parsed(nodes), c.Host, entries)
	for _, line := range v {
		c.UI.Warnf("%s", line)
	}
	if v != nil {
		return errors.New("members of a group must get the same credentials, a lead at least theirs")
	}
	return nil
}

// takes is what a provider's value looks like, for a fix.
func takes(p model.Provider) string {
	switch p.String() {
	case "claude":
		return "a 'claude setup-token' token (sk-ant-oat...) or an API key (sk-ant-api...)"
	case "copilot":
		return "a fine-grained GitHub token (github_pat_...) with 'Copilot Requests'"
	case "codex":
		return "an OpenAI API key"
	case "gemini":
		return "a Gemini API key"
	}
	return "a personal access token (github_pat_..., ghp_...) or 'gh auth token' (gho_...)"
}

// Remove deletes a credential from the store, then from every node.
func (c *Creds) Remove(ctx context.Context, p model.Provider) (err error) {
	l, err := c.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, l.Release()) }()
	if !c.Store.Exists(p) {
		return &errs.Error{
			What: fmt.Sprintf("no %s credentials stored on host %s", p, c.Host),
			Fix:  []string{"see what's stored: cred list"},
		}
	}
	if err := c.Store.Delete(p); err != nil {
		return &errs.Error{What: fmt.Sprintf("couldn't remove %s", p), Why: util.Printable(err.Error()), Cause: err}
	}
	c.UI.Logf("%s removed from host %s; the nodes now have:", p, c.Host)
	entries, err := c.load()
	if err != nil {
		return err
	}
	nodes, err := c.nodes(ctx)
	if err != nil {
		return err
	}
	return c.push(ctx, model.Scope{}, entries, nodes)
}
