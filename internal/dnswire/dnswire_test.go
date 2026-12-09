package dnswire

import (
	"net/netip"
	"testing"
)

func TestPackParseRoundTrip(t *testing.T) {
	q := Query{ID: 0xbeef, Name: "Example.COM", Type: TypeA, UDPSize: 1232, DO: true}
	msg, err := q.Pack(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := ID(msg); got != 0xbeef {
		t.Fatalf("ID = %#x, want 0xbeef", got)
	}
	ip := netip.MustParseAddr("192.0.2.7")
	resp, err := Reply(msg, ReplyOptions{IPs: []netip.Addr{ip, netip.MustParseAddr("2001:db8::1")}, TTL: 60, AuthenticData: true})
	if err != nil {
		t.Fatal(err)
	}
	r, err := Parse(resp)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Response || r.ID != 0xbeef || r.RCode != RCodeSuccess || !r.RecursionAvailable || !r.AuthenticData {
		t.Fatalf("unexpected header: %+v", r)
	}
	if r.QName != "Example.COM." || r.QType != TypeA {
		t.Fatalf("question = %q %v", r.QName, r.QType)
	}
	// Only the IPv4 address matches an A question.
	if ips := r.IPs(); len(ips) != 1 || ips[0] != ip {
		t.Fatalf("IPs = %v, want [%v]", ips, ip)
	}
	if !SameQuestion(msg, resp) {
		t.Fatal("SameQuestion = false for matching messages")
	}
}

func TestSameQuestionCaseInsensitive(t *testing.T) {
	a, _ := Query{Name: "WWW.example.com", Type: TypeA}.Pack(nil)
	b, _ := Query{Name: "www.EXAMPLE.com.", Type: TypeA}.Pack(nil)
	c, _ := Query{Name: "www.example.com", Type: TypeAAAA}.Pack(nil)
	if !SameQuestion(a, b) {
		t.Error("names differing only in case should match")
	}
	if SameQuestion(a, c) {
		t.Error("different types should not match")
	}
	if SameQuestion(a, []byte{1, 2, 3}) {
		t.Error("garbage should not match")
	}
}

func TestPadding(t *testing.T) {
	long := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa." +
		"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.example.org"
	for _, name := range []string{".", "a.co", "example.com", "a-much-longer-label-for-testing.example.org", long} {
		msg, err := Query{Name: name, Type: TypeA, UDPSize: 1232, Pad: true}.Pack(nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(msg)%paddingBlock != 0 {
			t.Errorf("%s: padded length %d is not a multiple of %d", name, len(msg), paddingBlock)
		}
	}
}

func TestSetID(t *testing.T) {
	msg, _ := Query{ID: 1, Name: "example.com", Type: TypeA}.Pack(nil)
	SetID(msg, 0x1234)
	if ID(msg) != 0x1234 {
		t.Fatalf("ID = %#x", ID(msg))
	}
}

func TestParseErrors(t *testing.T) {
	if _, err := Parse([]byte{1, 2}); err == nil {
		t.Error("expected error for short message")
	}
	if _, err := (Query{Name: "", Type: TypeA}).Pack(nil); err == nil {
		t.Error("expected error for empty name")
	}
}

func TestParseNXDomainNoQuestion(t *testing.T) {
	// Header only: ID 7, QR=1, RCODE=3, no records.
	msg := []byte{0, 7, 0x80, 0x03, 0, 0, 0, 0, 0, 0, 0, 0}
	r, err := Parse(msg)
	if err != nil {
		t.Fatal(err)
	}
	if r.RCode != RCodeNameError || r.QName != "" {
		t.Fatalf("got %+v", r)
	}
}
