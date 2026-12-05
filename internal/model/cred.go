package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Provider is a kind of credential khaos stores and gives to nodes.
type Provider struct{ s string }

// providers in the order every list shows them.
var providers = []string{"claude", "copilot", "codex", "gemini", "github"}

// Providers are all of them, in that order.
func Providers() []Provider {
	out := make([]Provider, len(providers))
	for i, p := range providers {
		out[i] = Provider{p}
	}
	return out
}

// ParseProvider checks a provider's name.
func ParseProvider(s string) (Provider, error) {
	if !slices.Contains(providers, s) {
		return Provider{}, fmt.Errorf("unknown provider '%s' — one of: %s", s, strings.Join(providers, " "))
	}
	return Provider{s}, nil
}

func (p Provider) String() string { return p.s }

// credValueRE: what any value may be, so the env file a node gets needs no escaping; 8
// to 4096 of them (Go's regexp counts to 1000 at most).
var (
	credValueRE = regexp.MustCompile(`\A[A-Za-z0-9._~+/=-]+\z`)
	codexRE     = regexp.MustCompile(`\A[A-Za-z0-9_-]+\z`)
)

// credShape is what's wrong with a value credValueRE refuses, without any of it.
func credShape(s string) string {
	if len(s) < 8 || len(s) > 4096 {
		return fmt.Sprintf("%d characters", len(s))
	}
	for _, r := range s {
		switch {
		case r == ' ' || r == '\t':
			return "it has a space"
		case r == '\n' || r == '\r':
			return "it has a line break"
		case r == 0x1b:
			return "it has an escape character (a terminal's paste markers?)"
		case r < 0x20 || r == 0x7f:
			return "it has a control character"
		case r > 0x7f:
			return "it has a character that isn't ASCII"
		case !credValueRE.MatchString(string(r)):
			return "it has a character that isn't allowed"
		}
	}
	return "it isn't allowed"
}

// CredVar checks a value for the provider and gives the environment variable it goes
// into. Messages never quote the value.
//
// Long-lived credentials only: nothing in a node refreshes them, so copies on many nodes
// and hosts can't invalidate each other.
func CredVar(p Provider, v Secret) (string, error) {
	s := v.Reveal()
	// what the browser shows after the sign-in, CODE#STATE, is for claude's own prompt
	if p.s == "claude" && strings.Contains(s, "#") && !strings.HasPrefix(s, "sk-ant-") {
		return "", errors.New("claude: that's the sign-in code from the browser (CODE#STATE), not the token — paste it into claude's prompt; the token it then prints starts sk-ant-oat01-")
	}
	if len(s) < 8 || len(s) > 4096 || !credValueRE.MatchString(s) {
		return "", fmt.Errorf("%s: that doesn't look like a token or key: %s (8-4096 of A-Z a-z 0-9 . _ ~ + / = -)", p, credShape(s))
	}
	switch p.s {
	case "claude":
		switch {
		case strings.HasPrefix(s, "sk-ant-oat"):
			return "CLAUDE_CODE_OAUTH_TOKEN", nil
		case strings.HasPrefix(s, "sk-ant-api"):
			return "ANTHROPIC_API_KEY", nil
		}
		return "", errors.New("claude: not a token from 'claude setup-token' (sk-ant-oat...) or an API key (sk-ant-api...)")
	case "copilot":
		if strings.HasPrefix(s, "ghp_") {
			return "", errors.New("copilot: classic tokens (ghp_...) don't work — use a fine-grained token (github_pat_...) with the 'Copilot Requests' permission")
		}
		return "COPILOT_GITHUB_TOKEN", nil
	case "codex":
		// what 'codex login --with-api-key' takes
		if !codexRE.MatchString(s) {
			return "", errors.New("codex: an OpenAI API key has only letters, digits, - and _")
		}
		return "OPENAI_API_KEY", nil
	case "gemini":
		return "GEMINI_API_KEY", nil
	case "github":
		// ghu_/ghs_ (apps' tokens) expire within hours, and ghr_ refreshes them
		for _, prefix := range []string{"github_pat_", "ghp_", "gho_"} {
			if strings.HasPrefix(s, prefix) {
				return "GH_TOKEN", nil
			}
		}
		return "", errors.New("github: not a personal access token (github_pat_... or ghp_...) or a 'gh auth token' (gho_...)")
	}
	return "", fmt.Errorf("unknown provider '%s'", p) // the zero Provider
}

