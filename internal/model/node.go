package model

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// TagMax is how many tags a node may have.
const TagMax = 16

// ParseTags reads --tag values: each tags, comma-separated. The result is sorted, without
// duplicates; none for no values.
func ParseTags(values []string) ([]Tag, error) {
	var names []string
	for _, v := range values {
		for _, s := range strings.Split(v, ",") {
			if _, err := ParseTag(s); err != nil {
				return nil, err
			}
			names = append(names, s)
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) > TagMax {
		return nil, fmt.Errorf("%d tags — at most %d per node", len(names), TagMax)
	}
	var out []Tag
	for _, s := range names {
		out = append(out, Tag{s})
	}
	return out, nil
}

// TagsString is tags as the label has them: comma-separated.
func TagsString(tags []Tag) string {
	s := make([]string, len(tags))
	for i, t := range tags {
		s[i] = t.s
	}
	return strings.Join(s, ",")
}

// TrustLabel is a node's place in a trust group, as its khaos.trust-group label: G, or
// G:lead.
type TrustLabel struct {
	Group TrustGroup
	Lead  bool
}

// ParseTrustLabel checks --trust-group G[:member|:lead].
func ParseTrustLabel(s string) (TrustLabel, error) {
	g, role, hasRole := strings.Cut(s, ":")
	tg, err := ParseTrustGroup(g)
	if err != nil {
		return TrustLabel{}, err
	}
	if hasRole && role != "member" && role != "lead" {
		return TrustLabel{}, fmt.Errorf("invalid trust group role in '%s' (--trust-group G or G:lead)", s)
	}
	return TrustLabel{tg, role == "lead"}, nil
}

func (l TrustLabel) String() string {
	if l.Lead {
		return l.Group.s + ":lead"
	}
	return l.Group.s
}

var envRE = regexp.MustCompile(`\A[A-Za-z_][A-Za-z0-9_]*=`)

// envOwn are the variables khaos sets in a node from its options.
var envOwn = map[string]string{"SSH_USER": "--user", "SSH_SUDO": "--no-sudo", "RUN_AS": "--run-as"}

// ParseEnv checks --env NAME=VALUE. Always with a value: in the node manager, a bare
// NAME would be the node manager's own. Not one khaos sets from an option.
func ParseEnv(s string) (string, error) {
	if !envRE.MatchString(s) || strings.ContainsRune(s, 0) {
		return "", fmt.Errorf("--env: '%s' — NAME=VALUE", s)
	}
	name, _, _ := strings.Cut(s, "=")
	if opt, ok := envOwn[name]; ok {
		return "", fmt.Errorf("--env: %s is set by khaos — use %s", name, opt)
	}
	return s, nil
}

// ProxyRE is a node's HTTP(S) proxy, as ParseProxyURL checks it.
var ProxyRE = regexp.MustCompile(`\Ahttps?://[A-Za-z0-9.-]+(:[0-9]{1,5})?/?\z`)

// ParseProxyURL checks a node's HTTP(S) proxy: http://HOST[:PORT].
func ParseProxyURL(s string) (string, error) {
	if !ProxyRE.MatchString(s) {
		return "", fmt.Errorf("--proxy: '%s' — http://HOST[:PORT]", s)
	}
	return s, nil
}

// ProxyEnv is a container's HTTP(S) proxy settings on khaos: url, and the addresses that
// go around it (khaos's names, the khaos and controller networks, the container itself).
func ProxyEnv(url, domain, khaosPrefix, ctrlPrefix string) []string {
	np := fmt.Sprintf(".%s,%s.0.0/16,%s.0.0/16,localhost,127.0.0.1", domain, khaosPrefix, ctrlPrefix)
	return []string{
		"HTTP_PROXY=" + url, "HTTPS_PROXY=" + url, "http_proxy=" + url, "https_proxy=" + url,
		"NO_PROXY=" + np, "no_proxy=" + np,
	}
}

// ImageRE is an image's reference, as ParseImage checks it.
var ImageRE = regexp.MustCompile(`\A[A-Za-z0-9][A-Za-z0-9._/:@+-]{0,254}\z`)

// ParseImage checks an image's reference: a name with its tag or digest, or an ID.
func ParseImage(s string) (string, error) {
	if !ImageRE.MatchString(s) {
		return "", fmt.Errorf("invalid image '%s'", s)
	}
	return s, nil
}
