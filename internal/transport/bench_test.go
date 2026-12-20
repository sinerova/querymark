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
	benchTransports(b, func(ctx context.Context, tr Transport, msg []byte) error {
		_, _, err := tr.Exchange(ctx, msg)
		return err
	})
}

// BenchmarkExchangeTimeout is BenchmarkExchange with each query bounded by
// a timeout, as the benchmark engine sends them: through ExchangeTimeout
// where a transport has it, otherwise under a context deadline.
func BenchmarkExchangeTimeout(b *testing.B) {
	benchTransports(b, func(ctx context.Context, tr Transport, msg []byte) error {
		if te, ok := tr.(TimeoutExchanger); ok {
			_, _, err := te.ExchangeTimeout(ctx, msg, time.Second)
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_, _, err := tr.Exchange(ctx, msg)
		return err
	})
}

// benchTransports runs exchange in a loop over each transport.
func benchTransports(b *testing.B, exchange func(ctx context.Context, tr Transport, msg []byte) error) {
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
				if err := exchange(ctx, tr, msg); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
