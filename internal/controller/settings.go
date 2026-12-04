package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/util"
)

// Settings are what the controller is made from: CONTROLLER_* and the rest of khaos.conf
// it reads, as given (Check checks them).
type Settings struct {
	User      string // CONTROLLER_USER
	Sudo      string // CONTROLLER_SUDO: 0 or 1
	Tailscale string // CONTROLLER_TAILSCALE: 0 or 1, the host's Tailscale gateway
	TSRoutes  string // CONTROLLER_TS_ROUTES: controller subnets it advertises, comma-separated
	TSSSH     string // CONTROLLER_TS_SSH: 0 or 1
	TSDNS     string // TS_GATEWAY_DNS: resolvers after CoreDNS, with direct internet
	WGPort    string // WG_PORT: the host's WireGuard port, which it relays
	TSPort    string // CONTROLLER_TS_PORT: tailscaled's UDP port on the host's LAN address
	TSAddr    string // that address (found on the host)
	Internet  string // CONTROLLER_INTERNET: 0 or 1
	Publish   string // CONTROLLER_PUBLISH: its SSH on this host port
	Proxy     string // NODE_PROXY
	Image     string // CONTROLLER_IMAGE
}

var (
	userRE = regexp.MustCompile(`\A[a-z_][a-z0-9_-]{0,31}\z`)
	portRE = regexp.MustCompile(`\A[1-9][0-9]{0,4}\z`)
	ipv4RE = regexp.MustCompile(`\A([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\z`)
)

func port(s string) bool {
	n, err := strconv.Atoi(s)
	return portRE.MatchString(s) && err == nil && n <= 65535
}

func (s Settings) wgPort() string {
	if s.WGPort == "" {
		return "51820"
	}
	return s.WGPort
}

// Network is what the settings are checked against: the host's prefixes, and whether it
// has WireGuard peers.
type Network struct {
	KhaosPrefix, CtrlPrefix string // 10.20, 10.21
	EdgeSubnet              string // 10.20.0.0/24
	Peers                   bool
}

// Check refuses settings the controller can't be made from, naming the setting.
func (n Network) Check(s Settings) error {
	bad := func(format string, args ...any) error {
		return &errs.Error{What: util.Printable(fmt.Sprintf(format, args...))}
	}
	if !userRE.MatchString(s.User) {
		return bad("CONTROLLER_USER: invalid user name '%s'", s.User)
	}
	for _, v := range [][2]string{{"SUDO", s.Sudo}, {"TAILSCALE", s.Tailscale}, {"TS_SSH", s.TSSSH}, {"INTERNET", s.Internet}} {
		if v[1] != "0" && v[1] != "1" {
			return bad("CONTROLLER_%s must be 0 or 1, got '%s'", v[0], v[1])
		}
	}
	if s.Publish != "" && !port(s.Publish) {
		return bad("CONTROLLER_PUBLISH must be a host port (1-65535) or empty, got '%s'", s.Publish)
	}
	ts := s.Tailscale == "1"
	if !ts && (s.TSRoutes != "" || s.TSSSH != "0") {
		return bad("CONTROLLER_TS_ROUTES / CONTROLLER_TS_SSH need CONTROLLER_TAILSCALE=1")
	}
	if !port(s.wgPort()) {
		return bad("WG_PORT must be 1-65535, got '%s'", s.WGPort)
	}
	route := regexp.MustCompile(`\A` + regexp.QuoteMeta(n.CtrlPrefix) + `\.[0-9]+\.[0-9]+/([0-9]+)\z`)
	for _, r := range strings.FieldsFunc(s.TSRoutes, func(c rune) bool { return c == ',' || c == ' ' || c == '\t' || c == '\n' }) {
		m := route.FindStringSubmatch(r)
		if bits, err := strconv.Atoi(at(m, 1)); m == nil || err != nil || bits < 16 {
			return bad("CONTROLLER_TS_ROUTES: '%s' is not a controller subnet (%s.x.x) — khaos is never advertised", r, n.CtrlPrefix)
		}
	}
	if ts && s.Internet != "1" && s.Proxy == "" {
		return bad("CONTROLLER_TAILSCALE=1 needs internet: CONTROLLER_INTERNET=1, or the edge proxy (NODE_PROXY, set by 'proxy start')")
	}
	if s.TSPort != "" {
		switch {
		case !port(s.TSPort):
			return bad("CONTROLLER_TS_PORT must be a UDP port (1-65535) or empty, got '%s'", s.TSPort)
		case !ts:
			return bad("CONTROLLER_TS_PORT needs CONTROLLER_TAILSCALE=1")
		case s.Internet != "1":
			return bad("CONTROLLER_TS_PORT needs CONTROLLER_INTERNET=1 (through the proxy, Tailscale has no UDP at all)")
		case s.TSPort == s.wgPort():
			return bad("CONTROLLER_TS_PORT can't be WG_PORT (%s): both are UDP ports on the host", s.TSPort)
		}
	}
	if s.TSAddr != "" {
		if s.TSPort == "" {
			return bad("CONTROLLER_TS_ADDR needs CONTROLLER_TS_PORT")
		}
		if !n.LANAddr(s.TSAddr) {
			return bad("CONTROLLER_TS_ADDR: '%s' isn't one of the host's LAN (or public) IPv4 addresses — not 127.x, 0.x, 100.64.0.0/10, %s.x.x or %s.x.x", s.TSAddr, n.KhaosPrefix, n.CtrlPrefix)
		}
	}
	if !ts && n.Peers {
		return bad("this host has WireGuard peers, so its controller must be a Tailscale gateway: set CONTROLLER_TAILSCALE=1 in the host's khaos.conf (with CONTROLLER_INTERNET=1, or the edge proxy)")
	}
	return nil
}

func at(m []string, i int) string {
	if i < len(m) {
		return m[i]
	}
	return ""
}

// LANAddr says whether ip is an IPv4 address the other hosts may reach this one at: not
// 0.x, 127.x, multicast or above, the tailnet's 100.64.0.0/10, nor khaos's, the
// controllers' or the edge's addresses.
func (n Network) LANAddr(ip string) bool {
	m := ipv4RE.FindStringSubmatch(ip)
	if m == nil {
		return false
	}
	var o [4]int
	for i := range o {
		o[i], _ = strconv.Atoi(m[i+1])
		if o[i] > 255 {
			return false
		}
	}
	if o[0] == 0 || o[0] == 127 || o[0] >= 224 || o[0] == 100 && o[1] >= 64 && o[1] <= 127 {
		return false
	}
	edge := n.EdgeSubnet[:max(strings.LastIndex(n.EdgeSubnet, "."), 0)]
	return !strings.HasPrefix(ip, n.KhaosPrefix+".") && !strings.HasPrefix(ip, n.CtrlPrefix+".") && !strings.HasPrefix(ip, edge+".")
}

// config is what the controller is made from, as its khaos.ctl-config label: any change
// (or a rebuilt image) recreates it, and status compares it with khaos.conf's. The same
// lines, and so the same hash, as the bash script's: a controller it made isn't
// recreated for that alone.
func config(imageID, ip string, s Settings, hasKey bool) string {
	key := "0"
	if hasKey {
		key = "1"
	}
	lines := []string{
		imageID, ip, s.User, s.Sudo, s.Tailscale, s.TSRoutes, s.TSSSH, s.TSDNS, key,
		s.Internet, s.Publish, s.Proxy, s.wgPort(), s.TSPort, s.TSAddr,
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n") + "\n"))
	return hex.EncodeToString(sum[:])[:16]
}
