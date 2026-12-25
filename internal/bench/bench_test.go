package bench

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sinerova/querymark/data"
	"github.com/sinerova/querymark/internal/dnstest"
	"github.com/sinerova/querymark/internal/dnswire"
	"github.com/sinerova/querymark/internal/resolver"
	"github.com/sinerova/querymark/internal/transport"
)

var testDomains = []string{"a.test", "b.test", "c.test"}

func known() map[string]netip.Addr {
	return map[string]netip.Addr{
		"a.test":      netip.MustParseAddr("192.0.2.1"),
		"b.test":      netip.MustParseAddr("192.0.2.2"),
		"c.test":      netip.MustParseAddr("192.0.2.3"),
		"signed.test": netip.MustParseAddr("192.0.2.4"),
	}
}

func plain(ap netip.AddrPort, name string) resolver.Resolver {
	return resolver.Resolver{Protocol: resolver.UDP4, Name: name, IP: ap.Addr(), Port: ap.Port()}
}

func testConfig(rs ...resolver.Resolver) Config {
	return Config{
		Resolvers:    rs,
		Domains:      testDomains,
		Rounds:       20,
		Interval:     3 * time.Millisecond,
		Timeout:      300 * time.Millisecond,
		DNSSEC:       true,
		RebindZone:   dnstest.RebindZone,
		DNSSECBogus:  "dnssec-failed.test",
		DNSSECSigned: "signed.test",
		Transport:    transport.Options{TLSConfig: dnstest.ClientTLS()},
	}
}

// deadAddr returns a loopback UDP address nothing listens on.
func deadAddr(t *testing.T) netip.AddrPort {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ap := pc.LocalAddr().(*net.UDPAddr).AddrPort()
	pc.Close()
	return ap
}

