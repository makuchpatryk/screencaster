// Package netpolicy decides which addresses `check_url` may reach: the host
// the developer's app runs on, loopback and private networks, nothing else
// (decision 94). The tool takes an LLM-chosen URL, so this is the one place
// that says what is allowed; it is pure and does no DNS (CODE_QUALITY, DRY).
package netpolicy

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"
)

// ErrRefused is wrapped by every refusal, so a caller can tell a policy
// refusal from a network failure.
var ErrRefused = errors.New("refused by policy")

// allowed holds the only ranges a check may reach. Everything else is denied,
// including 0.0.0.0/8, link-local (169.254/16, fe80::/10, where cloud metadata
// lives), CGNAT (100.64/10), multicast, broadcast and every public address.
var allowed = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("fc00::/7"),
}

// names are the host names allowed besides the detected host address: the
// loopback name and Docker Desktop's name for the host.
var names = []string{"localhost", "host.docker.internal"}

// AllowAddr reports whether a check may connect to a. An IPv4-mapped IPv6
// address (::ffff:10.0.0.1) is judged as the IPv4 address it carries, and a
// zone is ignored (netip's Contains never matches a zoned address).
func AllowAddr(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	return slices.ContainsFunc(allowed, func(p netip.Prefix) bool { return p.Contains(a) })
}

// AllowURL returns nil when a check may request u: http or https, and a host
// that is an allowed IP literal, hostAddress, localhost or
// host.docker.internal (case-insensitive, one trailing dot ignored). Any other
// name is refused without a lookup: the URL is LLM-chosen, and resolving
// arbitrary names would be DNS traffic to anywhere. The error wraps ErrRefused.
func AllowURL(u *url.URL, hostAddress string) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%w: the scheme must be http or https, not %q", ErrRefused, u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: the URL has no host", ErrRefused)
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if !AllowAddr(a) {
			return fmt.Errorf("%w: %s is not the host, loopback or a private address", ErrRefused, host)
		}
		return nil
	}
	name := strings.ToLower(strings.TrimSuffix(host, "."))
	if name == strings.ToLower(strings.TrimSuffix(hostAddress, ".")) || slices.Contains(names, name) {
		return nil
	}
	return fmt.Errorf("%w: %s is not the host address (%s), localhost or host.docker.internal", ErrRefused, host, hostAddress)
}
