package model

import (
	"fmt"
	"regexp"
	"strings"
)

var domainRE = regexp.MustCompile(`\A\.?([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?\z`)

// ParseDomain checks an entry of the proxy's allow-list and gives it in its one form:
// lowercase (ASCII only), without a trailing dot, "*.example.com" as ".example.com"
// (the domain and its subdomains).
func ParseDomain(s string) (string, error) {
	d := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
	d = strings.TrimSuffix(d, ".")
	if strings.HasPrefix(d, "*.") {
		d = d[1:]
	}
	if !domainRE.MatchString(d) {
		return "", fmt.Errorf("not a domain: '%s' (use example.com, or .example.com / *.example.com for subdomains too)", s)
	}
	return d, nil
}

// Covers says whether the allow-list entry e lets d through: the same, or e is ".x" and d
// is x, .x, or ends in .x.
func Covers(e, d string) bool {
	if e == d {
		return true
	}
	if !strings.HasPrefix(e, ".") {
		return false
	}
	return strings.TrimPrefix(d, ".") == e[1:] || strings.HasSuffix(d, e)
}
