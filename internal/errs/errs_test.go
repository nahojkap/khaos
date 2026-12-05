package errs

import (
	"errors"
	"fmt"
	"testing"
)

func TestExitCode(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want int
	}{
		{"nil", nil, 0},
		{"plain", errors.New("x"), 1},
		{"default", &Error{What: "x"}, 1},
		{"usage", Usagef("khaos x", "bad"), 2},
		{"usage, wrapped", fmt.Errorf("y: %w", &Error{What: "x", Exit: ExitUsage}), 2},
	} {
		if got := ExitCode(c.err); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

func TestRender(t *testing.T) {
	root := errors.New("dial: refused")
	e := &Error{
		What: "can't reach host 2", Why: "nothing listens there",
		Fix:   []string{"start it:\nsudo khaos manager start", "use --via"},
		Cause: fmt.Errorf("ssh: %w", root),
	}
	want := "khaos: can't reach host 2\n" +
		"  why: nothing listens there\n" +
		"  fix: start it:\n       sudo khaos manager start\n" +
		"   or: use --via\n"
	if got := Render(e, false); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if got := Render(e, true); got != want+"  cause: ssh: dial: refused\n  cause: dial: refused\n" {
		t.Errorf("debug: got:\n%s", got)
	}
	if got := Render(errors.New("plain"), true); got != "khaos: plain\n" {
		t.Errorf("plain: %q", got)
	}
	if got := Render(Usagef("khaos x [-y]", "x: unknown option '%s'", "-z"), false); got != "khaos: x: unknown option '-z'\nusage: khaos x [-y]\n" {
		t.Errorf("usage: %q", got)
	}
	shown := &Error{What: "host 2 refused or failed the command", Exit: 2, Shown: true}
	if got := Render(fmt.Errorf("x: %w", shown), false); got != "" || ExitCode(shown) != 2 {
		t.Errorf("shown: %q", got)
	}
	if got := Render(shown, true); got != "khaos: host 2 refused or failed the command\n" {
		t.Errorf("shown, debug: %q", got)
	}
	if !errors.Is(e, root) || e.Error() != "can't reach host 2: nothing listens there" {
		t.Error("cause or Error()")
	}
}
