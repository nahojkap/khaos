package gate

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/nahojkap/khaos/internal/model"
)

// The trust the script is given (KHAOS_TRUST): only the host may mount host folders.
const (
	TrustHost   = "host"
	TrustRemote = "remote"
)

// The environment variables secrets reach khaos-nodes.sh in: never its argv, which
// everyone on the host can read in /proc.
const (
	EnvCredValue = "KHAOS_CRED_VALUE" // #nosec G101 -- the name of a variable, not a credential
	EnvTSAuthKey = "KHAOS_TS_AUTHKEY"
)

// secretOptions are the options whose values are secrets, and where each goes.
var secretOptions = map[string]string{"--value": EnvCredValue, "--ts-authkey": EnvTSAuthKey}

const (
	maxArgs        = 200
	maxStatusNames = 64
)

// Decision is what the gate runs for an allowed command.
type Decision struct {
	Args    []string          // for the script, without the secrets
	Trust   string            // TrustHost or TrustRemote
	Secrets map[string]string // environment variable → value
	Audit   bool              // logged: everything but a sync key's 'proxy state'
}

// Denial is a refused command: the message the caller sees and the log keeps.
type Denial struct{ Msg string }

func (d *Denial) Error() string { return d.Msg }

func deny(format string, args ...any) error { return &Denial{fmt.Sprintf(format, args...)} }

// RoleFunc is a container's khaos.node label: "" if there's no such container.
type RoleFunc func(ctx context.Context, name string) (string, error)

// Decide is what this caller may run of args: a Decision, a *Denial, or another error
// when it can't tell (Docker didn't answer).
func Decide(ctx context.Context, c Caller, syncKey bool, args []string, role RoleFunc) (*Decision, error) {
	if len(args) == 0 {
		return nil, deny("no command — use khaos-nodes.sh -H <id>")
	}
	if len(args) > maxArgs {
		return nil, deny("too many arguments")
	}
	cmd := args[0]
	role = knownRole(role)
	// another host's node manager, with its sync key: the proxy domain list, nothing else
	if syncKey {
		if len(args) == 2 && cmd == "proxy" && args[1] == "state" {
			return &Decision{Args: args, Trust: TrustRemote}, nil
		}
		return nil, deny("sync keys may only read the proxy domain list")
	}
	sub := ""
	if cmd == "node" {
		sub = at(args, 1)
		if !slices.Contains([]string{"add", "remove", "keys", "info", "list", "status"}, sub) {
			return nil, deny("node: add, remove, keys, info, list or status")
		}
	}
	if c.Host != "" {
		return host(args, sub)
	}
	if !c.SSH {
		return nil, deny("not called over SSH or by the host's khaos-nodes.sh")
	}
	return remote(ctx, args, sub, role)
}

// host: every node and proxy command, the controller (ctl), volumes, credentials and trust
// groups. The node manager itself only with 'khaos-nodes.sh manager …', which never comes
// here.
func host(args []string, sub string) (*Decision, error) {
	cmd, name := args[0], at(args, 2)
	if !slices.Contains([]string{"node", "proxy", "controller", "volume", "cred", "trust-group"}, cmd) {
		return nil, deny("'%s' is not a node-manager command", cmd)
	}
	switch {
	case sub == "add" && name == "nodemgr":
		return nil, deny("the node manager is started with 'khaos-nodes.sh manager start'")
	case sub == "remove" && name == "nodemgr":
		return nil, deny("the node manager is stopped with 'khaos-nodes.sh manager stop'")
	case (sub == "add" || sub == "remove") && name == "ctl":
		return nil, deny("the controller is changed with 'khaos-nodes.sh controller start/stop'")
	}
	d := &Decision{Args: args, Trust: TrustHost, Audit: true}
	switch cmd {
	case "cred":
		return d.take("--value")
	case "controller":
		return d.take("--ts-authkey")
	}
	return d, nil
}

var logLines = regexp.MustCompile(`^[0-9]{1,5}$`)

