package model

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestProviders(t *testing.T) {
	var names []string
	for _, p := range Providers() {
		q, err := ParseProvider(p.String())
		if err != nil || q != p {
			t.Errorf("%s: %v", p, err)
		}
		names = append(names, p.String())
	}
	if strings.Join(names, " ") != "claude copilot codex gemini github" {
		t.Errorf("%q", names)
	}
	for _, s := range []string{"", "openai", "Claude", "claude ", "x\n"} {
		if _, err := ParseProvider(s); err == nil ||
			err.Error() != "unknown provider '"+s+"' — one of: claude copilot codex gemini github" {
			t.Errorf("%q: %v", s, err)
		}
	}
}

func TestCredVar(t *testing.T) {
	p := func(s string) Provider { v, _ := ParseProvider(s); return v }
	long := strings.Repeat("a", 4096)
	for _, c := range []struct {
		p, value, want, err string
	}{
		{"claude", "sk-ant-oat01-abc", "CLAUDE_CODE_OAUTH_TOKEN", ""},
		{"claude", "sk-ant-api03-abc", "ANTHROPIC_API_KEY", ""},
		{"claude", "nope-1234567890", "", "claude: not a token from 'claude setup-token'"},
		{"claude", "wTgXZRGbAENVqXQL#QqwYkm0-CHqG6il", "", "claude: that's the sign-in code from the browser (CODE#STATE), not the token"},
		{"claude", "sk-ant-oat01-a#b", "", "doesn't look like a token or key: it has a character that isn't allowed"},
		{"gemini", "AIzaSyabc#def", "", "doesn't look like a token or key: it has a character that isn't allowed"},
		{"copilot", "github_pat_abcdef", "COPILOT_GITHUB_TOKEN", ""},
		{"copilot", "ghp_abcdefghijklmnop", "", "classic tokens (ghp_...) don't work"},
		{"codex", "sk-proj-abc_DEF-1", "OPENAI_API_KEY", ""},
		{"codex", "sk-proj.abcdefghij", "", "codex: an OpenAI API key has only letters, digits, - and _"},
		{"gemini", "AIza" + long[:4092], "GEMINI_API_KEY", ""},
		{"gemini", "AIzaSy+/=~._-", "GEMINI_API_KEY", ""},
		{"github", "github_pat_abcdef", "GH_TOKEN", ""},
		{"github", "ghp_abcdefgh", "GH_TOKEN", ""},
		{"github", "gho_abcdefgh", "GH_TOKEN", ""},
		{"github", "ghu_abcdefgh", "", "github: not a personal access token"},
		{"github", "ghs_abcdefgh", "", "github: not a personal access token"},
		{"github", "ghr_abcdefgh", "", "github: not a personal access token"},
		// every provider: the characters and the length
		{"gemini", "short", "", "gemini: that doesn't look like a token or key: 5 characters (8-4096 of"},
		{"gemini", "1234567", "", "doesn't look like"},
		{"gemini", "12345678", "GEMINI_API_KEY", ""},
		{"gemini", long + "a", "", "doesn't look like"},
		{"claude", "sk-ant-oat01 with spaces", "", "doesn't look like a token or key: it has a space"},
		{"claude", "sk-ant-oat01-a'b", "", "doesn't look like a token or key: it has a character that isn't allowed"},
		{"claude", "sk-ant-oat01-ab\n", "", "doesn't look like a token or key: it has a line break"},
		{"claude", "\x1b[200~sk-ant-oat01-ab", "", "it has an escape character (a terminal's paste markers?)"},
		{"claude", "sk-ant-oat01-\x00ab", "", "it has a control character"},
		{"github", "ghp_abcdefgh$(x)", "", "doesn't look like"},
		{"gemini", "AIzaSyé12345", "", "doesn't look like a token or key: it has a character that isn't ASCII"},
		{"gemini", long + "a", "", "4097 characters"},
	} {
		got, err := CredVar(p(c.p), NewSecret(c.value))
		switch {
		case c.err == "" && (err != nil || got != c.want):
			t.Errorf("%s %.20q: %q %v", c.p, c.value, got, err)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%s %.20q: %v, want %q", c.p, c.value, err, c.err)
		case err != nil && len(c.value) >= 8 && strings.Contains(err.Error(), c.value):
			t.Errorf("the message has the value: %v", err)
		}
	}
	if _, err := CredVar(Provider{}, NewSecret("12345678")); err == nil {
		t.Error("the zero Provider")
	}
}

func TestFingerprint(t *testing.T) {
	// printf %s abc | sha256sum | cut -c1-12
	if fp := Fingerprint(NewSecret("abc")); fp != "ba7816bf8f01" {
		t.Error(fp)
	}
	if fp := Fingerprint(NewSecret("abc=")); fp == Fingerprint(NewSecret("abc")) {
		t.Error("a trailing '=' is part of the value")
	}
}

