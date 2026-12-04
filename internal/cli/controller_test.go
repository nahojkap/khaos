package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/model"
)

// the settings the host's khaos-nodes.sh gives, from the dev conf
func ctlArgs(extra ...string) []string {
	return append([]string{
		"controller", "start", "--user", "admin", "--sudo", "1", "--tailscale", "0", "--ts-routes", "",
		"--ts-ssh", "0", "--ts-dns", "1.1.1.1 9.9.9.9", "--wg-port", "51820", "--ts-port", "", "--ts-addr", "",
		"--internet", "0", "--publish", "", "--proxy", "", "--image", "khaos-controller:latest",
	}, extra...)
}

// ctlWith is ctlArgs with one setting's value changed.
func ctlWith(name, value string) []string {
	a := ctlArgs()
	a[slices.Index(a, name)+1] = value
	return a
}

func ctlManager(t *testing.T) *manager {
	t.Helper()
	m := newManager(t)
	m.engine.Networks = []string{"khaos-controller"}
	m.engine.Images = map[string]docker.Image{"khaos-controller:latest": {ID: "sha256:img"}}
	m.engine.All = []docker.Container{{
		Name: "nodemgr", State: "running", IPs: map[string]string{"khaos-controller": "10.21.1.4"},
		Labels: map[string]string{model.LabelNode: model.KindManager, model.LabelSSHUser: "nodemgr"},
	}}
	m.a.RefreshDNS = func(context.Context) {}
	// its host key, there already: no waiting for it
	pub := filepath.Join(m.state, "nodes", "ctl", "hostkeys", "ssh_host_ed25519_key.pub")
	if err := os.MkdirAll(filepath.Dir(pub), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pub, []byte("ssh-ed25519 HOSTKEY root@ctl\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestControllerThroughTheGate(t *testing.T) {
	m := ctlManager(t)
	if code := m.gate(ctlArgs("--key", k1, "--ts-authkey", "tskey-auth-MARKER")...); code != 0 {
		t.Fatalf("exit %d: %s", code, m.err.String())
	}
	var ctl docker.Spec
	for _, s := range m.engine.Ran {
		if s.Name == "ctl" {
			ctl = s
		}
	}
	if ctl.IP != "10.21.1.3" || ctl.Labels[model.LabelCtlConfig] == "" || ctl.Restart != "always" {
		t.Errorf("%+v", ctl)
	}
	// not a gateway: the key is kept for when it is one, and never mounted
	if b, err := os.ReadFile(filepath.Join(m.state, "nodes", "ctl", "ts-authkey")); err != nil || string(b) != "tskey-auth-MARKER" {
		t.Errorf("key file: %q %v", b, err)
	}
	if len(ctl.Mounts) != 2 || strings.Contains(m.out.String()+m.err.String(), "MARKER") {
		t.Errorf("%+v\n%s%s", ctl.Mounts, m.out.String(), m.err.String())
	}
	b, _ := os.ReadFile(filepath.Join(m.state, "nodes", "ctl", "authorized_keys", "admin"))
	if string(b) != k1+"\n" {
		t.Errorf("keys %q", b)
	}
	if out := m.out.String(); !strings.Contains(out, "node:      ctl (controller, host 1, running)\nip:        10.21.1.3\n") ||
		!strings.Contains(out, "  HostName 10.21.1.3\n") {
		t.Errorf("node info ctl:\n%s", out)
	}
	if !strings.Contains(m.err.String(), "==> starting the controller ctl at 10.21.1.3\n") {
		t.Errorf("%s", m.err.String())
	}
	// again: up to date
	if code := m.gate(ctlArgs()...); code != 0 || !strings.Contains(m.err.String(), "==> ctl is up to date") || len(m.engine.Ran) != 1 {
		t.Errorf("again: %d %s", code, m.err.String())
	}
	// stop: refused while there are khaos nodes, then gone
	m.engine.All = append(m.engine.All, docker.Container{Name: "web", Labels: map[string]string{model.LabelNode: model.KindKhaos}})
	if code := m.gate("controller", "stop"); code != 1 || !strings.Contains(m.err.String(), "khaos nodes still exist (web)") {
		t.Errorf("stop: %d %s", code, m.err.String())
	}
	m.engine.All = m.engine.All[:len(m.engine.All)-1]
	if code := m.gate("controller", "stop", "--purge"); code != 0 || !strings.Contains(m.err.String(), "--purge: keys go too") {
		t.Errorf("stop: %d %s", code, m.err.String())
	}
	if _, err := os.Stat(filepath.Join(m.state, "nodes", "ctl")); err == nil {
		t.Error("not purged")
	}
}

func TestControllerThroughTheGateRefused(t *testing.T) {
	for _, c := range []struct {
		args []string
		exit int
		want string
	}{
		{ctlArgs("--key-file", "k"), 2, "--key-file is read where you run khaos, not in the node manager"},
		{ctlArgs("--github", "u"), 2, "--github is read where you run khaos"},
		{ctlWith("--image", "a b"), 2, "--image: 'a b' isn't an image reference"},
		{ctlWith("--proxy", "ftp://x"), 2, "--proxy: 'ftp://x' isn't an http:// proxy URL"},
		{ctlWith("--ts-dns", "1.1.1.1;x"), 2, "--ts-dns: '1.1.1.1;x' isn't a list of addresses"},
		{ctlArgs("--key", "nope"), 2, "not a public key"},
		{ctlArgs("--key", k1, "--from", "a b"), 2, "--from: 'a b'"},
		{ctlWith("--sudo", "yes"), 1, "CONTROLLER_SUDO must be 0 or 1, got 'yes'"},
		{ctlArgs("--mount", "/srv:/mounts/x"), 2, "controller start: unknown option '--mount'"},
		{[]string{"controller", "status"}, 2, "controller: start, stop"},
		{[]string{"controller", "apply"}, 2, "controller: start, stop"},
	} {
		m := ctlManager(t)
		if code := m.gate(c.args...); code != c.exit || !strings.Contains(m.err.String(), c.want) {
			t.Errorf("%q: exit %d, %s", c.args[2:], code, m.err.String())
		}
		if len(m.engine.Ran) != 0 {
			t.Errorf("%q: ran", c.args)
		}
	}
}

func TestControllerStatusOnTheHost(t *testing.T) {
	h := newOnHost(t, "WG_PEERS=(\"2|key|100.64.0.2:51820|\")\nCONTROLLER_TAILSCALE=1\nCONTROLLER_INTERNET=1\nCONTROLLER_TS_PORT=41641\n")
	h.engine.Images["khaos-controller:latest"] = docker.Image{ID: "sha256:img"}
	h.engine.All = []docker.Container{{Name: "ctl", State: "running", Image: "sha256:img", Labels: map[string]string{
		model.LabelNode: model.KindController, model.LabelSSHUser: "admin", model.LabelTailscale: "1",
	}}}
	asked := []string{}
	h.engine.OnExec = func(c dockertest.Call) (string, string, int) {
		asked = append(asked, c.Argv[2])
		return "", "", 1
	}
	h.a.LANAddr = func(context.Context) string { return "192.168.1.10" }
	h.a.Firewall = func(context.Context) (string, error) { return "", nil }
	code := h.run("controller", "status")
	out := h.out.String()
	if code != 1 || !strings.HasPrefix(out, "controller ctl (host 1, 10.21.1.3)\n") ||
		!strings.Contains(out, "  !! settings   khaos.conf (CONTROLLER_*") || // made from other settings
		!strings.Contains(out, "  xx tailscale  no answer from tailscaled — docker logs ctl\n") ||
		!strings.Contains(out, "  xx host 2     its gateway 100.64.0.2 (its peer line's endpoint) isn't on this tailnet") ||
		!strings.Contains(out, "  xx relay      doesn't relay the tunnel (udp/51820)") {
		t.Errorf("exit %d:\n%s%s", code, out, h.err.String())
	}
	if !slices.Contains(asked, "tailscale status --json 2>/dev/null") {
		t.Errorf("%q", asked)
	}
	// the address it was checked with: the default route's, as the host's khaos-nodes.sh found it
	h.a.LANAddr = func(context.Context) string { return "127.0.0.1" }
	if h.run("controller", "status"); !strings.Contains(h.out.String(), "  xx settings   khaos.conf: CONTROLLER_TS_ADDR: '127.0.0.1' isn't one of the host's LAN") {
		t.Errorf("%s", h.out.String())
	}
	for _, c := range []struct {
		args []string
		exit int
		want string
	}{
		{[]string{"controller"}, 2, "khaos: controller: start, stop, status\nusage: khaos controller start|stop|status …\n"},
		{[]string{"controller", "start"}, 1, "khaos: controller start: runs in the node manager\n  fix: on the host: khaos-nodes.sh controller start …\n"},
		{[]string{"controller", "status", "x"}, 2, "controller status: too many arguments"},
	} {
		if code := h.run(c.args...); code != c.exit || !strings.Contains(h.err.String(), c.want) {
			t.Errorf("%q: exit %d, %s", c.args, code, h.err.String())
		}
	}
	if code := h.run("help", "controller"); code != 0 || !strings.Contains(h.out.String(), "  status   Is it running, made from khaos.conf") {
		t.Errorf("%d %s", code, h.out.String())
	}
	if h.execs != 0 {
		t.Error("the script ran")
	}
}
