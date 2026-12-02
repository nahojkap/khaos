// Package ui is all of khaos's output: results on stdout; progress and warnings on stderr,
// coloured only on a terminal. Nothing else prints.
//
// Commands write through the UI interface; Term is the real one, and uitest.Recorder a fake
// that keeps what was written, call by call.
package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
)

// UI is where a command's output goes.
type UI interface {
	// Logf says what's being done (stderr).
	Logf(format string, args ...any)
	// Warnf says what went wrong without stopping the command (stderr).
	Warnf(format string, args ...any)
	// Printf writes a result (stdout).
	Printf(format string, args ...any)
	// Errorf writes to the error output as is: a rendered error.
	Errorf(format string, args ...any)
	// Table writes rows in aligned columns, the header first (stdout).
	Table(header []string, rows [][]string) error
	// JSON writes v as one indented document (stdout, --json).
	JSON(v any) error
}

var _ UI = (*Term)(nil)

// Term writes to a pair of writers: the terminal, or whatever stdout and stderr are.
type Term struct {
	Out   io.Writer // results
	Err   io.Writer // progress, warnings, errors
	Color bool      // on Err
}

// New is a Term on these files, in colour if err is a terminal and NO_COLOR isn't set.
func New(out, err *os.File) *Term {
	color := false
	if st, e := err.Stat(); e == nil && os.Getenv("NO_COLOR") == "" {
		color = st.Mode()&os.ModeCharDevice != 0
	}
	return &Term{Out: out, Err: err, Color: color}
}

// Logf implements UI.
func (u *Term) Logf(format string, args ...any) { u.mark("==>", "34", format, args...) }

// Warnf implements UI.
func (u *Term) Warnf(format string, args ...any) { u.mark("!!", "33", format, args...) }

// Printf implements UI.
func (u *Term) Printf(format string, args ...any) { _, _ = fmt.Fprintf(u.Out, format, args...) }

// Errorf implements UI.
func (u *Term) Errorf(format string, args ...any) { _, _ = fmt.Fprintf(u.Err, format, args...) }

func (u *Term) mark(sign, color, format string, args ...any) {
	if u.Color {
		sign = "\x1b[1;" + color + "m" + sign + "\x1b[0m"
	}
	_, _ = fmt.Fprintf(u.Err, "%s %s\n", sign, fmt.Sprintf(format, args...))
}

// Table implements UI.
func (u *Term) Table(header []string, rows [][]string) error {
	w := tabwriter.NewWriter(u.Out, 0, 0, 2, ' ', 0)
	for _, row := range append([][]string{header}, rows...) {
		for i, cell := range row {
			if i > 0 {
				_, _ = io.WriteString(w, "\t")
			}
			_, _ = io.WriteString(w, cell)
		}
		_, _ = io.WriteString(w, "\n")
	}
	return w.Flush()
}

// JSON implements UI.
func (u *Term) JSON(v any) error {
	e := json.NewEncoder(u.Out)
	e.SetIndent("", "  ")
	return e.Encode(v)
}
