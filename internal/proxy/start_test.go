package proxy

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/ui/uitest"
)

// starting is setup with proxy start's settings, the edge network and the proxy's image.
func starting(t *testing.T) *fixture {
	t.Helper()
	f := setup(t)
	f.p.Settings = Settings{
		EdgeNet: "khaos-edge", EdgeSubnet: netip.MustParsePrefix("10.20.0.0/24"), Mode: "allowlist",
		Image: "khaos-proxy:latest", KhaosPrefix: "10.20", Domain: "khaos.internal",
		NodeProxy: "http://10.20.0.10:3128", KhaosToEdge: []string{"tcp:10.20.0.10:3128"},
	}
	f.engine.Networks = []string{"khaos-edge"}
	f.engine.Images = map[string]docker.Image{"khaos-proxy:latest": {ID: "sha256:p"}, "other:1": {ID: "sha256:o"}}
	return f
}

func TestStart(t *testing.T) {
	ctx := context.Background()
	f := starting(t)
	f.put(t, "domains.state", "b.com\tadd\t"+t1+"\t1\n.a.com\tadd\t"+t1+"\t1\nx.a.com\tadd\t"+t1+"\t2\ngone.com\tdel\t"+t1+"\t1\n")
	f.put(t, "local-domains", "l.org\n\n")
	f.put(t, "allowed-domains", "stale.com\n")
	if err := f.p.Start(ctx, StartSpec{}); err != nil {
		t.Fatal(err)
	}
	if got := f.file(t, "allowed-domains"); got != ".a.com\nb.com\nl.org\n" {
		t.Errorf("effective list: %q", got)
	}
	if len(f.engine.Removed) != 1 || f.engine.Removed[0] != (dockertest.Removal{Name: "edge-proxy"}) {
		t.Errorf("the old one: %+v", f.engine.Removed)
	}
	if len(f.engine.Ran) != 1 {
		t.Fatalf("ran %+v", f.engine.Ran)
	}
	s := f.engine.Ran[0]
	want := docker.Spec{
		Name: "edge-proxy", Hostname: "edge-proxy", Image: "khaos-proxy:latest", Restart: "unless-stopped",
		Network: "khaos-edge", IP: "10.20.0.10",
		Labels: map[string]string{model.LabelNode: model.KindProxy},
		Env:    []string{"PROXY_MODE=allowlist", "PROXY_CLIENTS=10.20.0.0/16 10.21.0.0/16"},
		Mounts: []docker.Mount{{Source: filepath.Join(f.state, "proxy"), Target: "/etc/squid/allow", ReadOnly: true}},
	}
	if s.Name != want.Name || s.Hostname != want.Hostname || s.Image != want.Image || s.Restart != want.Restart ||
		s.Network != want.Network || s.IP != want.IP || len(s.Labels) != 1 || s.Labels[model.LabelNode] != model.KindProxy ||
		!slices.Equal(s.Env, want.Env) || !slices.Equal(s.Mounts, want.Mounts) || s.Cmd != nil || s.Entrypoint != nil {
		t.Errorf("spec:\n%+v\nwant\n%+v", s, want)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{
		"starting proxy at 10.20.0.10:3128 (mode: allowlist)",
		"nodes use it with: --proxy http://10.20.0.10:3128 (or NODE_PROXY in the host's khaos.conf)",
	}) {
		t.Errorf("log %q", l)
	}
	if w := f.ui.Texts(uitest.Warn); w != nil {
		t.Errorf("warnings %q", w)
	}
	if f.ui.Texts(uitest.Print) != nil {
		t.Error("stdout")
	}
	for _, n := range []string{"", "proxy"} {
		if st, err := os.Stat(filepath.Join(f.state, n)); err != nil || st.Mode().Perm() != 0o755 {
			t.Errorf("%s: %v %v", n, st, err)
		}
	}
}

