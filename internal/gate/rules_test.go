package gate

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var (
	hostCall   = Caller{Host: "host:admin"}
	sshCall    = Caller{SSH: true, IP: "10.21.2.3", Key: "K", Fingerprint: "SHA256:f"}
	nobodyCall = Caller{}
	errDocker  = errors.New("docker down")
)

// roles: web is a khaos node, ctl, nodemgr, px and login aren't, broken can't be checked;
// anything else doesn't exist
func roles(_ context.Context, name string) (string, error) {
	switch name {
	case "web", "db":
		return "khaos", nil
	case "ctl":
		return "controller", nil
	case "nodemgr":
		return "manager", nil
	case "px":
		return "proxy", nil
	case "lg":
		return "login", nil
	case "broken":
		return "", errDocker
	}
	return "", nil
}

type ruleCase struct {
	caller  Caller
	sync    bool
	args    []string
	deny    string            // the refusal, a substring; "" if allowed
	err     error             // another error
	want    []string          // the script's arguments if allowed; nil: args unchanged
	secrets map[string]string // the secrets taken
}

func names(n int) []string {
	s := make([]string, n)
	for i := range s {
		s[i] = fmt.Sprintf("n%d", i)
	}
	return s
}

func a(s ...string) []string { return s }

var ruleCases = []ruleCase{
	// any caller
	{caller: hostCall, args: nil, deny: "no command — use khaos-nodes.sh -H <id>"},
	{caller: sshCall, args: append(a("node", "list"), names(199)...), deny: "too many arguments"},
	{caller: sshCall, args: append(a("node", "list"), names(198)...)},
	{caller: nobodyCall, args: a("node", "list"), deny: "not called over SSH or by the host's khaos-nodes.sh"},
	{caller: hostCall, args: a("node", "bogus"), deny: "node: add, remove, keys, info, list or status"},
	{caller: sshCall, args: a("node"), deny: "node: add, remove, keys, info, list or status"},

	// a sync key: 'proxy state' and nothing else, whoever it claims to be
	{caller: sshCall, sync: true, args: a("proxy", "state")},
	{caller: sshCall, sync: true, args: a("proxy", "state", "x"), deny: "sync keys may only read the proxy domain list"},
	{caller: sshCall, sync: true, args: a("proxy", "domains"), deny: "sync keys may only read"},
	{caller: sshCall, sync: true, args: a("node", "list"), deny: "sync keys may only read"},
	{caller: hostCall, sync: true, args: a("node", "list"), deny: "sync keys may only read"},

	// the host
	{caller: hostCall, args: a("manager", "stop"), deny: "'manager' is not a node-manager command"},
	{caller: hostCall, args: a("gate"), deny: "'gate' is not a node-manager command"},
	{caller: hostCall, args: a("-H", "2", "node", "list"), deny: "'-H' is not a node-manager command"},
	{caller: hostCall, args: a("node", "add", "nodemgr"), deny: "the node manager is started with 'khaos-nodes.sh manager start'"},
	{caller: hostCall, args: a("node", "remove", "nodemgr"), deny: "the node manager is stopped with 'khaos-nodes.sh manager stop'"},
	{caller: hostCall, args: a("node", "add", "ctl"), deny: "the controller is changed with 'khaos-nodes.sh controller start/stop'"},
	{caller: hostCall, args: a("node", "remove", "ctl", "--purge"), deny: "the controller is changed with"},
	{caller: hostCall, args: a("node", "keys", "ctl")},
	{caller: hostCall, args: a("node", "add", "web", "--mount", "/srv/x:/mounts/x", "--key-file", "k")},
	{caller: hostCall, args: a("node", "status", "ctl", "--all")},
	{caller: hostCall, args: a("proxy", "start")},
	{caller: hostCall, args: a("controller", "start")},
	{caller: hostCall, args: a("volume", "rename", "a", "b")},
	{caller: hostCall, args: a("trust-group", "link", "g")},
	{caller: hostCall, args: a("cred", "share", "gemini", "--to", "2")},
	{caller: hostCall, args: a("cred", "set", "gemini", "--value-file", "f")},
	{
		caller: hostCall, args: a("cred", "set", "gemini", "--value", "S1", "--tag", "t"),
		want: a("cred", "set", "gemini", "--tag", "t"), secrets: map[string]string{EnvCredValue: "S1"},
	},
	{caller: hostCall, args: a("cred", "set", "x", "--value", "a", "--value", "b"), deny: "cred: --value more than once"},
	{caller: hostCall, args: a("cred", "set", "x", "--value"), deny: "cred: --value needs a value"},
	{caller: hostCall, args: a("cred", "set", "x", "--", "--value", "S")}, // after --: an argument
	{caller: hostCall, args: a("cred", "set", "x", "--value", "--"), want: a("cred", "set", "x"), secrets: map[string]string{EnvCredValue: "--"}},
	{
		caller: hostCall, args: a("controller", "start", "--ts-authkey", "K1"),
		want: a("controller", "start"), secrets: map[string]string{EnvTSAuthKey: "K1"},
	},
	{caller: hostCall, args: a("controller", "start", "--ts-authkey", "a", "--ts-authkey", "b"), deny: "controller: --ts-authkey more than once"},
	{caller: hostCall, args: a("controller", "start", "--ts-authkey"), deny: "controller: --ts-authkey needs a value"},

	// over SSH: what's not for khaos nodes
	{caller: sshCall, args: a("controller", "start"), deny: "'controller' is not allowed (node add, node remove"},
	{caller: sshCall, args: a("manager", "logs"), deny: "'manager' is not allowed"},
	{caller: sshCall, args: a("gate"), deny: "'gate' is not allowed"},
	{caller: sshCall, args: a("-H", "2", "node", "list"), deny: "'-H' is not allowed"},

	// proxy
	{caller: sshCall, args: a("proxy", "start"), deny: "'proxy start' is not allowed remotely (proxy domains ..., sync, logs)"},
	{caller: sshCall, args: a("proxy", "stop"), deny: "'proxy stop' is not allowed remotely"},
	{caller: sshCall, args: a("proxy"), deny: "'proxy ' is not allowed remotely"},
	{caller: sshCall, args: a("proxy", "domains")},
	{caller: sshCall, args: a("proxy", "domains", "")},
	{caller: sshCall, args: a("proxy", "domains", "list")},
	{caller: sshCall, args: a("proxy", "domains", "add", "example.com")},
	{caller: sshCall, args: a("proxy", "domains", "remove", "example.com")},
	{caller: sshCall, args: a("proxy", "domains", "clear"), deny: "proxy domains: list, add or remove"},
	{caller: sshCall, args: a("proxy", "sync")},
	{caller: sshCall, args: a("proxy", "sync", "x"), deny: "proxy sync takes no arguments"},
	{caller: sshCall, args: a("proxy", "state")},
	{caller: sshCall, args: a("proxy", "state", "x"), deny: "proxy state takes no arguments"},
	{caller: sshCall, args: a("proxy", "logs")},
	{caller: sshCall, args: a("proxy", "logs", "99999")},
	{caller: sshCall, args: a("proxy", "logs", "123456"), deny: "proxy logs [N]"},
	{caller: sshCall, args: a("proxy", "logs", "-5"), deny: "proxy logs [N]"},
	{caller: sshCall, args: a("proxy", "logs", "5", "6"), deny: "proxy logs [N]"},

	// volume
	{caller: sshCall, args: a("volume", "create", "rv", "--owner", "1000:1000")},
	{caller: sshCall, args: a("volume", "remove", "rv")},
	{caller: sshCall, args: a("volume", "create", "--owner", "0:0"), deny: "volume create: missing volume name"},
	{caller: sshCall, args: a("volume", "remove"), deny: "volume remove: missing volume name"},
	{caller: sshCall, args: a("volume", "list")},
	{caller: sshCall, args: a("volume", "list", "x"), deny: "volume list takes no arguments"},
	{caller: sshCall, args: a("volume", "rename", "a", "b"), deny: "volume: create, list or remove"},

	// cred
	{
		caller: sshCall, args: a("cred", "set", "gemini", "--value", "S2", "--nodes", "web"),
		want: a("cred", "set", "gemini", "--nodes", "web"), secrets: map[string]string{EnvCredValue: "S2"},
	},
	{caller: sshCall, args: a("cred", "set", "--value", "S3"), deny: "cred set: missing provider"},
	{caller: sshCall, args: a("cred", "remove"), deny: "cred remove: missing provider"},
	{caller: sshCall, args: a("cred", "remove", "gemini")},
	{caller: sshCall, args: a("cred", "list")},
	{caller: sshCall, args: a("cred", "list", "x"), deny: "cred list takes no arguments"},
	{caller: sshCall, args: a("cred", "push")},
	{caller: sshCall, args: a("cred", "clear", "--nodes", "web")},
	{caller: sshCall, args: a("cred", "share", "gemini", "--to", "2"), deny: "cred: set, remove, list, push or clear"},
	{caller: sshCall, args: a("cred", "login-create", "claude"), deny: "cred: set, remove, list, push or clear"},
	{caller: sshCall, args: a("cred", "set", "g", "--value-file", "f"), deny: "--value-file must be resolved on the client — use khaos-nodes.sh -H <id>"},
	{caller: sshCall, args: a("cred", "push", "--", "--value-file"), deny: "--value-file must be resolved"},
	{caller: sshCall, args: a("cred", "set", "g", "--value", "x", "--value", "y"), deny: "cred: --value more than once"},
	{caller: sshCall, args: a("cred", "set", "g", "--value"), deny: "cred: --value needs a value"},

	// trust-group
	{caller: sshCall, args: a("trust-group", "list")},
	{caller: sshCall, args: a("trust-group", "list", "g")},
	{caller: sshCall, args: a("trust-group", "list", "g", "h"), deny: "trust-group list [G]"},
	{caller: sshCall, args: a("trust-group", "apply", "g")},
	{caller: sshCall, args: a("trust-group", "apply", "g", "h"), deny: "trust-group apply [G]"},
	{caller: sshCall, args: a("trust-group", "export", "g")},
	{caller: sshCall, args: a("trust-group", "export"), deny: "trust-group export G"},
	{caller: sshCall, args: a("trust-group", "import", "g", "--host", "2", "--member", "x")},
	{caller: sshCall, args: a("trust-group", "rekey", "web")},
	{caller: sshCall, args: a("trust-group", "rekey", "gone")},
	{caller: sshCall, args: a("trust-group", "rekey"), deny: "trust-group rekey NODE"},
	{caller: sshCall, args: a("trust-group", "rekey", "ctl"), deny: "trust-group rekey: ctl is not a khaos node"},
	{caller: sshCall, args: a("trust-group", "rekey", "nodemgr"), deny: "trust-group rekey: nodemgr is not a khaos node"},
	{caller: sshCall, args: a("trust-group", "rekey", "-x"), deny: "trust-group rekey: -x is not a khaos node"},
	{caller: sshCall, args: a("trust-group", "rekey", "px"), deny: "px is a proxy node — trust groups are for khaos nodes"},
	{caller: sshCall, args: a("trust-group", "rekey", "broken"), err: errDocker},
	{caller: sshCall, args: a("trust-group", "link", "g"), deny: "trust-group: list, apply, rekey, export or import (link/unlink run on the client)"},

	// node: options the client resolves, host folders
	{caller: sshCall, args: a("node", "add", "web2", "--key-file", "k"), deny: "--key-file must be resolved on the client — use khaos-nodes.sh -H <id>"},
	{caller: sshCall, args: a("node", "keys", "web", "--github", "u"), deny: "--github must be resolved on the client"},
	{caller: sshCall, args: a("node", "add", "vx", "--key", "K", "--mount", "/srv:/mounts/x"), deny: "--mount (host folders) only from the host itself"},
	{caller: sshCall, args: a("node", "list", "--mount"), deny: "--mount (host folders) only from the host itself"},
	{caller: sshCall, args: a("node", "add", "vx", "--key", "K", "--", "--mount", "x")}, // a command for the node
	{caller: sshCall, args: a("node", "add", "vx", "--env", "--", "--mount", "x")},      // khaos-nodes.sh refuses it

	// node status
	{caller: sshCall, args: a("node", "status")},
	{caller: sshCall, args: a("node", "status", "web", "db", "gone", "")},
	{caller: sshCall, args: append(a("node", "status"), names(64)...)},
	{caller: sshCall, args: append(a("node", "status"), names(65)...), deny: "node status: at most 64 names"},
	{caller: sshCall, args: a("node", "status", "--all"), deny: "node status takes node names, no options"},
	{caller: sshCall, args: a("node", "status", "web", "ctl"), deny: "ctl: node status is for khaos nodes — on its host: khaos-nodes.sh controller status / manager status"},
	{caller: sshCall, args: a("node", "status", "nodemgr"), deny: "nodemgr: node status is for khaos nodes"},
	{caller: sshCall, args: a("node", "status", "lg"), deny: "lg is a login node — node status is for khaos nodes"},
	{caller: sshCall, args: a("node", "status", "broken"), err: errDocker},

	// node add, remove, keys, info
	{caller: sshCall, args: a("node", "list")},
	{caller: sshCall, args: a("node", "list", "--json")},
	{caller: sshCall, args: a("node", "add", "web2", "--key", "ssh-ed25519 AAAA")},
	{caller: sshCall, args: a("node", "remove", "web", "--purge")},
	{caller: sshCall, args: a("node", "keys", "web", "--key", "k")},
	{caller: sshCall, args: a("node", "info", "web")},
	{caller: sshCall, args: a("node", "add"), deny: "missing node name"},
	{caller: sshCall, args: a("node", "add", "--key", "k"), deny: "missing node name"},
	{caller: sshCall, args: a("node", "add", ""), deny: "missing node name"},
	{caller: sshCall, args: a("node", "remove", "nodemgr"), deny: "the node manager can only be changed on its host"},
	{caller: sshCall, args: a("node", "info", "nodemgr"), deny: "the node manager can only be changed on its host"},
	{caller: sshCall, args: a("node", "add", "ctl"), deny: "ctl is the host's controller — it can only be changed on its host"},
	{caller: sshCall, args: a("node", "keys", "ctl"), deny: "ctl is the host's controller"},
	{caller: sshCall, args: a("node", "remove", "px"), deny: "px is a proxy node — only khaos nodes can be managed remotely"},
	{caller: sshCall, args: a("node", "info", "lg"), deny: "lg is a login node — only khaos nodes"},
	{caller: sshCall, args: a("node", "info", "broken"), err: errDocker},
}

