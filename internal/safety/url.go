package safety

import (
	"net"
	"net/url"
	"strings"

	"bxw/internal/exit"
)

var (
	metadataCIDRv4 = mustCIDR("169.254.0.0/16")
	metadataCIDRv6 = mustCIDR("fe80::/10")
	loopbackCIDRv4 = mustCIDR("127.0.0.0/8")
	zeroCIDRv4     = mustCIDR("0.0.0.0/8")
	privateCIDRs   = []*net.IPNet{
		mustCIDR("10.0.0.0/8"),
		mustCIDR("172.16.0.0/12"),
		mustCIDR("192.168.0.0/16"),
		mustCIDR("fc00::/7"),
	}
)

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

// ValidateNavigationURL enforces the http/https scheme allowlist (plus
// about:blank) and blocks cloud metadata / SSRF targets. When allowLocalhost is
// false, loopback and RFC1918 private network addresses are also rejected.
func ValidateNavigationURL(rawURL string, allowLocalhost bool) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return exit.New(exit.Validation, "navigation blocked: empty URL")
	}
	if strings.EqualFold(trimmed, "about:blank") {
		return nil
	}
	if strings.HasPrefix(trimmed, `\\`) {
		return exit.New(exit.Validation, "navigation blocked: UNC path %q is not allowed", rawURL)
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return exit.New(exit.Validation, "navigation blocked: invalid URL %q: %v", rawURL, err)
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return exit.New(exit.Validation, "navigation blocked: scheme %q is not allowed (only http/https)", u.Scheme)
	}

	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return exit.New(exit.Validation, "navigation blocked: missing host in %q", rawURL)
	}

	if host == "metadata.google.internal" || host == "metadata.goog" {
		return exit.New(exit.Validation, "navigation blocked: metadata host %q is not allowed", host)
	}

	if ip := net.ParseIP(host); ip != nil {
		if metadataCIDRv4.Contains(ip) || metadataCIDRv6.Contains(ip) || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
			return exit.New(exit.Validation, "navigation blocked: link-local/metadata IP %q is not allowed", host)
		}
		if !allowLocalhost {
			if ip.IsLoopback() || loopbackCIDRv4.Contains(ip) || zeroCIDRv4.Contains(ip) || ip.IsUnspecified() {
				return exit.New(exit.Validation, "navigation blocked: loopback address %q is not allowed (set BXW_ALLOW_LOCALHOST=1 to allow)", host)
			}
			for _, cidr := range privateCIDRs {
				if cidr.Contains(ip) {
					return exit.New(exit.Validation, "navigation blocked: private network IP %q is not allowed (set BXW_ALLOW_LOCALHOST=1 to allow)", host)
				}
			}
		}
		return nil
	}

	if !allowLocalhost && (host == "localhost" || strings.HasSuffix(host, ".localhost")) {
		return exit.New(exit.Validation, "navigation blocked: localhost %q is not allowed (set BXW_ALLOW_LOCALHOST=1 to allow)", host)
	}

	return nil
}
