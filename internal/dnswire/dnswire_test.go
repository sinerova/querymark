package dnswire

import (
	"net/netip"
	"strings"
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

func TestNameLength(t *testing.T) {
	label := strings.Repeat("a", 63)
	name253 := label + "." + label + "." + label + "." + strings.Repeat("a", 61) // 253 bytes
	for _, tt := range []struct {
		name string
		ok   bool
	}{
		{name253, true},
		{name253 + ".", true},
		{name253 + "a", false},  // 255 bytes with the dot: too long on the wire
		{name253 + "a.", false}, // likewise
		{name253 + "aa", false}, // 256 bytes with the dot: too long to hold
		{strings.Repeat("a.", 128), false},
		{"..", false},
	} {
		_, err := Query{Name: tt.name, Type: TypeA}.Pack(nil)
		if (err == nil) != tt.ok {
			t.Errorf("Pack(%d-byte name): err = %v, want ok = %v", len(tt.name), err, tt.ok)
		}
	}
}

// TestCheckRCodeAgreesWithParse feeds both functions well-formed and
// malformed messages: CheckRCode must accept and reject exactly what Parse
// does.
func TestCheckRCodeAgreesWithParse(t *testing.T) {
	question := []byte{1, 'a', 7, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 0, 0, 1, 0, 1}
	// answer returns a record whose owner points at the question's name.
	answer := func(typ byte, rdlen int, rdata ...byte) []byte {
		rr := []byte{0xc0, HeaderLen, 0, typ, 0, 1, 0, 0, 0, 60, byte(rdlen >> 8), byte(rdlen)}
		return append(rr, rdata...)
	}
	message := func(flags uint16, ancount int, body ...[]byte) []byte {
		m := []byte{0, 1, byte(flags >> 8), byte(flags), 0, 1, 0, byte(ancount), 0, 0, 0, 0}
		m = append(m, question...)
		for _, b := range body {
			m = append(m, b...)
		}
		return m
	}
	const noError, nxDomain, truncated = 0x8180, 0x8183, 0x8380
	a := answer(1, 4, 192, 0, 2, 1)
	badOwner := answer(1, 4, 192, 0, 2, 1)
	badOwner[1] = 0xff // pointer past the end of the message

	for _, tt := range []struct {
		name    string
		msg     []byte
		wantErr bool
	}{
		{"A answer", message(noError, 1, a), false},
		{"CNAME answer", message(noError, 1, answer(5, 2, 0xc0, HeaderLen)), false},
		{"header-only NXDOMAIN", []byte{0, 7, 0x81, 0x83, 0, 0, 0, 0, 0, 0, 0, 0}, false},
		{"NXDOMAIN", message(nxDomain, 0), false},
		{"truncated before its answers", message(truncated, 1), false},
		// Parse reads the four address bytes and stops at the answer
		// count, so it tolerates an oversized length on the last record.
		{"A length past the end", message(noError, 1, answer(1, 100, 192, 0, 2, 1)), false},
		{"short", []byte{0, 1, 2}, true},
		{"missing answer", message(noError, 2, a), true},
		{"bad owner name pointer", message(noError, 1, badOwner), true},
		{"bad CNAME target", message(noError, 1, answer(5, 2, 0xc0, 0xff)), true},
		{"A address cut short", message(noError, 1, answer(1, 4, 192, 0)), true},
		{"bad question", append([]byte{0, 1, 0x81, 0x80, 0, 1, 0, 0, 0, 0, 0, 0}, 0xc0, 0xff), true},
	} {
		r, perr := Parse(tt.msg)
		rcode, cerr := CheckRCode(tt.msg)
		if (perr != nil) != tt.wantErr {
			t.Errorf("%s: Parse err = %v, want error %v", tt.name, perr, tt.wantErr)
		}
		if (cerr != nil) != (perr != nil) {
			t.Errorf("%s: CheckRCode err = %v, Parse err = %v", tt.name, cerr, perr)
		}
		if perr == nil && cerr == nil && rcode != r.RCode {
			t.Errorf("%s: CheckRCode = %v, Parse RCode = %v", tt.name, rcode, r.RCode)
		}
	}
}

// TestNoAllocs checks that the functions on the query path do not allocate.
func TestNoAllocs(t *testing.T) {
	long := "a-rather-long-label-for-benchmarks.subdomain.example.org"
	buf := make([]byte, 0, 512)
	query, _ := Query{Name: long, Type: TypeA, UDPSize: 1232}.Pack(nil)
	reply, _ := Reply(query, ReplyOptions{IPs: []netip.Addr{netip.MustParseAddr("192.0.2.1")}})
	for name, f := range map[string]func(){
		"Pack": func() { _, _ = Query{Name: long, Type: TypeA, UDPSize: 1232}.Pack(buf) },
		"PackPadded": func() {
			_, _ = Query{Name: long, Type: TypeA, UDPSize: 1232, DO: true, Pad: true}.Pack(buf)
		},
		"SameQuestion": func() { SameQuestion(query, reply) },
		"CheckRCode":   func() { _, _ = CheckRCode(reply) },
	} {
		if n := testing.AllocsPerRun(100, f); n != 0 {
			t.Errorf("%s: %v allocations, want 0", name, n)
		}
	}
}
