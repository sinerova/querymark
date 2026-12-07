package bench

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	statuses := 0
	var last Event
	for ev := range run.Events() {
		switch e := ev.(type) {
		case PhaseEvent:
			phases = append(phases, e.Phase)
		case StatusEvent:
			statuses++
		}
		last = ev
	}
	res, err := run.Wait()
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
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

func TestConnectivityLost(t *testing.T) {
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
