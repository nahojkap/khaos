package cli

import (
	"embed"
	"strings"
)

// The help's longer texts, one per group (and 'hosts': -H and the rest), under its
// commands in 'khaos help GROUP'.
//
//go:embed topics/*.txt
var topics embed.FS

// topic is a topic's text.
func topic(name string) (string, bool) {
	if strings.ContainsAny(name, "/. ") {
		return "", false
	}
	b, err := topics.ReadFile("topics/" + name + ".txt")
	return string(b), err == nil
}
