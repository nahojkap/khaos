package model_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nahojkap/khaos/internal/model"
)

func TestParseVolumeMount(t *testing.T) {
	for in, want := range map[string]string{
		"data:/mounts/d":      "data:/mounts/d:rw",
		"data:/mounts/d:ro":   "data:/mounts/d:ro",
		"a-1:/mounts/x.y@z+w": "a-1:/mounts/x.y@z+w:rw",
	} {
		if m, err := model.ParseVolumeMount(in); err != nil || m.String() != want {
			t.Errorf("%s: %v %v", in, m, err)
		}
	}
	for in, msg := range map[string]string{
		"data":                     "V:DST or V:DST:ro|rw",
		"data:/mounts/d:ro:x":      "V:DST or V:DST:ro|rw",
		"Data:/mounts/d":           "invalid volume name",
		"data:/workspace/data":     "the workspace volume's — use --workspace V",
		"data:/mnt/d":              "only /mounts/<name>",
		"data:/mounts/..":          "only /mounts/<name>",
		"data:/mounts/.":           "only /mounts/<name>",
		"data:/mounts/a/b":         "only /mounts/<name>",
		"data:/mounts/" + long(65): "only /mounts/<name>",
		"data:/mounts/d:rx":        "bad mode 'rx'",
		"data:/mounts/d:":          "bad mode ''",
	} {
		if _, err := model.ParseVolumeMount(in); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func long(n int) string { return strings.Repeat("a", n) }

func TestParseHostMount(t *testing.T) {
	for in, want := range map[string]string{
		"/srv/x:/mounts/x":       "/srv/x:/mounts/x:ro",
		"/srv/x.y:/mounts/x:rw":  "/srv/x.y:/mounts/x:rw",
		"/srv/..x/a@b:/mounts/x": "/srv/..x/a@b:/mounts/x:ro",
	} {
		if m, err := model.ParseHostMount(in); err != nil || m.String() != want {
			t.Errorf("%s: %v %v", in, m, err)
		}
	}
	for in, msg := range map[string]string{
		"/srv/x":             "SRC:DST or SRC:DST:ro|rw",
		"srv/x:/mounts/x":    "bad host folder",
		"/srv//x:/mounts/x":  "no '//'",
		"/srv/x/:/mounts/x":  "no trailing /",
		"/:/mounts/x":        "bad host folder",
		"/srv/../x:/mounts/": "no . or ..",
		"/srv/./x:/mounts/x": "no . or ..",
		"/srv/x y:/mounts/x": "bad host folder",
		"/srv/x:/mounts/x:w": "bad mode 'w'",
	} {
		if _, err := model.ParseHostMount(in); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestParseTmpfs(t *testing.T) {
	for in, want := range map[string]int64{"/mounts/t": 64 << 20, "/mounts/t:2k": 2 << 10, "/mounts/t:999999g": 999999 << 30} {
		if m, err := model.ParseTmpfs(in); err != nil || m.Bytes != want {
			t.Errorf("%s: %v %v", in, m, err)
		}
	}
	if m, _ := model.ParseTmpfs("/mounts/t"); m.String() != "/mounts/t:64m" {
		t.Errorf("%s", m)
	}
	for in, msg := range map[string]string{
		"/mounts/t:1:2":       "DST or DST:SIZE",
		"/tmp:1m":             "only /mounts/<name>",
		"/mounts/t:0m":        "bad size '0m'",
		"/mounts/t:1000000m":  "bad size",
		"/mounts/t:1t":        "bad size",
		"/mounts/t:1M":        "bad size",
		"/mounts/t:":          "bad size ''",
		"/mounts/t:01m":       "bad size",
		"/workspace/data:64m": "workspace volume's",
	} {
		if _, err := model.ParseTmpfs(in); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestNests(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"/srv/a", "/srv/a", true},
		{"/srv/a", "/srv/a/b", true},
		{"/srv/a/b", "/srv/a", true},
		{"/srv/a", "/srv/ab", false},
		{"/srv/ab", "/srv/a", false},
		{"/srv", "/", false},
		{"/", "/", true},
	} {
		if model.Nests(c.a, c.b) != c.want {
			t.Errorf("%s %s", c.a, c.b)
		}
	}
}

func TestMountDeny(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "state")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	deny := model.MountDeny(link, "/opt/khaos/khaos.conf")
	for _, want := range []string{"/", "/etc", "/var/lib/docker", "/root", link, dir, "/opt/khaos"} {
		if !slices.Contains(deny, want) {
			t.Errorf("%q not in %q", want, deny)
		}
	}
	if d := model.MountDeny("/nowhere/state", ""); d[len(d)-1] != "/nowhere/state" {
		t.Errorf("no real path, no conf: %q", d)
	}
	for _, c := range []struct{ path, hit string }{
		{"/", "/"},
		{"/etc/x", "/etc"},
		{"/var/lib", "/var/lib/docker"}, // above it
		{"/opt/khaos", "/opt/khaos"},    // khaos.conf's folder
		{link + "/nodes", link},
		{"/srv/share", ""},
		{"/rooted", ""},
	} {
		if e, hit := model.DenyHit(c.path, deny); e != c.hit || hit != (c.hit != "") {
			t.Errorf("%s: %q %v, want %q", c.path, e, hit, c.hit)
		}
	}
	if e, hit := model.DenyHit("/srv/a/b", []string{"/srv/a/"}); !hit || e != "/srv/a" {
		t.Errorf("a trailing slash: %q %v", e, hit)
	}
}

func TestParseTags(t *testing.T) {
	tags, err := model.ParseTags([]string{"b,a", "a", "c"})
	if err != nil || model.TagsString(tags) != "a,b,c" {
		t.Errorf("%v %v", tags, err)
	}
	if tags, err := model.ParseTags(nil); err != nil || tags != nil || model.TagsString(tags) != "" {
		t.Errorf("none: %v %v", tags, err)
	}
	var many []string
	for i := range 17 {
		many = append(many, string(rune('a'+i)))
	}
	for _, in := range [][]string{{""}, {"a,"}, {"a,,b"}, {"A"}, many} {
		if _, err := model.ParseTags(in); err == nil {
			t.Errorf("%q", in)
		}
	}
	if _, err := model.ParseTags(many[:16]); err != nil {
		t.Error(err)
	}
}

func TestParseTrustLabel(t *testing.T) {
	for in, want := range map[string]string{"g": "g", "g:member": "g", "g:lead": "g:lead"} {
		if l, err := model.ParseTrustLabel(in); err != nil || l.String() != want || l.Group.String() != "g" {
			t.Errorf("%s: %v %v", in, l, err)
		}
	}
	for _, in := range []string{"", "G", "g:boss", "g:", ":lead", "g:lead:x"} {
		if _, err := model.ParseTrustLabel(in); err == nil {
			t.Errorf("%q", in)
		}
	}
}

func TestParseEnv(t *testing.T) {
	for _, in := range []string{"A=1", "_x=", "A=b=c d", "A=\n"} {
		if got, err := model.ParseEnv(in); err != nil || got != in {
			t.Errorf("%q: %v", in, err)
		}
	}
	for in, msg := range map[string]string{
		"A": "NAME=VALUE", "=x": "NAME=VALUE", "1A=x": "NAME=VALUE", "A-B=x": "NAME=VALUE", "A=\x00": "NAME=VALUE",
		"SSH_USER=root": "use --user", "SSH_SUDO=1": "use --no-sudo", "RUN_AS=x": "use --run-as",
	} {
		if _, err := model.ParseEnv(in); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func TestParseProxyAndImage(t *testing.T) {
	for _, in := range []string{"http://10.20.0.10:3128", "https://proxy.example", "http://p/"} {
		if _, err := model.ParseProxyURL(in); err != nil {
			t.Errorf("%s: %v", in, err)
		}
	}
	for _, in := range []string{"", "10.0.0.1:3128", "http://a b", "http://u@p:1", "http://p:123456", "socks5://p"} {
		if _, err := model.ParseProxyURL(in); err == nil {
			t.Errorf("%q", in)
		}
	}
	for _, in := range []string{"khaos-node:latest", "ghcr.io/x/y:1.2", "img@sha256:abc", "sha256:0123"} {
		if _, err := model.ParseImage(in); err != nil {
			t.Errorf("%s: %v", in, err)
		}
	}
	for _, in := range []string{"", "-x", "a b", "a;b", strings.Repeat("a", 256)} {
		if _, err := model.ParseImage(in); err == nil {
			t.Errorf("%q", in)
		}
	}
}

func TestProxyEnv(t *testing.T) {
	np := ".khaos.internal,10.20.0.0/16,10.21.0.0/16,localhost,127.0.0.1"
	want := []string{
		"HTTP_PROXY=http://p:3128", "HTTPS_PROXY=http://p:3128", "http_proxy=http://p:3128", "https_proxy=http://p:3128",
		"NO_PROXY=" + np, "no_proxy=" + np,
	}
	if got := model.ProxyEnv("http://p:3128", "khaos.internal", "10.20", "10.21"); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}
