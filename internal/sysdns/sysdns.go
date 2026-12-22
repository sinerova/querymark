// Package sysdns finds the DNS resolvers the operating system is
// configured to use, so the benchmark can compare them with alternatives.
//
// Local stub resolvers are looked through where possible: on Linux with
// systemd-resolved, the upstream servers are returned rather than
// 127.0.0.53, because the stub's own cache would make it look unrealistically
// fast.
package sysdns

import (
	"bufio"
	"io"
	"net/netip"
	"strings"

	"github.com/sinerova/querymark/internal/resolver"
)

// Servers returns the system's configured DNS resolvers, in order of
// preference and without duplicates.
func Servers() ([]netip.Addr, error) { return servers() }

// Resolvers returns the system's configured DNS resolvers, as Servers does,
// ready to benchmark.
func Resolvers() ([]resolver.Resolver, error) {
	addrs, err := Servers()
	var out []resolver.Resolver
	for _, ip := range addrs {
		r := resolver.Plain(ip)
		r.System = true
		out = append(out, r)
	}
	return out, err
}

// parseResolvConf extracts nameserver addresses from resolv.conf content.
func parseResolvConf(r io.Reader) []netip.Addr {
	var out []netip.Addr
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 || f[0] != "nameserver" {
			continue
		}
		if ip, err := netip.ParseAddr(f[1]); err == nil {
			out = append(out, ip)
		}
	}
	return out
}

// parseScutil extracts nameserver addresses from `scutil --dns` output,
// considering only the main "DNS configuration" section (not the scoped
// per-interface duplicates that follow it).
func parseScutil(r io.Reader) []netip.Addr {
	var out []netip.Addr
	sc := bufio.NewScanner(r)
	inMain := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "DNS configuration":
			inMain = true
			continue
		case strings.HasPrefix(line, "DNS configuration (") || strings.HasPrefix(line, "DNS configuration for"):
			inMain = false
			continue
		}
		if !inMain || !strings.HasPrefix(line, "nameserver[") {
			continue
		}
		_, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if ip, err := netip.ParseAddr(strings.TrimSpace(value)); err == nil {
			out = append(out, ip)
		}
	}
	return out
}

// clean drops unusable addresses and duplicates, preserving order.
func clean(addrs []netip.Addr) []netip.Addr {
	seen := make(map[netip.Addr]bool)
	var out []netip.Addr
	for _, a := range addrs {
		a = a.Unmap()
		switch {
		case !a.IsValid(), a.IsUnspecified():
			continue
		case a.Is6() && isDeprecatedSiteLocal(a):
			// fec0:0:0:ffff::1-3 are Windows' placeholder IPv6 DNS servers.
			continue
		case a.Zone() != "", a.Is6() && a.IsLinkLocalUnicast():
			// IPv6 link-local resolvers need a zone, which the benchmark
			// does not support. Windows leaves it out of the address.
			continue
		}
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	return out
}

func isDeprecatedSiteLocal(a netip.Addr) bool {
	b := a.As16()
	return b[0] == 0xfe && b[1]&0xc0 == 0xc0
}
