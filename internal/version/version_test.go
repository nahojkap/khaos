package version

import (
	"slices"
	"strings"
	"testing"
)

func TestImages(t *testing.T) {
	// a development build: what make images tags
	if Released() || Image("nodemgr") != "khaos-nodemgr:latest" || NodeImage() != "khaos-node:latest" {
		t.Errorf("development: %v %s %s", Released(), Image("nodemgr"), NodeImage())
	}
	// a release: by digest; khaos-node by tag
	defer func(r, d, v string) { Registry, digests, Version = r, d, v }(Registry, digests, Version)
	Registry, Version = "ghcr.io/o", "1.2.3"
	digests = "controller=sha256:aaa,nodemgr=sha256:bbb,proxy=sha256:ccc,wg=sha256:ddd"
	for name, want := range map[string]string{
		"controller": "ghcr.io/o/khaos-controller@sha256:aaa",
		"nodemgr":    "ghcr.io/o/khaos-nodemgr@sha256:bbb",
		"wg":         "ghcr.io/o/khaos-wg@sha256:ddd",
		"base":       "ghcr.io/o/khaos-base:1.2.3", // none built in: its tag
	} {
		if got := Image(name); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
	if !Released() || NodeImage() != "ghcr.io/o/khaos-node:latest" {
		t.Errorf("release: %v %s", Released(), NodeImage())
	}
}

func TestImageFix(t *testing.T) {
	if got := ImageFix("x:1", "NODE_IMAGE (or --image)", "make images"); !slices.Equal(got, []string{"make images"}) {
		t.Errorf("development: %q", got)
	}
	defer func(r string) { Registry = r }(Registry)
	Registry = "ghcr.io/o"
	if got := ImageFix("x:1", "NODE_IMAGE (or --image)", "make images"); !slices.Equal(got, []string{"build or pull x:1", "leave out NODE_IMAGE (or --image) to run this release's own"}) {
		t.Errorf("release: %q", got)
	}
	if got := ImageFix("", "NODE_MGR_IMAGE", "make images"); !slices.Equal(got, []string{"leave out NODE_MGR_IMAGE to run this release's own"}) {
		t.Errorf("release, another version: %q", got)
	}
}

func TestCompatible(t *testing.T) {
	for _, c := range []struct {
		a, b string
		ok   bool
	}{
		{"1.2.3", "1.2.9", true},
		{"1.2.3", "1.3.0", false},
		{"2.2.3", "1.2.3", false},
		{"0.0.0-dev+abc", "0.0.0-dev+def.dirty.123", true},
		{"0.0.0-dev+abc", "1.0.0", false},
		{"1.2", "1.2.0", false},
		{"", "", false},
		{"x.y.z", "x.y.z", false},
		{"1.2.3; id", "1.2.3", true}, // X.Y is all it reads: the rest is the sender's business
	} {
		if got := Compatible(c.a, c.b); got != c.ok {
			t.Errorf("Compatible(%q, %q) = %v", c.a, c.b, got)
		}
	}
	defer func(v string) { Version = v }(Version)
	Version = "1.2.3"
	if got := Stated([]string{"node", "list"}); strings.Join(got, " ") != "--khaos-version 1.2.3 node list" {
		t.Errorf("%q", got)
	}
}
