package ssh

import (
	"fmt"
	"strings"

	"github.com/nahojkap/khaos/internal/errs"
)

// Target is a node manager as the messages name it.
type Target struct {
	Host string // the host ID
	Addr string // where ssh connects: nodemgr@10.21.2.4
	Sudo bool   // run under sudo without an SSH agent
}

// failure is one way ssh itself fails.
type failure struct {
	marks []string // any of these in ssh's stderr
	why   string
	fix   func(Target) []string
}

// failures in the order they're looked for: a jump host's failure comes with a second,
// vaguer line from the outer ssh, and a changed host key with "verification failed".
var failures = []failure{
	{
		[]string{"REMOTE HOST IDENTIFICATION HAS CHANGED"},
		"its host key isn't the recorded one: a new node manager, a new host, or someone in between",
		hostKeyFix,
	},
	{
		[]string{"key is known for", "No ED25519 host key is known"},
		"khaos doesn't know this node manager's host key yet",
		func(t Target) []string { return []string{"khaos host add " + t.Host} },
	},
	{
		[]string{"Host key verification failed"},
		"its host key couldn't be verified",
		hostKeyFix,
	},
	{
		[]string{"stdio forwarding failed", "open failed: "},
		"the jump host can't reach the node manager",
		func(Target) []string { return []string{"check the jump host and its route (-J, KHAOS_JUMP)"} },
	},
	{
		[]string{"Permission denied (", "Too many authentication failures"},
		"it refused your SSH key",
		func(t Target) []string {
			give := fmt.Sprintf("give the key: khaos -H %s -i KEY …", t.Host)
			add := "add your key, on that host: sudo khaos node keys nodemgr --append --key-file KEY.pub"
			if t.Sudo {
				return []string{"you're running under sudo, which drops your SSH agent — keep it with\nsudo --preserve-env=SSH_AUTH_SOCK …", give, add}
			}
			return []string{give, add}
		},
	},
	{
		[]string{"Could not resolve hostname"},
		"its name doesn't resolve here",
		func(t Target) []string {
			return []string{
				"run it from a khaos host or its controller",
				fmt.Sprintf("give the address: khaos -H %s --via ADDR …", t.Host),
			}
		},
	},
	{
		[]string{"Connection refused"},
		"nothing listens there: the node manager isn't running",
		func(Target) []string { return []string{"on that host: sudo khaos manager start"} },
	},
	{
		[]string{"Connection timed out", "Operation timed out", "No route to host", "Network is unreachable"},
		"the host is unreachable: the tunnel, the tailnet or the host is down",
		func(Target) []string {
			return []string{"check this host's WireGuard and Tailscale: sudo khaos-setup.sh status (and sudo khaos controller status)"}
		},
	},
}

func hostKeyFix(t Target) []string {
	return []string{fmt.Sprintf("compare the fingerprints; if the host was set up again:\nkhaos host add %s --replace", t.Host)}
}

// Classify is the error for a failure of ssh itself (exit 255), from its stderr. The whole
// of stderr, which must be redacted already, is the cause.
func Classify(t Target, stderr string, cause error) *errs.Error {
	e := &errs.Error{What: fmt.Sprintf("can't reach the node manager of host %s (%s)", t.Host, t.Addr)}
	if out := strings.TrimSpace(stderr); out != "" {
		e.Cause = fmt.Errorf("ssh said:\n%s", out)
	} else {
		e.Cause = cause
	}
	for _, f := range failures {
		for _, m := range f.marks {
			if strings.Contains(stderr, m) {
				e.Why, e.Fix = f.why, f.fix(t)
				return e
			}
		}
	}
	e.Why = lastLine(stderr)
	if e.Why == "" {
		e.Why = "ssh failed without saying why"
	}
	e.Fix = []string{"the whole output of ssh: khaos --debug …"}
	return e
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