func TestStartOptions(t *testing.T) {
	ctx := context.Background()
	f := starting(t)
	f.engine.All = nil // none yet
	f.p.Settings.KhaosToEdge = []string{"tcp:10.20.0.10:3128", "udp:10.20.0.99:"}
	if err := f.p.Start(ctx, StartSpec{IP: "10.20.0.99", Mode: "open", Image: "other:1"}); err != nil {
		t.Fatal(err)
	}
	s := f.engine.Ran[0]
	if s.IP != "10.20.0.99" || s.Image != "other:1" || s.Env[0] != "PROXY_MODE=open" || f.engine.Removed != nil {
		t.Errorf("%+v %+v", s, f.engine.Removed)
	}
	// open: an empty list is no warning; the rule's protocol is udp
	if w := f.ui.Texts(uitest.Warn); !slices.Equal(w, []string{
		`khaos can't reach the proxy yet: add "tcp:10.20.0.99:3128" to KHAOS_TO_EDGE in the host's khaos.conf, then 'khaos-setup.sh apply'`,
	}) {
		t.Errorf("%q", w)
	}

	// the host's PROXY_IP; an empty allow-list is said
	f = starting(t)
	f.p.Settings.IP, f.p.Settings.KhaosToEdge = "10.20.0.20", []string{"all::3128"}
	if err := f.p.Start(ctx, StartSpec{}); err != nil {
		t.Fatal(err)
	}
	if f.engine.Ran[0].IP != "10.20.0.20" || f.file(t, "allowed-domains") != "" {
		t.Errorf("%+v", f.engine.Ran[0])
	}
	if w := f.ui.Texts(uitest.Warn); !slices.Equal(w, []string{"allow-list is empty, so nothing gets through yet: proxy domains add DOMAIN"}) {
		t.Errorf("%q", w)
	}
}

func TestAllows(t *testing.T) {
	for _, c := range []struct {
		rules []string
		want  bool
	}{
		{nil, false},
		{[]string{"tcp:10.20.0.10:3128"}, true},
		{[]string{"tcp:10.20.0.10"}, true},
		{[]string{"tcp::3128"}, true},
		{[]string{"all:10.20.0.10:3128"}, true},
		{[]string{"tcp"}, true},
		{[]string{"udp:10.20.0.10:3128", "tcp:10.20.0.11:3128", "tcp:10.20.0.10:80"}, false},
		{[]string{"tcp:10.20.0.1:3128"}, false},
	} {
		if got := allows("tcp", "10.20.0.10", "3128", c.rules); got != c.want {
			t.Errorf("%q: %v", c.rules, got)
		}
	}
}

