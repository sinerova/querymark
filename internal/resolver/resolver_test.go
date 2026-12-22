package resolver

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func TestParseSpec(t *testing.T) {
	cases := []struct {
		in, spec   string
		proto      Protocol
		host, addr string
		port       uint16
		path       string
	}{
		{"1.1.1.1", "1.1.1.1", UDP4, "", "1.1.1.1", 53, ""},
		{"1.1.1.1:5353", "1.1.1.1:5353", UDP4, "", "1.1.1.1", 5353, ""},
		{"udp://9.9.9.9", "9.9.9.9", UDP4, "", "9.9.9.9", 53, ""},
		{"2606:4700:4700::1111", "2606:4700:4700::1111", UDP6, "", "2606:4700:4700::1111", 53, ""},
		{"[2620:fe::fe]", "2620:fe::fe", UDP6, "", "2620:fe::fe", 53, ""},
		{"[2620:fe::fe]:5353", "[2620:fe::fe]:5353", UDP6, "", "2620:fe::fe", 5353, ""},
		{"::ffff:1.2.3.4", "1.2.3.4", UDP4, "", "1.2.3.4", 53, ""},
		{"tls://dns.quad9.net", "tls://dns.quad9.net", DoT, "dns.quad9.net", "", 853, ""},
		{"TLS://DNS.Quad9.net:8853", "tls://dns.quad9.net:8853", DoT, "dns.quad9.net", "", 8853, ""},
		{"tls://dns.quad9.net@9.9.9.9", "tls://dns.quad9.net@9.9.9.9", DoT, "dns.quad9.net", "9.9.9.9", 853, ""},
		{"tls://1.1.1.1", "tls://1.1.1.1", DoT, "", "1.1.1.1", 853, ""},
		{"dot://dns.google@[2001:4860:4860::8888]", "tls://dns.google@[2001:4860:4860::8888]", DoT, "dns.google", "2001:4860:4860::8888", 853, ""},
		{"https://dns.google/dns-query", "https://dns.google/dns-query", DoH, "dns.google", "", 443, "/dns-query"},
		{"https://dns.google", "https://dns.google/dns-query", DoH, "dns.google", "", 443, "/dns-query"},
		{"https://[2620:fe::10]/dns-query", "https://[2620:fe::10]/dns-query", DoH, "", "2620:fe::10", 443, "/dns-query"},
		{"https://freedns.controld.com/p0", "https://freedns.controld.com/p0", DoH, "freedns.controld.com", "", 443, "/p0"},
		{"https://dns.google@8.8.8.8/resolve?x=1", "https://dns.google@8.8.8.8/resolve?x=1", DoH, "dns.google", "8.8.8.8", 443, "/resolve?x=1"},
		{"quic://dns.adguard-dns.com", "quic://dns.adguard-dns.com", DoQ, "dns.adguard-dns.com", "", 853, ""},
		{"doq://dns.adguard-dns.com:784", "quic://dns.adguard-dns.com:784", DoQ, "dns.adguard-dns.com", "", 784, ""},
	}
	for _, c := range cases {
		r, err := ParseSpec(c.in)
		if err != nil {
			t.Errorf("ParseSpec(%q): %v", c.in, err)
			continue
		}
		if got := r.Spec(); got != c.spec {
			t.Errorf("ParseSpec(%q).Spec() = %q, want %q", c.in, got, c.spec)
		}
		if r.Protocol != c.proto || r.Host != c.host || r.Port != c.port || r.Path != c.path {
			t.Errorf("ParseSpec(%q) = %+v", c.in, r)
		}
		var want netip.Addr
		if c.addr != "" {
			want = netip.MustParseAddr(c.addr)
		}
		if r.IP != want {
			t.Errorf("ParseSpec(%q).IP = %v, want %v", c.in, r.IP, want)
		}
		// The canonical spec must parse back to itself.
		again, err := ParseSpec(r.Spec())
		if err != nil || again.Spec() != r.Spec() {
			t.Errorf("round trip of %q: %q, %v", r.Spec(), again.Spec(), err)
		}
	}
}

func TestParseSpecErrors(t *testing.T) {
	for _, in := range []string{
		"", "dns.google", "ftp://x", "tls://", "tls://name@not-an-ip",
		"tls://host/path", "quic://host/x", "1.1.1.1:0", "fe80::1%eth0", "tls://h:99999",
		"tls://dns.example@[fe80::1%25eth0]",
	} {
		if r, err := ParseSpec(in); err == nil {
			t.Errorf("ParseSpec(%q) = %+v, want error", in, r)
		}
	}
}

