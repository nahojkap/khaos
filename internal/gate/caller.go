package gate

import (
	"crypto/sha256"
	"encoding/base64"
	"regexp"
	"strings"
)

// Caller is who runs the gate.
type Caller struct {
	Host string // "host:USER" for the host's own khaos; "" otherwise
	SSH  bool   // over SSH: sshd set SSH_CLIENT
	IP   string // the SSH client's address
	// Key is the public key the SSH caller logged in with (its base64 blob), and
	// Fingerprint its SHA256 fingerprint, as ssh-keygen -l shows it.
	Key, Fingerprint string
}

var hostCaller = regexp.MustCompile(`^host:[A-Za-z0-9._-]{1,64}$`)

// identify works out the caller from the environment and the file sshd describes the
// login in (SSH_USER_AUTH, kept by sudo; ExposeAuthInfo in sshd_config).
func identify(env map[string]string, read func(string) ([]byte, error)) Caller {
	var c Caller
	sshClient := env["SSH_CLIENT"]
	c.SSH = sshClient != ""
	if !c.SSH && hostCaller.MatchString(env["KHAOS_CALLER"]) {
		c.Host = env["KHAOS_CALLER"]
	}
	c.IP, _, _ = strings.Cut(sshClient, " ")
	if p := env["SSH_USER_AUTH"]; p != "" {
		if data, err := read(p); err == nil {
			c.Key, c.Fingerprint = publicKey(string(data))
		}
	}
	return c
}

// publicKey is the first public key in an SSH_USER_AUTH file ("publickey TYPE BLOB"),
// and its fingerprint ("" if the blob isn't base64).
func publicKey(auth string) (blob, fingerprint string) {
	for line := range strings.Lines(auth) {
		f := strings.Fields(line)
		if len(f) < 3 || f[0] != "publickey" {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(f[2])
		if err != nil {
			return f[2], ""
		}
		sum := sha256.Sum256(raw)
		return f[2], "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
	}
	return "", ""
}

// isSyncKey says whether blob is one of the other hosts' sync keys, in the authorized_keys
// file khaos-setup.sh writes: "restrict ssh-ed25519 BLOB khaos-sync-hID".
func isSyncKey(blob string, authorizedKeys []byte) bool {
	if blob == "" {
		return false
	}
	for line := range strings.Lines(string(authorizedKeys)) {
		if f := strings.Fields(line); len(f) >= 3 && !strings.HasPrefix(f[0], "#") && f[2] == blob {
			return true
		}
	}
	return false
}

// String is the caller as the audit log and the credentials' records name it: "IP
// FINGERPRINT" ("?" for what isn't known), or "host:USER -".
func (c Caller) String() string {
	if c.Host != "" {
		return c.Host + " -"
	}
	return or(c.IP, "?") + " " + or(c.Fingerprint, "?")
}

func or(s, alt string) string {
	if s == "" {
		return alt
	}
	return s
}
