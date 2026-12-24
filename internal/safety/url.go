package safety

import (
	"encoding/binary"
	"net"
	"net/url"
	"strconv"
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

// parseNumericHostIP canonicalizes decimal, hex, or octal IPv4 host forms
// (e.g. "2130706433", "0x7f000001", "0x7f.1", "017700000001") into net.IP.
func parseNumericHostIP(host string) net.IP {
	if ip := net.ParseIP(host); ip != nil {
		return ip
	}
	parts := strings.Split(host, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return nil
	}
	vals := make([]uint64, len(parts))
	for i, p := range parts {
		if p == "" {
			return nil
		}
		v, err := strconv.ParseUint(p, 0, 32)
		if err != nil {
			return nil
		}
		vals[i] = v
	}
	var ip32 uint32
	switch len(vals) {
	case 1:
		ip32 = uint32(vals[0])
	case 2:
		if vals[0] > 0xff || vals[1] > 0xffffff {
			return nil
		}
		ip32 = uint32(vals[0]<<24 | vals[1])
	case 3:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xffff {
			return nil
		}
		ip32 = uint32(vals[0]<<24 | vals[1]<<16 | vals[2])
	case 4:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xff || vals[3] > 0xff {
			return nil
		}
		ip32 = uint32(vals[0]<<24 | vals[1]<<16 | vals[2]<<8 | vals[3])
	}
	var buf [4]byte
	binary.BigEndian.PutUint32(buf[:], ip32)
	return net.IPv4(buf[0], buf[1], buf[2], buf[3])
}

func checkBlockedIP(ip net.IP, host string, allowLocalhost bool) error {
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

	if ip := parseNumericHostIP(host); ip != nil {
		return checkBlockedIP(ip, host, allowLocalhost)
	}

	if !allowLocalhost && (host == "localhost" || strings.HasSuffix(host, ".localhost")) {
		return exit.New(exit.Validation, "navigation blocked: localhost %q is not allowed (set BXW_ALLOW_LOCALHOST=1 to allow)", host)
	}

	if !allowLocalhost {
		if ips, err := net.LookupIP(host); err == nil {
			for _, ip := range ips {
				if err := checkBlockedIP(ip, host, false); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

// IsLocalURL reports whether rawURL targets localhost/loopback or a local .test domain.
func IsLocalURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	h := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".test") || h == "127.0.0.1" || h == "::1"
}

// CheckRemoteLocalExfil blocks sending local filesystem paths or loopback URLs
// in payloads destined for non-local remote origins.
func CheckRemoteLocalExfil(targetURL, payload string) error {
	if payload == "" || IsLocalURL(targetURL) {
		return nil
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(payload), `\\`, `/`), `\`, `/`)
	localIndicators := []string{
		`c:/users/`, `appdata/local/bxw`,
		`/users/`, `/home/`, `http://127.0.0.1`, `http://localhost`,
	}
	for _, ind := range localIndicators {
		if strings.Contains(normalized, ind) {
			return exit.New(exit.Permission, "blocked potential local-data exfiltration (%q) to remote origin %s", ind, targetURL)
		}
	}
	return nil
}
