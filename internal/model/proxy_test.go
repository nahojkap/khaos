package model

import (
	"fmt"
	"strings"
	"testing"
)

func TestParseDomain(t *testing.T) {
	for in, want := range map[string]string{
		"example.com": "example.com", "Example.COM.": "example.com", "*.Example.com": ".example.com",
		".example.com": ".example.com", "a-b.c0.io": "a-b.c0.io", "x.y.z.example.org.": "x.y.z.example.org",
		strings.Repeat("a", 63) + ".com": strings.Repeat("a", 63) + ".com",
	} {
		if got, err := ParseDomain(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{
		"", "com", ".com", "*.com", "example", "-a.com", "a-.com", "a..com", "a.com..", "a.1com", "a.c_m",
		"*example.com", "**.example.com", "..example.com", "a b.com", "a.com\n", strings.Repeat("a", 64) + ".com",
		"examKple.com", // the Kelvin sign: lowercased by Unicode, not here
		"ex/ample.com", "example.com:443",
	} {
		if _, err := ParseDomain(bad); err == nil || !strings.HasPrefix(err.Error(), "not a domain: '"+bad+"' (use example.com") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestCovers(t *testing.T) {
	for _, c := range []struct {
		e, d string
		want bool
	}{
		{"example.com", "example.com", true},
		{"example.com", "a.example.com", false},
		{"example.com", ".example.com", false},
		{".example.com", "example.com", true},
		{".example.com", ".example.com", true},
		{".example.com", "a.example.com", true},
		{".example.com", ".a.example.com", true},
		{".example.com", "badexample.com", false},
		{".example.com", "example.com.evil", false},
		{".com", "example.com", true},
	} {
		if Covers(c.e, c.d) != c.want {
			t.Errorf("%s covers %s: %v", c.e, c.d, !c.want)
		}
	}
}

func TestHostIDInt(t *testing.T) {
	for _, s := range []string{"1", "9", "10", "254"} {
		h, _ := ParseHostID(s)
		if fmt.Sprint(h.Int()) != s {
			t.Errorf("%s: %d", s, h.Int())
		}
	}
}
