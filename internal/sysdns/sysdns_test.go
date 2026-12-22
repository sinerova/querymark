package sysdns

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func addrs(ss ...string) []netip.Addr {
	var out []netip.Addr
	for _, s := range ss {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

func TestParseResolvConf(t *testing.T) {
	conf := `# generated
nameserver 192.168.1.1
nameserver   2001:db8::53
nameserver not-an-ip
search example.com
options edns0
nameserver 192.168.1.1
`
	got := clean(parseResolvConf(strings.NewReader(conf)))
	if want := addrs("192.168.1.1", "2001:db8::53"); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParseScutil(t *testing.T) {
	out := `DNS configuration

resolver #1
  search domain[0] : lan
  nameserver[0] : 192.168.1.1
  nameserver[1] : 2001:db8::1
  if_index : 15 (en0)
  reach    : 0x00020002 (Reachable,Directly Reachable Address)

resolver #2
  domain   : local
  options  : mdns

DNS configuration (for scoped queries)

resolver #1
  nameserver[0] : 10.9.9.9
  if_index : 15 (en0)
`
	got := clean(parseScutil(strings.NewReader(out)))
	if want := addrs("192.168.1.1", "2001:db8::1"); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestClean(t *testing.T) {
	in := addrs("::ffff:8.8.8.8", "fec0:0:0:ffff::1", "0.0.0.0", "8.8.8.8", "fe80::1%eth0", "fe80::1", "::1", "169.254.169.253")
	if got, want := clean(in), addrs("8.8.8.8", "::1", "169.254.169.253"); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestServers(t *testing.T) {
	// Only checks that detection works on this machine; the result depends
	// on its network configuration.
	got, err := Servers()
	if err != nil {
		t.Skipf("no system resolvers: %v", err)
	}
	t.Logf("system resolvers: %v", got)
}
