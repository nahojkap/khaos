package gate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/ui/uitest"
)

// a key and its fingerprint, as ssh-keygen -lf shows it
const (
	testKey = "AAAAC3NzaC1lZDI1NTE5AAAAICaNSHteD8du/vLpRkQYQlh9LhAjS3oXfBDFwyC6tARq"
	testFP  = "SHA256:Ern95cOwq7Lc2OXGeU1sHOH4gWGjpeUHv2vWoU0FvPo"
	script  = "/opt/khaos/khaos-nodes.sh"
	stamp   = "2026-12-02T08:00:00+00:00"
)

type world struct {
	dir, state string
	g          *Gate
	ui         *uitest.Recorder
	execs      [][]string // argv
	envs       [][]string
	umask      int
}

// newWorld is a node manager in a temporary directory: its khaos.conf, sync keys, the
// container's log, and an SSH login's auth file.
func newWorld(t *testing.T, env ...string) *world {
	t.Helper()
	w := &world{dir: t.TempDir(), ui: &uitest.Recorder{}, umask: -1}
	w.state = filepath.Join(w.dir, "state")
	if err := os.Mkdir(w.state, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(w.dir, "khaos.conf"), "HOST_ID=1\nSTATE_DIR="+w.state+"  # the state\n")
	write(t, filepath.Join(w.dir, "sync"), "restrict ssh-ed25519 SYNCKEY khaos-sync-h2\n")
	write(t, filepath.Join(w.dir, "console"), "")
	write(t, filepath.Join(w.dir, "auth"), "publickey ssh-ed25519 "+testKey+"\n")
	w.g = &Gate{
		Env: env, UI: w.ui, Roles: roles, Script: script,
		Exec: func(path string, argv, env []string) error {
			if path != argv[0] {
				t.Errorf("exec %s as %s", path, argv[0])
			}
			w.execs, w.envs = append(w.execs, argv), append(w.envs, env)
			return errors.New("exec: no such file")
		},
		Umask: func(m int) int { w.umask = m; return 0 },
		Now: func() time.Time {
			return time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
		},
		Conf: filepath.Join(w.dir, "khaos.conf"), SyncKeys: filepath.Join(w.dir, "sync"),
		Console: filepath.Join(w.dir, "console"),
	}
	return w
}

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (w *world) run(t *testing.T, args ...string) error {
	t.Helper()
	w.g.Stdin = strings.NewReader(nul(args...))
	return w.g.Run(context.Background())
}

func nul(args ...string) string {
	var b strings.Builder
	for _, a := range args {
		b.WriteString(a + "\x00")
	}
	return b.String()
}

func (w *world) log(t *testing.T) []string {
	t.Helper()
	return lines(t, filepath.Join(w.state, LogName))
}

func lines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func envOf(env []string, k string) (string, bool) {
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, k+"="); ok {
			return v, true
		}
	}
	return "", false
}

func TestHostCredSet(t *testing.T) {
	w := newWorld(t, "KHAOS_CALLER=host:admin", "PATH=/usr/bin", "KHAOS_TRUST=remote", "KHAOS_CLIENT=forged",
		"KHAOS_CRED_VALUE=stale", "KHAOS_TS_AUTHKEY=stale", "NODEMGR=0")
	err := w.run(t, "cred", "set", "gemini", "--value", "S3CR3T", "--tag", "t")
	if err == nil || !strings.Contains(err.Error(), "can't run "+script) {
		t.Errorf("after a failed exec: %v", err)
	}
	if w.umask != 0o022 {
		t.Errorf("umask %o", w.umask)
	}
	if want := [][]string{{script, "cred", "set", "gemini", "--tag", "t"}}; !reflect.DeepEqual(w.execs, want) {
		t.Fatalf("exec %q, want %q", w.execs, want)
	}
	env := w.envs[0]
	for k, want := range map[string]string{
		"NODEMGR": "1", "KHAOS_TRUST": "host", "KHAOS_CLIENT": "host:admin -", "KHAOS_CALLER": "host:admin",
		EnvCredValue: "S3CR3T", "PATH": "/usr/bin",
	} {
		if got, _ := envOf(env, k); got != want {
			t.Errorf("%s=%q, want %q", k, got, want)
		}
	}
	if _, ok := envOf(env, EnvTSAuthKey); ok {
		t.Error("the caller's KHAOS_TS_AUTHKEY was passed on")
	}
	for _, k := range gateEnv {
		n := 0
		for _, e := range env {
			if strings.HasPrefix(e, k+"=") {
				n++
			}
		}
		if n > 1 {
			t.Errorf("%s %d times", k, n)
		}
	}
	want := stamp + " host:admin - cred set gemini --value <redacted> --tag t"
	if got := w.log(t); !reflect.DeepEqual(got, []string{want}) {
		t.Errorf("log %q, want %q", got, want)
	}
	if got := lines(t, w.g.Console); !reflect.DeepEqual(got, []string{"khaos gate: " + want}) {
		t.Errorf("console %q", got)
	}
}

