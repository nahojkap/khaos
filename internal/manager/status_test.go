package manager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/ui/uitest"
)

// healthy is a running manager, as 'manager start' made it, with keys and a log entry.
func healthy(t *testing.T) *fixture {
	t.Helper()
	c := manager("running")
	f := setup(t)
	c.Labels[model.LabelConf] = f.m.Conf
	c.Health, c.StartedAt, c.Restarts = "healthy", time.Date(2026, 1, 2, 3, 4, 0, 0, time.Local), 2
	f.engine.All = []docker.Container{c}
	f.engine.OnExec = func(c dockertest.Call) (string, string, int) {
		if c.Container == Name && strings.Join(c.Argv, " ") == Binary+" version" {
			return "khaos 1.2.3\n", "", 0
		}
		return "", "unexpected", 1
	}
	for p, text := range map[string]string{
		"nodes/nodemgr/authorized_keys/nodemgr":           "ssh-ed25519 A\nssh-ed25519 B\n",
		"sync/authorized_keys":                            "ssh-ed25519 S\n",
		"nodes/nodemgr/hostkeys/ssh_host_ed25519_key.pub": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAICaNSHteD8du/vLpRkQYQlh9LhAjS3oXfBDFwyC6tARq root@nodemgr\n",
		LogName: "2026-01-02T03:04:05+00:00 host:root node list\n2026-03-04T05:06:07+00:00 host:root node info x\n",
	} {
		if err := f.write(p, text); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func runStatus(t *testing.T, f *fixture) (string, error) {
	t.Helper()
	err := f.m.Status(context.Background())
	return f.ui.Stdout(), err
}

// has fails unless a line of out matches re (whole lines).
func has(t *testing.T, out, re string) {
	t.Helper()
	if !regexp.MustCompile(`(?m)^` + re + `$`).MatchString(out) {
		t.Errorf("no line %q in:\n%s", re, out)
	}
}

func TestStatusHealthy(t *testing.T) {
	f := healthy(t)
	out, err := runStatus(t, f)
	if err != nil {
		t.Fatal(err)
	}
	log := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC).Local().Format("2006-01-02 15:04")
	want := "node manager nodemgr (host 1, 10.21.1.4)\n" +
		"  ok container  running since 2026-01-02 03:04, healthy, restarts: 2\n" +
		"  ok image      khaos-nodemgr:latest (0123456789ab)\n" +
		"  ok version    khaos 1.2.3, as this khaos\n" +
		"  ok conf       " + f.m.Conf + "\n" +
		"  ok keys       2 admin key(s), 1 sync key(s) (other hosts' managers)\n" +
		"  ok hostkey    SHA256:Ern95cOwq7Lc2OXGeU1sHOH4gWGjpeUHv2vWoU0FvPo — on a client: khaos host add 1 (compare it)\n" +
		"  ok sync       no WireGuard peers: nothing to sync\n" +
		"  ok log        " + f.state + "/khaos-nodemgr.log (last entry: " + log + ") — manager logs\n"
	if out != want {
		t.Errorf("%s\nwant\n%s", out, want)
	}
	// what 'khaos host import' reads
	ui := &uitest.Recorder{}
	f.m.UI = ui
	if err := f.m.Machine(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ui.Texts(uitest.Print), ""); got != "host=1\naddress=10.21.1.4\nhostkey=ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAICaNSHteD8du/vLpRkQYQlh9LhAjS3oXfBDFwyC6tARq\nfingerprint=SHA256:Ern95cOwq7Lc2OXGeU1sHOH4gWGjpeUHv2vWoU0FvPo\n" {
		t.Errorf("machine: %q", got)
	}
	if err := os.Remove(filepath.Join(f.state, "nodes/nodemgr/hostkeys/ssh_host_ed25519_key.pub")); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Machine(); err == nil || !strings.Contains(err.Error(), "has no host key yet") {
		t.Errorf("no key: %v", err)
	}
}

func TestStatusWarnings(t *testing.T) {
	f := healthy(t)
	f.engine.All[0].Image = "sha256:old"
	f.engine.All[0].Labels[model.LabelConf] = "/other/khaos.conf"
	f.engine.All[0].Labels[model.LabelMountRoots] = "/srv/a"
	f.engine.All[0].Health = "starting"
	if err := os.Remove(filepath.Join(f.state, "nodes/nodemgr/authorized_keys/nodemgr")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.state, LogName)); err != nil {
		t.Fatal(err)
	}
	out, err := runStatus(t, f)
	if err != nil {
		t.Fatalf("warnings only: %v", err)
	}
	has(t, out, `  ok container  running since .*, health check pending, restarts: 2`)
	has(t, out, `  !! image      khaos-nodemgr:latest was rebuilt since it started — sudo khaos manager start to update`)
	has(t, out, `  !! conf       started with /other/khaos.conf, not `+regexp.QuoteMeta(f.m.Conf)+` — manager start`)
	has(t, out, `  !! mounts     MOUNT_ROOTS changed \(it has: /srv/a; khaos.conf: none\) — manager start`)
	has(t, out, `  !! keys       no admin keys: only this host can use it — manager start --key-file <admin key.pub>`)
	has(t, out, `  ok log        .*khaos-nodemgr.log \(last entry: none\) — manager logs`)

	f = healthy(t)
	f.m.Roots = []string{"/srv/a", "/srv/b"}
	f.engine.All[0].Labels[model.LabelMountRoots] = "/srv/a,/srv/b"
	delete(f.engine.Images, "khaos-nodemgr:latest")
	f.engine.All[0].Labels[model.LabelConf] = ""
	f.m.Color = true
	out, _ = runStatus(t, f)
	has(t, out, `  ok mounts     host folders for --mount: /srv/a /srv/b`)
	has(t, out, `  \x1b\[1;33m!!\x1b\[0m image      khaos-nodemgr:latest isn't on this host any more \(it runs 0123456789ab\)`)
	has(t, out, `  \x1b\[1;33m!!\x1b\[0m conf       started with another khaos.conf, not .*`)
}

