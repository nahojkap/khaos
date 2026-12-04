package manager

import (
	"context"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/util"
)

// rootRE is a MOUNT_ROOTS path: absolute, and only characters a mount label can carry.
var rootRE = regexp.MustCompile(`\A/[A-Za-z0-9._/@+-]+\z`)

// roots checks MOUNT_ROOTS, on the host before the manager starts: real folders, none
// protected, each once, and a Docker that can bind them without what's mounted under
// them. They're its mounts: read-only, at the same path (the manager checks --mount paths
// there). A root whoever isn't root can write to, or a folder above it, is a warning:
// they decide what nodes see.
func (m *Manager) roots(ctx context.Context) ([]docker.Mount, error) {
	if len(m.Roots) == 0 {
		return nil, nil
	}
	api, err := m.Docker.APIVersion(ctx)
	if err != nil {
		return nil, docker.Explain("can't ask Docker for its version", err)
	}
	if !apiAtLeast(api, 1, 44) {
		return nil, &errs.Error{
			What: fmt.Sprintf("MOUNT_ROOTS needs Docker Engine 25 or newer (API 1.44, for bind-recursive=disabled); this one has API %s", util.Printable(or(api, "?"))),
			Fix:  []string{"empty MOUNT_ROOTS in the host's khaos.conf (volumes and tmpfs work without it)", "update Docker"},
		}
	}
	deny := model.MountDeny(m.StateDir, m.Conf)
	var out []docker.Mount
	for i, r := range m.Roots {
		p := util.Printable(r)
		if !rootRE.MatchString(r) || strings.Contains(r, "//") || strings.HasSuffix(r, "/") ||
			strings.Contains(r+"/", "/./") || strings.Contains(r+"/", "/../") {
			return nil, &errs.Error{What: "MOUNT_ROOTS: bad path '" + p + "' — absolute, A-Z a-z 0-9 . _ / @ + -, no . or .. or '//', no trailing /"}
		}
		if real, err := filepath.EvalSymlinks(r); err != nil || real != r {
			return nil, &errs.Error{What: "MOUNT_ROOTS: '" + p + "' doesn't exist or has a symlink in its path — give the real path of a folder"}
		}
		if st, err := os.Stat(r); err != nil || !st.IsDir() {
			return nil, &errs.Error{What: "MOUNT_ROOTS: '" + p + "' isn't a folder"}
		}
		if e, hit := model.DenyHit(r, deny); hit {
			return nil, &errs.Error{What: "MOUNT_ROOTS: '" + p + "' is, is under or contains " + e + " — never mounted"}
		}
		if slices.Contains(m.Roots[:i], r) {
			return nil, &errs.Error{What: "MOUNT_ROOTS: '" + p + "' is listed twice"}
		}
		for d := r; ; d = filepath.Dir(d) {
			if who, ok := writable(d); ok {
				m.UI.Warnf("MOUNT_ROOTS: %s is %s — whoever can write there can change what '%s' gives nodes", d, who, r)
			}
			if d == "/" {
				break
			}
		}
		out = append(out, docker.Mount{Source: r, Target: r, ReadOnly: true})
	}
	return out, nil
}

// writable says whether someone but root may change path: it isn't root's, or its group
// or everyone may write to it. As "owner:group mode" (stat's %U:%G %a).
func writable(path string) (string, bool) {
	st, err := os.Lstat(path)
	if err != nil {
		return "", false
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return "", false
	}
	mode := st.Mode()
	if sys.Uid == 0 && mode.Perm()&0o022 == 0 {
		return "", false
	}
	bits := uint32(mode.Perm())
	if mode&os.ModeSetuid != 0 {
		bits |= 0o4000
	}
	if mode&os.ModeSetgid != 0 {
		bits |= 0o2000
	}
	if mode&os.ModeSticky != 0 {
		bits |= 0o1000
	}
	return fmt.Sprintf("%s:%s %o", userName(sys.Uid), groupName(sys.Gid), bits), true
}

func userName(uid uint32) string {
	id := strconv.FormatUint(uint64(uid), 10)
	if u, err := user.LookupId(id); err == nil {
		return u.Username
	}
	return id
}

func groupName(gid uint32) string {
	id := strconv.FormatUint(uint64(gid), 10)
	if g, err := user.LookupGroupId(id); err == nil {
		return g.Name
	}
	return id
}

// apiAtLeast says whether a Docker API version ("1.47") is major.minor or newer.
func apiAtLeast(v string, major, minor int) bool {
	a, b, ok := strings.Cut(v, ".")
	ma, err1 := strconv.Atoi(a)
	mi, err2 := strconv.Atoi(b)
	if !ok || err1 != nil || err2 != nil {
		return false
	}
	return ma > major || ma == major && mi >= minor
}
