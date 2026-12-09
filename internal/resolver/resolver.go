// Package resolver defines the DNS resolvers Querymark benchmarks: how they
// are written ("specs"), parsed, listed in files, and shipped built in.
//
// Spec syntax:
//
//	1.1.1.1                          plain DNS over UDP/IPv4, port 53
//	2606:4700:4700::1111             plain DNS over UDP/IPv6, port 53
//	[2606:4700:4700::1111]:5353      plain DNS on another port
//	tls://dns.quad9.net              DNS over TLS (port 853), bootstrapped by name
//	tls://dns.quad9.net@9.9.9.9      DNS over TLS pinned to an address
//	https://dns.google/dns-query     DNS over HTTPS (port 443)
//	https://[2620:fe::10]/dns-query  DNS over HTTPS by address
//	quic://dns.adguard-dns.com       DNS over QUIC (port 853)
//
// "name@address" pins a TLS-based resolver to an address while still
// verifying its certificate against name.
package resolver

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// Protocol is the transport a resolver is benchmarked over.
type Protocol string

// The protocols Querymark benchmarks.
const (
	UDP4 Protocol = "udp4" // plain DNS over IPv4
	UDP6 Protocol = "udp6" // plain DNS over IPv6
	DoT  Protocol = "dot"  // DNS over TLS, RFC 7858
	DoH  Protocol = "doh"  // DNS over HTTPS, RFC 8484
	DoQ  Protocol = "doq"  // DNS over QUIC, RFC 9250
)

// AllProtocols lists every protocol in display order.
var AllProtocols = []Protocol{UDP4, UDP6, DoT, DoH, DoQ}

// ParseProtocol accepts a protocol name or a common alias.
func ParseProtocol(s string) (Protocol, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "udp4", "ipv4", "v4", "4":
		return UDP4, nil
	case "udp6", "ipv6", "v6", "6":
		return UDP6, nil
	case "dot", "tls":
		return DoT, nil
	case "doh", "https":
		return DoH, nil
	case "doq", "quic":
		return DoQ, nil
	}
	return "", fmt.Errorf("unknown protocol %q (want udp4, udp6, dot, doh or doq)", s)
}

// Label is the short human-readable protocol name.
func (p Protocol) Label() string {
	switch p {
	case UDP4:
		return "IPv4"
	case UDP6:
		return "IPv6"
	case DoT:
		return "DoT"
	case DoH:
		return "DoH"
	case DoQ:
		return "DoQ"
	}
	return string(p)
}

// Encrypted reports whether the protocol runs over TLS or QUIC.
func (p Protocol) Encrypted() bool { return p == DoT || p == DoH || p == DoQ }

// DefaultPort is the protocol's well-known port.
func (p Protocol) DefaultPort() uint16 {
	switch p {
	case DoT, DoQ:
		return 853
	case DoH:
		return 443
	}
	return 53
}

func (p Protocol) scheme() string {
	switch p {
	case DoT:
		return "tls"
	case DoH:
		return "https"
	case DoQ:
		return "quic"
	}
	return ""
}

// Resolver is one endpoint to benchmark.
type Resolver struct {
	Protocol Protocol `json:"protocol"`
	// Name is a display name such as "Cloudflare". It may be empty.
	Name string `json:"name,omitempty"`
	// Host is the TLS server name (and HTTP host for DoH). It is empty for
	// plain DNS and for encrypted resolvers given only by address.
	Host string `json:"host,omitempty"`
	// IP is the address given in the spec. It is invalid for encrypted
	// resolvers given only by name.
	IP   netip.Addr `json:"ip,omitzero"`
	Port uint16     `json:"port"`
	// Resolved is the address a by-name resolver was bootstrapped to. It is
	// not part of the resolver's identity.
	Resolved netip.Addr `json:"resolved,omitzero"`
	// Path is the DoH request path, including any query string.
	Path string `json:"path,omitempty"`
	// System marks a resolver the operating system is configured to use.
	System bool `json:"system,omitempty"`
}

// Spec returns the canonical spec string, which also identifies the
// resolver across runs. A bootstrapped address is not part of the spec.
func (r Resolver) Spec() string {
	if !r.Protocol.Encrypted() {
		if r.Port == r.Protocol.DefaultPort() {
			return r.IP.String() // bare, even for IPv6
		}
		return hostPort(r.IP.String(), r.IP.Is6(), r.Port, r.Protocol.DefaultPort())
	}
	var b strings.Builder
	b.WriteString(r.Protocol.scheme())
	b.WriteString("://")
	switch {
	case r.Host != "" && r.IP.IsValid():
		b.WriteString(r.Host)
		b.WriteByte('@')
		b.WriteString(hostPort(r.IP.String(), r.IP.Is6(), r.Port, r.Protocol.DefaultPort()))
	case r.Host != "":
		b.WriteString(hostPort(r.Host, false, r.Port, r.Protocol.DefaultPort()))
	default:
		b.WriteString(hostPort(r.IP.String(), r.IP.Is6(), r.Port, r.Protocol.DefaultPort()))
	}
	if r.Protocol == DoH {
		b.WriteString(r.Path)
	}
	return b.String()
}

