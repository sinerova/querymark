package bench

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sinerova/querymark/internal/dnstest"
	"github.com/sinerova/querymark/internal/dnswire"
	"github.com/sinerova/querymark/internal/resolver"
)

// echoUDP serves a minimal resolver on a loopback UDP port. It turns each
// query into a NOERROR reply with recursion available and no answers, in
// place and without allocating, so that benchmarks measure the client. It
// returns the address and a count of the queries served.
func echoUDP(tb testing.TB) (netip.AddrPort, *atomic.Int64) {
	tb.Helper()
	conn, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { conn.Close() })
	served := new(atomic.Int64)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := conn.ReadFromUDPAddrPort(buf)
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err != nil || n < dnswire.HeaderLen {
				continue
			}
			served.Add(1)
			buf[2] |= 0x80 // QR: a response
			buf[3] = 0x80  // RA set, RCODE NOERROR
			_, _ = conn.WriteToUDPAddrPort(buf[:n], from)
		}
	}()
	return conn.LocalAddr().(*net.UDPAddr).AddrPort(), served
}

// BenchmarkEngineNoPacing runs whole unpaced benchmarks of 40 resolvers on
// the loopback interface and reports the engine's cost per query sent.
// The fake resolvers do not allocate, so the allocations are the engine's
// and the transports'.
func BenchmarkEngineNoPacing(b *testing.B) {
	const resolvers = 40
	var rs []resolver.Resolver
	var served []*atomic.Int64
	for i := range resolvers {
		ap, n := echoUDP(b)
		rs = append(rs, plain(ap, strconv.Itoa(i)))
		served = append(served, n)
	}
	cfg := testConfig(rs...)
	cfg.Rounds = 20
	cfg.Interval = -1
	cfg.DNSSEC = false

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	runs := 0
	for b.Loop() {
		res, err := Benchmark(context.Background(), cfg)
		if err != nil {
			b.Fatal(err)
		}
		if got := res.Results[0].Cached.Answered; got != cfg.Rounds {
			b.Fatalf("answered %d of %d", got, cfg.Rounds)
		}
		runs++
	}
	runtime.ReadMemStats(&after)
	var queries int64
	for _, n := range served {
		queries += n.Load()
	}
	q := float64(queries)
	b.ReportMetric(q/float64(runs), "queries/op")
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/q, "ns/query")
	b.ReportMetric(float64(after.Mallocs-before.Mallocs)/q, "allocs/query")
	b.ReportMetric(float64(after.TotalAlloc-before.TotalAlloc)/q, "B/query")
}

// TestEngineScaleAndAccuracy benchmarks 60 fake resolvers at the default
// pace, with DNSSEC testing on: 55 healthy ones with latencies from 5 to
// 100 ms, 2 lossy and 3 dead. Every healthy resolver must be timed at the
// latency it injects, give or take scheduling noise.
func TestEngineScaleAndAccuracy(t *testing.T) {
	if testing.Short() {
		t.Skip("benchmarks 60 resolvers for about 10 s")
	}
	const healthy, lossy, dead = 55, 2, 3
	var rs []resolver.Resolver
	latency := make(map[string]time.Duration)
	for k := range healthy {
		l := time.Duration(5+k*95/(healthy-1)) * time.Millisecond
		fake := &dnstest.Resolver{Latency: l, Known: known(), Validate: k%2 == 0}
		name := "healthy-" + strconv.Itoa(k)
		latency[name] = l
		rs = append(rs, plain(dnstest.UDP(t, fake.Handle), name))
	}
	for k := range lossy {
		fake := &dnstest.Resolver{Latency: 20 * time.Millisecond, Known: known(), DropEvery: 10}
		rs = append(rs, plain(dnstest.UDP(t, fake.Handle), "lossy-"+strconv.Itoa(k)))
	}
	for k := range dead {
		rs = append(rs, plain(deadAddr(t), "dead-"+strconv.Itoa(k)))
	}
	cfg := testConfig(rs...)
	cfg.Interval = 0 // the default
	cfg.Timeout = 0  // the default

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	run, err := Start(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var clock phaseClock
	for ev := range run.Events() {
		if e, ok := ev.(PhaseEvent); ok {
			clock.mark(e.Phase)
		}
	}
	res, err := run.Wait()
	if err != nil {
		t.Fatal(err)
	}
	clock.log(t)

	// Loopback, timers and scheduling add a little to the injected
	// latency, never take from it.
	const slack = 3.0 // ms
	worst := 0.0
	for _, r := range res.Results {
		name := r.Resolver.Name
		want, ok := latency[name]
		switch {
		case ok:
			if r.Status.State != StateOK || r.Status.Sidelined {
				t.Errorf("%s: state %s, sidelined %v", name, r.Status.State, r.Status.Sidelined)
				continue
			}
			for _, k := range Kinds {
				tm := r.Timing(k)
				over := tm.Mean - ms(want)
				worst = max(worst, over)
				if tm.Answered != cfg.Rounds || over < 0 || over > slack {
					t.Errorf("%s %s: answered %d of %d, mean %.2f ms, want %v + [0, %.0f] ms",
						name, k, tm.Answered, cfg.Rounds, tm.Mean, want, slack)
				}
			}
		case strings.HasPrefix(name, "lossy"):
			if rel := r.Reliability(); r.Status.State != StateOK || r.Status.Sidelined || rel < 0.8 || rel > 0.97 {
				t.Errorf("%s: state %s, sidelined %v, reliability %.2f", name, r.Status.State, r.Status.Sidelined, rel)
			}
		default:
			if r.Status.State != StateDead {
				t.Errorf("%s: state %s, want dead", name, r.Status.State)
			}
		}
	}
	t.Logf("largest excess of a mean over its injected latency: %.2f ms", worst)
}
