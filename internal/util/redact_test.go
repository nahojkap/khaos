package util

import "testing"

func TestRedact(t *testing.T) {
	for _, c := range []struct {
		in, want string
		secrets  []string
	}{
		{"a tok b tok", "a <redacted> b <redacted>", []string{"tok"}},
		{"tok-long", "<redacted>", []string{"tok", "tok-long"}},
		{"unchanged", "unchanged", []string{""}},
		{"unchanged", "unchanged", nil},
	} {
		if got := Redact(c.in, c.secrets...); got != c.want {
			t.Errorf("%q %v: %q, want %q", c.in, c.secrets, got, c.want)
		}
	}
}
