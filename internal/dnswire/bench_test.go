package dnswire

import (
	"net/netip"
	"testing"
)

// longName is longer than 32 bytes, the size the compiler can convert to a
// string on the stack.
const longName = "a-rather-long-label-for-benchmarks.subdomain.example.org"

func benchPack(b *testing.B, q Query) {
	buf := make([]byte, 0, 512)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := q.Pack(buf); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPack(b *testing.B) {
	benchPack(b, Query{ID: 1, Name: "www.example.com", Type: TypeA, UDPSize: 1232})
}

func BenchmarkPackPadded(b *testing.B) {
	benchPack(b, Query{ID: 1, Name: "www.example.com", Type: TypeA, UDPSize: 1232, Pad: true})
}

// benchReply returns a query for name and a reply to it with one A record.
func benchReply(b *testing.B, name string) (query, reply []byte) {
	query, err := Query{ID: 1, Name: name, Type: TypeA, UDPSize: 1232}.Pack(nil)
	if err != nil {
		b.Fatal(err)
	}
	reply, err = Reply(query, ReplyOptions{IPs: []netip.Addr{netip.MustParseAddr("192.0.2.1")}, TTL: 60})
	if err != nil {
		b.Fatal(err)
	}
	return query, reply
}

func BenchmarkParse(b *testing.B) {
	_, reply := benchReply(b, "www.example.com")
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Parse(reply); err != nil {
			b.Fatal(err)
		}
	}
}

func benchSameQuestion(b *testing.B, name string) {
	query, reply := benchReply(b, name)
	b.ReportAllocs()
	for b.Loop() {
		if !SameQuestion(query, reply) {
			b.Fatal("questions differ")
		}
	}
}

func BenchmarkSameQuestion(b *testing.B)     { benchSameQuestion(b, "www.example.com") }
func BenchmarkSameQuestionLong(b *testing.B) { benchSameQuestion(b, longName) }

func BenchmarkCheckRCode(b *testing.B) {
	_, reply := benchReply(b, "www.example.com")
	b.ReportAllocs()
	for b.Loop() {
		if _, err := CheckRCode(reply); err != nil {
			b.Fatal(err)
		}
	}
}