func TestStartRefused(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		spec  StartSpec
		setup func(f *fixture)
		want  string
	}{
		{"outside the subnet", StartSpec{IP: "10.20.1.10"}, nil, "--ip must be an address in the edge subnet 10.20.0.0/24 (got '10.20.1.10')"},
		{"not an address", StartSpec{IP: "10.20.0.x"}, nil, "--ip must be an address in the edge subnet 10.20.0.0/24 (got '10.20.0.x')"},
		{"IPv6", StartSpec{IP: "::1"}, nil, "--ip must be an address in the edge subnet 10.20.0.0/24 (got '::1')"},
		{"the mode", StartSpec{Mode: "closed"}, nil, "--mode must be allowlist or open"},
		{"no network", StartSpec{}, func(f *fixture) { f.engine.Networks = nil }, "network 'khaos-edge' missing"},
		{"no image", StartSpec{Image: "none:1"}, nil, "image 'none:1' not found"},
		{
			"not the proxy",
			StartSpec{},
			func(f *fixture) { f.engine.All[0].Labels = map[string]string{model.LabelNode: model.KindKhaos} },
			"a container named edge-proxy exists and isn't the proxy; not touching it",
		},
		{
			"not ours",
			StartSpec{},
			func(f *fixture) { f.engine.All[0].Labels = nil },
			"a container named edge-proxy exists and isn't the proxy; not touching it",
		},
	} {
		f := starting(t)
		f.put(t, "allowed-domains", "stale.com\n")
		if c.setup != nil {
			c.setup(f)
		}
		err := f.p.Start(ctx, c.spec)
		if what(err) != c.want {
			t.Errorf("%s: %v", c.name, err)
		}
		if f.engine.Ran != nil || f.engine.Removed != nil || f.file(t, "allowed-domains") != "stale.com\n" {
			t.Errorf("%s: changed something", c.name)
		}
	}

	// lists that can't be read: the running proxy stays
	f := starting(t)
	if err := os.MkdirAll(filepath.Join(f.state, "proxy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(f.state, "proxy", "local-domains")); err != nil {
		t.Fatal(err)
	}
	if err := f.p.Start(ctx, StartSpec{}); what(err) != "can't use "+filepath.Join(f.state, "proxy") || f.engine.Removed != nil || f.engine.Ran != nil {
		t.Errorf("%v %+v", err, f.engine.Removed)
	}

	// Docker fails to start it: an error, the list written
	f = starting(t)
	f.engine.OnRun = func(docker.Spec) error { return errors.New("port taken") }
	if err := f.p.Start(ctx, StartSpec{}); what(err) != "can't start the proxy" || !strings.Contains(err.Error(), "port taken") {
		t.Errorf("%v", err)
	}
}

func TestStartUpdateNodes(t *testing.T) {
	ctx := context.Background()
	f := starting(t)
	f.put(t, "local-domains", "a.org\n")
	khaos := map[string]string{model.LabelNode: model.KindKhaos}
	url := "http://10.20.0.10:3128"
	f.engine.All = append(f.engine.All,
		docker.Container{Name: "a", Labels: khaos, Env: []string{"PATH=/bin"}},
		docker.Container{Name: "b", Labels: khaos, Env: []string{"HTTPS_PROXY=" + url}},
		docker.Container{Name: "c", Labels: khaos, Env: []string{"HTTPS_PROXY=http://other:8080"}},
		docker.Container{Name: "d", Labels: khaos},
		docker.Container{Name: "e", Labels: khaos},
		docker.Container{Name: "ctl", Labels: map[string]string{model.LabelNode: model.KindController}},
	)
	f.engine.OnCopy = func(c dockertest.Copy) error {
		if c.Container == "d" {
			return errors.New("no such directory")
		}
		return nil
	}
	if err := f.p.Start(ctx, StartSpec{UpdateNodes: true}); err != nil {
		t.Fatal(err)
	}
	np := ".khaos.internal,10.20.0.0/16,10.21.0.0/16,localhost,127.0.0.1"
	want := "# the edge proxy — set by 'proxy start --update-nodes'\n" +
		"export HTTP_PROXY=" + url + "\nexport HTTPS_PROXY=" + url + "\nexport http_proxy=" + url + "\nexport https_proxy=" + url +
		"\nexport NO_PROXY=" + np + "\nexport no_proxy=" + np + "\n"
	var to []string
	for _, c := range f.engine.Copies {
		to = append(to, c.Container)
		if c.Path != "/etc/profile.d/khaos-proxy.sh" || c.Data != want || c.Mode != 0o644 {
			t.Errorf("%+v", c)
		}
	}
	if !slices.Equal(to, []string{"a", "e"}) {
		t.Errorf("copied to %q", to)
	}
	if w := f.ui.Texts(uitest.Warn); !slices.Equal(w, []string{
		"c keeps its own proxy (http://other:8080)",
		"d: couldn't write /etc/profile.d/khaos-proxy.sh (an image without /etc/profile.d?)",
	}) {
		t.Errorf("%q", w)
	}
	l := f.ui.Texts(uitest.Log)
	if !slices.Contains(l, "a: proxy settings for new SSH sessions") || !slices.Contains(l, "e: proxy settings for new SSH sessions") ||
		l[len(l)-1] != "updated 2 node(s). Running processes keep their environment: a node's app gets the proxy when it's recreated ('node add NAME --replace ...')" {
		t.Errorf("%q", l)
	}

	// nothing to do; NODE_PROXY empty is said
	f = starting(t)
	f.put(t, "local-domains", "a.org\n")
	f.p.Settings.NodeProxy = ""
	if err := f.p.Start(ctx, StartSpec{UpdateNodes: true}); err != nil {
		t.Fatal(err)
	}
	if l := f.ui.Texts(uitest.Log); l[len(l)-1] != "no khaos nodes needed the proxy settings" {
		t.Errorf("%q", l)
	}
	if w := f.ui.Texts(uitest.Warn); !slices.Equal(w, []string{"NODE_PROXY is empty in the host's khaos.conf: new nodes won't get the proxy unless you give --proxy"}) {
		t.Errorf("%q", w)
	}
}