// over SSH, whatever the environment says: remote, the caller's fingerprint, no host
func TestSSHCallerCantPoseAsTheHost(t *testing.T) {
	w := newWorld(t, "SSH_CLIENT=10.21.2.3 51000 22", "KHAOS_CALLER=host:root", "KHAOS_TRUST=host", "KHAOS_CRED_VALUE=forged")
	w.g.Env = append(w.g.Env, "SSH_USER_AUTH="+filepath.Join(w.dir, "auth"))
	if err := w.run(t, "node", "add", "vx", "--key", "K", "--mount", "/srv:/mounts/x"); errs.ExitCode(err) != errs.ExitUsage ||
		!strings.Contains(err.Error(), "--mount (host folders) only from the host itself") {
		t.Errorf("--mount: %v", err)
	}
	_ = w.run(t, "node", "add", "vx", "--key", "K")
	if len(w.execs) != 1 {
		t.Fatalf("execs %q", w.execs)
	}
	env := w.envs[0]
	for k, want := range map[string]string{"KHAOS_TRUST": "remote", "KHAOS_CLIENT": "10.21.2.3 " + testFP} {
		if got, _ := envOf(env, k); got != want {
			t.Errorf("%s=%q, want %q", k, got, want)
		}
	}
	for _, k := range []string{"KHAOS_CALLER", EnvCredValue} {
		if v, ok := envOf(env, k); ok {
			t.Errorf("%s=%s passed on", k, v)
		}
	}
	got := w.log(t)
	want := []string{
		stamp + " 10.21.2.3 " + testFP + " DENIED: --mount (host folders) only from the host itself — node add vx --key K --mount /srv:/mounts/x",
		stamp + " 10.21.2.3 " + testFP + " node add vx --key K",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("log %q,\nwant %q", got, want)
	}
}

func TestDenied(t *testing.T) {
	w := newWorld(t, "SSH_CLIENT=10.21.2.3 51000 22")
	err := w.run(t, "controller", "start", "--ts-authkey", "S3CR3T")
	var e *errs.Error
	if !errors.As(err, &e) || e.Exit != errs.ExitUsage || !strings.HasPrefix(e.What, "'controller' is not allowed") {
		t.Errorf("%#v", err)
	}
	if w.execs != nil {
		t.Errorf("ran %q", w.execs)
	}
	log := strings.Join(w.log(t), "\n")
	if !strings.Contains(log, "DENIED: 'controller' is not allowed") || strings.Contains(log, "S3CR3T") {
		t.Errorf("log %q", log)
	}
}

