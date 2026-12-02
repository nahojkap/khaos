package util

import (
	"os/exec"
	"strings"
	"testing"
	"unicode"
)

var quoteCases = map[string]string{
	"":                 "''",
	"node":             "node",
	"a/b-c_d.e:f,g@h%": "a/b-c_d.e:f,g@h%",
	"a b":              "'a b'",
	"it's":             `'it'\''s'`,
	"$(id)":            "'$(id)'",
	"a\nb":             `$'a\nb'`,
	"\x1b[31m":         `$'\x1b[31m'`,
	"x\xff'\\":         `$'x\xff\'\\'`,
	"é":                "'é'",
	"x\u0085":          `$'x\u0085'`, // a C1 control character
}

func TestQuote(t *testing.T) {
	for in, want := range quoteCases {
		got := Quote(in)
		if got != want {
			t.Errorf("Quote(%q) = %s, want %s", in, got, want)
		}
		if strings.IndexFunc(got, unicode.IsControl) >= 0 {
			t.Errorf("Quote(%q) has a control character", in)
		}
	}
}

// bash reads each quoted word back as the original
func TestQuoteRoundTrip(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	for in := range quoteCases {
		if in == "x\u0085" {
			continue // bash's \u depends on the locale
		}
		out, err := exec.Command(bash, "-c", "printf %s "+Quote(in)).Output() // #nosec G204 -- the test's own strings
		if err != nil || string(out) != in {
			t.Errorf("bash read %s as %q (%v), want %q", Quote(in), out, err, in)
		}
	}
}

func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"plain 'text'": "plain 'text'",
		"a\nb":         `a\x0ab`,
		"\x1b[2J":      `\x1b[2J`,
		"\xffé":        `\xffé`,
		"x\u0085":      `x\u0085`,
	} {
		if got := Printable(in); got != want {
			t.Errorf("Printable(%q) = %q, want %q", in, got, want)
		}
	}
}