// remote: an SSH caller, on khaos nodes only.
func remote(ctx context.Context, args []string, sub string, role RoleFunc) (*Decision, error) {
	cmd, verb := args[0], at(args, 1)
	d := &Decision{Args: args, Trust: TrustRemote, Audit: true}
	switch cmd {
	case "node":
		if err := remoteNode(ctx, args, sub, role); err != nil {
			return nil, err
		}
	case "proxy":
		// only the domain allow-list and the logs; starting and stopping it is host-only
		switch verb {
		case "domains":
			if !slices.Contains([]string{"", "list", "add", "remove"}, at(args, 2)) {
				return nil, deny("proxy domains: list, add or remove")
			}
		case "sync", "state":
			if len(args) != 2 {
				return nil, deny("proxy %s takes no arguments", verb)
			}
		case "logs":
			if len(args) > 3 || at(args, 2) != "" && !logLines.MatchString(args[2]) {
				return nil, deny("proxy logs [N]")
			}
		default:
			return nil, deny("'proxy %s' is not allowed remotely (proxy domains ..., sync, logs)", verb)
		}
	case "volume":
		switch verb {
		case "create", "remove":
			if !isName(at(args, 2)) {
				return nil, deny("volume %s: missing volume name", verb)
			}
		case "list":
			if len(args) != 2 {
				return nil, deny("volume list takes no arguments")
			}
		default:
			return nil, deny("volume: create, list or remove")
		}
	case "cred":
		// the login container and sharing with other hosts are host-only
		switch verb {
		case "set", "remove":
			if !isName(at(args, 2)) {
				return nil, deny("cred %s: missing provider", verb)
			}
		case "list":
			if len(args) != 2 {
				return nil, deny("cred list takes no arguments")
			}
		case "push", "clear":
		default:
			return nil, deny("cred: set, remove, list, push or clear")
		}
		if slices.Contains(args[2:], "--value-file") {
			return nil, deny("--value-file must be resolved on the client — use khaos-nodes.sh -H <id>")
		}
		return d.take("--value")
	case "trust-group":
		// link and unlink run on the client, through both hosts' gates
		switch verb {
		case "list", "apply":
			if len(args) > 3 {
				return nil, deny("trust-group %s [G]", verb)
			}
		case "export":
			if len(args) != 3 {
				return nil, deny("trust-group export G")
			}
		case "import":
		case "rekey":
			if len(args) != 3 {
				return nil, deny("trust-group rekey NODE")
			}
			name := args[2]
			if name == "nodemgr" || name == "ctl" || strings.HasPrefix(name, "-") {
				return nil, deny("trust-group rekey: %s is not a khaos node", name)
			}
			if r, err := role(ctx, name); err != nil {
				return nil, err
			} else if r != "" && r != model.KindKhaos {
				return nil, deny("%s is a %s node — trust groups are for khaos nodes", name, r)
			}
		default:
			return nil, deny("trust-group: list, apply, rekey, export or import (link/unlink run on the client)")
		}
	default:
		return nil, deny("'%s' is not allowed (node add, node remove, node keys, node info, node list, node status, volume, cred, trust-group, proxy domains, proxy logs)", cmd)
	}
	return d, nil
}

func remoteNode(ctx context.Context, args []string, sub string, role RoleFunc) error {
	for _, a := range args[2:] {
		if a == "--" {
			break
		}
		switch a {
		case "--key-file", "--github":
			return deny("%s must be resolved on the client — use khaos-nodes.sh -H <id>", a)
		case "--mount": // host folders: only from the host itself (khaos-nodes.sh checks it again)
			return deny("--mount (host folders) only from the host itself")
		}
	}
	switch sub {
	case "list":
		return nil
	case "status":
		// read-only: khaos nodes by name, any number (none: all of them); no options
		if len(args)-2 > maxStatusNames {
			return deny("node status: at most %d names", maxStatusNames)
		}
		for _, name := range args[2:] {
			if strings.HasPrefix(name, "-") {
				return deny("node status takes node names, no options")
			}
			if name == "nodemgr" || name == "ctl" {
				return deny("%s: node status is for khaos nodes — on its host: khaos-nodes.sh controller status / manager status", name)
			}
			if r, err := role(ctx, name); err != nil {
				return err
			} else if r != "" && r != model.KindKhaos {
				return deny("%s is a %s node — node status is for khaos nodes", name, r)
			}
		}
		return nil
	}
	name := at(args, 2)
	switch {
	case !isName(name):
		return deny("missing node name")
	case name == "nodemgr":
		return deny("the node manager can only be changed on its host")
	case name == "ctl":
		// by name, not by its container's label: with the container gone, its keys and host
		// key are still there, and a node created under its name would get to keep them
		return deny("ctl is the host's controller — it can only be changed on its host")
	}
	if r, err := role(ctx, name); err != nil {
		return err
	} else if r != "" && r != model.KindKhaos {
		return deny("%s is a %s node — only khaos nodes can be managed remotely", name, r)
	}
	return nil
}

// take is d with 'OPT VALUE' (before any --) moved out of the arguments into Secrets; at
// most once.
func (d *Decision) take(opt string) (*Decision, error) {
	if err := d.takeSecret(opt); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *Decision) takeSecret(opt string) error {
	rest := make([]string, 0, len(d.Args))
	seen, dashdash := false, false
	for i := 0; i < len(d.Args); i++ {
		a := d.Args[i]
		if dashdash || a != opt {
			dashdash = dashdash || a == "--"
			rest = append(rest, a)
			continue
		}
		if seen {
			return deny("%s: %s more than once", d.Args[0], opt)
		}
		if i+1 == len(d.Args) {
			return deny("%s: %s needs a value", d.Args[0], opt)
		}
		seen, i = true, i+1
		if d.Secrets == nil {
			d.Secrets = map[string]string{}
		}
		d.Secrets[secretOptions[opt]] = d.Args[i]
	}
	d.Args = rest
	return nil
}

// knownRole: an empty name is no container (and isn't a question for Docker)
func knownRole(role RoleFunc) RoleFunc {
	return func(ctx context.Context, name string) (string, error) {
		if name == "" {
			return "", nil
		}
		return role(ctx, name)
	}
}

func at(args []string, i int) string {
	if i < len(args) {
		return args[i]
	}
	return ""
}

// isName: there, and not an option
func isName(s string) bool { return s != "" && !strings.HasPrefix(s, "-") }
