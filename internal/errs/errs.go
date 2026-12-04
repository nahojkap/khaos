package errs

import (
	"errors"
	"fmt"
	"strings"
)

// The exit codes of every khaos command.
const (
	ExitOK      = 0
	ExitFailed  = 1
	ExitUsage   = 2 // a bad option or argument
	ExitPartial = 3 // partly done: e.g. stored, but one node didn't get it
)

// Error is a failure as the user sees it. What and Why are lower case, without a final
// period; a Fix is a command to run whenever there is one.
type Error struct {
	What  string   // what failed, naming the object: "can't reach host 2"
	Why   string   // in the user's terms, not a library's
	Fix   []string // what to do; further entries are alternatives
	Usage string   // the one usage line, for a usage error
	Cause error    // shown only with --debug
	Exit  int      // 0 means ExitFailed
	// Shown: the user has seen why already (a node manager said it): Render adds
	// nothing, but with --debug.
	Shown bool
}

// Error is what failed and why, on one line.
func (e *Error) Error() string {
	if e.Why == "" {
		return e.What
	}
	return e.What + ": " + e.Why
}

// Unwrap gives the cause to errors.Is and errors.As.
func (e *Error) Unwrap() error { return e.Cause }

// Usagef is a usage error (exit 2) for a command with this usage line.
func Usagef(usage, format string, args ...any) *Error {
	return &Error{What: fmt.Sprintf(format, args...), Usage: usage, Exit: ExitUsage}
}

// ExitCode is the exit code for err: 0 for nil, 1 unless an *Error in its chain says
// otherwise.
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	var e *Error
	if errors.As(err, &e) && e.Exit != 0 {
		return e.Exit
	}
	return ExitFailed
}

// Render is the message for err, as lines ending in a newline:
//
//	khaos: can't reach the node manager of host 2
//	  why: it refused your SSH key
//	  fix: give the key: khaos -H 2 -i KEY …
//
// The cause chain follows only with debug.
func Render(err error, debug bool) string {
	var b strings.Builder
	var e *Error
	if !errors.As(err, &e) {
		e = &Error{What: err.Error()}
	}
	if e.Shown && !debug {
		return ""
	}
	fmt.Fprintf(&b, "khaos: %s\n", e.What)
	if e.Why != "" {
		field(&b, "why", e.Why)
	}
	for i, f := range e.Fix {
		if i == 0 {
			field(&b, "fix", f)
		} else {
			field(&b, " or", f)
		}
	}
	if e.Usage != "" {
		fmt.Fprintf(&b, "usage: %s\n", e.Usage)
	}
	if debug {
		for c := e.Cause; c != nil; c = errors.Unwrap(c) {
			field(&b, "cause", c.Error())
		}
	}
	return b.String()
}

// field writes "  name: text", further lines of text aligned under the first.
func field(b *strings.Builder, name, text string) {
	indent := "\n" + strings.Repeat(" ", len(name)+4)
	fmt.Fprintf(b, "  %s: %s\n", name, strings.ReplaceAll(strings.TrimRight(text, "\n"), "\n", indent))
}
