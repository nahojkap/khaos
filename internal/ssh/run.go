package ssh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/util"
)

// ownFailure is the exit status ssh uses for its own failures.
const ownFailure = 255

// Call is one command sent to a node manager.
type Call struct {
	Target   Target
	Identity string   // -i
	Jump     string   // -J
	Options  []string // further -o values
	Args     []string // for the node manager; may hold secrets
	Secrets  []string // blanked out wherever ssh repeats them
	Stdout   io.Writer
	Stderr   io.Writer // gets the remote command's stderr
}

// Runner runs ssh; Program is its path, for tests.
type Runner struct{ Program string }

// Run sends the call. A failure of ssh itself becomes a classified *errs.Error; a failed
// remote command, which has said why on stderr, an *errs.Error with its exit status.
func (r Runner) Run(ctx context.Context, c Call) error {
	if err := c.check(); err != nil {
		return err
	}
	program := r.Program
	if program == "" {
		program = "ssh"
	}
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, program, c.argv()...) // #nosec G204 -- an argv, no shell; see check
	// Invariant: secrets never in an argv — Args go on stdin only.
	cmd.Stdin = strings.NewReader(nulJoin(c.Args))
	cmd.Stdout = c.Stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	said := util.Redact(stderr.String(), c.Secrets...)

	var exit *exec.ExitError
	switch {
	case err == nil:
		_, _ = io.WriteString(c.stderr(), said)
		return nil
	case ctx.Err() != nil:
		return &errs.Error{What: "stopped", Cause: ctx.Err()}
	case !errors.As(err, &exit):
		return &errs.Error{What: "can't run ssh", Why: "is it installed?", Cause: err}
	case exit.ExitCode() == ownFailure:
		return Classify(c.Target, said, err)
	}
	_, _ = io.WriteString(c.stderr(), said)
	return &errs.Error{
		What:  fmt.Sprintf("host %s refused or failed the command", c.Target.Host),
		Why:   lastLine(said),
		Cause: err,
		Exit:  exit.ExitCode(),
	}
}

func (c Call) stderr() io.Writer {
	if c.Stderr == nil {
		return io.Discard
	}
	return c.Stderr
}

// check refuses what ssh would take for an option, or the node manager for two arguments.
func (c Call) check() error {
	if c.Target.Addr == "" || strings.HasPrefix(c.Target.Addr, "-") || strings.HasPrefix(c.Jump, "-") {
		return &errs.Error{What: "bad ssh address", Exit: errs.ExitUsage}
	}
	for _, a := range c.Args {
		if strings.ContainsRune(a, 0) {
			return &errs.Error{What: "an argument contains a NUL byte", Exit: errs.ExitUsage}
		}
	}
	return nil
}

func (c Call) argv() []string {
	argv := []string{"-T", "-o", "ConnectTimeout=10"}
	for _, o := range c.Options {
		argv = append(argv, "-o", o)
	}
	if c.Identity != "" {
		argv = append(argv, "-i", c.Identity)
	}
	if c.Jump != "" {
		argv = append(argv, "-J", c.Jump)
	}
	return append(argv, "--", c.Target.Addr, "nodemgr")
}

// nulJoin ends every argument with a NUL, as the node manager's gate reads them.
func nulJoin(args []string) string {
	var b strings.Builder
	for _, a := range args {
		b.WriteString(a)
		b.WriteByte(0)
	}
	return b.String()
}