func TestWants(t *testing.T) {
	claude, _ := ParseProvider("claude")
	codex, _ := ParseProvider("codex")
	for _, c := range []struct {
		in, out      string
		claude, none bool
	}{
		{"all", "all", true, false},
		{"none", "none", false, true},
		{"gemini,claude", "claude,gemini", true, false},
		{"claude,claude", "claude", true, false},
		{"gemini", "gemini", false, false},
	} {
		w, err := ParseWants(c.in)
		if err != nil || w.String() != c.out || w.Has(claude) != c.claude || w.IsNone() != c.none {
			t.Errorf("%q: %v %v", c.in, w, err)
		}
	}
	for _, s := range []string{"", "bogus", "all,claude", "claude,", ",claude", "none,claude", "Claude", "claude codex"} {
		if _, err := ParseWants(s); err == nil || !strings.HasPrefix(err.Error(), "--creds: all, none, or providers from: claude,copilot,codex,gemini,github (got '") {
			t.Errorf("%q: %v", s, err)
		}
	}
	if w, err := WantsLabel(""); err != nil || !w.Has(codex) || w.String() != "all" {
		t.Errorf("no label: %v %v", w, err)
	}
	if _, err := WantsLabel("x"); err == nil {
		t.Error("a bad label")
	}
	if NoWants.Has(claude) || !NoWants.IsNone() {
		t.Error("NoWants")
	}
}

func TestNodeGlobs(t *testing.T) {
	g, err := ParseNodeGlobs("web,dev-*,web,t?")
	if err != nil || fmt.Sprint(g) != "[web dev-* t?]" {
		t.Errorf("%v %v", g, err)
	}
	for _, s := range []string{"", ",", "a,", ",a", "a,,b", "a(", "A", "a_b", "t[a]", "a b", strings.Repeat("a", 64)} {
		if _, err := ParseNodeGlobs(s); err == nil || !strings.HasPrefix(err.Error(), "--nodes: node names or globs") {
			t.Errorf("%q: %v", s, err)
		}
	}
	var many []string
	for i := range NodesMax + 1 {
		many = append(many, fmt.Sprintf("n%d", i))
	}
	if _, err := ParseNodeGlobs(strings.Join(many[:NodesMax], ",")); err != nil {
		t.Error(err)
	}
	if _, err := ParseNodeGlobs(strings.Join(many, ",")); err == nil || err.Error() != "--nodes: at most 32 names or globs" {
		t.Error(err)
	}
	// duplicates don't count
	if _, err := ParseNodeGlobs(strings.Join(slices.Repeat(many[:1], 40), ",")); err != nil {
		t.Error(err)
	}
}

func TestScope(t *testing.T) {
	name := func(s string) NodeName { n, _ := ParseNodeName(s); return n }
	web, _ := ParseTag("web")
	db, _ := ParseTag("db")
	globs := func(s string) []NodeGlob { g, _ := ParseNodeGlobs(s); return g }
	for _, c := range []struct {
		scope Scope
		text  string
		picks []string // of ta (web,db), tb (none), tc (web), web1 (none)
	}{
		{Scope{}, "every node", []string{"ta", "tb", "tc", "web1"}},
		{Scope{Tag: web}, "nodes tagged web", []string{"ta", "tc"}},
		{Scope{Nodes: globs("tb,web*")}, "nodes named tb or web*", []string{"tb", "web1"}},
		{Scope{Tag: web, Nodes: globs("t?")}, "nodes tagged web and named t?", []string{"ta", "tc"}},
		{Scope{Tag: web, Nodes: globs("tb")}, "nodes tagged web and named tb", nil},
		{Scope{Nodes: globs("t")}, "nodes named t", nil}, // a whole name
		{Scope{Nodes: globs("*a")}, "nodes named *a", []string{"ta"}},
	} {
		var got []string
		for _, n := range []struct {
			name string
			tags []Tag
		}{{"ta", []Tag{db, web}}, {"tb", nil}, {"tc", []Tag{web}}, {"web1", nil}} {
			if c.scope.Picks(name(n.name), n.tags) {
				got = append(got, n.name)
			}
		}
		if c.scope.String() != c.text || !slices.Equal(got, c.picks) {
			t.Errorf("%s: %q, picks %q", c.text, c.scope.String(), got)
		}
	}
	if s := (Scope{Nodes: globs("a,b*")}); s.NodesList() != "a,b*" {
		t.Error(s.NodesList())
	}
}

func TestTagsLabel(t *testing.T) {
	if tags, err := TagsLabel("db,web"); err != nil || fmt.Sprint(tags) != "[db web]" {
		t.Errorf("%v %v", tags, err)
	}
	if tags, err := TagsLabel(""); err != nil || tags != nil {
		t.Errorf("%v %v", tags, err)
	}
	for _, s := range []string{",", "a,", "A", "a b"} {
		if _, err := TagsLabel(s); err == nil {
			t.Errorf("%q", s)
		}
	}
}
