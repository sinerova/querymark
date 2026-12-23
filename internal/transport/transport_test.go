package transport

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sinerova/querymark/internal/clock"
	"github.com/sinerova/querymark/internal/dnstest"
	"github.com/sinerova/querymark/internal/dnswire"
	"github.com/sinerova/querymark/internal/resolver"
)

type server struct {
	proto resolver.Protocol
	serve func(testing.TB, func([]byte) []byte) netip.AddrPort
}

var servers = []server{
	{resolver.UDP4, dnstest.UDP},
	{resolver.DoT, dnstest.DoT},
	{resolver.DoH, dnstest.DoH},
	{resolver.DoQ, dnstest.DoQ},
}

func newTransport(t testing.TB, proto resolver.Protocol, ap netip.AddrPort) Transport {
	t.Helper()
	r := resolver.Resolver{Protocol: proto, IP: ap.Addr(), Port: ap.Port()}
	if proto.Encrypted() {
		r.Host = dnstest.ServerName
		r.Path = "/dns-query"
	}
	tr, err := New(r, Options{TLSConfig: dnstest.ClientTLS()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tr.Close() })
	return tr
}

func query(t testing.TB, name string) []byte {
	t.Helper()
	msg, err := dnswire.Query{Name: name, Type: dnswire.TypeA, UDPSize: 1232}.Pack(nil)
	if err != nil {
		t.Fatal(err)
	}
	return msg
}

// TestLatencyAndLoss checks that every transport measures injected latency
// accurately and reports dropped queries as timeouts.
func TestLatencyAndLoss(t *testing.T) {
	const (
		latency = 30 * time.Millisecond
		queries = 20
	)
	for _, s := range servers {
		t.Run(string(s.proto), func(t *testing.T) {
			t.Parallel()
			fake := &dnstest.Resolver{
				Latency: latency,
				Known:   map[string]netip.Addr{"example.com": netip.MustParseAddr("192.0.2.1")},
			}
			tr := newTransport(t, s.proto, s.serve(t, fake.Handle))
			ctx := context.Background()
			info, err := tr.Connect(ctx)
			if err != nil {
				t.Fatalf("Connect: %v", err)
			}
			if s.proto.Encrypted() && (info.Handshake <= 0 || info.TLSVersion == "") {
				t.Errorf("Connect info = %+v", info)
			}
			// Drop every 10th query from now on. The fake is serving, so
			// this must go through its concurrency-safe setter.
			fake.SetDropEvery(10)
			base := fake.Queries()
			var rtts []time.Duration
			lost := 0
			for i := range queries {
				qctx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
				resp, rtt, err := tr.Exchange(qctx, query(t, "example.com"))
				cancel()
				if (base+int64(i)+1)%10 == 0 {
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Errorf("query %d should have been dropped, got err=%v", i, err)
					}
					lost++
					continue
				}
				if err != nil {
					t.Fatalf("query %d: %v", i, err)
				}
				r, err := dnswire.Parse(resp)
				if err != nil || len(r.IPs()) != 1 {
					t.Fatalf("query %d: bad response %+v %v", i, r, err)
				}
				rtts = append(rtts, rtt)
			}
			if lost != 2 || len(rtts) != queries-2 {
				t.Errorf("lost %d, answered %d", lost, len(rtts))
			}
			slices.Sort(rtts)
			// Loopback adds well under a millisecond; allow generous slack
			// for slow CI machines and coarse timers.
			if rtts[0] < latency || rtts[len(rtts)/2] > latency+40*time.Millisecond {
				t.Errorf("rtt min %v median %v, want about %v", rtts[0], rtts[len(rtts)/2], latency)
			}
			if s.proto.Encrypted() {
				if st := tr.Stats(); st.Connects != 1 {
					t.Errorf("Connects = %d, want 1 (connection should be reused)", st.Connects)
				}
			}
		})
	}
}

