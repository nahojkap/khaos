package model

import (
	"slices"
	"strings"
	"testing"
)

const testKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIIAfmne86hpBp8dMIX0sDF6e2ZDqL7Rx8ht8si3bjpFH"

func TestSSHKey(t *testing.T) {
	k, err := ParseSSHKey(testKey)
	if err != nil || k.String() != testKey || k.IsZero() {
		t.Fatalf("%v %v", k, err)
	}
	// as ssh-keygen -lf shows it
	if got := k.Fingerprint(); got != "SHA256:66f2Ohhc5TPM7lyAlRCDjzpP5xCTWhQLK378ambqRMM" {
		t.Error(got)
	}
	if !(SSHKey{}).IsZero() {
		t.Error("the zero key isn't zero")
	}
	for _, bad := range []string{
		"", testKey + " comment", testKey + "\n", "ssh-rsa " + testKey[12:], testKey[:len(testKey)-1],
		testKey + "A", " " + testKey, strings.Replace(testKey, " ", "  ", 1), "ssh-ed25519 " + strings.Repeat("-", 68),
	} {
		if _, err := ParseSSHKey(bad); err == nil || err.Error() != "not one ssh-ed25519 key" {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestCredsList(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []string
	}{
		{"-", nil},
		{"claude:0123456789ab", []string{"claude:0123456789ab"}},
		{"claude:0123456789ab,codex:aaaaaaaaaaaa", []string{"claude:0123456789ab", "codex:aaaaaaaaaaaa"}},
	} {
		got, err := ParseCredsList(c.in)
		if err != nil || !slices.Equal(got, c.want) || CredsList(got) != c.in {
			t.Errorf("%q: %q %v", c.in, got, err)
		}
	}
	for _, bad := range []string{
		"", "--", "claude", "claude:0123456789", "claude:0123456789AB", "claude:0123456789abc",
		"claude:0123456789ab,", ",claude:0123456789ab", "-,claude:0123456789ab", "claude:0123456789ab\n",
	} {
		if _, err := ParseCredsList(bad); err == nil || !strings.HasPrefix(err.Error(), "credentials must be") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, err := ParseCredsList("openai:0123456789ab"); err == nil || !strings.HasPrefix(err.Error(), "unknown provider 'openai'") {
		t.Error(err)
	}
}