func TestStatusBroken(t *testing.T) {
	for _, c := range []struct {
		name  string
		prep  func(f *fixture)
		lines []string
	}{
		{"gone", func(f *fixture) { f.engine.All = nil }, []string{`  xx container  none — sudo khaos manager start --key-file <admin key.pub>`}},
		{"not ours", func(f *fixture) { f.engine.All[0].Labels[model.LabelNode] = model.KindKhaos }, []string{`  xx container  nodemgr exists, but isn't the node manager`}},
		{
			"unhealthy", func(f *fixture) { f.engine.All[0].Health = "unhealthy" },
			[]string{`  xx container  running since .*, unhealthy, restarts: 2 — docker inspect -f '\{\{json .State.Health\}\}' nodemgr`},
		},
		{
			"exited", func(f *fixture) { f.engine.All[0].State, f.engine.All[0].ExitCode = "exited", 137 },
			[]string{`  xx container  exited \(code 137\), restarts: 2 — docker logs nodemgr`},
		},
		{"created", func(f *fixture) { f.engine.All[0].State = "created" }, []string{`  xx container  created, restarts: 2 — docker logs nodemgr`}},
		{"another version", func(f *fixture) {
			f.engine.OnExec = func(dockertest.Call) (string, string, int) { return "khaos 0.0.0-dev+abc\n", "", 0 }
		}, []string{`  xx version    khaos 0.0.0-dev\+abc, not this khaos's 1.2.3: the host's commands are refused — make images, then manager start`}},
		{"no answer", func(f *fixture) {
			f.engine.OnExec = func(dockertest.Call) (string, string, int) { return "", "exec failed", 126 }
		}, []string{`  xx version    can't ask its khaos for its version \('khaos version' gave "exec failed", exit 126\) — docker logs nodemgr`}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := healthy(t)
			c.prep(f)
			out, err := runStatus(t, f)
			if what(err) != "the node manager isn't all right: the xx lines" {
				t.Errorf("%v", err)
			}
			for _, l := range c.lines {
				has(t, out, l)
			}
			if strings.Contains(c.name, "exited") && strings.Contains(out, "version") {
				t.Errorf("version asked of a stopped manager:\n%s", out)
			}
		})
	}
}

func TestStatusSync(t *testing.T) {
	ids := func(s ...string) []model.HostID {
		var out []model.HostID
		for _, x := range s {
			id, _ := model.ParseHostID(x)
			out = append(out, id)
		}
		return out
	}
	f := healthy(t)
	f.m.Peers = ids("12", "7", "1", "7")
	out, err := runStatus(t, f)
	if what(err) != "the node manager isn't all right: the xx lines" {
		t.Errorf("no sync key: %v", err)
	}
	has(t, out, `  xx sync       no sync key — khaos-setup.sh wg-keys, and exchange peer lines again`)

	f = healthy(t)
	f.m.Peers = ids("12", "7", "1", "7")
	if err := f.write("sync_key", "k"); err != nil {
		t.Fatal(err)
	}
	down := filepath.Join(f.state, "sync", ".down-12")
	if err := f.write("sync/.down-12", ""); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 2, 3, 4, 0, 0, time.Local)
	if err := os.Chtimes(down, at, at); err != nil {
		t.Fatal(err)
	}
	out, err = runStatus(t, f)
	if err != nil {
		t.Errorf("a warning only: %v", err)
	}
	if !strings.Contains(out, "  ok sync       host 7: proxy domains in sync (every 30s)\n"+
		"  !! sync       host 12: its node manager unreachable since 2026-01-02 03:04: is the tunnel up? its sync key exchanged?\n") {
		t.Errorf("each peer once, in order, not this host:\n%s", out)
	}
	// with why (khaos sync's): that, instead
	if err := f.write("sync/.down-12", "it refused your SSH key\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(down, at, at); err != nil {
		t.Fatal(err)
	}
	*f.ui = uitest.Recorder{}
	out, _ = runStatus(t, f)
	if !strings.Contains(out, "  !! sync       host 12: its node manager unreachable since 2026-01-02 03:04: it refused your SSH key\n") {
		t.Errorf("why:\n%s", out)
	}
	f.engine.All[0].State = "exited"
	*f.ui = uitest.Recorder{}
	out, _ = runStatus(t, f)
	has(t, out, `  xx sync       host 7: not syncing \(the manager isn't running\)`)
	has(t, out, `  xx sync       host 12: not syncing \(the manager isn't running\)`)
}

func TestStatusDockerDown(t *testing.T) {
	f := healthy(t)
	f.engine.Err = errors.New("no daemon")
	if _, err := runStatus(t, f); what(err) != "can't look at nodemgr" {
		t.Errorf("%v", err)
	}
}

func TestVersion(t *testing.T) {
	f := healthy(t)
	if v, err := Version(context.Background(), f.engine); err != nil || v != "1.2.3" {
		t.Errorf("%q %v", v, err)
	}
	f.engine.OnExec = func(dockertest.Call) (string, string, int) { return "something\n", "", 0 }
	if _, err := Version(context.Background(), f.engine); err == nil {
		t.Error("not a version")
	}
	f.engine.All = nil
	if _, err := Version(context.Background(), f.engine); !errors.Is(err, docker.ErrNotFound) {
		t.Errorf("%v", err)
	}
}
