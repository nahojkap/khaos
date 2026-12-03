package model

import (
	"slices"
	"strings"
	"testing"
)

func TestParseKeys(t *testing.T) {
	k1 := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIIAfmne86hpBp8dMIX0sDF6e2ZDqL7Rx8ht8si3bjpFH me@x"
	k2 := "ecdsa-sha2-nistp256 AAAAE2VjZHNh=="
	k3 := "sk-ssh-ed25519@openssh.com AAAAGnNr"
	got, err := ParseKeys("# mine\n" + k1 + "\r\n\n" + k2 + "\n" + k3)
	if err != nil || !slices.Equal(got, []string{k1, k2, k3}) {
		t.Fatalf("%q %v", got, err)
	}
	for _, bad := range []string{
		`command="sh" ssh-ed25519 AAAA`, "ssh-ed448 AAAA", "ssh-ed25519", "ssh-ed25519  AAAA", "ssh-ed25519 AA-A",
		"ssh-ed25519 AAAA comment\x1b[2J", "ssh-ed25519 AAAA a\tb", " ssh-ed25519 AAAA",
	} {
		if _, err := ParseKeys(bad); err == nil || !strings.HasPrefix(err.Error(), "not a public key: '") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	for _, none := range []string{"", "\n\n", "# only a comment\n"} {
		if _, err := ParseKeys(none); err == nil || err.Error() != "no public keys found in the given input" {
			t.Errorf("%q: %v", none, err)
		}
	}
	long := "ssh-ed25519 " + strings.Repeat("é", 60)
	if _, err := ParseKeys(long); err == nil || err.Error() != "not a public key: '"+long[:12]+strings.Repeat("é", 38)+"...'" {
		t.Errorf("long: %v", err)
	}
}

func TestParseFrom(t *testing.T) {
	for _, ok := range []string{"10.21.1.0/24", "*.example.com,!bad.example.com", "fd00::/8", "host-1,10.0.0.?"} {
		if got, err := ParseFrom(ok); err != nil || got != ok {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", `x",command="sh`, "a b", "a,,b", ",a", "a,", "x\n"} {
		if _, err := ParseFrom(bad); err == nil || !strings.HasPrefix(err.Error(), "--from: '") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}
