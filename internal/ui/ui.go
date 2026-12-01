// Package ui is all of khaos's output: results on stdout; progress and warnings on stderr,
// coloured only on a terminal. Nothing else prints.
package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
)

// UI writes a command's output.
type UI struct {
	Out   io.Writer // results
	Err   io.Writer // progress, warnings, errors
	Color bool      // on Err
}

// New is a UI on these files, in colour if err is a terminal and NO_COLOR isn't set.
func New(out, err *os.File) *UI {
	color := false
	if st, e := err.Stat(); e == nil && os.Getenv("NO_COLOR") == "" {
		color = st.Mode()&os.ModeCharDevice != 0
	}
	return &UI{Out: out, Err: err, Color: color}
}

// Logf says what's being done.
func (u *UI) Logf(format string, args ...any) { u.mark("==>", "34", format, args...) }

// Warnf says what went wrong without stopping the command.
func (u *UI) Warnf(format string, args ...any) { u.mark("!!", "33", format, args...) }

// Printf writes a result.
func (u *UI) Printf(format string, args ...any) { _, _ = fmt.Fprintf(u.Out, format, args...) }

// Errorf writes to the error output as is (a rendered error).
func (u *UI) Errorf(format string, args ...any) { _, _ = fmt.Fprintf(u.Err, format, args...) }

func (u *UI) mark(sign, color, format string, args ...any) {
	if u.Color {
		sign = "\x1b[1;" + color + "m" + sign + "\x1b[0m"
	}
	_, _ = fmt.Fprintf(u.Err, "%s %s\n", sign, fmt.Sprintf(format, args...))
}

// Table writes rows in aligned columns, the header first.
func (u *UI) Table(header []string, rows [][]string) error {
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

// JSON writes v as one indented document (--json).
func (u *UI) JSON(v any) error {
	e := json.NewEncoder(u.Out)
	e.SetIndent("", "  ")
	return e.Encode(v)
}