func TestBenchmark(t *testing.T) {
	t.Parallel() // these tests mostly wait; TestEngineScaleAndAccuracy, which needs a quiet computer, runs alone
	fast := &dnstest.Resolver{Latency: 5 * time.Millisecond, Known: known()}
	slow := &dnstest.Resolver{Latency: 30 * time.Millisecond, Known: known()}
	lossy := &dnstest.Resolver{Latency: 5 * time.Millisecond, Known: known(), DropEvery: 5}
	hijack := &dnstest.Resolver{Latency: 5 * time.Millisecond, Known: known(), Hijack: netip.MustParseAddr("198.51.100.7")}
	refuse := &dnstest.Resolver{Refuse: true}
	secure := &dnstest.Resolver{Latency: 5 * time.Millisecond, Known: known(), Validate: true, FilterRebind: true}

	cfg := testConfig(
		plain(dnstest.UDP(t, fast.Handle), "fast"),
		plain(dnstest.UDP(t, slow.Handle), "slow"),
		plain(dnstest.UDP(t, lossy.Handle), "lossy"),
		plain(dnstest.UDP(t, hijack.Handle), "hijack"),
		plain(dnstest.UDP(t, refuse.Handle), "refuse"),
		plain(dnstest.UDP(t, secure.Handle), "secure"),
		plain(deadAddr(t), "dead"),
	)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	run, err := Start(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var phases []Phase
	var clock phaseClock
	statuses := 0
	var last Event
	for ev := range run.Events() {
		switch e := ev.(type) {
		case PhaseEvent:
			phases = append(phases, e.Phase)
			clock.mark(e.Phase)
		case StatusEvent:
			statuses++
		}
		last = ev
	}
	res, err := run.Wait()
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	clock.log(t)
	if d, ok := last.(DoneEvent); !ok || d.Result == nil {
		t.Errorf("last event = %#v, want DoneEvent", last)
	}
	if want := []Phase{PhaseCharacterize, PhaseWarmUp, PhaseMeasure, PhaseDone}; !equal(phases, want) {
		t.Errorf("phases = %v, want %v", phases, want)
	}
	if statuses < len(cfg.Resolvers) {
		t.Errorf("got %d status events for %d resolvers", statuses, len(cfg.Resolvers))
	}

	by := make(map[string]*ResolverResult)
	for i := range res.Results {
		by[res.Results[i].Resolver.Name] = &res.Results[i]
	}
	wantState := map[string]State{
		"fast": StateOK, "slow": StateOK, "lossy": StateOK, "hijack": StateOK,
		"refuse": StateRefused, "secure": StateOK, "dead": StateDead,
	}
	for name, want := range wantState {
		if got := by[name].Status.State; got != want {
			t.Errorf("%s: state %s, want %s (%s)", name, got, want, by[name].Status.Detail)
		}
	}

	// Timing: every measured resolver was timed each round, and the
	// latencies come out in the right order and magnitude.
	for _, name := range []string{"fast", "slow", "hijack", "secure"} {
		r := by[name]
		for _, k := range Kinds {
			if tm := r.Timing(k); tm.Sent != cfg.Rounds || tm.Answered != cfg.Rounds {
				t.Errorf("%s %s: sent %d answered %d, want %d", name, k, tm.Sent, tm.Answered, cfg.Rounds)
			}
		}
	}
	if f, s := by["fast"].Cached.Mean, by["slow"].Cached.Mean; !(f >= 5 && f < 25 && s >= 30 && s < 60) {
		t.Errorf("cached means: fast %.1f ms, slow %.1f ms", f, s)
	}
	if rel := by["lossy"].Reliability(); rel < 0.7 || rel > 0.9 {
		t.Errorf("lossy reliability = %.2f, want about 0.8", rel)
	}
	if rel := by["fast"].Reliability(); rel != 1 {
		t.Errorf("fast reliability = %.2f, want 1", rel)
	}

	// Redirection.
	h := by["hijack"].Status.Redirects
	if !h.BadDomains || !h.DotCom || !h.WWW || h.To != netip.MustParseAddr("198.51.100.7") {
		t.Errorf("hijack redirects = %+v", h)
	}
	if r := by["fast"].Status.Redirects; !r.Tested || r.Any() {
		t.Errorf("fast redirects = %+v", r)
	}

	// Rebinding protection.
	if r := by["secure"].Status.Rebinding; !r.Protected() {
		t.Errorf("secure rebinding = %+v", r)
	}
	if r := by["fast"].Status.Rebinding; r.Unknown || r.Blocked() != 0 || len(r.Results) != len(rebindTargets) {
		t.Errorf("fast rebinding = %+v", r)
	}

	// DNSSEC.
	if d := by["secure"].Status.DNSSEC; !d.Validates() || !d.SetsAD {
		t.Errorf("secure DNSSEC = %+v", d)
	}
	if d := by["fast"].Status.DNSSEC; d == nil || d.Validates() || d.SetsAD {
		t.Errorf("fast DNSSEC = %+v", d)
	}
}

// phaseClock times a run's phases from the arrival of its PhaseEvents.
type phaseClock struct {
	phases []Phase
	at     []time.Time
}

func (c *phaseClock) mark(p Phase) {
	c.phases = append(c.phases, p)
	c.at = append(c.at, time.Now())
}

func (c *phaseClock) log(t *testing.T) {
	for k := 0; k+1 < len(c.phases); k++ {
		t.Logf("%-12s %v", c.phases[k], c.at[k+1].Sub(c.at[k]).Round(time.Millisecond))
	}
}

func equal[T comparable](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestEncryptedProtocols(t *testing.T) {
	t.Parallel()
	fake := &dnstest.Resolver{Latency: 5 * time.Millisecond, Known: known()}
	mk := func(p resolver.Protocol, ap netip.AddrPort) resolver.Resolver {
		return resolver.Resolver{Protocol: p, Name: string(p), Host: dnstest.ServerName, IP: ap.Addr(), Port: ap.Port(), Path: "/dns-query"}
	}
	byName := resolver.Resolver{Protocol: resolver.DoT, Name: "by-name", Host: dnstest.ServerName}
	dot := dnstest.DoT(t, fake.Handle)
	byName.Port = dot.Port()
	cfg := testConfig(
		mk(resolver.DoT, dot),
		mk(resolver.DoH, dnstest.DoH(t, fake.Handle)),
		mk(resolver.DoQ, dnstest.DoQ(t, fake.Handle)),
		byName,
	)
	cfg.Rounds = 5
	cfg.DNSSEC = false
	var lookups atomic.Int32
	cfg.Bootstrap = func(_ context.Context, host string) ([]netip.Addr, error) {
		lookups.Add(1)
		if host != dnstest.ServerName {
			return nil, errors.New("unexpected host " + host)
		}
		return []netip.Addr{netip.MustParseAddr("::1"), netip.MustParseAddr("127.0.0.1")}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := Benchmark(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res.Results {
		if r.Status.State != StateOK {
			t.Errorf("%s: %s %s", r.Resolver.Name, r.Status.State, r.Status.Detail)
			continue
		}
		if r.Cached.Answered != cfg.Rounds || r.Conn.Connects < 1 || r.Conn.Handshake.Mean <= 0 || !strings.HasPrefix(r.Conn.TLSVersion, "TLS") {
			t.Errorf("%s: cached %+v conn %+v", r.Resolver.Name, r.Cached, r.Conn)
		}
	}
	last := res.Results[len(res.Results)-1]
	if last.Resolver.Resolved != netip.MustParseAddr("127.0.0.1") || last.Resolver.Spec() != "tls://dns.test:"+strconv.Itoa(int(dot.Port())) {
		t.Errorf("bootstrap: resolved %v, spec %s", last.Resolver.Resolved, last.Resolver.Spec())
	}
	if lookups.Load() != 1 {
		t.Errorf("bootstrap lookups = %d, want 1", lookups.Load())
	}
}

// TestCertificateErrors checks that a certificate problem is described as
// one, for a server with a certificate for dnstest.ServerName.
func TestCertificateErrors(t *testing.T) {
	ap := dnstest.DoT(t, (&dnstest.Resolver{}).Handle)
	for _, tt := range []struct {
		name, host string
		conf       *tls.Config
		want       string
	}{
		{"self-signed", dnstest.ServerName, &tls.Config{RootCAs: x509.NewCertPool()}, "TLS certificate is not trusted"},
		{"other name", "other.test", dnstest.ClientTLS(), "TLS certificate does not match the server name"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := testConfig(resolver.Resolver{Protocol: resolver.DoT, Host: tt.host, IP: ap.Addr(), Port: ap.Port()})
			cfg.Transport.TLSConfig = tt.conf
			if st := newBench(cfg).characterize(t.Context(), 0); st.State != StateError || st.Detail != tt.want {
				t.Errorf("state %s, detail %q; want %s, %q", st.State, st.Detail, StateError, tt.want)
			}
		})
	}
}

func TestClassify(t *testing.T) {
	for _, tt := range []struct {
		name  string
		rcode dnswire.RCode
		err   error
		want  outcome
	}{
		{"resolved", dnswire.RCodeSuccess, nil, answered},
		{"no such name", dnswire.RCodeNameError, nil, answered},
		{"server failure", dnswire.RCodeServerFailure, nil, failed},
		{"unusable reply", 0, errInvalidReply, failed},
		{"another query's reply", 0, transport.ErrMismatch, failed},
		{"rate limited over HTTPS", 0, fmt.Errorf("%w: 429 Too Many Requests", transport.ErrHTTP), failed},
		{"no reply", 0, context.DeadlineExceeded, lost},
	} {
		if got := classify(tt.rcode, tt.err); got != tt.want {
			t.Errorf("%s: outcome %d, want %d", tt.name, got, tt.want)
		}
	}
}

// sleepyTransport answers as if the computer slept with the reply on its way.
type sleepyTransport struct{ transport.Transport }

func (sleepyTransport) Exchange(_ context.Context, query []byte) ([]byte, time.Duration, error) {
	resp, err := dnswire.Reply(query, dnswire.ReplyOptions{})
	return resp, time.Hour, err
}

// TestReplyAfterSleep checks that a reply read after the computer slept
// does not count as an hour-long round trip.
func TestReplyAfterSleep(t *testing.T) {
	b := newBench(testConfig(plain(netip.MustParseAddrPort("192.0.2.1:53"), "r")))
	b.transports[0] = sleepyTransport{}
	if _, rtt, err := b.timed(t.Context(), 0, "a.test", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("rtt = %v, err = %v; want the query to count as lost", rtt, err)
	}
}

func TestConnectivityLost(t *testing.T) {
	t.Parallel()
	// Answers characterization and warm-up, then goes silent.
	fake := &dnstest.Resolver{Known: known()}
	var n atomic.Int32
	silentAfter := int32(40)
	h := func(q []byte) []byte {
		if n.Add(1) > silentAfter {
			return nil
		}
		return fake.Handle(q)
	}
	cfg := testConfig(plain(dnstest.UDP(t, h), "flaky"))
	cfg.DNSSEC = false
	cfg.Timeout = 100 * time.Millisecond
	// Sidelining needs a quarter of this; the watchdog, all of it.
	cfg.ConnectivityTimeout = time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := Benchmark(ctx, cfg)
	if !errors.Is(err, ErrConnectivityLost) {
		t.Fatalf("err = %v, want ErrConnectivityLost", err)
	}
	if !res.Interrupted || !res.Results[0].Status.Sidelined {
		t.Errorf("interrupted=%v sidelined=%v", res.Interrupted, res.Results[0].Status.Sidelined)
	}
}

func TestCancel(t *testing.T) {
	t.Parallel()
	fake := &dnstest.Resolver{Latency: 5 * time.Millisecond, Known: known()}
	cfg := testConfig(plain(dnstest.UDP(t, fake.Handle), "r"))
	cfg.Rounds = 10000
	cfg.DNSSEC = false
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run, err := Start(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for ev := range run.Events() {
		if p, ok := ev.(ProgressEvent); ok && p.Phase == PhaseMeasure && p.Done > 20 {
			cancel()
		}
	}
	res, err := run.Wait()
	if !errors.Is(err, context.Canceled) || !res.Interrupted {
		t.Fatalf("err = %v, interrupted = %v", err, res.Interrupted)
	}
	r := res.Results[0]
	if r.Cached.Sent == 0 || r.Cached.Lost != 0 {
		t.Errorf("partial cached timing = %+v (cancelled queries must not count as lost)", r.Cached)
	}
}

func TestNoResolvers(t *testing.T) {
	if _, err := Start(context.Background(), Config{}); !errors.Is(err, ErrNoResolvers) {
		t.Fatalf("err = %v", err)
	}
}

func TestNoConnectivity(t *testing.T) {
	cfg := testConfig(plain(deadAddr(t), "dead"))
	cfg.Timeout = 50 * time.Millisecond
	if _, err := Benchmark(context.Background(), cfg); !errors.Is(err, ErrNoConnectivity) {
		t.Fatalf("err = %v", err)
	}
}

// TestSlowDNSSECValidation reproduces a live finding: a validating
// resolver can take longer than the normal query timeout to reject a
// broken signature. It must still count as validating.
func TestSlowDNSSECValidation(t *testing.T) {
	t.Parallel()
	fake := &dnstest.Resolver{Known: known(), Validate: true, ValidateDelay: 500 * time.Millisecond}
	cfg := testConfig(plain(dnstest.UDP(t, fake.Handle), "slow-validator"))
	cfg.Rounds = 2
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := Benchmark(ctx, cfg) // query timeout is 300 ms
	if err != nil {
		t.Fatal(err)
	}
	if d := res.Results[0].Status.DNSSEC; !d.Validates() || d.Unknown {
		t.Errorf("DNSSEC = %+v, want validating", d)
	}
}

func TestEstimate(t *testing.T) {
	if n := len(data.Domains()); n < 50 {
		t.Fatalf("test assumes at least 50 built-in domains, have %d", n)
	}
	for _, tt := range []struct {
		resolvers, rounds int
		interval          time.Duration
		want              time.Duration
	}{
		// 80 resolvers at 2 ms: the interval sets the pace of measurement
		// (12,000 queries, 24 s); the per-resolver limit, 50 ms / 80, that
		// of warm-up (4,000 queries, 2.5 s).
		{80, 50, 2 * time.Millisecond, 10*time.Second + 2500*time.Millisecond + 24*time.Second},
		// 5 resolvers: the per-resolver limit sets both paces, 10 ms.
		{5, 50, 2 * time.Millisecond, 10*time.Second + 2500*time.Millisecond + 7500*time.Millisecond},
		// Fewer rounds than domains: only as many domains are warmed up.
		{10, 10, 20 * time.Millisecond, 10*time.Second + 500*time.Millisecond + 6*time.Second},
		// No pacing.
		{80, 50, -1, 10 * time.Second},
	} {
		if got := Estimate(tt.resolvers, tt.rounds, tt.interval); got != tt.want {
			t.Errorf("Estimate(%d, %d, %v) = %v, want %v", tt.resolvers, tt.rounds, tt.interval, got, tt.want)
		}
	}
}

func TestRebindName(t *testing.T) {
	for ip, want := range map[string]string{
		"10.0.0.1": "10-0-0-1.z", "::1": "--1.z", "fd00::1": "fd00--1.z",
	} {
		if got := rebindName(netip.MustParseAddr(ip), "z"); got != want {
			t.Errorf("rebindName(%s) = %s, want %s", ip, got, want)
		}
	}
	// The fake resolver decodes what the engine encodes.
	fake := &dnstest.Resolver{}
	for _, ip := range rebindTargets {
		q, _ := dnswire.Query{Name: rebindName(ip, dnstest.RebindZone), Type: dnswire.TypeAAAA}.Pack(nil)
		if ip.Is4() {
			q, _ = dnswire.Query{Name: rebindName(ip, dnstest.RebindZone), Type: dnswire.TypeA}.Pack(nil)
		}
		r, err := dnswire.Parse(fake.Handle(q))
		if err != nil || len(r.IPs()) != 1 || r.IPs()[0] != ip {
			t.Errorf("%s: %+v %v", ip, r, err)
		}
	}
}

// checkRebindingOn runs the rebinding check against a resolver serving h,
// with the query timeout given.
func checkRebindingOn(t *testing.T, h func([]byte) []byte, timeout time.Duration) Rebinding {
	t.Helper()
	cfg := testConfig(plain(dnstest.UDP(t, h), "r"))
	cfg.Timeout = timeout
	b := newBench(cfg)
	tr, err := transport.New(b.res.Results[0].Resolver, cfg.Transport)
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	b.transports[0] = tr
	return b.checkRebinding(context.Background(), 0)
}

// TestRebindingTakesOneRoundTrip checks that the control lookup goes out
// together with the others rather than before them: the resolver answers
// none until it has them all.
func TestRebindingTakesOneRoundTrip(t *testing.T) {
	fake := &dnstest.Resolver{}
	var mu sync.Mutex
	asked := make(map[string]bool) // by name: a lost lookup is sent again
	all := make(chan struct{})
	r := checkRebindingOn(t, func(q []byte) []byte {
		name, _, _ := dnswire.QuestionName(q)
		mu.Lock()
		if !asked[name] {
			asked[name] = true
			if len(asked) == 1+len(rebindTargets) {
				close(all)
			}
		}
		mu.Unlock()
		select {
		case <-all:
			return fake.Handle(q)
		case <-t.Context().Done():
			return nil
		}
	}, time.Second)
	if r.Unknown || len(r.Results) != len(rebindTargets) || r.Blocked() != 0 {
		t.Errorf("rebinding = %+v, want every address returned", r)
	}
}

// TestRebindingControlFails checks that a resolver through which the
// rebinding test zone does not work is reported as untested, and that the
// lookups of the other names stop rather than wait out their deadline.
func TestRebindingControlFails(t *testing.T) {
	control := rebindName(rebindControl, dnstest.RebindZone) + "."
	// The other lookups would take two of these. The control's takes one if
	// its first packet is lost.
	timeout := time.Second
	start := time.Now()
	r := checkRebindingOn(t, func(q []byte) []byte {
		// Refuse the control name; never answer the others.
		if name, _, _ := dnswire.QuestionName(q); name != control {
			return nil
		}
		resp, _ := dnswire.Reply(q, dnswire.ReplyOptions{RCode: dnswire.RCodeRefused})
		return resp
	}, timeout)
	if !r.Tested || !r.Unknown || r.Results != nil {
		t.Errorf("rebinding = %+v, want tested but unknown", r)
	}
	if elapsed := time.Since(start); elapsed >= timeout*3/2 {
		t.Errorf("took %v; the other lookups should stop when the control fails", elapsed)
	}
}

// TestSidelining checks that a resolver is sidelined only after a streak of
// lost queries that is long both in number and in time: a quarter of the
// connectivity timeout.
func TestSidelining(t *testing.T) {
	cfg := testConfig(plain(netip.MustParseAddrPort("192.0.2.53:53"), "r"))
	cfg.ConnectivityTimeout = 8 * time.Second // sidelining takes 2 s of losses
	b := newBench(cfg)
	ctx := context.Background()
	lose := func() { b.record(ctx, 0, Cached, 0, 0, context.DeadlineExceeded) }
	sidelined := func() bool {
		st := b.res.Results[0].Status.Sidelined
		if b.sidelined[0].Load() != st {
			t.Fatalf("Status.Sidelined is %v, but the measurement loop sees %v", st, !st)
		}
		return st
	}

	// Many losses in quick succession, as a passing outage brings at a
	// fast pace.
	for range 3 * sidelineAfter {
		lose()
	}
	if sidelined() {
		t.Fatalf("sidelined after %d losses in a moment", 3*sidelineAfter)
	}

	// An answer ends the streak. A new one that has lasted long enough,
	// but is one loss short, does not sideline it either.
	b.record(ctx, 0, Cached, dnswire.RCodeSuccess, time.Millisecond, nil)
	lose()
	b.streaks[0].since = time.Now().Add(-cfg.ConnectivityTimeout / 4)
	for range sidelineAfter - 2 {
		lose()
	}
	if sidelined() {
		t.Fatalf("sidelined after %d losses; an answer should have reset the count", sidelineAfter-1)
	}
	lose()
	if !sidelined() {
		t.Fatalf("not sidelined after %d losses over %v", sidelineAfter, cfg.ConnectivityTimeout/4)
	}
	select {
	case ev := <-b.events:
		if st, ok := ev.(StatusEvent); !ok || st.Index != 0 || !st.Status.Sidelined {
			t.Errorf("event = %#v, want a StatusEvent for the sidelined resolver", ev)
		}
	default:
		t.Error("no StatusEvent for the sidelined resolver")
	}
}

// TestScheduleCatchUp checks how far a paced sender catches up: when it
// falls up to maxLag behind, the slots it missed go at once, so that the
// long-run rate holds; further behind, as after the computer sleeps, the
// schedule restarts from now rather than bursting.
func TestScheduleCatchUp(t *testing.T) {
	const interval = time.Millisecond
	now := time.Now()
	if d := (&schedule{}).delay(now); d != 0 {
		t.Errorf("unpaced delay = %v, want 0", d)
	}
	for _, tt := range []struct {
		lag  time.Duration
		want int // slots that go at once
	}{
		{0, 1},
		{maxLag / 2, 6},
		{maxLag, 11},
		{maxLag + time.Nanosecond, 1},
		{time.Hour, 1},
	} {
		s := schedule{interval: interval, next: now.Add(-tt.lag)}
		n := 0
		d := s.delay(now)
		for ; d <= 0; d = s.delay(now) {
			n++
		}
		// After the slots that go at once, the schedule resumes its pace.
		if n != tt.want || d != interval {
			t.Errorf("%v behind: %d slots at once, then one %v later; want %d, then %v",
				tt.lag, n, d, tt.want, interval)
		}
	}
}

// TestAskHedges checks the hedged characterization query: a second
// attempt goes out when the first has had no reply within the query
// timeout, and whichever reply comes first wins.
func TestAskHedges(t *testing.T) {
	const timeout = 50 * time.Millisecond
	ip1, ip2 := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
	// attempt scripts the fake resolver's reply to one attempt.
	type attempt struct {
		delay time.Duration
		ip    netip.Addr // none drops the query
	}
	for _, tt := range []struct {
		name     string
		attempts [2]attempt
		limit    time.Duration
		want     netip.Addr // none expects a timeout
	}{
		{"first lost", [2]attempt{{}, {0, ip2}}, time.Second, ip2},
		{"first slow, second lost", [2]attempt{{3 * timeout, ip1}, {}}, time.Second, ip1},
		{"first slow, second slower", [2]attempt{{3 * timeout, ip1}, {5 * timeout, ip2}}, time.Second, ip1},
		{"both lost", [2]attempt{}, 4 * timeout, netip.Addr{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var n atomic.Int32
			ap := dnstest.UDP(t, func(q []byte) []byte {
				k := int(n.Add(1)) - 1
				if k >= len(tt.attempts) || !tt.attempts[k].ip.IsValid() {
					return nil
				}
				time.Sleep(tt.attempts[k].delay)
				resp, _ := dnswire.Reply(q, dnswire.ReplyOptions{IPs: []netip.Addr{tt.attempts[k].ip}})
				return resp
			})
			cfg := testConfig(plain(ap, "r"))
			cfg.Interval = -1 // no pacing
			cfg.Timeout = timeout
			b := newBench(cfg)
			tr, err := transport.New(cfg.Resolvers[0], cfg.Transport)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { tr.Close() })
			b.transports[0] = tr

			start := time.Now()
			resp, err := b.askWithin(context.Background(), 0, "a.test", dnswire.TypeA, false, tt.limit)
			elapsed := time.Since(start)
			if !tt.want.IsValid() {
				if !errors.Is(err, context.DeadlineExceeded) || elapsed < tt.limit {
					t.Errorf("err = %v after %v, want deadline exceeded after %v", err, elapsed, tt.limit)
				}
			} else if err != nil || len(resp.IPs()) != 1 || resp.IPs()[0] != tt.want {
				t.Errorf("got %+v, %v; want the reply with %v", resp, err, tt.want)
			} else if elapsed >= tt.limit/2 {
				t.Errorf("took %v; the first reply should not wait for the %v limit", elapsed, tt.limit)
			}
			if got := n.Load(); got != 2 {
				t.Errorf("resolver got %d queries, want 2: the first and the hedge", got)
			}
		})
	}
}
