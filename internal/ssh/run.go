package ssh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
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

// Run sends the call. The remote command's stdout and stderr are passed on as they come
// (stderr redacted, a line at a time); ssh's own messages go to a log file of their own
// (-E), so a failure of ssh itself becomes a classified *errs.Error and doesn't reach the
// user as is. A failed remote command, which has said why on stderr, is an *errs.Error
// with its exit status: Shown if that went to c.Stderr.
func (r Runner) Run(ctx context.Context, c Call) error {
	if err := c.check(); err != nil {
		return err
	}
	program := r.Program
	if program == "" {
		program = "ssh"
	}
	logf, err := os.CreateTemp("", "khaos-ssh-*.log") // 0600
	if err != nil {
		return &errs.Error{What: "can't run ssh", Why: "no temporary file for its messages", Cause: err}
	}
	_ = logf.Close()
	defer func() { _ = os.Remove(logf.Name()) }()

	said := &lines{to: c.stderr(), secrets: c.Secrets}
	cmd := exec.CommandContext(ctx, program, c.argv(logf.Name())...) // #nosec G204 -- an argv, no shell; see check
	// Invariant: secrets never in an argv — Args go on stdin only.
	cmd.Stdin = strings.NewReader(nulJoin(c.Args))
	cmd.Stdout = c.Stdout
	cmd.Stderr = said
	err = cmd.Run()
	said.flush()

	var exit *exec.ExitError
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return &errs.Error{What: "stopped", Cause: ctx.Err()}
	case !errors.As(err, &exit):
		return &errs.Error{What: "can't run ssh", Why: "is it installed?", Cause: err}
	case exit.ExitCode() == ownFailure:
		// a jump host's ssh writes to stderr, not to the log
		own, _ := os.ReadFile(logf.Name()) // #nosec G304 -- our own temporary file
		return Classify(c.Target, util.Redact(string(own), c.Secrets...)+"\n"+said.kept.String(), err)
	}
	return &errs.Error{
		What:  fmt.Sprintf("host %s refused or failed the command", c.Target.Host),
		Why:   lastLine(said.kept.String()),
		Cause: err,
		Exit:  exit.ExitCode(),
		Shown: c.Stderr != nil,
	}
}

// lines passes what it gets on, a whole line at a time, with the secrets redacted (a
// secret split across two writes is still found), and keeps the last keep bytes.
type lines struct {
	to      io.Writer
	secrets []string
	part    []byte
	kept    bytes.Buffer
}

const keep = 64 << 10

func (l *lines) Write(p []byte) (int, error) {
	l.part = append(l.part, p...)
	if i := bytes.LastIndexByte(l.part, '\n'); i >= 0 {
		l.out(l.part[:i+1])
		l.part = append([]byte(nil), l.part[i+1:]...)
	}
	if len(l.part) > keep { // no newline for that long: pass it on anyway
		l.flush()
	}
	return len(p), nil
}

func (l *lines) flush() {
	if len(l.part) > 0 {
		l.out(l.part)
		l.part = nil
	}
}

func (l *lines) out(b []byte) {
	s := util.Redact(string(b), l.secrets...)
	_, _ = io.WriteString(l.to, s)
	l.kept.WriteString(s)
	if n := l.kept.Len(); n > keep {
		l.kept.Next(n - keep)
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

func (c Call) argv(logFile string) []string {
	argv := []string{"-T", "-E", logFile, "-o", "ConnectTimeout=10"}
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
