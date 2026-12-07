package cli

import (
	"context"
	"slices"
	"strings"

	"github.com/nahojkap/khaos/internal/gate"
)

// Option is one option of a command. The same option has the same Value in every command
// that has it, and the same Summary where it means the same (--tag on node add tags the
// node; on cred, it picks nodes).
type Option struct {
	Name    string // "--tag", "-H"
	Value   string // "T"; empty for a flag
	Summary string
}

// Command is one entry of the table.
type Command struct {
	Path     string // "version", "cred set"
	Args     string // "PROVIDER", "[TOPIC]"
	Summary  string // one line
	Options  []Option
	Examples []string // at most three
	Topic    string   // more to read: khaos help TOPIC
	MinArgs  int
	MaxArgs  int
	// Many are the options that may be given more than once: their values are in
	// Input.All, in order, not in Input.Options.
	Many []string
	// Run is Go code that runs where khaos does; nil for a group, or a node manager's
	// command.
	Run func(ctx context.Context, in *Input) error
	// Manager is Go code that runs only in the node manager, from its gate; from a
	// command line, the client sends it there (both: Run, which sends it itself).
	Manager func(ctx context.Context, in *Input) error
	// Gate are the options the gate takes, when they aren't Options (the client reads
	// what it sends).
	Gate []Option
	// HostOnly: the node manager's command only from its own host, never with -H.
	// OneHost: one host at a time. Hosts: a Run that takes -H (the client's own).
	HostOnly, OneHost, Hosts bool
}

// gateOptions are the options the gate takes: Gate, else Options but the client's own.
func (c *Command) gateOptions() []Option {
	if c.Gate != nil {
		return c.Gate
	}
	var out []Option
	for _, o := range c.Options {
		if o.Name != sshOption.Name {
			out = append(out, o)
		}
	}
	return out
}

// Input is a parsed command line.
type Input struct {
	Raw     []string // the arguments as given
	Args    []string
	Tail    []string            // the arguments after "--" (the end of Args); nil without one
	Options map[string]string   // by name; a flag's value is ""
	All     map[string][]string // the values of the Many options, by name
	Global  Globals
	App     *App
	Request *gate.Request // what the gate knows, for a Manager command; else nil
}

// Globals are the options before the command.
type Globals struct {
	Hosts    string // -H
	Identity string // -i
	Jump     string // -J
	Via      string // --via
	Debug    bool   // --debug
}

// globalOptions are the options before the command, as the help shows them.
var globalOptions = []Option{
	{"-H", "ID[,ID]", "the hosts to run it on, through their node managers"},
	{"-i", "FILE", "SSH key for the node manager"},
	{"-J", "JUMP", "SSH jump host, [user@]host[:port]"},
	{"--via", "ADDR", "reach the node manager at ADDR"},
	{"--debug", "", "show the cause of an error (or KHAOS_DEBUG=1)"},
}