func TestDecide(t *testing.T) {
	for _, c := range ruleCases {
		name := fmt.Sprintf("%v sync=%v %q", c.caller, c.sync, c.args)
		d, err := Decide(context.Background(), c.caller, c.sync, slices.Clone(c.args), roles)
		var den *Denial
		switch {
		case c.deny != "":
			if !errors.As(err, &den) || !strings.Contains(den.Msg, c.deny) {
				t.Errorf("%s: %v (%v), want refused: %s", name, err, d, c.deny)
			}
			if d != nil {
				t.Errorf("%s: a decision with the refusal", name)
			}
		case c.err != nil:
			if !errors.Is(err, c.err) || errors.As(err, &den) {
				t.Errorf("%s: %v, want %v", name, err, c.err)
			}
		case err != nil:
			t.Errorf("%s: refused: %v", name, err)
		default:
			want := c.want
			if want == nil {
				want = c.args
			}
			trust := TrustRemote
			if c.caller.Host != "" {
				trust = TrustHost
			}
			if !reflect.DeepEqual(d.Args, want) || d.Trust != trust || !reflect.DeepEqual(d.Secrets, c.secrets) || d.Audit == c.sync {
				t.Errorf("%s: %+v, want %q %s %v audit=%v", name, d, want, trust, c.secrets, !c.sync)
			}
		}
	}
}