// TestShortRoundTrips checks that every transport can time replies that
// come well within a millisecond, as they do on a local network. A round
// trip can never be shorter than the time the server held the query.
func TestShortRoundTrips(t *testing.T) {
	const hold = 300 * time.Microsecond
	for _, s := range servers {
		t.Run(string(s.proto), func(t *testing.T) {
			fake := &dnstest.Resolver{}
			tr := newTransport(t, s.proto, s.serve(t, func(q []byte) []byte {
				for start := clock.Now(); clock.Since(start) < hold; {
				}
				return fake.Handle(q)
			}))
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for range 20 {
				_, rtt, err := tr.Exchange(ctx, query(t, "example.com"))
				if err != nil {
					t.Fatal(err)
				}
				if rtt < hold {
					t.Errorf("rtt = %v, but the server alone took %v", rtt, hold)
				}
			}
		})
	}
}

// TestConcurrent checks that queries are pipelined on one connection.
//
// Queries start 3 ms apart rather than all at once: some Windows network
// filter drivers drop back-to-back UDP datagrams on the same flow, which
// would make this test fail for reasons unrelated to Querymark.
func TestConcurrent(t *testing.T) {
	const (
		n       = 50
		stagger = 3 * time.Millisecond
	)
	for _, s := range servers {
		t.Run(string(s.proto), func(t *testing.T) {
			t.Parallel()
			fake := &dnstest.Resolver{
				Latency: 50 * time.Millisecond,
				Known:   map[string]netip.Addr{"example.com": netip.MustParseAddr("192.0.2.1")},
			}
			tr := newTransport(t, s.proto, s.serve(t, fake.Handle))
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := tr.Connect(ctx); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			var wg sync.WaitGroup
			errs := make(chan error, n)
			for i := range n {
				wg.Go(func() {
					time.Sleep(time.Duration(i) * stagger)
					if _, _, err := tr.Exchange(ctx, query(t, "example.com")); err != nil {
						errs <- err
					}
				})
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				t.Error(err)
			}
			// Pipelined: about n × 3 ms + 50 ms. Sequential: n × 50 ms = 2.5 s.
			if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
				t.Errorf("%d concurrent queries took %v; not pipelined?", n, elapsed)
			}
		})
	}
}

func TestDoTReconnect(t *testing.T) {
	fake := &dnstest.Resolver{Known: map[string]netip.Addr{"example.com": netip.MustParseAddr("192.0.2.1")}}
	tr := newTransport(t, resolver.DoT, dnstest.DoT(t, fake.Handle))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := tr.Exchange(ctx, query(t, "example.com")); err != nil {
		t.Fatal(err)
	}
	// Simulate the server dropping an idle connection.
	st := tr.(*streamTransport)
	st.mu.Lock()
	st.cur.conn.Close()
	st.mu.Unlock()
	if _, _, err := tr.Exchange(ctx, query(t, "example.com")); err != nil {
		t.Fatalf("after server close: %v", err)
	}
	if c := tr.Stats().Connects; c != 2 {
		t.Errorf("Connects = %d, want 2", c)
	}
}

