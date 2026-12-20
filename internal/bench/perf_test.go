package bench

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sinerova/querymark/internal/dnstest"
	"github.com/sinerova/querymark/internal/dnswire"
	"github.com/sinerova/querymark/internal/resolver"
	"github.com/sinerova/querymark/internal/stats"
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

// measureKind maps a query's question name to the measurement Kind it
// belongs to in TestEngineScaleAndAccuracy. Queries belonging solely to
// characterization (rebind, DNSSEC, random TLDs, www.<random>.com) return
// false.
func measureKind(q []byte) (Kind, bool) {
	name, _, ok := dnswire.QuestionName(q)
	if !ok {
		return 0, false
	}
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	for _, d := range testDomains {
		if name == d {
			return Cached, true
		}
		if strings.HasSuffix(name, "."+d) {
			return Uncached, true
		}
	}
	if strings.HasSuffix(name, ".com") && strings.Count(name, ".") == 1 {
		return DotCom, true
	}
	return 0, false
}

// dwellRecorder records how long a fake resolver actually spent handling
// each query, by Kind. Comparing Querymark's reported RTT against the
// server's measured handling time rather than the nominal sleep duration
// separates Querymark's own timing overhead from OS timer coalescing and
// VM scheduling jitter inside dnstest's time.Sleep.
type dwellRecorder struct {
	mu   sync.Mutex
	held [3][]float64
}

func (r *dwellRecorder) wrap(h func([]byte) []byte) func([]byte) []byte {
	return func(q []byte) []byte {
		start := time.Now()
		resp := h(q)
		held := time.Since(start)
		if resp != nil {
			if k, ok := measureKind(q); ok {
				r.mu.Lock()
				r.held[k] = append(r.held[k], ms(held))
				r.mu.Unlock()
			}
		}
		return resp
	}
}

// meanLast returns the mean of the last n recorded durations for kind k.
// Because warm-up waits for every reply before measurement begins, and
// wrap records each duration before the reply is written back, the last
// cfg.Rounds entries are the exact measurement rounds. Using stats.Summarize
// matches the sorted float64 summation order of Timing.Mean, so equal
// durations on coarse clocks (such as Windows) never round below zero.
func (r *dwellRecorder) meanLast(k Kind, n int) (float64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ds := r.held[k]
	if len(ds) < n {
		return 0, false
	}
	return stats.Summarize(ds[len(ds)-n:]).Mean, true
}

// TestEngineScaleAndAccuracy benchmarks 60 fake resolvers at the default
// pace, with DNSSEC testing on: 55 healthy ones with latencies from 5 to
// 100 ms, 2 lossy and 3 dead. Every healthy resolver must be timed at the
// latency it actually takes to answer, give or take loopback and client
// scheduling noise.
func TestEngineScaleAndAccuracy(t *testing.T) {
	if testing.Short() {
		t.Skip("benchmarks 60 resolvers for about 10 s")
	}
	const healthy, lossy, dead = 55, 2, 3
	type healthyExpect struct {
		latency time.Duration
		dwell   *dwellRecorder
	}
	var rs []resolver.Resolver
	expected := make(map[string]healthyExpect, healthy)
	for k := range healthy {
		l := time.Duration(5+k*95/(healthy-1)) * time.Millisecond
		fake := &dnstest.Resolver{Latency: l, Known: known(), Validate: k%2 == 0}
		name := "healthy-" + strconv.Itoa(k)
		dwell := &dwellRecorder{}
		expected[name] = healthyExpect{latency: l, dwell: dwell}
		rs = append(rs, plain(dnstest.UDP(t, dwell.wrap(fake.Handle)), name))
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

	// Loopback and client-side scheduling add a little to the time the
	// fake resolver actually spent handling each query, never take from it.
	const slack = 3.0 // ms
	worst, worstNominal := 0.0, 0.0
	for _, r := range res.Results {
		name := r.Resolver.Name
		want, ok := expected[name]
		switch {
		case ok:
			if r.Status.State != StateOK || r.Status.Sidelined {
				t.Errorf("%s: state %s, sidelined %v", name, r.Status.State, r.Status.Sidelined)
				continue
			}
			for _, k := range Kinds {
				tm := r.Timing(k)
				if tm.Answered != cfg.Rounds {
					t.Errorf("%s %s: answered %d of %d", name, k, tm.Answered, cfg.Rounds)
					continue
				}
				serverMean, ok := want.dwell.meanLast(k, cfg.Rounds)
				if !ok {
					t.Errorf("%s %s: server recorded fewer than %d queries", name, k, cfg.Rounds)
					continue
				}
				if serverMean < ms(want.latency) {
					t.Errorf("%s %s: server handled in %.2f ms, below injected latency %v",
						name, k, serverMean, want.latency)
				}
				over := tm.Mean - serverMean
				worst = max(worst, over)
				worstNominal = max(worstNominal, tm.Mean-ms(want.latency))
				if over < 0 || over > slack {
					t.Errorf("%s %s: mean %.2f ms, server handled in %.2f ms, want +[0, %.0f] ms",
						name, k, tm.Mean, serverMean, slack)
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
	t.Logf("largest excess of a mean over server handling time: %.2f ms (over nominal latency: %.2f ms)", worst, worstNominal)
}
