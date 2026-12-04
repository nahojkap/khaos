package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The user documentation's checks (docs/adr/0002, "User documentation"); make lint runs
// them too.

const root = "../.." // the repository, from here

// the command reference is what the table makes of it now: make docs writes it
func TestDocsCommandsCurrent(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(root, "docs/reference/commands.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != markdown(Table()) {
		t.Error("docs/reference/commands.md isn't the command table's any more: run make docs")
	}
}

var (
	linkRE    = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	headingRE = regexp.MustCompile(`(?m)^#{1,6} +(.+?) *$`)
	fenceRE   = regexp.MustCompile("(?ms)^```.*?^```")
	codeRE    = regexp.MustCompile("`[^`\n]*`")
)

// anchor is the id GitHub gives a heading.
func anchor(h string) string {
	h = strings.ToLower(strings.ReplaceAll(h, "`", ""))
	var b strings.Builder
	for _, r := range h {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return b.String()
}

// pages are the Markdown files of the repository, but tools' own folders.
func pages(t *testing.T) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == ".claude" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(p, ".md") {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// links are a page's relative links (no web addresses), outside code.
func links(text string) []string {
	text = codeRE.ReplaceAllString(fenceRE.ReplaceAllString(text, ""), "")
	var out []string
	for _, m := range linkRE.FindAllStringSubmatch(text, -1) {
		l := m[1]
		if strings.Contains(l, "://") || strings.HasPrefix(l, "mailto:") {
			continue
		}
		out = append(out, l)
	}
	return out
}

func anchors(text string) []string {
	var out []string
	for _, m := range headingRE.FindAllStringSubmatch(fenceRE.ReplaceAllString(text, ""), -1) {
		out = append(out, anchor(m[1]))
	}
	return out
}

// every relative link leads to a file or folder that's there, and its #anchor to a heading
func TestDocsLinks(t *testing.T) {
	for _, p := range pages(t) {
		b, err := os.ReadFile(p) // #nosec G304 -- the repository's own pages
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range links(string(b)) {
			file, frag, _ := strings.Cut(l, "#")
			target := p
			if file != "" {
				target = filepath.Join(filepath.Dir(p), file)
				if _, err := os.Stat(target); err != nil {
					t.Errorf("%s: a link to %s: no such file", p, l)
					continue
				}
			}
			if frag == "" || !strings.HasSuffix(target, ".md") {
				continue
			}
			tb, err := os.ReadFile(target) // #nosec G304 -- as above
			if err == nil && !slices.Contains(anchors(string(tb)), frag) {
				t.Errorf("%s: a link to %s: no heading #%s there", p, l, frag)
			}
		}
	}
}

// every page of the user documentation can be reached from the README, link by link
func TestDocsReachable(t *testing.T) {
	seen := map[string]bool{}
	next := []string{filepath.Join(root, "README.md")}
	for len(next) > 0 {
		p := next[0]
		next = next[1:]
		if seen[p] {
			continue
		}
		seen[p] = true
		b, err := os.ReadFile(p) // #nosec G304 -- as above
		if err != nil {
			continue
		}
		for _, l := range links(string(b)) {
			file, _, _ := strings.Cut(l, "#")
			if strings.HasSuffix(file, ".md") {
				next = append(next, filepath.Clean(filepath.Join(filepath.Dir(p), file)))
			}
		}
	}
	for _, p := range pages(t) {
		rel, _ := filepath.Rel(root, p)
		user := rel == "docs/development.md" || strings.HasPrefix(rel, "docs/architecture/") ||
			strings.HasPrefix(rel, "docs/guides/") || strings.HasPrefix(rel, "docs/reference/")
		if user && !seen[filepath.Clean(p)] {
			t.Errorf("%s: not reachable from the README", rel)
		}
	}
}

func TestAnchor(t *testing.T) {
	for h, want := range map[string]string{
		"Coding agents: Claude Code, Copilot, Codex, Gemini": "coding-agents-claude-code-copilot-codex-gemini",
		"`-H`: through a node manager":                       "-h-through-a-node-manager",
		"Shared data: volumes, tmpfs, host folders":          "shared-data-volumes-tmpfs-host-folders",
		"khaos node add": "khaos-node-add",
	} {
		if got := anchor(h); got != want {
			t.Errorf("%q: %q, want %q", h, got, want)
		}
	}
}
