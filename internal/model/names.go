package model

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
)

// \z, not $: without (?m) both mean the end of the text in Go, but \z says so.
var (
	nameRE  = regexp.MustCompile(`\A[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\z`)
	groupRE = regexp.MustCompile(`\A[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?\z`)
	userRE  = regexp.MustCompile(`\A[a-z_][a-z0-9_-]{0,31}\z`)
	globRE  = regexp.MustCompile(`\A[a-z0-9*?-]{1,63}\z`)
	hostRE  = regexp.MustCompile(`\A[0-9]{1,3}\z`)
)

// NodeName is the name of a khaos node (a DNS label).
type NodeName struct{ s string }

// ParseNodeName checks a node name.
func ParseNodeName(s string) (NodeName, error) {
	if !nameRE.MatchString(s) {
		return NodeName{}, fmt.Errorf("invalid node name '%s' (lowercase letters, digits and '-')", s)
	}
	return NodeName{s}, nil
}

func (n NodeName) String() string { return n.s }

// Tag is a node's tag, which a credential's scope can name.
type Tag struct{ s string }

// ParseTag checks a tag.
func ParseTag(s string) (Tag, error) {
	if !nameRE.MatchString(s) {
		return Tag{}, fmt.Errorf("invalid tag '%s' (lowercase letters, digits and '-')", s)
	}
	return Tag{s}, nil
}

func (t Tag) String() string { return t.s }

// TrustGroup is the name of a trust group.
type TrustGroup struct{ s string }

// ParseTrustGroup checks a trust group's name.
func ParseTrustGroup(s string) (TrustGroup, error) {
	if !groupRE.MatchString(s) {
		return TrustGroup{}, fmt.Errorf("invalid trust group '%s' (lowercase letters, digits and '-', at most 32)", s)
	}
	return TrustGroup{s}, nil
}

func (g TrustGroup) String() string { return g.s }

// UserName is a login user in a node.
type UserName struct{ s string }

// ParseUserName checks a login user's name.
func ParseUserName(s string) (UserName, error) {
	if !userRE.MatchString(s) {
		return UserName{}, fmt.Errorf("invalid user name '%s'", s)
	}
	return UserName{s}, nil
}

func (u UserName) String() string { return u.s }

// NodeGlob is a node name, or a pattern of them with * and ?.
type NodeGlob struct{ s string }

// ParseNodeGlob checks a glob: only *, ? and the characters of a name, so no brackets.
func ParseNodeGlob(s string) (NodeGlob, error) {
	if !globRE.MatchString(s) {
		return NodeGlob{}, fmt.Errorf("invalid node name or glob '%s' (lowercase letters, digits, '-', '*' and '?')", s)
	}
	return NodeGlob{s}, nil
}

func (g NodeGlob) String() string { return g.s }

// Match says whether the whole of the node's name matches.
func (g NodeGlob) Match(n NodeName) bool {
	ok, err := path.Match(g.s, n.s) // the only error is a bad pattern, which Parse refuses
	return err == nil && ok
}

// HostID is a khaos host's HOST_ID, the third octet of its subnets.
type HostID struct{ n uint8 }

// ParseHostID checks a host ID: 1-254, without leading zeros.
func ParseHostID(s string) (HostID, error) {
	n, err := strconv.Atoi(s)
	if !hostRE.MatchString(s) || err != nil || n < 1 || n > 254 || s[0] == '0' {
		return HostID{}, fmt.Errorf("invalid host id '%s' (1-254)", s)
	}
	return HostID{uint8(n)}, nil
}

func (h HostID) String() string { return strconv.Itoa(int(h.n)) }

// Int is the host ID as a number.
func (h HostID) Int() int { return int(h.n) }