// a caller can't break the log's lines, or the caller's terminal, with control characters
func TestControlCharacters(t *testing.T) {
	w := newWorld(t, "SSH_CLIENT=10.21.2.3 51000 22")
	err := w.run(t, "bad\ncmd\x1b[2J", "x\ny")
	if err == nil || strings.ContainsAny(err.Error(), "\n\x1b") {
		t.Errorf("%q", err)
	}
	_ = w.run(t, "node", "add", "web\nweb", "--key", "a\rb")
	got := w.log(t)
	if len(got) != 2 || strings.ContainsAny(strings.Join(got, ""), "\x1b\r") {
		t.Errorf("log %q", got)
	}
	if !strings.Contains(got[0], `DENIED: 'bad\x0acmd\x1b[2J' is not allowed`) || !strings.HasSuffix(got[0], `— $'bad\ncmd\x1b[2J' $'x\ny'`) {
		t.Errorf("log %q", got[0])
	}
}

func TestSyncKey(t *testing.T) {
	w := newWorld(t, "SSH_CLIENT=10.21.2.4 51000 22", "SSH_USER_AUTH="+filepath.Join(t.TempDir(), "auth"))
	write(t, envPath(w.g.Env, "SSH_USER_AUTH"), "publickey ssh-ed25519 SYNCKEY\n")
	if err := w.run(t, "node", "list"); err == nil || !strings.Contains(err.Error(), "sync keys may only read the proxy domain list") {
		t.Errorf("node list: %v", err)
	}
	_ = w.run(t, "proxy", "state")
	if want := [][]string{{script, "proxy", "state"}}; !reflect.DeepEqual(w.execs, want) {
		t.Errorf("exec %q", w.execs)
	}
	if got := w.log(t); len(got) != 1 || !strings.Contains(got[0], "DENIED: sync keys") {
		t.Errorf("log %q: only the denial, not every sync", got)
	}
}

func envPath(env []string, k string) string { v, _ := envOf(env, k); return v }

func TestInput(t *testing.T) {
	for in, want := range map[string][]string{
		"":               nil,
		"\x00":           {""},
		"a\x00b\x00":     {"a", "b"},
		"a\x00b":         {"a", "b"},
		"a\x00\x00b\x00": {"a", "", "b"},
	} {
		got, err := readArgs(strings.NewReader(in))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
	if _, err := readArgs(strings.NewReader(strings.Repeat("x", maxInput+1))); err == nil {
		t.Error("no limit")
	}
	w := newWorld(t, "KHAOS_CALLER=host:admin")
	w.g.Stdin = strings.NewReader(strings.Repeat("x", maxInput+1))
	if err := w.g.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "too much input") {
		t.Errorf("%v", err)
	}
	w.g.Stdin = strings.NewReader("")
	if err := w.g.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "no command") {
		t.Errorf("%v", err)
	}
	if w.execs != nil {
		t.Errorf("ran %q", w.execs)
	}
}

// khaos.conf is read, never run; the gate won't guess where the log goes
func TestConf(t *testing.T) {
	w := newWorld(t, "KHAOS_CALLER=host:admin")
	write(t, w.g.Conf, "STATE_DIR=$(touch /tmp/pwned)\n")
	err := w.run(t, "node", "list")
	if err == nil || !strings.Contains(err.Error(), "can't read the host's khaos.conf") || w.execs != nil {
		t.Errorf("%v %q", err, w.execs)
	}
	// none: /etc/khaos, as for the scripts
	if err := os.Remove(w.g.Conf); err != nil {
		t.Fatal(err)
	}
	if _, d, err := LoadConf(w.g.Conf); err != nil || d != "/etc/khaos" {
		t.Errorf("%q %v", d, err)
	}
}

// without its log the gate still works, and says so
func TestLogUnwritable(t *testing.T) {
	w := newWorld(t, "KHAOS_CALLER=host:admin")
	write(t, w.g.Conf, "STATE_DIR="+filepath.Join(w.dir, "missing")+"\n")
	_ = w.run(t, "node", "list")
	if len(w.execs) != 1 {
		t.Errorf("not run: %q", w.execs)
	}
	if got := w.ui.Texts(uitest.Warn); len(got) != 1 || !strings.Contains(got[0], "can't write the audit log") {
		t.Errorf("warnings %q", got)
	}
	// nor through a symlink
	if err := os.Symlink(filepath.Join(w.dir, "elsewhere"), filepath.Join(w.state, LogName)); err != nil {
		t.Fatal(err)
	}
	write(t, w.g.Conf, "STATE_DIR="+w.state+"\n")
	_ = w.run(t, "node", "list")
	if _, err := os.Stat(filepath.Join(w.dir, "elsewhere")); err == nil {
		t.Error("the log followed a symlink")
	}
}