// Table is all of khaos's commands.
func Table() []*Command {
	return []*Command{
		{Path: "node", Summary: "khaos nodes: add, remove, keys, info, list, status"},
		{
			Path: "node add", Args: "NAME [-- CMD...]", MinArgs: 1, MaxArgs: maxCmd, Manager: runNodeAdd,
			Summary: "Create a khaos node (or with --replace, recreate it); CMD is its app.",
			Options: []Option{
				{"--key", "KEY", "a public key (one or more lines)"},
				{"--key-file", "FILE", "public keys from FILE"},
				{"--github", "USER", "USER's public keys on GitHub"},
				{"--from", "PATTERNS", "only from these addresses (authorized_keys from=)"},
				{"--user", "NAME", "its login user (default admin)"},
				{"--no-sudo", "", "no passwordless sudo for it"},
				{"--ip", "IP", "its address on khaos, .3 to .127 (default: Docker's)"},
				{"--alias", "NAMES", "more DNS names, comma-separated"},
				{"--proxy", "URL", "its HTTP(S) proxy (default NODE_PROXY)"},
				{"--env", "NAME=VALUE", "an environment variable"},
				{"--run-as", "USER", "the user CMD runs as (default root)"},
				{"--image", "IMAGE", "its image (default NODE_IMAGE)"},
				{"--replace", "", "recreate it: its host key, home, keys stay"},
				{"--tag", "T", "its tags, comma-separated; kept on --replace"},
				{"--no-tags", "", "with --replace: no tags"},
				{"--creds", "LIST", "the credentials it gets: all, none, or providers"},
				{"--trust-group", "G", "in trust group G (G:lead: as its lead)"},
				{"--no-trust-group", "", "with --replace: in no trust group"},
				{"--workspace", "V", "volume V at /workspace/data"},
				{"--no-workspace", "", "with --replace: no workspace volume"},
				{"--volume", "V:DST[:MODE]", "volume V at DST, /mounts/NAME (rw or ro)"},
				{"--no-volumes", "", "with --replace: no volumes"},
				{"--mount", "SRC:DST[:MODE]", "host folder SRC at DST (from the host only)"},
				{"--no-mounts", "", "with --replace: no host folders"},
				{"--tmpfs", "DST[:SIZE]", "scratch space in RAM at DST (default 64m)"},
				{"--no-tmpfs", "", "with --replace: no tmpfs"},
				sshOption,
			},
			Many: []string{"--key", "--key-file", "--github", "--tag", "--env", "--volume", "--mount", "--tmpfs"},
			Examples: []string{
				"khaos node add web1 --key-file ~/.ssh/id_ed25519.pub",
				"khaos node add web1 --replace --workspace shared",
				"khaos node add api --tag dev --creds claude -- my-app",
			},
			Topic: "node",
		},
		{
			Path: "node list", Manager: runNodeList,
			Summary:  "Every node khaos made on the host: role, address, user, mounts, tags, state.",
			Examples: []string{"khaos node list", "khaos -H 2 node list"},
			Topic:    "node",
		},
		{
			Path: "node info", Args: "NAME", MinArgs: 1, MaxArgs: 1, Manager: runNodeInfo,
			Summary: "A node: address, names, login, mounts, trust group, and its SSH lines.",
			Options: []Option{
				{"--machine", "", "key=value lines, for scripts"},
			},
			Examples: []string{"khaos node info web1", "khaos -H 2 node info web1 --machine"},
			Topic:    "node",
		},
		{
			Path: "node status", Args: "[NAME]...", MaxArgs: 64, Manager: runNodeStatus,
			Summary:  "How khaos nodes run: state, health, since, restarts, image; fails if one's down.",
			Examples: []string{"khaos node status", "khaos node status web1 web2"},
			Topic:    "node",
		},
		{
			Path: "node keys", Args: "NAME", MinArgs: 1, MaxArgs: 1, Manager: runNodeKeys,
			Summary: "Replace a node's login keys (or add to them, or clear them); live at once.",
			Options: []Option{
				{"--key", "KEY", "a public key (one or more lines)"},
				{"--key-file", "FILE", "public keys from FILE"},
				{"--github", "USER", "USER's public keys on GitHub"},
				{"--from", "PATTERNS", "only from these addresses (authorized_keys from=)"},
				{"--append", "", "add them to the keys there"},
				{"--clear", "", "remove every key: nobody can log in"},
			},
			Many:     []string{"--key", "--key-file", "--github"},
			Examples: []string{"khaos node keys web1 --key-file ~/.ssh/id_ed25519.pub", "khaos node keys web1 --github alice --append"},
			Topic:    "node",
		},
		{
			Path: "node remove", Args: "NAME", MinArgs: 1, MaxArgs: 1, Manager: runNodeRemove,
			Summary: "Remove a khaos node; its keys, home and /workspace stay for 'node add'.",
			Options: []Option{
				{"--purge", "", "delete its keys, host key, home and /workspace too"},
				sshOption,
			},
			Examples: []string{"khaos node remove web1", "khaos node remove web1 --purge"},
			Topic:    "node",
		},
		{Path: "volume", Summary: "managed volumes that nodes share"},
		{
			Path: "volume create", Args: "NAME", MinArgs: 1, MaxArgs: 1, Manager: runVolumeCreate, OneHost: true,
			Summary: "Create a managed volume, a folder that nodes on its host can share.",
			Options: []Option{
				{"--owner", "UID:GID", "its owner, numeric (default 1000:1000, the login user)"},
				{"--mode", "MODE", "its mode, octal (default 2770)"},
			},
			Examples: []string{"khaos volume create shared", "khaos volume create sets --mode 2750"},
		},
		{
			Path: "volume list", Manager: runVolumeList,
			Summary:  "The managed volumes: owner, mode, size, and the nodes that use them.",
			Examples: []string{"khaos volume list", "khaos -H 1,2 volume list"},
		},
		{
			Path: "volume remove", Args: "NAME", MinArgs: 1, MaxArgs: 1, Manager: runVolumeRemove, OneHost: true,
			Summary:  "Delete a volume and its data; refused while a node uses it.",
			Examples: []string{"khaos volume remove shared"},
		},
		{Path: "cred", Summary: "credentials for the coding agents and gh"},
		{
			Path: "cred set", Args: "PROVIDER", MinArgs: 1, MaxArgs: 1, Manager: runCredSet,
			Summary: "Store a credential on this host and give it to the nodes in its scope.",
			Options: []Option{
				{"--value-file", "FILE", "read the value from FILE (- for stdin) instead of asking"},
				{"--tag", "T", "only the nodes with this tag"},
				{"--nodes", "LIST", "only these nodes: names or globs, comma-separated"},
			},
			Examples: []string{"khaos cred set claude", "khaos cred set github --nodes 'web*'", "khaos -H 2,3 cred set claude"},
			Topic:    "cred",
		},
		{
			Path: "cred remove", Args: "PROVIDER", MinArgs: 1, MaxArgs: 1, Manager: runCredRemove,
			Summary:  "Delete a credential from this host's store and from every node.",
			Examples: []string{"khaos cred remove codex"},
			Topic:    "cred",
		},
		{
			Path: "cred list", Manager: runCredList,
			Summary:  "What's stored (fingerprints, never values), and what each node has.",
			Examples: []string{"khaos cred list", "khaos -H 2 cred list"},
			Topic:    "cred",
		},
		{
			Path: "cred push", Manager: runCredPush,
			Summary: "Give the nodes the credentials they should have now.",
			Options: []Option{
				{"--tag", "T", "only the nodes with this tag"},
				{"--nodes", "LIST", "only these nodes: names or globs, comma-separated"},
			},
			Examples: []string{"khaos cred push", "khaos cred push --nodes web1"},
			Topic:    "cred",
		},
		{
			Path: "cred login", Args: "claude", MinArgs: 1, MaxArgs: 1, Run: runCredLogin,
			Summary: "Sign in with 'claude setup-token' in a throwaway container; store the token.",
			Options: []Option{
				{"--to", "ID[,ID]", "other hosts to send it to, as 'cred set' there"},
				{"--tag", "T", "only the nodes with this tag"},
				{"--nodes", "LIST", "only these nodes: names or globs, comma-separated"},
			},
			Examples: []string{"sudo khaos cred login claude", "sudo khaos cred login claude --to 2,3"},
			Topic:    "cred",
		},
		{
			Path: "cred share", Args: "PROVIDER", MinArgs: 1, MaxArgs: 1, Run: runCredShare,
			Summary: "Send this host's credential, and its scope, to other hosts ('cred set').",
			Options: []Option{
				{"--to", "ID[,ID]", "other hosts to send it to, as 'cred set' there"},
				{"--tag", "T", "only the nodes with this tag"},
				{"--nodes", "LIST", "only these nodes: names or globs, comma-separated"},
			},
			Examples: []string{"sudo khaos cred share github --to 2,3", "sudo khaos cred share claude --to 2 --tag ai"},
			Topic:    "cred",
		},
		{
			Path: "cred login-create", Args: "PROVIDER", MinArgs: 1, MaxArgs: 1, Manager: runCredLoginCreate, HostOnly: true,
			Summary:  "The login container, for the host's 'cred login' (claude only).",
			Examples: []string{"khaos cred login claude   (runs it)"},
			Topic:    "cred",
		},
		{
			Path: "cred login-done", Manager: runCredLoginDone, HostOnly: true,
			Summary:  "Remove the login container, after the host's 'cred login'.",
			Examples: []string{"khaos cred login claude   (runs it)"},
			Topic:    "cred",
		},
		{
			Path: "cred clear", Manager: runCredClear,
			Summary: "Delete the credentials file from the nodes ('cred push' brings it back).",
			Options: []Option{
				{"--tag", "T", "only the nodes with this tag"},
				{"--nodes", "LIST", "only these nodes: names or globs, comma-separated"},
			},
			Examples: []string{"khaos cred clear --nodes web1"},
			Topic:    "cred",
		},
		{Path: "trust-group", Summary: "nodes that may drive each other's terminals"},
		{
			Path: "trust-group list", Args: "[G]", MaxArgs: 1, Manager: runTrustList,
			Summary:  "The trust groups: members here and linked, keys, and whether all is current.",
			Examples: []string{"khaos trust-group list", "khaos -H 1,2 trust-group list dev"},
			Topic:    "trust-group",
		},
		{
			Path: "trust-group apply", Args: "[G]", MaxArgs: 1, Manager: runTrustApply, OneHost: true,
			Summary:  "Write the members' trust files again from the records.",
			Examples: []string{"khaos trust-group apply", "khaos trust-group apply dev"},
			Topic:    "trust-group",
		},
		{
			Path: "trust-group rekey", Args: "NODE", MinArgs: 1, MaxArgs: 1, Manager: runTrustRekey, OneHost: true,
			Summary:  "Make a new trust key in the node; its group's members accept only that one.",
			Examples: []string{"khaos trust-group rekey web1"},
			Topic:    "trust-group",
		},
		{
			Path: "trust-group export", Args: "G", MinArgs: 1, MaxArgs: 1, Manager: runTrustExport, OneHost: true,
			Summary:  "This host's members of G, for 'trust-group link': public keys only.",
			Examples: []string{"khaos -H 2 trust-group export dev"},
			Topic:    "trust-group",
		},
		{
			Path: "trust-group import", Args: "G", MinArgs: 1, MaxArgs: 1, Manager: runTrustImport, OneHost: true,
			Summary: "Trust another host's members of G, as its export has them (half of link).",
			Options: []Option{
				{"--host", "ID", "the host whose members these are (a WireGuard peer)"},
				{"--member", "LINE", "one of them, as 'trust-group export' writes it"},
				{"--dry-run", "", "only check; change nothing"},
			},
			Many:     []string{"--member"},
			Examples: []string{"khaos -H 1,2 trust-group link dev   (runs export and import)"},
			Topic:    "trust-group",
		},
		{
			Path: "trust-group link", Args: "G", MinArgs: 1, MaxArgs: 1, Run: runTrustLink, Hosts: true,
			Summary:  "Make G on the -H hosts one group: each trusts the others' members.",
			Examples: []string{"khaos -H 1,2 trust-group link dev"},
			Topic:    "trust-group",
		},
		{
			Path: "trust-group unlink", Args: "G", MinArgs: 1, MaxArgs: 1, Run: runTrustUnlink, Hosts: true,
			Summary:  "Undo link: the -H hosts no longer trust each other's members of G.",
			Examples: []string{"khaos -H 1,2 trust-group unlink dev"},
			Topic:    "trust-group",
		},
		{Path: "proxy", Summary: "the edge proxy and its allowed domains"},
		{
			Path: "proxy domains list", Manager: runProxyList,
			Summary:  "The allowed domains: global (every host's) and local, and what's covered.",
			Examples: []string{"khaos proxy domains list", "khaos -H 2 proxy domains list"},
			Topic:    "proxy",
		},
		{
			Path: "proxy domains add", Args: "DOMAIN...", MinArgs: 1, MaxArgs: 1000, Manager: runProxyAdd,
			Summary: "Let khaos nodes reach these domains (.example.com: its subdomains too).",
			Options: []Option{
				{"--local", "", "this host's list only, never synced to the others"},
			},
			Examples: []string{"khaos proxy domains add github.com .githubusercontent.com", "khaos proxy domains add --local example.org"},
			Topic:    "proxy",
		},
		{
			Path: "proxy domains remove", Args: "DOMAIN...", MinArgs: 1, MaxArgs: 1000, Manager: runProxyRemove,
			Summary: "Take domains off the list: the global one on every host, or --local.",
			Options: []Option{
				{"--local", "", "this host's list only, never synced to the others"},
			},
			Examples: []string{"khaos proxy domains remove github.com"},
			Topic:    "proxy",
		},
		{
			Path: "proxy start", Manager: runProxyStart, HostOnly: true,
			Summary: "Start the edge proxy (again), with the allowed domains; on the host itself.",
			Options: []Option{
				{"--ip", "IP", "its address in the edge subnet (default PROXY_IP, or .10)"},
				{"--mode", "MODE", "allowlist (the default, PROXY_MODE) or open"},
				{"--image", "IMAGE", "its image (default PROXY_IMAGE)"},
				{"--update-nodes", "", "khaos nodes without a proxy get it for new SSH sessions"},
			},
			Examples: []string{"sudo khaos proxy start", "sudo khaos proxy start --mode open --update-nodes"},
			Topic:    "proxy",
		},
		{
			Path: "proxy stop", Manager: runProxyStop, HostOnly: true,
			Summary:  "Stop the edge proxy: khaos has no way out then. On the host itself.",
			Examples: []string{"sudo khaos proxy stop"},
			Topic:    "proxy",
		},
		{
			Path: "proxy logs", Args: "[N]", MaxArgs: 1, Manager: runProxyLogs,
			Summary:  "The edge proxy's last N lines of log (default 50).",
			Examples: []string{"khaos proxy logs", "khaos -H 2 proxy logs 200"},
			Topic:    "proxy",
		},
		{
			Path: "proxy state", Manager: runProxyState, HostOnly: true,
			Summary:  "The global list's state, which the other hosts' node managers read.",
			Examples: []string{"khaos proxy state"},
			Topic:    "proxy",
		},
		{
			Path: "proxy sync", Manager: runProxySync,
			Summary:  "Merge the other hosts' global lists into this host's now.",
			Examples: []string{"khaos proxy sync", "khaos -H 2 proxy sync"},
			Topic:    "proxy",
		},
		{Path: "controller", Summary: "this host's controller, ctl"},
		{
			Path: "controller start", Run: runControllerHost, Manager: runControllerStart,
			Summary: "Create the controller from khaos.conf (again if that or its image changed).",
			Options: []Option{
				{"--key", "KEY", "a public key (one or more lines)"},
				{"--key-file", "FILE", "public keys from FILE"},
				{"--github", "USER", "USER's public keys on GitHub"},
				{"--from", "PATTERNS", "only from these addresses (authorized_keys from=)"},
				{"--ts-authkey-file", "FILE", "a Tailscale auth key to log in with (else TS_AUTHKEY)"},
				{"--replace", "", "recreate it, even if nothing changed"},
				sshOption,
			},
			Gate: append([]Option{
				{"--key", "KEY", "a public key (one or more lines)"},
				{"--key-file", "FILE", "public keys from FILE"},
				{"--github", "USER", "USER's public keys on GitHub"},
				{"--from", "PATTERNS", "only from these addresses (authorized_keys from=)"},
				{"--ts-authkey", "KEY", "a Tailscale auth key to log in with"},
				{"--replace", "", "recreate it, even if nothing changed"},
			}, controllerOptions...),
			Many:     []string{"--key", "--key-file", "--github"},
			Examples: []string{"sudo khaos controller start --key-file ~/.ssh/id_ed25519.pub", "sudo khaos controller start --replace"},
			Topic:    "controller",
		},
		{
			Path: "controller stop", Manager: runControllerStop, HostOnly: true,
			Summary: "Remove the controller (only with no khaos nodes); its keys stay.",
			Options: []Option{
				{"--purge", "", "delete its keys, host key and Tailscale state too"},
				sshOption,
			},
			Examples: []string{"sudo khaos controller stop"},
			Topic:    "controller",
		},
		{
			Path: "controller status", Run: runControllerStatus,
			Summary:  "Is it running, made from khaos.conf; its login, tailnet and tunnel.",
			Examples: []string{"sudo khaos controller status"},
			Topic:    "controller",
		},
		{Path: "manager", Summary: "this host's node manager"},
		{
			Path: "manager start", Run: runManagerStart,
			Summary: "Start the node manager (or recreate it), with the keys that may use it.",
			Options: []Option{
				{"--key", "KEY", "a public key (one or more lines)"},
				{"--key-file", "FILE", "public keys from FILE"},
				{"--github", "USER", "USER's public keys on GitHub"},
				{"--from", "PATTERNS", "only from these addresses (authorized_keys from=)"},
				{"--image", "IMAGE", "its image (default NODE_MGR_IMAGE)"},
				sshOption,
			},
			Many:     []string{"--key", "--key-file", "--github"},
			Examples: []string{"sudo khaos manager start --key-file ~/.ssh/id_ed25519.pub", "sudo khaos manager start"},
			Topic:    "manager",
		},
		{
			Path: "manager stop", Run: runManagerStop,
			Summary:  "Remove the node manager; its keys and host key stay.",
			Options:  []Option{sshOption},
			Examples: []string{"sudo khaos manager stop"},
			Topic:    "manager",
		},
		{
			Path: "manager logs", Args: "[N]", MaxArgs: 1, Run: runManagerLogs,
			Summary:  "The last N lines (default 50) of its audit log: who ran what.",
			Examples: []string{"sudo khaos manager logs", "sudo khaos manager logs 500"},
			Topic:    "manager",
		},
		{
			Path: "manager status", Run: runManagerStatus,
			Summary: "Is it running and current; its keys, sync and log. Fails if broken.",
			Options: []Option{
				{"--machine", "", "its host key and address, for 'khaos host import'"},
			},
			Examples: []string{"sudo khaos manager status", "sudo khaos manager status --machine | ssh laptop khaos host import -"},
			Topic:    "manager",
		},
		{Path: "host", Summary: "the node managers' host keys this client trusts"},
		{
			Path: "host add", Args: "ID", MinArgs: 1, MaxArgs: 1, Run: runHostAdd, Hosts: true,
			Summary: "Fetch host ID's node manager key, show it, record it once you confirm.",
			Options: []Option{
				{"--via", "ADDR", "reach the node manager at ADDR"},
				{"--fingerprint", "SHA256:…", "record it, if it has this one, without asking"},
				{"--replace", "", "in place of the key recorded (set up again)"},
			},
			Examples: []string{"khaos host add 2", "khaos -J admin@bastion host add 3 --fingerprint SHA256:…"},
			Topic:    "hosts",
		},
		{
			Path: "host import", Args: "FILE|-", MinArgs: 1, MaxArgs: 1, Run: runHostImport,
			Summary: "Record what 'khaos manager status --machine' wrote on that host.",
			Options: []Option{
				{"--replace", "", "in place of the key recorded (set up again)"},
			},
			Examples: []string{"ssh host2 sudo khaos manager status --machine | khaos host import -"},
			Topic:    "hosts",
		},
		{
			Path: "host list", Run: runHostList,
			Summary:  "The node managers' keys recorded here: their hosts and fingerprints.",
			Examples: []string{"khaos host list"},
			Topic:    "hosts",
		},
		{
			Path: "host remove", Args: "ID", MinArgs: 1, MaxArgs: 1, Run: runHostRemove,
			Summary:  "Forget host ID's node manager key: khaos won't reach it until 'host add'.",
			Examples: []string{"khaos host remove 2"},
			Topic:    "hosts",
		},
		{
			Path: "sync", Run: runSync,
			Summary: "The node manager's main loop: syncs the proxy domains.",
		},
		{
			Path: "gate", Run: runGate,
			Summary: "The node manager's gate: what an SSH login to it runs.",
		},
		{
			Path: "version", Summary: "The version of this khaos.", Run: runVersion,
			Options: []Option{
				{"--images", "", "the images it runs (a release's: by digest), NAME=REF lines"},
			},
			Examples: []string{"khaos version", "khaos version --images"},
		},
		{
			Path: "help", Args: "[COMMAND]", Summary: "This help, or a command's.", MaxArgs: 2, Run: runHelp,
			Options: []Option{
				{"--markdown", "", "every command's help, as docs/reference/commands.md has it"},
			},
			Examples: []string{"khaos help", "khaos help node"},
		},
	}
}

// usage is a command's one usage line; its options as [OPTIONS] if they'd make it
// longer than a terminal's 80 columns (the help lists them).
func (c *Command) usage() string {
	parts := []string{"khaos", c.Path}
	if c.Args != "" {
		parts = append(parts, c.Args)
	}
	short := strings.Join(append(parts, "[OPTIONS]"), " ")
	for _, o := range c.Options {
		p := "[" + o.label() + "]"
		if slices.Contains(c.Many, o.Name) {
			p += "..."
		}
		parts = append(parts, p)
	}
	if long := strings.Join(parts, " "); len("Usage: "+long) <= 80 {
		return long
	}
	return short
}

func (o Option) label() string {
	if o.Value == "" {
		return o.Name
	}
	return o.Name + " " + o.Value
}

// find is the option with the name in opts.
func find(opts []Option, name string) (Option, bool) {
	for _, o := range opts {
		if o.Name == name {
			return o, true
		}
	}
	return Option{}, false
}
