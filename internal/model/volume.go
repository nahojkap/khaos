package model

import (
	"fmt"
	"regexp"
	"strconv"
)

var (
	ownerRE = regexp.MustCompile(`\A([0-9]{1,10}):([0-9]{1,10})\z`)
	modeRE  = regexp.MustCompile(`\A[0-7]{3,4}\z`)
)

// VolumeName is the name of a managed volume: $STATE_DIR/volumes/NAME.
type VolumeName struct{ s string }

// ParseVolumeName checks a volume's name: the rule of a node's name, so it's a plain
// folder name, and neither ',' nor ':' can break the labels that list volumes.
func ParseVolumeName(s string) (VolumeName, error) {
	if !nameRE.MatchString(s) {
		return VolumeName{}, fmt.Errorf("invalid volume name '%s' (lowercase letters, digits and '-')", s)
	}
	return VolumeName{s}, nil
}

func (v VolumeName) String() string { return v.s }

// maxID is the largest UID or GID a file can have: chown(2) takes 4294967295 (-1) to
// mean "leave it as it is", which would quietly keep the folder root's.
const maxID = 1<<32 - 2

// Owner is a numeric UID:GID: names would be looked up in the node manager, not the node.
type Owner struct{ UID, GID uint32 }

// ParseOwner checks UID:GID.
func ParseOwner(s string) (Owner, error) {
	m := ownerRE.FindStringSubmatch(s)
	if m == nil {
		return Owner{}, fmt.Errorf("--owner: numeric UID:GID, e.g. 1000:1000 (got '%s')", s)
	}
	uid, err1 := strconv.ParseUint(m[1], 10, 64)
	gid, err2 := strconv.ParseUint(m[2], 10, 64)
	if err1 != nil || err2 != nil || uid > maxID || gid > maxID {
		return Owner{}, fmt.Errorf("--owner: UID and GID are at most %d (got '%s')", uint64(maxID), s)
	}
	return Owner{uint32(uid), uint32(gid)}, nil
}

func (o Owner) String() string { return fmt.Sprintf("%d:%d", o.UID, o.GID) }

// DirMode is a folder's permission bits, setgid and sticky included: 3 or 4 octal digits.
type DirMode struct{ m uint32 }

// ParseDirMode checks a mode such as 2770.
func ParseDirMode(s string) (DirMode, error) {
	if !modeRE.MatchString(s) {
		return DirMode{}, fmt.Errorf("--mode: 3 or 4 octal digits, e.g. 2770 (got '%s')", s)
	}
	m, err := strconv.ParseUint(s, 8, 32)
	if err != nil { // the pattern already rules it out
		return DirMode{}, fmt.Errorf("--mode: %w", err)
	}
	return DirMode{uint32(m)}, nil
}

// Bits are the mode for chmod(2).
func (m DirMode) Bits() uint32 { return m.m }

// String is the mode as stat -c %a shows it: octal, no leading zeros.
func (m DirMode) String() string { return strconv.FormatUint(uint64(m.m), 8) }
