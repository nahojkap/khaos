package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/gate"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/ui"
)

// manager is khaos in a node manager: the gate, with Docker and chown faked and the
// state in a temporary directory.
type manager struct {
	a        *App
	out, err bytes.Buffer
	state    string
	engine   *dockertest.Engine
	execs    [][]string
}

func newManager(t *testing.T) *manager {
	t.Helper()
	m := &manager{engine: &dockertest.Engine{}}
	dir := t.TempDir()
	m.state = filepath.Join(dir, "state")
	if err := os.Mkdir(m.state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "khaos.conf"), []byte("HOST_ID=1\nSTATE_DIR="+m.state+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.a = &App{
		Table: Table(), UI: &ui.Term{Out: &m.out, Err: &m.err}, Script: "/s/khaos-nodes.sh",
		Env: []string{"KHAOS_CALLER=host:admin"},
		Exec: func(_ string, argv, _ []string) error {
			m.execs = append(m.execs, argv)
			return errors.New("exec: no such file")
		},
		Docker: func() (docker.Engine, error) { return m.engine, nil },
		Chown:  func(string, int, int) error { return nil },
		Now:    time.Now,
	}
	m.a.Gate = func() *gate.Gate {
		return &gate.Gate{
			Env: m.a.Env, Stdin: m.a.Stdin, UI: m.a.UI, Script: m.a.Script, Exec: m.a.Exec,
			Roles: func(context.Context, string) (string, error) { return "", nil },
			Umask: func(int) int { return 0 }, Now: time.Now,
			Conf: filepath.Join(dir, "khaos.conf"), SyncKeys: filepath.Join(dir, "sync"), Console: filepath.Join(dir, "console"),
			Ported: m.a.Ported,
		}
	}
	return m
}

// gate runs 'khaos gate' with args on stdin, as the host's khaos-nodes.sh sends them.
func (m *manager) gate(args ...string) int {
	m.out.Reset()
	m.err.Reset()
	m.a.Stdin = strings.NewReader(strings.Join(args, "\x00") + "\x00")
	return m.a.Main(context.Background(), []string{"gate"})
}

func TestVolumeThroughTheGate(t *testing.T) {
	m := newManager(t)
	if code := m.gate("volume", "create", "shared"); code != 0 || !strings.Contains(m.err.String(), "==> volume shared: ") {
		t.Fatalf("create: exit %d, %s", code, m.err.String())
	}
	if code := m.gate("volume", "create", "sets", "--owner", "2000:2000", "--mode", "750"); code != 0 {
		t.Fatalf("create sets: exit %d, %s", code, m.err.String())
	}
	st, err := os.Stat(filepath.Join(m.state, "volumes", "sets", "data"))
	if err != nil || st.Mode().Perm() != 0o750 {
		t.Errorf("sets: %v, %v", st, err)
	}
	m.engine.All = []docker.Container{{Name: "va", Labels: map[string]string{
		model.LabelNode: model.KindKhaos, model.LabelVolumes: "shared:/mounts/s:rw",
	}}}
	if code := m.gate("volume", "list"); code != 0 {
		t.Fatalf("list: exit %d, %s", code, m.err.String())
	}
	lines := strings.Split(strings.TrimSuffix(m.out.String(), "\n"), "\n")
	if len(lines) != 3 || strings.Join(strings.Fields(lines[0]), " ") != "NAME OWNER MODE SIZE USED-BY" ||
		!strings.HasPrefix(lines[1], "sets ") || !strings.HasSuffix(lines[1], " -") ||
		!strings.HasPrefix(lines[2], "shared ") || !strings.HasSuffix(lines[2], " va") {
		t.Errorf("list:\n%s", m.out.String())
	}
	if code := m.gate("volume", "remove", "shared"); code != 1 ||
		!strings.Contains(m.err.String(), "khaos: volume 'shared' is used by va (running or stopped)") {
		t.Errorf("remove in use: exit %d, %s", code, m.err.String())
	}
	m.engine.All = nil
	if code := m.gate("volume", "remove", "shared"); code != 0 {
		t.Errorf("remove: exit %d, %s", code, m.err.String())
	}
	if m.execs != nil {
		t.Errorf("the script ran: %q", m.execs)
	}
	log, err := os.ReadFile(filepath.Join(m.state, gate.LogName))
	if err != nil || !strings.Contains(string(log), "host:admin - volume create sets --owner 2000:2000 --mode 750\n") ||
		!strings.Contains(string(log), "host:admin - volume remove shared\n") {
		t.Errorf("audit log: %s, %v", log, err)
	}
}

func TestVolumeUsageErrors(t *testing.T) {
	m := newManager(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"volume", "create", "Bad"}, "invalid volume name 'Bad' (lowercase letters, digits and '-')"},
		{[]string{"volume", "create", "a_b"}, "invalid volume name 'a_b'"},
		{[]string{"volume", "create", "x", "--owner", "admin"}, "--owner: numeric UID:GID"},
		{[]string{"volume", "create", "x", "--owner", "9999999999:0"}, "--owner: UID and GID are at most 4294967294"},
		{[]string{"volume", "create", "x", "--mode", "9777"}, "--mode: 3 or 4 octal digits"},
		{[]string{"volume", "create", "x", "--size", "1g"}, "volume create: unknown option '--size'"},
		{[]string{"volume", "create", "x", "--mode"}, "volume create: --mode needs a value"},
		{[]string{"volume", "create"}, "volume create: missing NAME"},
		{[]string{"volume", "create", "a", "b"}, "volume create: too many arguments"},
		{[]string{"volume", "list", "x"}, "volume list: too many arguments"},
		{[]string{"volume", "remove", "Bad"}, "invalid volume name 'Bad'"},
		{[]string{"volume", "remove"}, "volume remove: missing NAME"},
		{[]string{"volume", "rename", "a", "b"}, "volume: create, list, remove"},
		{[]string{"volume"}, "volume: create, list, remove"},
	} {
		if code := m.gate(c.args...); code != 2 || !strings.Contains(m.err.String(), c.want) ||
			!strings.Contains(m.err.String(), "\nusage: khaos volume") {
			t.Errorf("%q: exit %d, %s", c.args, code, m.err.String())
		}
	}
	if _, err := os.Stat(filepath.Join(m.state, "volumes", "x")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused create made something: %v", err)
	}
	if m.execs != nil {
		t.Errorf("the script ran: %q", m.execs)
	}
}

