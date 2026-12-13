package transport

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/sinerova/querymark/internal/dnstest"
)

// BenchmarkExchange times one query and reply over each transport against
// a fake server on the loopback interface. Allocations include the fake
// server's, which runs in the same process.
func BenchmarkExchange(b *testing.B) {
	for _, s := range servers {
		b.Run(string(s.proto), func(b *testing.B) {
			fake := &dnstest.Resolver{Known: map[string]netip.Addr{"example.com": netip.MustParseAddr("192.0.2.1")}}
			tr := newTransport(b, s.proto, s.serve(b, fake.Handle))
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if _, err := tr.Connect(ctx); err != nil {
				b.Fatal(err)
			}
			msg := query(b, "example.com")
			b.ReportAllocs()
			for b.Loop() {
				if _, _, err := tr.Exchange(ctx, msg); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
