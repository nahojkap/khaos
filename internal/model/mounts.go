package model

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A khaos node's mounts (docs/specs/node-volumes.md). Their labels are the only record
// of them: khaos.workspace=V, khaos.volumes=V:DST:MODE,…, khaos.mounts=SRC:DST:MODE,…,
// khaos.tmpfs=DST:SIZE,…. The character rules keep ',' and ':' out of every name and
// path, so they're safe there.

// MountMax is how many mounts a node may have, every kind together.
const MountMax = 16

// WorkspaceTarget is where the workspace volume is in a node.
const WorkspaceTarget = "/workspace/data"

var (
	targetRE = regexp.MustCompile(`\A/mounts/([A-Za-z0-9._@+-]{1,64})\z`)
	srcRE    = regexp.MustCompile(`\A/[A-Za-z0-9._/@+-]+\z`)
	// SizeRE is a size, as ParseSize reads it.
	SizeRE = regexp.MustCompile(`\A([1-9][0-9]{0,5})([kmg])\z`)
)

// VolumeMount is a managed volume at a target: --volume V:DST[:ro|rw].
type VolumeMount struct {
	Volume   VolumeName
	Target   string
	ReadOnly bool
}

// ParseVolumeMount checks --volume V:DST[:ro|rw] (default rw).
func ParseVolumeMount(s string) (VolumeMount, error) {
	f := strings.Split(s, ":")
	if len(f) < 2 || len(f) > 3 {
		return VolumeMount{}, fmt.Errorf("--volume: '%s' — V:DST or V:DST:ro|rw", s)
	}
	v, err := ParseVolumeName(f[0])
	if err != nil {
		return VolumeMount{}, err
	}
	if err := checkTarget("--volume", f[1]); err != nil {
		return VolumeMount{}, err
	}
	ro, err := mode("--volume", f, "rw")
	return VolumeMount{v, f[1], ro}, err
}

func (m VolumeMount) String() string {
	return m.Volume.String() + ":" + m.Target + ":" + modeOf(m.ReadOnly)
}

// HostMount is a host folder at a target: --mount SRC:DST[:ro|rw].
type HostMount struct {
	Source, Target string
	ReadOnly       bool
}

// ParseHostMount checks --mount SRC:DST[:ro|rw] (default ro): the syntax only. Whether
// the node may have the folder is the node manager's to check, on the host's files.
func ParseHostMount(s string) (HostMount, error) {
	f := strings.Split(s, ":")
	if len(f) < 2 || len(f) > 3 {
		return HostMount{}, fmt.Errorf("--mount: '%s' — SRC:DST or SRC:DST:ro|rw", s)
	}
	if err := checkSource(f[0]); err != nil {
		return HostMount{}, err
	}
	if err := checkTarget("--mount", f[1]); err != nil {
		return HostMount{}, err
	}
	ro, err := mode("--mount", f, "ro")
	return HostMount{f[0], f[1], ro}, err
}

func (m HostMount) String() string { return m.Source + ":" + m.Target + ":" + modeOf(m.ReadOnly) }

// Tmpfs is scratch space in RAM: --tmpfs DST[:SIZE].
type Tmpfs struct {
	Target string
	Size   string // as given: 64m
	Bytes  int64
}

// ParseTmpfs checks --tmpfs DST[:SIZE] (default 64m).
func ParseTmpfs(s string) (Tmpfs, error) {
	f := strings.Split(s, ":")
	if len(f) > 2 {
		return Tmpfs{}, fmt.Errorf("--tmpfs: '%s' — DST or DST:SIZE", s)
	}
	if err := checkTarget("--tmpfs", f[0]); err != nil {
		return Tmpfs{}, err
	}
	t := Tmpfs{Target: f[0], Size: "64m"}
	if len(f) == 2 {
		t.Size = f[1]
	}
	var err error
	t.Bytes, err = ParseSize("--tmpfs", t.Size)
	return t, err
}

func (t Tmpfs) String() string { return t.Target + ":" + t.Size }

// ParseSize reads a size such as 64m: 1-999999 and k, m or g.
func ParseSize(what, s string) (int64, error) {
	m := SizeRE.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("%s: bad size '%s' — 1-999999 and k, m or g, e.g. 64m", what, s)
	}
	n, _ := strconv.ParseInt(m[1], 10, 64) // the pattern makes it a small number
	shift := map[string]int{"k": 10, "m": 20, "g": 30}[m[2]]
	return n << shift, nil
}

// checkTarget: mounts land only in /mounts/<name>.
func checkTarget(opt, dst string) error {
	if dst == WorkspaceTarget {
		return fmt.Errorf("%s: target '%s' is the workspace volume's — use --workspace V", opt, dst)
	}
	if m := targetRE.FindStringSubmatch(dst); m == nil || m[1] == "." || m[1] == ".." {
		return fmt.Errorf("%s: bad target '%s' — only /mounts/<name> (name: 1-64 of A-Z a-z 0-9 . _ @ + -, not . or ..)", opt, dst)
	}
	return nil
}

// checkSource: a host folder's syntax — absolute, plain characters, no . or .., no '//',
// no trailing /.
func checkSource(src string) error {
	if !srcRE.MatchString(src) || strings.Contains(src, "//") || strings.HasSuffix(src, "/") {
		return fmt.Errorf("--mount: bad host folder '%s' — an absolute path of A-Z a-z 0-9 . _ / @ + -, no '//', no trailing /", src)
	}
	if slices.ContainsFunc(strings.Split(src[1:], "/"), func(c string) bool { return c == "." || c == ".." }) {
		return fmt.Errorf("--mount: bad host folder '%s' — no . or .. in it", src)
	}
	return nil
}

// mode is f's third field, ro or rw, or def without one; true for ro.
func mode(opt string, f []string, def string) (bool, error) {
	m := def
	if len(f) == 3 {
		m = f[2]
	}
	if m != "ro" && m != "rw" {
		return false, fmt.Errorf("%s: bad mode '%s' — ro or rw", opt, m)
	}
	return m == "ro", nil
}

func modeOf(ro bool) string {
	if ro {
		return "ro"
	}
	return "rw"
}

// mountDeny are never mounted, nor anything under them or above them.
var mountDeny = []string{
	"/", "/etc", "/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32", "/boot", "/dev",
	"/proc", "/sys", "/run", "/var/run", "/var/lib/docker", "/root",
}

// MountDeny are the host paths never mounted, nor anything under or above them: the
// system's, $STATE_DIR (as given, and its real path) and the folder of khaos.conf (its
// path on the host; "" if it isn't known).
func MountDeny(stateDir, conf string) []string {
	out := append(slices.Clone(mountDeny), stateDir)
	if real, err := filepath.EvalSymlinks(stateDir); err == nil {
		out = append(out, real)
	}
	if conf != "" {
		out = append(out, filepath.Dir(conf))
	}
	return out
}

// DenyHit is the path of deny that path is, is under, or contains ("/" only itself).
func DenyHit(path string, deny []string) (string, bool) {
	for _, e := range deny {
		if e != "/" {
			e = strings.TrimSuffix(e, "/")
		}
		if Nests(path, e) {
			return e, true
		}
	}
	return "", false
}

// Nests says whether a and b are the same path, or one is inside the other (by
// component: /srv/a and /srv/ab don't nest). "/" nests only with itself: it's no
// folder's parent here, as no host folder is "/".
func Nests(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}