// String is the display form: the name if set, else the spec.
func (r Resolver) String() string {
	if r.Name != "" {
		return r.Name + " (" + r.Spec() + ")"
	}
	return r.Spec()
}

// ServerName is the name to verify the TLS certificate against.
func (r Resolver) ServerName() string {
	if r.Host != "" {
		return r.Host
	}
	return r.IP.String()
}

// Addr is the address to connect to: the spec's IP, else the bootstrapped
// one. It is invalid for a by-name resolver that is not bootstrapped yet.
func (r Resolver) Addr() netip.Addr {
	if r.IP.IsValid() {
		return r.IP
	}
	return r.Resolved
}

// AddrPort is Addr with the resolver's port. It is invalid when Addr is.
func (r Resolver) AddrPort() netip.AddrPort {
	if !r.Addr().IsValid() {
		return netip.AddrPort{}
	}
	return netip.AddrPortFrom(r.Addr(), r.Port)
}

// URL is the DoH endpoint URL.
func (r Resolver) URL() string {
	return "https://" + hostPort(r.ServerName(), r.Host == "" && r.IP.Is6(), r.Port, 443) + r.Path
}

// NeedsBootstrap reports whether the resolver's address must be looked up
// before it can be used.
func (r Resolver) NeedsBootstrap() bool { return !r.Addr().IsValid() }

// Family returns 4 or 6 for a resolver with an address, else 0.
func (r Resolver) Family() int {
	switch a := r.Addr(); {
	case !a.IsValid():
		return 0
	case a.Is4():
		return 4
	}
	return 6
}

func hostPort(host string, v6 bool, port, def uint16) string {
	if v6 {
		host = "[" + host + "]"
	}
	if port == def || port == 0 {
		return host
	}
	return host + ":" + strconv.Itoa(int(port))
}

// ParseSpec parses a resolver spec (see the package documentation).
func ParseSpec(s string) (Resolver, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Resolver{}, errors.New("empty resolver spec")
	}
	scheme, rest, hasScheme := strings.Cut(s, "://")
	if !hasScheme {
		return parsePlain(s, s)
	}
	var proto Protocol
	switch strings.ToLower(scheme) {
	case "udp", "dns":
		return parsePlain(rest, s)
	case "tls", "dot":
		proto = DoT
	case "https", "doh":
		proto = DoH
	case "quic", "doq":
		proto = DoQ
	default:
		return Resolver{}, fmt.Errorf("resolver %q: unknown scheme %q", s, scheme)
	}
	u, err := url.Parse("https://" + rest)
	if err != nil {
		return Resolver{}, fmt.Errorf("resolver %q: %w", s, err)
	}
	r := Resolver{Protocol: proto, Port: proto.DefaultPort()}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return Resolver{}, fmt.Errorf("resolver %q: invalid port %q", s, p)
		}
		r.Port = uint16(n)
	}
	host := u.Hostname()
	if host == "" {
		return Resolver{}, fmt.Errorf("resolver %q: missing host", s)
	}
	ip, ipErr := netip.ParseAddr(host)
	switch {
	case u.User != nil:
		if ipErr != nil {
			return Resolver{}, fmt.Errorf("resolver %q: %q after @ must be an IP address", s, host)
		}
		if ip.Zone() != "" {
			return Resolver{}, fmt.Errorf("resolver %q: zoned addresses are not supported", s)
		}
		name := u.User.Username()
		if name == "" {
			return Resolver{}, fmt.Errorf("resolver %q: empty server name before @", s)
		}
		r.Host = strings.ToLower(name)
		r.IP = ip.Unmap()
	case ipErr == nil:
		if ip.Zone() != "" {
			return Resolver{}, fmt.Errorf("resolver %q: zoned addresses are not supported", s)
		}
		r.IP = ip.Unmap()
	default:
		r.Host = strings.ToLower(host)
	}
	path := u.EscapedPath()
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	if proto == DoH {
		if path == "" {
			path = "/dns-query"
		}
		r.Path = path
	} else if path != "" && path != "/" {
		return Resolver{}, fmt.Errorf("resolver %q: a path is only allowed for DoH", s)
	}
	return r, nil
}

func parsePlain(s, orig string) (Resolver, error) {
	var (
		ip   netip.Addr
		port = uint16(53)
	)
	if ap, err := netip.ParseAddrPort(s); err == nil {
		ip, port = ap.Addr(), ap.Port()
	} else if a, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")); err == nil {
		ip = a
	} else {
		return Resolver{}, fmt.Errorf("resolver %q: not an IP address (use tls://, https:// or quic:// for named resolvers)", orig)
	}
	if ip.Zone() != "" {
		return Resolver{}, fmt.Errorf("resolver %q: zoned addresses are not supported", orig)
	}
	if port == 0 {
		return Resolver{}, fmt.Errorf("resolver %q: invalid port 0", orig)
	}
	ip = ip.Unmap()
	r := Resolver{Protocol: UDP4, IP: ip, Port: port}
	if ip.Is6() {
		r.Protocol = UDP6
	}
	return r, nil
}

// Plain returns a plain-DNS resolver for ip on port 53.
func Plain(ip netip.Addr) Resolver {
	r, _ := parsePlain(ip.Unmap().String(), ip.String())
	return r
}
