package conf

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/nahojkap/khaos/internal/store"
)

// khaos.conf is changed only by khaos on the host, for what it starts ('proxy start'), and
// only with checked values: root sources the file (khaos-setup.sh). It's written in place:
// the node manager has it bind-mounted, and a new file would leave it reading the old one.

var (
	// plain values only: nothing a shell would expand or end a quoted string with; the
	// comment (why) on one line
	plainValue = regexp.MustCompile(`\A[A-Za-z0-9_.:/@,=+%-]*\z`)
	plainWhy   = regexp.MustCompile(`\A[^\x00-\x1f\x7f]*\z`) // a comment's: one line
)

// Append adds value to the array name, after a comment saying why (and when):
//
//	# added by khaos (2026-12-04): why
//	NAME+=( "value" )
func Append(path, name, value, why string, now time.Time) error {
	if err := check(name, value, why); err != nil {
		return err
	}
	return edit(path, func(text string) (string, error) {
		return withNewline(text) + fmt.Sprintf("\n# added by khaos (%s): %s\n%s+=( \"%s\" )\n",
			now.Format(time.DateOnly), why, name, value), nil
	})
}

// Set makes the first NAME= line NAME="value", with a comment saying why, and drops the
// others; without one, the line is added at the end. An array (NAME=( …) isn't Set.
func Set(path, name, value, why string) error {
	if err := check(name, value, why); err != nil {
		return err
	}
	line := fmt.Sprintf("%s=\"%s\"   # set by khaos: %s", name, value, why)
	return edit(path, func(text string) (string, error) {
		lines := strings.SplitAfter(text, "\n")
		var b strings.Builder
		done := false
		for _, l := range lines {
			if !strings.HasPrefix(l, name+"=") {
				b.WriteString(l)
				continue
			}
			if strings.HasPrefix(l, name+"=(") {
				return "", fmt.Errorf("%s is an array there", name)
			}
			if !done {
				b.WriteString(line + "\n")
				done = true
			}
		}
		if !done {
			return withNewline(b.String()) + line + "\n", nil
		}
		return b.String(), nil
	})
}

func check(name, value, why string) error {
	switch {
	case !nameRE.MatchString(name):
		return fmt.Errorf("not a setting's name: %q", name)
	case !plainValue.MatchString(value):
		return fmt.Errorf("%s: not a plain value: %q", name, value)
	case !plainWhy.MatchString(why):
		return fmt.Errorf("%s: not a plain comment: %q", name, why)
	}
	return nil
}

// edit changes the file at path (a real path: a symlink isn't followed) in place, if the
// result still parses.
func edit(path string, change func(string) (string, error)) error {
	data, err := store.Read(path)
	if err != nil {
		return err
	}
	if _, err := Parse(string(data)); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	text, err := change(string(data))
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if _, err := Parse(text); err != nil {
		return fmt.Errorf("%s: the change wouldn't parse: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW, 0) // #nosec G304 -- the host's khaos.conf, by its root
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func withNewline(s string) string {
	if s != "" && !strings.HasSuffix(s, "\n") {
		return s + "\n"
	}
	return s
}
