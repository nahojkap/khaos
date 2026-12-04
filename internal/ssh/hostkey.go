package ssh

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/nahojkap/khaos/internal/errs"
)

// HostKey is the ed25519 host key ("ssh-ed25519 BASE64") of the node manager at t, over
// the route a command would take (identity, jump), as ssh sees it: it connects without
// logging in (no key, no password is offered) and keeps what the server showed.
// Nothing is trusted or recorded here: the caller shows it, and decides.
func (r Runner) HostKey(ctx context.Context, t Target, jump, alias string) (string, error) {
	c := Call{Target: t, Jump: jump}
	if err := c.check(); err != nil {
		return "", err
	}
	program := r.Program
	if program == "" {
		program = "ssh"
	}
	dir, err := os.MkdirTemp("", "khaos-hostkey-*")
	if err != nil {
		return "", &errs.Error{What: "can't run ssh", Why: "no temporary folder", Cause: err}
	}
	defer func() { _ = os.RemoveAll(dir) }()
	known, logf := filepath.Join(dir, "known_hosts"), filepath.Join(dir, "log")
	argv := []string{
		"-T", "-E", logf, "-o", "ConnectTimeout=10", "-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new", "-o", "UserKnownHostsFile=" + known,
		"-o", "GlobalKnownHostsFile=/dev/null", "-o", "HostKeyAlias=" + alias, "-o", "CheckHostIP=no",
		"-o", "HashKnownHosts=no", // as it is, to be found (Debian's ssh_config hashes)
		"-o", "HostKeyAlgorithms=ssh-ed25519",
		// no way in: it stops after the server's key, at the login
		"-o", "PreferredAuthentications=keyboard-interactive", "-o", "KbdInteractiveAuthentication=no",
		"-o", "IdentitiesOnly=yes", "-o", "IdentityFile=/dev/null",
	}
	if jump != "" {
		argv = append(argv, "-J", jump)
	}
	argv = append(argv, "--", t.Addr, "true")
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, program, argv...) // #nosec G204 -- an argv, no shell; see check
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	b, _ := os.ReadFile(known) // #nosec G304 -- our own temporary file
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) >= 3 && f[0] == alias && f[1] == "ssh-ed25519" {
			return f[1] + " " + f[2], nil
		}
	}
	if ctx.Err() != nil {
		return "", &errs.Error{What: "stopped", Cause: ctx.Err()}
	}
	var exit *exec.ExitError
	if runErr != nil && !errors.As(runErr, &exit) {
		return "", &errs.Error{What: "can't run ssh", Why: "is it installed?", Cause: runErr}
	}
	own, _ := os.ReadFile(logf) // #nosec G304 -- as above
	return "", Classify(t, string(own)+"\n"+stderr.String(), runErr)
}