func TestDockerFails(t *testing.T) {
	w := newWorld(t, "SSH_CLIENT=10.21.2.3 51000 22")
	err := w.run(t, "node", "remove", "broken")
	if err == nil || errs.ExitCode(err) != errs.ExitFailed || w.execs != nil {
		t.Errorf("%v %q", err, w.execs)
	}
	if got := w.log(t); len(got) != 1 || !strings.Contains(got[0], "FAILED: can't check the command: node remove broken") {
		t.Errorf("log %q", got)
	}
}

func TestIdentify(t *testing.T) {
	dir := t.TempDir()
	auth := filepath.Join(dir, "auth")
	write(t, auth, "password\npublickey ssh-ed25519 "+testKey+"\npublickey ssh-rsa OTHER\n")
	read := func(p string) ([]byte, error) { return os.ReadFile(p) }
	for _, c := range []struct {
		env  map[string]string
		want Caller
	}{
		{map[string]string{"KHAOS_CALLER": "host:admin"}, Caller{Host: "host:admin"}},
		{map[string]string{"KHAOS_CALLER": "host:"}, Caller{}},
		{map[string]string{"KHAOS_CALLER": "host:a b"}, Caller{}},
		{map[string]string{"KHAOS_CALLER": "host:" + strings.Repeat("a", 65)}, Caller{}},
		{map[string]string{"KHAOS_CALLER": "admin"}, Caller{}},
		{
			map[string]string{"KHAOS_CALLER": "host:admin", "SSH_CLIENT": "10.0.0.1 1 22", "SSH_USER_AUTH": auth},
			Caller{SSH: true, IP: "10.0.0.1", Key: testKey, Fingerprint: testFP},
		},
		{map[string]string{"SSH_CLIENT": "10.0.0.1 1 22", "SSH_USER_AUTH": filepath.Join(dir, "none")}, Caller{SSH: true, IP: "10.0.0.1"}},
	} {
		if got := identify(c.env, read); got != c.want {
			t.Errorf("%v: %+v, want %+v", c.env, got, c.want)
		}
	}
	if k, fp := publicKey("publickey ssh-ed25519 !!notbase64"); k != "!!notbase64" || fp != "" {
		t.Errorf("%q %q", k, fp)
	}
	if s := (Caller{SSH: true}).String(); s != "? ?" {
		t.Errorf("%q", s)
	}
}

func TestIsSyncKey(t *testing.T) {
	keys := []byte("# sync keys\nrestrict ssh-ed25519 AAA khaos-sync-h2\n\nrestrict ssh-ed25519 BBB khaos-sync-h3\n")
	for k, want := range map[string]bool{"AAA": true, "BBB": true, "": false, "khaos-sync-h2": false, "ssh-ed25519": false, "AA": false} {
		if isSyncKey(k, keys) != want {
			t.Errorf("%q: %v", k, !want)
		}
	}
	if isSyncKey("AAA", []byte("# restrict ssh-ed25519 AAA\n")) {
		t.Error("a comment")
	}
}

func TestCommand(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{a("cred", "set", "g", "--value", "S", "--tag", "a b"), "cred set g --value <redacted> --tag 'a b'"},
		{a("controller", "start", "--ts-authkey", "K"), "controller start --ts-authkey <redacted>"},
		{a("x", "--value", "--value", "S"), "x --value <redacted> <redacted>"},
		{a("x", "--value"), "x --value"},
		{a("x", ""), "x ''"},
	} {
		if got := command(c.args); got != c.want {
			t.Errorf("%q: %s, want %s", c.args, got, c.want)
		}
	}
	long := command(a("node", "add", strings.Repeat("é", 400)))
	if len(long) > maxCommand+len(" …") || !strings.HasSuffix(long, " …") || !strings.HasPrefix(long, "node add 'éé") {
		t.Errorf("%d %q", len(long), long[:20])
	}
}