func TestStop(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	if err := f.p.Stop(ctx); err != nil || len(f.engine.Removed) != 1 || f.engine.Removed[0].Name != "edge-proxy" {
		t.Errorf("%v %+v", err, f.engine.Removed)
	}
	if l := f.ui.Texts(uitest.Log); !slices.Equal(l, []string{"proxy stopped — khaos has no way out now"}) {
		t.Errorf("%q", l)
	}
	if err := f.p.Stop(ctx); err != nil || len(f.engine.Removed) != 1 {
		t.Errorf("again: %v", err)
	}
	if w := f.ui.Texts(uitest.Warn); !slices.Equal(w, []string{"proxy isn't running"}) {
		t.Errorf("%q", w)
	}
	f = setup(t)
	f.engine.All[0].Labels = nil
	if err := f.p.Stop(ctx); what(err) != "edge-proxy isn't the proxy; not touching it" || f.engine.Removed != nil {
		t.Errorf("%v", err)
	}
}

func TestLogs(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	f.engine.Logged = map[string]string{"edge-proxy": "a\nGET http://x/\x1b[2J\nno newline"}
	if err := f.p.Logs(ctx, 5); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, p := range f.ui.Texts(uitest.Print) {
		out.WriteString(p)
	}
	if out.String() != "a\nGET http://x/\\x1b[2J\nno newline" {
		t.Errorf("%q", out.String())
	}
	f.engine.All[0].Labels = nil
	if err := f.p.Logs(ctx, 5); what(err) != "edge-proxy isn't the proxy" {
		t.Errorf("%v", err)
	}
	f.engine.All = nil
	if err := f.p.Logs(ctx, 5); what(err) != "no proxy on this host" {
		t.Errorf("%v", err)
	}
}

func TestLets(t *testing.T) {
	ctx := context.Background()
	want := []string{"claude.ai", "platform.claude.com", "api.anthropic.com"}
	f := setup(t)
	// no list yet: none of them
	if m, up, err := f.p.Lets(ctx, want); err != nil || !up || !slices.Equal(m, want) {
		t.Errorf("%q %v %v", m, up, err)
	}
	f.put(t, "allowed-domains", ".claude.com\nclaude.ai.evil\nanthropic.com\n")
	if m, up, err := f.p.Lets(ctx, want); err != nil || !up || !slices.Equal(m, []string{"claude.ai", "api.anthropic.com"}) {
		t.Errorf("%q %v %v", m, up, err)
	}
	f.engine.All[0].Env = []string{"PROXY_MODE=open"}
	if m, up, err := f.p.Lets(ctx, want); err != nil || !up || m != nil {
		t.Errorf("open: %q %v %v", m, up, err)
	}
	f.engine.All[0].State = "exited"
	if m, up, err := f.p.Lets(ctx, want); err != nil || up || m != nil {
		t.Errorf("stopped: %q %v %v", m, up, err)
	}
}
