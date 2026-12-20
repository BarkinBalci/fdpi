package proxy

import (
	"net"
	"strings"
)

// MatchSite finds host's rule: the one for host itself or, failing that,
// for its closest parent domain, so a rule for example.com also covers
// www.example.com. Rule keys are hostnames as NormalizeHost returns them.
func MatchSite[V any](rules map[string]V, host string) (key string, v V, ok bool) {
	if len(rules) == 0 {
		return "", v, false
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if net.ParseIP(host) != nil {
		return "", v, false
	}
	for {
		if v, ok := rules[host]; ok {
			return host, v, true
		}
		_, parent, found := strings.Cut(host, ".")
		if !found {
			return "", v, false
		}
		host = parent
	}
}

// ModeFor is the mode to use for host: its site rule, or the default.
func (s Settings) ModeFor(host string) Mode {
	if _, m, ok := MatchSite(s.Sites, host); ok {
		return m
	}
	return s.Mode
}

// hostOnly drops the port from a CONNECT target or URL host.
func hostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return hostport
}
