package ssh

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nahojkap/khaos/internal/errs"
)

var target = Target{Host: "2", Addr: "nodemgr@10.21.2.4"}

func TestClassify(t *testing.T) {
	for _, c := range []struct{ stderr, why, fix string }{
		{"nodemgr@10.21.2.4: Permission denied (publickey).", "refused your SSH key", "-H 2 -i KEY"},
		{"Received disconnect: 2: Too many authentication failures", "refused your SSH key", "-i KEY"},
		{"@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @\nHost key verification failed.", "isn't the recorded one", "khaos host add 2 --replace"},
		{"No ED25519 host key is known for 10.21.2.4 and you have requested strict checking.\nHost key verification failed.", "doesn't know", "khaos host add 2"},
		{"Host key verification failed.", "couldn't be verified", "--replace"},
		{"ssh: Could not resolve hostname nodemgr.ctl.h2.khaos.internal: Name or service not known", "doesn't resolve", "--via ADDR"},
		{"ssh: connect to host 10.21.2.4 port 22: Connection timed out", "unreachable", "khaos status"},
		{"ssh: connect to host 10.21.2.4 port 22: No route to host", "unreachable", "khaos status"},
		{"ssh: connect to host 10.21.2.4 port 22: Connection refused", "isn't running", "khaos manager start"},
		{"channel 0: open failed: connect failed: No route to host\nstdio forwarding failed\nConnection closed by UNKNOWN port 65535", "jump host", "-J"},
		{"channel 0: open failed: connect failed: Connection refused", "jump host", "-J"},
		{"noise\nkex_exchange: something new\n", "kex_exchange: something new", "--debug"},
		{"", "without saying why", "--debug"},
	} {
		e := Classify(target, c.stderr, errors.New("exit status 255"))
		if !strings.Contains(e.Why, c.why) || !strings.Contains(strings.Join(e.Fix, "\n"), c.fix) {
			t.Errorf("%q:\n  why %q, want %q\n  fix %q, want %q", c.stderr, e.Why, c.why, e.Fix, c.fix)
		}
		if e.What != "can't reach the node manager of host 2 (nodemgr@10.21.2.4)" || e.Cause == nil || errs.ExitCode(e) != 1 {
			t.Errorf("%q: %+v", c.stderr, e)
		}
	}
	sudo := target
	sudo.Sudo = true
	if e := Classify(sudo, "Permission denied (publickey)", nil); !strings.Contains(e.Fix[0], "--preserve-env=SSH_AUTH_SOCK") {
		t.Errorf("sudo: %q", e.Fix)
	}
}

// fakeSSH is a Runner whose ssh records its argv and stdin and then runs script.
func fakeSSH(t *testing.T, script string) (Runner, func(string) string) {
	t.Helper()
	d := t.TempDir()
	p := filepath.Join(d, "ssh")
	sh := "#!/bin/sh\nprintf '%s\\n' \"$@\" >" + d + "/argv\ncat >" + d + "/stdin\n" + script + "\n"
	if err := os.WriteFile(p, []byte(sh), 0o700); err != nil {
		t.Fatal(err)
	}
	return Runner{p}, func(f string) string {
		b, err := os.ReadFile(filepath.Join(d, f))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

func TestRun(t *testing.T) {
	r, file := fakeSSH(t, "echo out; echo note >&2")
	var out, errOut bytes.Buffer
	err := r.Run(context.Background(), Call{
		Target: target, Identity: "key", Jump: "admin@b", Options: []string{"BatchMode=yes"},
		Args: []string{"cred", "set", "x; rm -rf /", "--value", "tok-MARKER", ""}, Secrets: []string{"tok-MARKER"},
		Stdout: &out, Stderr: &errOut,
	})
	if err != nil || out.String() != "out\n" || errOut.String() != "note\n" {
		t.Fatalf("%v, out %q, err %q", err, out.String(), errOut.String())
	}
	want := "-T\n-o\nConnectTimeout=10\n-o\nBatchMode=yes\n-i\nkey\n-J\nadmin@b\n--\nnodemgr@10.21.2.4\nnodemgr\n"
	if got := file("argv"); got != want {
		t.Errorf("argv %q, want %q", got, want)
	}
	if got := file("stdin"); got != "cred\x00set\x00x; rm -rf /\x00--value\x00tok-MARKER\x00\x00" {
		t.Errorf("stdin %q", got)
	}
}

func TestRunFailures(t *testing.T) {
	call := Call{Target: target, Args: []string{"a", "tok-MARKER"}, Secrets: []string{"tok-MARKER"}}
	for _, c := range []struct {
		script, why string
		exit        int
	}{
		{"echo 'Connection refused: tok-MARKER' >&2; exit 255", "isn't running", 1},
		{"echo 'nodemgr: no tok-MARKER' >&2; exit 2", "nodemgr: no <redacted>", 2},
	} {
		r, _ := fakeSSH(t, c.script)
		var errOut bytes.Buffer
		call.Stderr = &errOut
		err := r.Run(context.Background(), call)
		if err == nil || errs.ExitCode(err) != c.exit || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v", c.script, err)
			continue
		}
		if all := errs.Render(err, true) + errOut.String(); strings.Contains(all, "MARKER") {
			t.Errorf("a secret in: %s", all)
		}
	}
	if err := (Runner{"/nonexistent/ssh"}).Run(context.Background(), call); err == nil || !strings.Contains(err.Error(), "can't run ssh") {
		t.Errorf("no ssh: %v", err)
	}
}

func TestRunRefuses(t *testing.T) {
	r, _ := fakeSSH(t, "")
	for name, c := range map[string]Call{
		"option as address": {Target: Target{Addr: "-oProxyCommand=x"}},
		"option as jump":    {Target: target, Jump: "-oProxyCommand=x"},
		"no address":        {},
		"NUL":               {Target: target, Args: []string{"a\x00b"}},
	} {
		if err := r.Run(context.Background(), c); errs.ExitCode(err) != errs.ExitUsage {
			t.Errorf("%s: %v", name, err)
		}
	}
}
