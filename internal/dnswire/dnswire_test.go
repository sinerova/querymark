package dnswire

import (
	"bytes"
	"errors"
	"net/netip"
	"strings"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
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
	// A question whose name is a pointer, which SameQuestion leaves to the
	// parser.
	compressed := []byte{0, 1, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0xc0, HeaderLen + 6, 0, 1, 0, 1, 3, 'w', 'w', 'w', 0}
	for name, f := range map[string]func(){
		"Pack": func() { _, _ = Query{Name: long, Type: TypeA, UDPSize: 1232}.Pack(buf) },
		"PackPadded": func() {
			_, _ = Query{Name: long, Type: TypeA, UDPSize: 1232, DO: true, Pad: true}.Pack(buf)
		},
		"SameQuestion":           func() { SameQuestion(query, reply) },
		"SameQuestionCompressed": func() { SameQuestion(compressed, compressed) },
		"CheckRCode":             func() { _, _ = CheckRCode(reply) },
	} {
		if n := testing.AllocsPerRun(100, f); n != 0 {
			t.Errorf("%s: %v allocations, want 0", name, n)
		}
	}
}

// builderPack encodes q with dnsmessage.Builder. FuzzPack checks that
// Pack's output matches it byte for byte.
func builderPack(q Query) ([]byte, error) {
	if q.Name == "" {
		return nil, errors.New("empty name")
	}
	name, err := dnsmessage.NewName(strings.TrimSuffix(q.Name, ".") + ".")
	if err != nil {
		return nil, err
	}
	build := func(opts []dnsmessage.Option) ([]byte, error) {
		b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: q.ID, RecursionDesired: true, CheckingDisabled: q.CD})
		_ = b.StartQuestions()
		if err := b.Question(dnsmessage.Question{Name: name, Type: q.Type, Class: dnsmessage.ClassINET}); err != nil {
			return nil, err
		}
		if q.UDPSize > 0 {
			_ = b.StartAdditionals()
			var rh dnsmessage.ResourceHeader
			_ = rh.SetEDNS0(int(q.UDPSize), RCodeSuccess, q.DO)
			if err := b.OPTResource(rh, dnsmessage.OPTResource{Options: opts}); err != nil {
				return nil, err
			}
		}
		return b.Finish()
	}
	if !q.Pad || q.UDPSize == 0 {
		return build(nil)
	}
	// Measure the message with an empty padding option, then fill it out.
	msg, err := build([]dnsmessage.Option{{Code: optionCodePadding}})
	if err != nil {
		return nil, err
	}
	pad := (paddingBlock - len(msg)%paddingBlock) % paddingBlock
	return build([]dnsmessage.Option{{Code: optionCodePadding, Data: make([]byte, pad)}})
}

func FuzzPack(f *testing.F) {
	label := strings.Repeat("a", 63)
	name253 := label + "." + label + "." + label + "." + strings.Repeat("a", 61)
	for _, name := range []string{
		".", "a", "a.co", "Example.COM.", "bücher.example", "a b.c", "\x00.\xff",
		label + ".com", label + "a.com", name253, name253 + ".", name253 + "a",
		"", "..", "a..b", ".a", "a..", strings.Repeat("a.", 128),
	} {
		f.Add(name, uint16(TypeA), uint16(0), false, false, false)
		f.Add(name, uint16(TypeAAAA), uint16(1232), true, true, true)
	}
	f.Fuzz(func(t *testing.T, name string, typ, udpSize uint16, do, cd, pad bool) {
		q := Query{ID: 0xbeef, Name: name, Type: Type(typ), UDPSize: udpSize, DO: do, CD: cd, Pad: pad}
		got, err := q.Pack([]byte{0xff})
		want, wantErr := builderPack(q)
		if (err == nil) != (wantErr == nil) {
			t.Fatalf("Pack(%+v) err = %v, Builder err = %v", q, err, wantErr)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("Pack(%+v) =\n%x, Builder wrote\n%x", q, got, want)
		}
	})
}

type sameQuestionCase struct {
	name string
	a, b []byte
	want bool
}

