package model

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"
)

// TrustMax is the most members a trust group has, linked ones included.
const TrustMax = 64

var (
	ed25519RE   = regexp.MustCompile(`\Assh-ed25519 [A-Za-z0-9+/]{68}\z`)
	credsListRE = regexp.MustCompile(`\A(-|[a-z]+:[0-9a-f]{12}(,[a-z]+:[0-9a-f]{12})*)\z`)
)

// SSHKey is an ed25519 public key, "ssh-ed25519 BASE64" without a comment: a trust key
// or a node's host key.
type SSHKey struct{ s string }

// ParseSSHKey checks a key.
func ParseSSHKey(s string) (SSHKey, error) {
	if !ed25519RE.MatchString(s) {
		return SSHKey{}, fmt.Errorf("not one ssh-ed25519 key")
	}
	return SSHKey{s}, nil
}

func (k SSHKey) String() string { return k.s }

// IsZero says whether there's no key.
func (k SSHKey) IsZero() bool { return k.s == "" }

// Fingerprint is the key's SHA256 fingerprint, as ssh-keygen -l shows it.
func (k SSHKey) Fingerprint() string {
	_, b64, _ := strings.Cut(k.s, " ")
	blob, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		blob = []byte(b64) // can't happen for a parsed key; still a stable answer
	}
	sum := sha256.Sum256(blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// ParseCredsList reads what a member of a trust group gets, as 'trust-group export'
// writes it: "-" for nothing, else "provider:fingerprint" comma-separated.
func ParseCredsList(s string) ([]string, error) {
	if !credsListRE.MatchString(s) {
		return nil, fmt.Errorf("credentials must be - or p:fingerprint,..., got '%s'", s)
	}
	if s == "-" {
		return nil, nil
	}
	out := strings.Split(s, ",")
	for _, c := range out {
		p, _, _ := strings.Cut(c, ":")
		if _, err := ParseProvider(p); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// CredsList is the inverse of ParseCredsList.
func CredsList(creds []string) string {
	if len(creds) == 0 {
		return "-"
	}
	return strings.Join(creds, ",")
}