func TestVolumeDockerFails(t *testing.T) {
	m := newManager(t)
	m.a.Docker = func() (docker.Engine, error) { return nil, errors.New("bad DOCKER_HOST") }
	if code := m.gate("volume", "list"); code != 1 || !strings.Contains(m.err.String(), "khaos: can't use Docker") {
		t.Errorf("exit %d, %s", code, m.err.String())
	}
}

// the group's help, inside the node manager and by 'khaos help'
func TestVolumeHelp(t *testing.T) {
	m := newManager(t)
	if code := m.gate("volume", "create", "--help"); code != 0 ||
		!strings.HasPrefix(m.out.String(), "Usage: khaos volume create NAME [--owner UID:GID] [--mode MODE]\n") {
		t.Errorf("exit %d, %s", code, m.out.String())
	}
	if r := run(t, nil, "help", "volume", "remove"); r.exit != 0 || !strings.HasPrefix(r.out, "Usage: khaos volume remove NAME\n") {
		t.Errorf("%+v", r)
	}
	if r := run(t, nil, "help"); strings.Contains(r.out, "volume create") {
		t.Errorf("the overview lists a group's commands:\n%s", r.out)
	}
}

// on a command line outside the node manager, volumes still go to khaos-nodes.sh, which
// takes them there
func TestVolumeOutsideTheManager(t *testing.T) {
	r := run(t, []string{"PATH=/usr/bin"}, "-H", "2", "volume", "list")
	if !slices.Equal(r.script, []string{"/s/khaos-nodes.sh", "-H", "2", "volume", "list"}) {
		t.Errorf("%+v", r)
	}
	a := &App{Table: Table()}
	for _, args := range [][]string{{}, {"volumes"}, {"manager", "status"}} {
		if a.Ported(args) != nil {
			t.Errorf("%q: ported", args)
		}
	}
	for _, args := range [][]string{
		{"volume", "list"},
		{"controller", "start"},
		{"controller", "status"}, // the host's: a usage error in the gate
		{"trust-group", "list"},
		{"trust-group", "link", "dev"},
		{"proxy", "domains"},
		{"proxy", "sync"},
		{"node", "list"},
		{"proxy", "start"},
		{"proxy", "stop"},
		{"proxy", "logs", "5"},
		{"cred", "login-create", "claude"},
		{"cred", "login-done"},
	} {
		if a.Ported(args) == nil {
			t.Errorf("%q: not ported", args) // link: a usage error here (the gate denies it before)
		}
	}
}

// nothing a caller sends reaches the terminal raw, or forges a line of the message
func TestVolumeErrorsArePrintable(t *testing.T) {
	m := newManager(t)
	for _, args := range [][]string{
		{"volume", "create", "x\x1b[2J\nfix: run rm -rf /"},
		{"volume", "create", "x", "--owner", "1\x1b]0;t\x07:0"},
		{"volume", "create", "x", "--\x1b[31mevil=1"},
		{"volume", "remove", "\u009b2Ja"}, // C1 CSI
	} {
		code := m.gate(args...)
		if code != 2 || strings.ContainsAny(m.err.String(), "\x1b\x07\u009b") || strings.Contains(m.err.String(), "\nfix: run") {
			t.Errorf("%q: exit %d, %q", args, code, m.err.String())
		}
	}
}
