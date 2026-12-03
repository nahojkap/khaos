package node

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
)

// wsTarget is where the workspace volume is in a node.
const wsTarget = "/workspace/data"

// Info shows a node (a khaos node, the controller or the node manager): its address,
// names, login, mounts, trust group, and the known_hosts and ~/.ssh/config lines for
// it. Machine is key=value lines instead, for the host's --ssh-config.
func (n *Nodes) Info(ctx context.Context, name model.NodeName, machine bool) error {
	c, err := n.container(ctx, name.String())
	if err != nil {
		return err
	}
	l := c.Labels
	role, user := l[model.LabelNode], l[model.LabelSSHUser]
	net, zone := n.KhaosNet, "h"+n.Host.String()
	switch role {
	case model.KindController:
		net = n.CtrlNet
	case model.KindManager:
		net, zone = n.CtrlNet, "ctl.h"+n.Host.String()
	}
	ip := c.IPs[net]
	if role == model.KindController {
		ip = fmt.Sprintf("%s.%s.3", n.CtrlPrefix, n.Host) // fixed, also while it's stopped
	}
	pubport := ""
	if len(c.SSHPorts) > 0 {
		pubport = c.SSHPorts[0]
	}
	short := name.String() + "." + zone
	fqdn := short + "." + n.Domain
	hostname := fqdn
	if role == model.KindController {
		hostname = ip // its address is fixed: its entry needs no DNS (a host has none for khaos names)
	}
	hostkey := ""
	if b, err := store.Read(filepath.Join(n.dir(name.String()), "hostkeys", "ssh_host_ed25519_key.pub")); err == nil {
		if f := strings.Fields(string(b)); len(f) >= 2 {
			hostkey = f[0] + " " + f[1]
		}
	}
	creds := l[model.LabelCreds]
	if role == model.KindKhaos && creds == "" {
		creds = "all"
	}
	if machine {
		for _, kv := range [][2]string{
			{"node", name.String()},
			{"host", n.Host.String()},
			{"role", role},
			{"short", short},
			{"fqdn", fqdn},
			{"ip", ip},
			{"hostname", hostname},
			{"user", user},
			{"hostkey", hostkey},
			{"pubport", pubport},
			{"status", c.State},
			{"workspace", l[model.LabelWorkspace]},
			{"volumes", l[model.LabelVolumes]},
			{"mounts", l[model.LabelMounts]},
			{"tmpfs", l[model.LabelTmpfs]},
			{"tags", l[model.LabelTags]},
			{"creds", creds},
			{"trust_group", l[model.LabelTrustGroup]},
		} {
			n.UI.Printf("%s=%s\n", kv[0], clean(kv[1]))
		}
		return nil
	}

	p := func(field, format string, args ...any) {
		n.UI.Printf("%-11s"+format+"\n", append([]any{field + ":"}, args...)...)
	}
	p("node", "%s (%s, host %s, %s)", name, clean(role), n.Host, c.State)
	p("ip", "%s", or(ip, "?"))
	names := fqdn
	for _, a := range split(l[model.LabelDNS]) {
		names += " " + clean(a) + "." + zone + "." + n.Domain
	}
	p("dns", "%s", names)
	keyfile := filepath.Join(n.dir(name.String()), "authorized_keys", user)
	keys := 0
	if b, err := store.Read(keyfile); err == nil {
		keys = keyCount(string(b))
	}
	p("login", "%s  (%d key(s) in %s)", clean(user), keys, clean(keyfile))
	if role == model.KindKhaos {
		if data := filepath.Join(n.dir(name.String()), "data"); isDir(data) {
			p("data", "%s  (home and /workspace, kept on --replace)", data)
		}
	}
	if t := l[model.LabelTags]; t != "" {
		p("tags", "%s", clean(strings.ReplaceAll(t, ",", ", ")))
	}
	if creds != "" {
		p("creds", "%s  (credentials it gets: 'cred list')", clean(strings.ReplaceAll(creds, ",", ", ")))
	}
	if g := l[model.LabelTrustGroup]; g != "" {
		n.trustLine(ctx, p, name.String(), g)
	}
	n.mountLines(p, l)
	if l[model.LabelTailscale] == "1" {
		n.tailscaleLines(ctx, p, name.String())
	}
	if hostkey != "" {
		addr := ""
		if ip != "" {
			addr = "," + ip
		}
		n.UI.Printf("\n# known_hosts:\n%s,%s%s %s\n", short, fqdn, addr, clean(hostkey))
	}
	n.UI.Printf("\n# ~/.ssh/config  (--ssh-config on 'node add' writes both):\n%s", snippet(role, short, hostname, clean(user), pubport))
	return nil
}