func TestEngineRoles(t *testing.T) {
	ctx := context.Background()
	e := &dockertest.Engine{All: []docker.Container{
		{Name: "web", Labels: map[string]string{"khaos.node": "khaos"}},
		{Name: "ctl", Labels: map[string]string{"khaos.node": "controller"}},
		{Name: "other"},
	}}
	connects := 0
	role := EngineRoles(func() (docker.Engine, error) { connects++; return e, nil })
	for name, want := range map[string]string{"web": "khaos", "ctl": "controller", "other": "", "gone": ""} {
		if got, err := role(ctx, name); err != nil || got != want {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
	if connects != 1 {
		t.Errorf("connected %d times", connects)
	}
	e.Err = errDocker
	if _, err := role(ctx, "web"); !errors.Is(err, errDocker) {
		t.Errorf("%v", err)
	}
	if _, err := EngineRoles(func() (docker.Engine, error) { return nil, errDocker })(ctx, "web"); !errors.Is(err, errDocker) {
		t.Errorf("%v", err)
	}
}

// a ported command runs in this process, after the audit line; the script isn't exec'd
func TestPorted(t *testing.T) {
	w := newWorld(t, "SSH_CLIENT=10.21.2.3 51000 22")
	w.g.Env = append(w.g.Env, "SSH_USER_AUTH="+filepath.Join(w.dir, "auth"))
	var got *Request
	var asked [][]string
	logged := 0
	w.g.Ported = func(args []string) Handler {
		asked = append(asked, args)
		if args[0] != "volume" {
			return nil
		}
		return func(_ context.Context, r *Request) error {
			got, logged = r, len(w.log(t))
			return errors.New("from the handler")
		}
	}
	if err := w.run(t, "volume", "create", "v", "--mode", "750"); err == nil || err.Error() != "from the handler" {
		t.Errorf("the handler's error isn't returned: %v", err)
	}
	want := &Request{
		Args: []string{"volume", "create", "v", "--mode", "750"}, Trust: TrustRemote,
		Client: "10.21.2.3 " + testFP, StateDir: w.state,
	}
	if host, _ := got.Conf.Scalar("HOST_ID"); host != "1" {
		t.Errorf("the request's conf: HOST_ID %q", host)
	}
	got.Conf = nil
	if !reflect.DeepEqual(got, want) || logged != 1 || w.execs != nil {
		t.Errorf("request %+v (want %+v), %d log lines when it ran, execs %q", got, want, logged, w.execs)
	}
	// not ported: the script
	_ = w.run(t, "node", "list")
	if len(w.execs) != 1 || w.execs[0][1] != "node" {
		t.Errorf("execs %q", w.execs)
	}
	// denied: never asked
	asked = nil
	if err := w.run(t, "volume", "rename", "a", "b"); errs.ExitCode(err) != errs.ExitUsage || asked != nil {
		t.Errorf("denied: %v, asked %q", err, asked)
	}
}

// the host's secrets reach a ported command as Secrets, not as arguments
func TestPortedSecrets(t *testing.T) {
	w := newWorld(t, "KHAOS_CALLER=host:admin")
	var got *Request
	w.g.Ported = func([]string) Handler {
		return func(_ context.Context, r *Request) error { got = r; return nil }
	}
	if err := w.run(t, "cred", "set", "claude", "--value", "S3CR3T"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Args, []string{"cred", "set", "claude"}) || got.Trust != TrustHost ||
		got.Client != "host:admin -" || got.Secrets[EnvCredValue].Reveal() != "S3CR3T" || len(got.Secrets) != 1 {
		t.Errorf("%+v", got)
	}
}