func TestBootstrap(t *testing.T) {
	r, _ := ParseSpec("https://dns.google/dns-query")
	if !r.NeedsBootstrap() || r.Family() != 0 {
		t.Fatal("by-name resolver should need bootstrap")
	}
	r.Resolved = netip.MustParseAddr("8.8.8.8")
	if r.NeedsBootstrap() || r.AddrPort().String() != "8.8.8.8:443" || r.Family() != 4 {
		t.Fatalf("after bootstrap: %+v", r)
	}
	if r.Spec() != "https://dns.google/dns-query" || r.URL() != "https://dns.google/dns-query" {
		t.Fatalf("bootstrap changed identity: %s %s", r.Spec(), r.URL())
	}
	if r.ServerName() != "dns.google" {
		t.Fatalf("ServerName = %s", r.ServerName())
	}
	v6, _ := ParseSpec("https://[2620:fe::10]/dns-query")
	if v6.URL() != "https://[2620:fe::10]/dns-query" || v6.ServerName() != "2620:fe::10" {
		t.Fatalf("v6 URL = %s, ServerName = %s", v6.URL(), v6.ServerName())
	}
}

func TestParseListGRCINI(t *testing.T) {
	ini := "\uFEFF; GRC DNS Benchmark INI\n" +
		"[Nameservers]\n" +
		"1.1.1.1         one.one.one.one\n" +
		"8.8.8.8\tdns.google\n" +
		"  # comment\n" +
		"\n" +
		"not-an-ip       junk line\n" +
		"1.1.1.1         duplicate\n" +
		"tls://dns.quad9.net  Quad9  ; DoT\n" +
		"[2620:fe::zz]:53  not an address\n"
	list, warnings, err := ParseList(strings.NewReader(ini))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 2 || !strings.Contains(warnings[0], "line 7") || !strings.Contains(warnings[1], "line 10") {
		t.Errorf("warnings = %q", warnings)
	}
	if len(list) != 3 {
		t.Fatalf("got %d resolvers: %+v", len(list), list)
	}
	if list[0].Name != "one.one.one.one" || list[1].Name != "dns.google" || list[2].Name != "Quad9 ; DoT" {
		t.Errorf("names: %q %q %q", list[0].Name, list[1].Name, list[2].Name)
	}
}

// TestListRoundTrip checks a list keeps every kind of resolver: the app
// saves the ones a user adds as a list.
func TestListRoundTrip(t *testing.T) {
	want := Builtin()
	for _, spec := range []string{
		"192.0.2.1:5353",
		"[2001:db8::1]:5353",
		"tls://dns.example@[2001:db8::1]:8853",
		"https://[2001:db8::1]:8443/dns-query?key=1",
		"quic://dns.example:8853",
	} {
		r, err := ParseSpec(spec)
		if err != nil {
			t.Fatal(err)
		}
		r.Name = "My resolver"
		want = append(want, r)
	}
	var list strings.Builder
	for _, r := range want {
		list.WriteString(r.Spec() + " " + r.Name + "\n")
	}
	got, warnings, err := ParseList(strings.NewReader(list.String()))
	if err != nil || len(warnings) > 0 {
		t.Fatalf("err %v, warnings %q", err, warnings)
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %d resolvers, want %d:\n%v\n%v", len(got), len(want), got, want)
	}
}

func TestBuiltin(t *testing.T) {
	list := Builtin()
	if len(list) < 50 {
		t.Fatalf("built-in list has only %d resolvers", len(list))
	}
	counts := make(map[Protocol]int)
	for _, r := range list {
		counts[r.Protocol]++
		if r.Name == "" {
			t.Errorf("%s has no name", r.Spec())
		}
	}
	for _, p := range AllProtocols {
		if counts[p] == 0 {
			t.Errorf("no built-in %s resolvers", p.Label())
		}
	}
}

func TestMergeAndFilter(t *testing.T) {
	a, _ := ParseSpec("1.1.1.1")
	b, _ := ParseSpec("tls://dns.google")
	sys := a
	sys.System = true
	sys.Name = "ignored"
	a.Name = "Cloudflare"
	list := Merge([]Resolver{a}, sys, b)
	if len(list) != 2 || !list[0].System || list[0].Name != "Cloudflare" {
		t.Fatalf("Merge = %+v", list)
	}
	if got := Filter(list, []Protocol{DoT}); len(got) != 1 || got[0].Protocol != DoT {
		t.Fatalf("Filter = %+v", got)
	}
}