// Fingerprint is how a value is shown and compared: the first 12 hex digits of its
// sha256. Never the value itself.
func Fingerprint(v Secret) string {
	sum := sha256.Sum256([]byte(v.Reveal()))
	return hex.EncodeToString(sum[:])[:12]
}

// Wants is a node's khaos.creds: which providers it takes. The zero Wants is all.
type Wants struct {
	none bool
	some []string // sorted; nil: all
}

// ParseWants checks --creds: all, none, or providers, comma-separated; the result is
// sorted, without duplicates.
func ParseWants(s string) (Wants, error) {
	switch s {
	case "all":
		return Wants{}, nil
	case "none":
		return Wants{none: true}, nil
	}
	var some []string
	for _, p := range strings.Split(s, ",") {
		if !slices.Contains(providers, p) {
			return Wants{}, fmt.Errorf("--creds: all, none, or providers from: %s (got '%s')", strings.Join(providers, ","), s)
		}
		some = append(some, p)
	}
	slices.Sort(some)
	return Wants{some: slices.Compact(some)}, nil
}

// WantsLabel reads the label on a node: as ParseWants, and no label is all (as on a node
// added before there were credentials).
func WantsLabel(s string) (Wants, error) {
	if s == "" {
		return Wants{}, nil
	}
	return ParseWants(s)
}

// NoWants is a node that takes nothing.
var NoWants = Wants{none: true}

// Has says whether a node with these Wants takes the provider.
func (w Wants) Has(p Provider) bool {
	switch {
	case w.none:
		return false
	case w.some == nil:
		return true
	}
	return slices.Contains(w.some, p.s)
}

// IsNone says whether it takes nothing: --creds none.
func (w Wants) IsNone() bool { return w.none }

func (w Wants) String() string {
	switch {
	case w.none:
		return "none"
	case w.some == nil:
		return "all"
	}
	return strings.Join(w.some, ",")
}

// NodesMax is how many names or globs --nodes may have.
const NodesMax = 32

// ParseNodeGlobs checks --nodes: node names or globs, comma-separated, no empty parts, at
// most NodesMax; duplicates dropped, order kept.
func ParseNodeGlobs(s string) ([]NodeGlob, error) {
	var out []NodeGlob
	for _, part := range strings.Split(s, ",") {
		g, err := ParseNodeGlob(part)
		if err != nil {
			return nil, fmt.Errorf("--nodes: node names or globs (lowercase letters, digits, '-', and '*' or '?'), comma-separated (got '%s')", s)
		}
		if !slices.Contains(out, g) {
			out = append(out, g)
		}
	}
	if len(out) > NodesMax {
		return nil, fmt.Errorf("--nodes: at most %d names or globs", NodesMax)
	}
	return out, nil
}

// Scope picks nodes: those with Tag (if set) and with a name that one of Nodes (if any)
// matches. The zero Scope is every node.
type Scope struct {
	Tag   Tag // the zero Tag: any
	Nodes []NodeGlob
}

// Picks says whether the node, with these tags, is in the scope.
func (s Scope) Picks(n NodeName, tags []Tag) bool {
	if s.Tag != (Tag{}) && !slices.Contains(tags, s.Tag) {
		return false
	}
	if len(s.Nodes) == 0 {
		return true
	}
	return slices.ContainsFunc(s.Nodes, func(g NodeGlob) bool { return g.Match(n) })
}

// NodesList is Nodes as --nodes takes them.
func (s Scope) NodesList() string {
	parts := make([]string, len(s.Nodes))
	for i, g := range s.Nodes {
		parts[i] = g.String()
	}
	return strings.Join(parts, ",")
}

// String says which nodes: "every node", "nodes tagged web and named a or b*".
func (s Scope) String() string {
	var parts []string
	if s.Tag != (Tag{}) {
		parts = append(parts, "tagged "+s.Tag.String())
	}
	if len(s.Nodes) > 0 {
		parts = append(parts, "named "+strings.ReplaceAll(s.NodesList(), ",", " or "))
	}
	if parts == nil {
		return "every node"
	}
	return "nodes " + strings.Join(parts, " and ")
}

// TagsLabel reads khaos.tags: tags, comma-separated; no label, none.
func TagsLabel(s string) ([]Tag, error) {
	if s == "" {
		return nil, nil
	}
	var out []Tag
	for _, part := range strings.Split(s, ",") {
		t, err := ParseTag(part)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}
