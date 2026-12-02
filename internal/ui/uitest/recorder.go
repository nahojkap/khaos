// Package uitest has a fake ui.UI for unit tests: it keeps each call instead of printing.
package uitest

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/nahojkap/khaos/internal/ui"
)

// Kind is which UI method was called.
type Kind string

// The kinds of call.
const (
	Log   Kind = "log"
	Warn  Kind = "warn"
	Print Kind = "print"
	Error Kind = "error"
	Table Kind = "table"
	JSON  Kind = "json"
)

// Call is one call to the UI. Text is the formatted text (Log, Warn, Print, Error) or the
// JSON (JSON); Header and Rows are a Table's.
type Call struct {
	Kind   Kind
	Text   string
	Header []string
	Rows   [][]string
}

// Recorder is a fake UI: use it, then look at Calls. It's safe for concurrent use.
type Recorder struct {
	mu    sync.Mutex
	calls []Call
}

var _ ui.UI = (*Recorder)(nil)

// Calls is every call so far, in order.
func (r *Recorder) Calls() []Call {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Call(nil), r.calls...)
}

// Texts is the Text of each call of this kind, in order.
func (r *Recorder) Texts(k Kind) []string {
	var t []string
	for _, c := range r.Calls() {
		if c.Kind == k {
			t = append(t, c.Text)
		}
	}
	return t
}

// Stdout is what a Term would have written to stdout, but tables as tab-separated lines.
func (r *Recorder) Stdout() string {
	var b strings.Builder
	for _, c := range r.Calls() {
		switch c.Kind {
		case Print, JSON:
			b.WriteString(c.Text)
		case Table:
			for _, row := range append([][]string{c.Header}, c.Rows...) {
				b.WriteString(strings.Join(row, "\t") + "\n")
			}
		}
	}
	return b.String()
}

func (r *Recorder) add(c Call) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, c)
}

// Logf implements ui.UI.
func (r *Recorder) Logf(format string, args ...any) {
	r.add(Call{Kind: Log, Text: fmt.Sprintf(format, args...)})
}

// Warnf implements ui.UI.
func (r *Recorder) Warnf(format string, args ...any) {
	r.add(Call{Kind: Warn, Text: fmt.Sprintf(format, args...)})
}

// Printf implements ui.UI.
func (r *Recorder) Printf(format string, args ...any) {
	r.add(Call{Kind: Print, Text: fmt.Sprintf(format, args...)})
}

// Errorf implements ui.UI.
func (r *Recorder) Errorf(format string, args ...any) {
	r.add(Call{Kind: Error, Text: fmt.Sprintf(format, args...)})
}

// Table implements ui.UI. It keeps copies, so the caller may reuse its slices.
func (r *Recorder) Table(header []string, rows [][]string) error {
	c := Call{Kind: Table, Header: append([]string(nil), header...)}
	for _, row := range rows {
		c.Rows = append(c.Rows, append([]string(nil), row...))
	}
	r.add(c)
	return nil
}

// JSON implements ui.UI, encoding v as a Term would.
func (r *Recorder) JSON(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	r.add(Call{Kind: JSON, Text: string(b) + "\n"})
	return nil
}
