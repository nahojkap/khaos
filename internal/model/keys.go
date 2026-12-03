package model

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

var (
	authKeyRE = regexp.MustCompile(`\A(ssh-(ed25519|rsa|dss)|ecdsa-sha2-nistp(256|384|521)|sk-(ssh-ed25519|ecdsa-sha2-nistp256)@openssh\.com) [A-Za-z0-9+/]+=*( .*)?\z`)
	fromRE    = regexp.MustCompile(`\A[A-Za-z0-9.:/*?!_-]+(,[A-Za-z0-9.:/*?!_-]+)*\z`)
)

// ParseKeys reads public keys for a node's login, one per line, as in authorized_keys
// but without options: blank lines and # comments are skipped, a trailing CR dropped.
// None is an error.
func ParseKeys(text string) ([]string, error) {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !authKeyRE.MatchString(line) || strings.ContainsFunc(line, unicode.IsControl) {
			short := []rune(line)
			if len(short) > 50 {
				short = short[:50]
			}
			return nil, fmt.Errorf("not a public key: '%s...'", string(short))
		}
		out = append(out, line)
	}
	if out == nil {
		return nil, errors.New("no public keys found in the given input")
	}
	return out, nil
}

// ParseFrom checks --from: the patterns of an authorized_keys from="..." (host names,
// addresses, CIDRs, with * ? and ! negation), comma-separated. No quotes or spaces, so
// nothing else gets into the key's options.
func ParseFrom(s string) (string, error) {
	if !fromRE.MatchString(s) {
		return "", fmt.Errorf("--from: '%s' — host names, addresses or CIDRs (with * ? !), comma-separated", s)
	}
	return s, nil
}