func TestUDPTruncationFallsBackToTCP(t *testing.T) {
	ip := netip.MustParseAddr("192.0.2.9")
	udp := dnstest.UDP(t, func(q []byte) []byte {
		resp, _ := dnswire.Reply(q, dnswire.ReplyOptions{Truncated: true})
		return resp
	})
	dnstest.TCP(t, udp, func(q []byte) []byte {
		resp, _ := dnswire.Reply(q, dnswire.ReplyOptions{IPs: []netip.Addr{ip}})
		return resp
	})
	tr := newTransport(t, resolver.UDP4, udp)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, _, err := tr.Exchange(ctx, query(t, "big.example"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := dnswire.Parse(resp)
	if err != nil || r.Truncated || len(r.IPs()) != 1 || r.IPs()[0] != ip {
		t.Fatalf("got %+v, %v", r, err)
	}
}

// TestUDPExchangeTimeout covers the UDP transport's timeout fast path.
func TestUDPExchangeTimeout(t *testing.T) {
	ip := netip.MustParseAddr("192.0.2.1")
	answer := func(q []byte) []byte {
		resp, _ := dnswire.Reply(q, dnswire.ReplyOptions{IPs: []netip.Addr{ip}})
		return resp
	}
	truncate := func(q []byte) []byte {
		resp, _ := dnswire.Reply(q, dnswire.ReplyOptions{Truncated: true})
		return resp
	}
	// exchange runs one ExchangeTimeout and checks its outcome: the answer
	// if want is nil, otherwise want, within about the time given.
	exchange := func(t *testing.T, ctx context.Context, tr Transport, timeout time.Duration, want error, within time.Duration) {
		t.Helper()
		start := time.Now()
		resp, _, err := tr.(TimeoutExchanger).ExchangeTimeout(ctx, query(t, "example.com"), timeout)
		elapsed := time.Since(start)
		if want != nil {
			if !errors.Is(err, want) {
				t.Fatalf("err = %v, want %v", err, want)
			}
		} else if r, perr := dnswire.Parse(resp); err != nil || perr != nil || r.Truncated || len(r.IPs()) != 1 || r.IPs()[0] != ip {
			t.Fatalf("got %+v, %v, %v; want the answer", r, err, perr)
		}
		if elapsed > within+500*time.Millisecond {
			t.Errorf("took %v, want about %v", elapsed, within)
		}
	}

	t.Run("lost, then answered", func(t *testing.T) {
		t.Parallel()
		var drop atomic.Bool
		drop.Store(true)
		tr := newTransport(t, resolver.UDP4, dnstest.UDP(t, func(q []byte) []byte {
			if drop.Load() {
				return nil
			}
			return answer(q)
		}))
		exchange(t, context.Background(), tr, 50*time.Millisecond, context.DeadlineExceeded, 50*time.Millisecond)
		// The transport, and the pooled timer, serve the next queries.
		drop.Store(false)
		for range 3 {
			exchange(t, context.Background(), tr, 5*time.Second, nil, 0)
		}
		// A reused timer fires for its new duration. The backstop turns
		// one that never fires into a failure rather than a hang.
		drop.Store(true)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		exchange(t, ctx, tr, 50*time.Millisecond, context.DeadlineExceeded, 50*time.Millisecond)
	})
	t.Run("cancelled", func(t *testing.T) {
		t.Parallel()
		tr := newTransport(t, resolver.UDP4, dnstest.UDP(t, func([]byte) []byte { return nil }))
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(20*time.Millisecond, cancel)
		exchange(t, ctx, tr, time.Minute, context.Canceled, 20*time.Millisecond)
	})
	t.Run("truncated", func(t *testing.T) {
		t.Parallel()
		udp := dnstest.UDP(t, truncate)
		dnstest.TCP(t, udp, answer)
		exchange(t, context.Background(), newTransport(t, resolver.UDP4, udp), 5*time.Second, nil, 0)
	})
	t.Run("truncated, TCP silent", func(t *testing.T) {
		t.Parallel()
		// The timeout covers the TCP retry too.
		udp := dnstest.UDP(t, truncate)
		dnstest.TCP(t, udp, func([]byte) []byte { return nil })
		exchange(t, context.Background(), newTransport(t, resolver.UDP4, udp), 100*time.Millisecond, context.DeadlineExceeded, 100*time.Millisecond)
	})
}

// TestDoTExchangeTimeout covers the DoT transport's timeout fast path: a
// lost query times out without costing the connection, which then serves
// the next queries, and cancelling ctx still ends the wait.
func TestDoTExchangeTimeout(t *testing.T) {
	fake := &dnstest.Resolver{Known: map[string]netip.Addr{"example.com": netip.MustParseAddr("192.0.2.1")}}
	tr := newTransport(t, resolver.DoT, dnstest.DoT(t, fake.Handle))
	te := tr.(TimeoutExchanger)
	ctx := context.Background()

	fake.SetDropEvery(1) // drop every query
	start := time.Now()
	if _, _, err := te.ExchangeTimeout(ctx, query(t, "example.com"), 50*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lost query: err = %v, want %v", err, context.DeadlineExceeded)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Errorf("lost query took %v, want about 50ms", elapsed)
	}

	fake.SetDropEvery(0)
	for range 3 {
		resp, _, err := te.ExchangeTimeout(ctx, query(t, "example.com"), 5*time.Second)
		if r, perr := dnswire.Parse(resp); err != nil || perr != nil || len(r.IPs()) != 1 {
			t.Fatalf("got %+v, %v, %v; want the answer", r, err, perr)
		}
	}
	if c := tr.Stats().Connects; c != 1 {
		t.Errorf("Connects = %d, want 1: a timeout should not cost the connection", c)
	}

	fake.SetDropEvery(1)
	cctx, cancel := context.WithCancel(ctx)
	time.AfterFunc(20*time.Millisecond, cancel)
	if _, _, err := te.ExchangeTimeout(cctx, query(t, "example.com"), time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled query: err = %v, want %v", err, context.Canceled)
	}
}

// TestPendingRemove checks that a query withdrawing after its reply leaves
// its ID to whichever query has taken it since.
func TestPendingRemove(t *testing.T) {
	var s pendingSet
	id, first := s.add(query(t, "example.com"))
	reply := slices.Clone(first.query)
	reply[2] |= 0x80 // QR: a response
	if !s.deliver(reply, time.Now(), true) {
		t.Fatal("the reply was not claimed")
	}
	// Before the first query withdraws, a second draws the freed ID.
	second := &pending{query: first.query, done: make(chan struct{}, 1)}
	s.mu.Lock()
	s.m[id] = second
	s.mu.Unlock()
	s.remove(id, first)
	if !s.deliver(reply, time.Now(), true) {
		t.Fatal("the first query's withdrawal took the second's ID")
	}
	select {
	case <-second.done:
	default:
		t.Fatal("the second query did not get its reply")
	}
}

func TestUDPIgnoresMismatchedResponse(t *testing.T) {
	// The server answers a different question than the one asked.
	udp := dnstest.UDP(t, func(q []byte) []byte {
		other, _ := dnswire.Query{ID: dnswire.ID(q), Name: "evil.example", Type: dnswire.TypeA}.Pack(nil)
		resp, _ := dnswire.Reply(other, dnswire.ReplyOptions{IPs: []netip.Addr{netip.MustParseAddr("203.0.113.66")}})
		return resp
	})
	tr := newTransport(t, resolver.UDP4, udp)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, _, err := tr.Exchange(ctx, query(t, "example.com")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
}

// TestDoHErrorStatus checks that an HTTP error is told apart from a query
// that got no reply.
func TestDoHErrorStatus(t *testing.T) {
	ap := dnstest.DoH(t, (&dnstest.Resolver{}).Handle)
	r := resolver.Resolver{Protocol: resolver.DoH, Host: dnstest.ServerName, IP: ap.Addr(), Port: ap.Port(), Path: "/elsewhere"}
	tr, err := New(r, Options{TLSConfig: dnstest.ClientTLS()})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	if _, _, err := tr.Exchange(t.Context(), query(t, "example.com")); !errors.Is(err, ErrHTTP) || err.Error() != "HTTP error: 404 Not Found" {
		t.Errorf("err = %v, want an HTTP error with its status", err)
	}
}

func TestNewRequiresAddress(t *testing.T) {
	r, _ := resolver.ParseSpec("tls://dns.example")
	if _, err := New(r, Options{}); err == nil {
		t.Fatal("expected an error for a resolver without an address")
	}
}