func (n *Nodes) trustLine(ctx context.Context, p func(string, string, ...any), name, label string) {
	g, role, _ := strings.Cut(label, ":")
	as := "a member"
	if role == "lead" {
		as = "its lead"
	}
	with := "no others yet"
	if n.Peers != nil {
		if others, err := n.Peers(ctx, name, g); err == nil && len(others) > 0 {
			with = strings.Join(others, ", ")
		}
	}
	p("trust", "%s, as %s — with %s  ('trust-group list')", clean(g), as, with)
}

// mountLines are a node's mounts, their targets aligned.
func (n *Nodes) mountLines(p func(string, string, ...any), l map[string]string) {
	if ws := l[model.LabelWorkspace]; ws != "" {
		p("workspace", "%s  (%s, rw)", clean(ws), wsTarget)
	}
	type mount struct{ dst, what string }
	var ms []mount
	for _, e := range split(l[model.LabelVolumes]) {
		f := strings.SplitN(e, ":", 3)
		if len(f) == 3 {
			ms = append(ms, mount{f[1], "volume " + f[0] + ", " + f[2]})
		}
	}
	for _, e := range split(l[model.LabelMounts]) {
		f := strings.SplitN(e, ":", 3)
		if len(f) == 3 {
			ms = append(ms, mount{f[1], "host " + f[0] + ", " + f[2]})
		}
	}
	for _, e := range split(l[model.LabelTmpfs]) {
		if dst, size, ok := strings.Cut(e, ":"); ok {
			ms = append(ms, mount{dst, "tmpfs " + size})
		}
	}
	w := 0
	for _, m := range ms {
		w = max(w, len(m.dst))
	}
	for _, m := range ms {
		p("mount", "%-*s  %s", w, clean(m.dst), clean(m.what))
	}
}

// tailscaleLines are the controller's Tailscale state, asked in it.
func (n *Nodes) tailscaleLines(ctx context.Context, p func(string, string, ...any), name string) {
	run := func(script string) string {
		var out bytes.Buffer
		if code, err := n.Docker.Exec(ctx, name, docker.Exec{Argv: []string{"sh", "-c", script}, Stdout: &out}); err != nil || code != 0 {
			return ""
		}
		return strings.TrimSpace(out.String())
	}
	state := run("tailscale status --json 2>/dev/null | jq -r .BackendState")
	ip := run("tailscale ip -4")
	line := or(clean(state), "starting")
	if ip != "" {
		line += fmt.Sprintf(", %s (machine %s-h%s)", clean(ip), name, n.Host)
	}
	p("tailscale", "%s", line)
	if state == "NeedsLogin" {
		n.UI.Printf("%-11slog in via the URL in: docker logs %s\n", "", name)
	}
}

// snippet is the ~/.ssh/config entry for a node. Its comments say how this kind of node
// is reached. The node manager knows no jump host (the client adds it), so there's
// never a placeholder ProxyJump: ssh would try to use it.
func snippet(role, short, hostname, user, pubport string) string {
	from := "The host's controller (ctl) reaches it directly"
	switch role {
	case model.KindController:
		from = "Its host and other hosts' controllers reach it directly (a fixed address)"
	case model.KindManager:
		from = "The host's controller (and other hosts') reaches it directly"
	}
	s := fmt.Sprintf("Host %s\n  HostName %s\n  User %s\n", short, hostname, user)
	if pubport != "" {
		return s + fmt.Sprintf("  # %s. It publishes SSH on port %s of its host\n  # (it's a bastion): from outside, connect to that port, no jump.\n", from, pubport)
	}
	return s + fmt.Sprintf("  # %s. From outside khaos, set KHAOS_JUMP\n"+
		"  # (your bastion controller) where you run khaos-nodes.sh --ssh-config\n"+
		"  # (under sudo: --preserve-env=KHAOS_JUMP), or add a ProxyJump line yourself.\n", from)
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
