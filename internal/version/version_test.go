package version

import "testing"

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
