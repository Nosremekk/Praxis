package webui

import (
	"fmt"
	"net"
	"strings"
)

var (
	tailscaleCGNATNet = mustParseCIDR("100.64.0.0/10")
	tailscaleULANet   = mustParseCIDR("fd7a:115c:a1e0::/48")
)

func mustParseCIDR(cidr string) *net.IPNet {
	_, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		panic(fmt.Sprintf("invalid CIDR %q: %v", cidr, err))
	}
	return ipNet
}

// IsAllowedPrivateIP reports whether ip is a loopback address or belongs to
// Tailscale's CGNAT (100.64.0.0/10) or ULA (fd7a:115c:a1e0::/48) ranges.
func IsAllowedPrivateIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || tailscaleCGNATNet.Contains(ip) || tailscaleULANet.Contains(ip)
}

// ValidatePrivateListenAddr validates that listenAddr is a host:port pair
// bound to a loopback or Tailscale private IP address, returning the normalized
// address.
func ValidatePrivateListenAddr(listenAddr string) (string, error) {
	addr := strings.TrimSpace(listenAddr)
	if addr == "" {
		return "", fmt.Errorf("listen address must not be empty")
	}

	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("invalid listen address %q: %w", listenAddr, err)
	}
	if port == "" {
		return "", fmt.Errorf("listen address %q must include a port", listenAddr)
	}
	if host == "" {
		return "", fmt.Errorf("listen address %q must include a host", listenAddr)
	}

	if strings.EqualFold(host, "localhost") {
		return net.JoinHostPort("127.0.0.1", port), nil
	}

	ip := net.ParseIP(host)
	if ip == nil {
		return "", fmt.Errorf("listen address %q must use a literal IP address", listenAddr)
	}
	if ip.IsUnspecified() {
		return "", fmt.Errorf("wildcard listen address %q is not allowed", listenAddr)
	}
	if !IsAllowedPrivateIP(ip) {
		return "", fmt.Errorf("listen address %q is not an allowed loopback or Tailscale IP", listenAddr)
	}

	return net.JoinHostPort(ip.String(), port), nil
}
