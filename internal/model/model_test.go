package model

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	parsers := map[string]func(string) (string, error){
		"node":  func(s string) (string, error) { v, err := ParseNodeName(s); return v.String(), err },
		"tag":   func(s string) (string, error) { v, err := ParseTag(s); return v.String(), err },
		"group": func(s string) (string, error) { v, err := ParseTrustGroup(s); return v.String(), err },
		"user":  func(s string) (string, error) { v, err := ParseUserName(s); return v.String(), err },
		"glob":  func(s string) (string, error) { v, err := ParseNodeGlob(s); return v.String(), err },
		"host":  func(s string) (string, error) { v, err := ParseHostID(s); return v.String(), err },
		"vol":   func(s string) (string, error) { v, err := ParseVolumeName(s); return v.String(), err },
		"owner": func(s string) (string, error) { v, err := ParseOwner(s); return v.String(), err },
		"mode":  func(s string) (string, error) { v, err := ParseDirMode(s); return v.String(), err },
	}
	// refused by every one of them
	bad := []string{"", " ", "a b", "a\n", "\na", "a;b", "$(x)", "a/b", "../a", "A", "é", "a\x00"}
	cases := map[string]struct{ good, bad []string }{
		"node":  {[]string{"a", "web", "dev-1", "0", strings.Repeat("a", 63)}, []string{"-a", "a-", "a_b", "a.b", "*", strings.Repeat("a", 64)}},
		"tag":   {[]string{"a", "web-1"}, []string{"-a", "a_b", strings.Repeat("a", 64)}},
		"group": {[]string{"g", strings.Repeat("a", 32)}, []string{"g:lead", strings.Repeat("a", 33)}},
		"user":  {[]string{"admin", "_x", "a-b_c", strings.Repeat("a", 32)}, []string{"0a", "-a", strings.Repeat("a", 33)}},
		"glob":  {[]string{"web", "web*", "?-1", "*"}, []string{"[ab]", "a,b", `\*`, strings.Repeat("a", 64)}},
		"host":  {[]string{"1", "42", "254"}, []string{"0", "255", "01", "-1", "+1", "1,2", "999", "a"}},
		"vol":   {[]string{"a", "shared", "ws-1", strings.Repeat("a", 63)}, []string{"-a", "a-", "a_b", "a.b", "a:b", "a,b", ".lock", strings.Repeat("a", 64)}},
		"owner": {[]string{"0:0", "1000:1000", "4294967294:4294967294"}, []string{
			"admin", "1000", "1000:", ":1000", "-1:0", "0:-1", "1000:1000:0", "+1:0", " 1:0",
			"4294967295:0", "0:4294967295", "9999999999:0", "12345678901:0",
		}},
		"mode": {[]string{"770", "2770", "755", "1777"}, []string{"77", "27700", "9777", "0o770", "rwx", "-770", "+770"}},
	}
	for kind, parse := range parsers {
		for _, s := range cases[kind].good {
			if got, err := parse(s); err != nil || got != s {
				t.Errorf("%s %q: %q, %v", kind, s, got, err)
			}
		}
		for _, s := range append(cases[kind].bad, bad...) {
			if got, err := parse(s); err == nil {
				t.Errorf("%s %q: accepted as %q", kind, s, got)
			}
		}
	}
}

func TestNodeGlobMatch(t *testing.T) {
	for _, c := range []struct {
		glob, name string
		want       bool
	}{
		{"web", "web", true},
		{"web", "web1", false},
		{"web*", "web1", true},
		{"t?", "ta", true},
		{"t?", "t", false},
		{"*", "a-b", true},
	} {
		g, err := ParseNodeGlob(c.glob)
		n, err2 := ParseNodeName(c.name)
		if err != nil || err2 != nil || g.Match(n) != c.want {
			t.Errorf("%s ~ %s: want %v (%v %v)", c.glob, c.name, c.want, err, err2)
		}
	}
}

func TestSecretNeverPrints(t *testing.T) {
	const marker = "sk-MARKER"
	s := NewSecret(marker)
	if s.Reveal() != marker {
		t.Fatal("Reveal")
	}
	wrapped := struct{ S Secret }{s}
	j, err := json.Marshal(wrapped)
	if err != nil {
		t.Fatal(err)
	}
	out := string(j)
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		out += fmt.Sprintf(verb, s) + fmt.Sprintf(verb, &s) + fmt.Sprintf(verb, wrapped)
	}
	out += fmt.Errorf("x: %v", s).Error() + fmt.Sprint([]Secret{s}) + fmt.Sprint(map[string]Secret{"k": s})
	if strings.Contains(out, "MARKER") || strings.Contains(out, fmt.Sprintf("%x", marker)) {
		t.Error("a secret was printed: " + out)
	}
}

func TestOwnerAndMode(t *testing.T) {
	o, err := ParseOwner("4294967294:7")
	if err != nil || o.UID != 4294967294 || o.GID != 7 {
		t.Errorf("owner: %+v, %v", o, err)
	}
	if _, err := ParseOwner("4294967295:0"); err == nil || !strings.Contains(err.Error(), "at most 4294967294") {
		t.Errorf("chown's -1: %v", err)
	}
	for s, bits := range map[string]uint32{"2770": 0o2770, "755": 0o755, "0700": 0o700, "1777": 0o1777} {
		if m, err := ParseDirMode(s); err != nil || m.Bits() != bits {
			t.Errorf("mode %s: %o, %v", s, m.Bits(), err)
		}
	}
}