func sameQuestionCases(t testing.TB) []sameQuestionCase {
	pack := func(name string, typ Type) []byte {
		msg, err := Query{ID: 1, Name: name, Type: typ, UDPSize: 1232}.Pack(nil)
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	// raw returns a header announcing qdcount questions, followed by body.
	raw := func(qdcount byte, body ...byte) []byte {
		return append([]byte{0, 1, 1, 0, 0, qdcount, 0, 0, 0, 0, 0, 0}, body...)
	}
	query := pack("www.example.com", TypeA)
	reply, err := Reply(query, ReplyOptions{IPs: []netip.Addr{netip.MustParseAddr("192.0.2.1")}})
	if err != nil {
		t.Fatal(err)
	}
	// The question's name is a pointer to the name after it.
	compressed := raw(1, 0xc0, HeaderLen+6, 0, 1, 0, 1,
		3, 'W', 'W', 'W', 7, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 3, 'c', 'o', 'm', 0)
	label := strings.Repeat("a", 63)
	longest := label + "." + label + "." + label + "." + strings.Repeat("a", 61) // 255 bytes on the wire
	// tooLong's name is 256 bytes on the wire: one too many for the parser.
	tooLong := raw(1)
	for _, n := range []int{63, 63, 63, 62} {
		tooLong = append(tooLong, byte(n))
		tooLong = append(tooLong, strings.Repeat("a", n)...)
	}
	tooLong = append(tooLong, 0, 0, 1, 0, 1)
	// Names with a pointer or a reserved label type, followed by bytes that
	// must not be read as a label.
	loop := append(raw(1, 0xc0, HeaderLen), strings.Repeat("a", 191)...)
	loop = append(loop, 0, 0, 1, 0, 1)
	reserved := append(raw(1, 0x40), strings.Repeat("a", 64)...)
	reserved = append(reserved, 0, 0, 1, 0, 1)

	return []sameQuestionCase{
		{"reply", query, reply, true},
		{"case", query, pack("WWW.Example.COM.", TypeA), true},
		{"compressed", query, compressed, true},
		{"root", pack(".", TypeNS), pack(".", TypeNS), true},
		{"longest name", pack(longest, TypeA), pack(strings.ToUpper(longest), TypeA), true},
		{"type", query, pack("www.example.com", TypeAAAA), false},
		{"class", raw(1, 1, 'a', 0, 0, 1, 0, 1), raw(1, 1, 'a', 0, 0, 1, 0, 3), false},
		{"label", query, pack("wwx.example.com", TypeA), false},
		{"label split", pack("ab.c", TypeA), pack("a.bc", TypeA), false},
		{"symbols", pack("[@]", TypeA), pack("{`}", TypeA), false},
		{"root and TLD", pack(".", TypeA), pack("com", TypeA), false},
		{"name too long", tooLong, tooLong, false},
		{"dot in label", raw(1, 3, 'a', '.', 'b', 0, 0, 1, 0, 1), raw(1, 3, 'a', '.', 'b', 0, 0, 1, 0, 1), false},
		{"reserved label type", reserved, reserved, false},
		{"pointer loop", loop, loop, false},
		{"bad pointer", raw(1, 0xc0, 0xff, 0, 1, 0, 1), raw(1, 0xc0, 0xff, 0, 1, 0, 1), false},
		{"no question", raw(0, 1, 'a', 0, 0, 1, 0, 1), raw(0, 1, 'a', 0, 0, 1, 0, 1), false},
		{"cut short", raw(1, 1, 'a', 0, 0, 1, 0), raw(1, 1, 'a', 0, 0, 1, 0), false},
		{"garbage", query, []byte{1, 2, 3}, false},
	}
}

func TestSameQuestionEdgeCases(t *testing.T) {
	for _, tt := range sameQuestionCases(t) {
		if got := SameQuestion(tt.a, tt.b); got != tt.want {
			t.Errorf("%s: SameQuestion(a, b) = %v, want %v", tt.name, got, tt.want)
		}
		if got := SameQuestion(tt.b, tt.a); got != tt.want {
			t.Errorf("%s: SameQuestion(b, a) = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// FuzzSameQuestion checks that SameQuestion's fast path never reports a
// match the parser would not, so it cannot change SameQuestion's result.
func FuzzSameQuestion(f *testing.F) {
	for _, tt := range sameQuestionCases(f) {
		f.Add(tt.a, tt.b)
	}
	f.Fuzz(func(t *testing.T, a, b []byte) {
		if equalQuestions(a, b) && !sameParsedQuestion(a, b) {
			t.Fatalf("fast path matched questions the parser does not:\n%x\n%x", a, b)
		}
	})
}
