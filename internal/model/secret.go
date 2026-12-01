package model

import (
	"fmt"
	"io"

	"github.com/nahojkap/khaos/internal/util"
)

// Secret is a credential or auth key. Printing it in any way gives "<redacted>"; only
// Reveal gives the value, so every use of it can be found.
//
// Invariant: secrets are never in an argv, a log or output.
type Secret struct{ v string }

// NewSecret wraps a value.
func NewSecret(v string) Secret { return Secret{v} }

// Reveal is the value, to be written to a stdin or an environment only.
func (s Secret) Reveal() string { return s.v }

// Format makes every verb, %#v too, print the placeholder.
func (s Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, util.Redacted) }

// MarshalText keeps it out of JSON as well.
func (s Secret) MarshalText() ([]byte, error) { return []byte(util.Redacted), nil }