// Docker is asked about a name only when a rule needs its role
func TestDecideAsksDockerOnlyWhenNeeded(t *testing.T) {
	var asked []string
	role := func(ctx context.Context, n string) (string, error) {
		asked = append(asked, n)
		return roles(ctx, n)
	}
	for _, args := range [][]string{
		a("node", "list"), a("node", "status", ""), a("node", "add", "ctl"), a("cred", "list"),
		a("node", "add", "web", "--mount", "x"), a("trust-group", "rekey", "ctl"),
	} {
		_, _ = Decide(context.Background(), sshCall, false, args, role)
	}
	_, _ = Decide(context.Background(), hostCall, false, a("node", "add", "px"), role)
	if asked != nil {
		t.Errorf("asked Docker about %q", asked)
	}
}

// a secret given anywhere, to any caller, is never in a refusal, and never in the log
func TestSecretsNeverInMessages(t *testing.T) {
	const mark = "S3CR3T-MARK"
	bases := [][]string{
		a("cred", "set", "gemini"), a("cred", "set"), a("cred"), a("cred", "list"), a("cred", "share", "g"),
		a("controller", "start"), a("controller"), a("node", "add", "web"), a("node", "status", "web"),
		a("node"), a("trust-group", "rekey"), a("proxy", "logs"), a("volume", "create"), a("bogus"), nil,
	}
	for _, base := range bases {
		for _, opt := range []string{"--value", "--ts-authkey"} {
			for i := 0; i <= len(base); i++ {
				for _, extra := range [][]string{nil, {opt}, {opt, mark}, {"--"}} {
					args := slices.Concat(base[:i], []string{opt, mark}, extra, base[i:])
					for _, c := range []Caller{hostCall, sshCall, nobodyCall} {
						for _, sync := range []bool{false, true} {
							d, err := Decide(context.Background(), c, sync, slices.Clone(args), roles)
							if err != nil && strings.Contains(err.Error(), mark) {
								t.Errorf("%v %q: the secret in %q", c, args, err)
							}
							if strings.Contains(command(args), mark) {
								t.Errorf("%q: the secret in the log: %s", args, command(args))
							}
							if d != nil && d.Secrets != nil && slices.Contains(d.Args, mark) && !slices.Contains(args, "--") {
								t.Errorf("%v %q: a secret taken, and still in the arguments %q", c, args, d.Args)
							}
						}
					}
				}
			}
		}
	}
}
