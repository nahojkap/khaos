package util

import (
	"slices"
	"strings"
)

// Redacted is what a secret is replaced with.
const Redacted = "<redacted>"

// Redact is s with every one of the secrets in it replaced. Longer ones go first, so a
// secret that contains another leaves nothing of itself behind.
func Redact(s string, secrets ...string) string {
	sorted := slices.Clone(secrets)
	slices.SortFunc(sorted, func(a, b string) int { return len(b) - len(a) })
	for _, x := range sorted {
		if x != "" {
			s = strings.ReplaceAll(s, x, Redacted)
		}
	}
	return s
}
