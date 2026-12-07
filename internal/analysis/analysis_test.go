package analysis

import (
	"math/rand/v2"
	"net/netip"
	"strings"
	"testing"

	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/resolver"
	"github.com/sinerova/querymark/internal/stats"
)

// measured builds a resolver result whose timings are normally distributed
// around mean (ms).
func measured(spec, name string, system bool, mean float64, seed uint64) bench.ResolverResult {
	r, err := resolver.ParseSpec(spec)
	if err != nil {
		panic(err)
	}
	r.Name, r.System = name, system
	rng := rand.New(rand.NewPCG(seed, seed))
	rr := bench.ResolverResult{Resolver: r, Status: bench.Status{State: bench.StateOK}}
	for _, k := range bench.Kinds {
		t := rr.Timing(k)
		for range 50 {
			t.Samples = append(t.Samples, mean*(1+float64(k))+rng.NormFloat64()*2)
		}
		t.Sent, t.Answered = 50, 50
		t.Summary = stats.Summarize(t.Samples)
	}
	return rr
}

func find(fs []Finding, substr string) *Finding {
	for i := range fs {
		if strings.Contains(fs[i].Text, substr) {
			return &fs[i]
		}
	}
	return nil
}

func TestAnalyzeFasterThanSystem(t *testing.T) {
	res := &bench.Result{Results: []bench.ResolverResult{
		measured("192.168.1.1", "Router", true, 30, 1),
		measured("1.1.1.1", "Cloudflare", false, 10, 2),
		measured("8.8.8.8", "Google", false, 15, 3),
		measured("9.9.9.9", "Quad9", false, 31, 4), // not significantly faster
		{Resolver: resolver.Plain(netip.MustParseAddr("192.0.2.1")), Status: bench.Status{State: bench.StateDead}},
	}}
	a := Analyze(res)
	if want := []int{1, 2, 0, 3}; !slicesEqual(a.Ranking, want) {
		t.Fatalf("ranking = %v, want %v", a.Ranking, want)
	}
	if a.Baseline != 0 {
		t.Fatalf("baseline = %d, want 0", a.Baseline)
	}
	if len(a.Faster) != 2 || a.Faster[0].Index != 1 || a.Faster[1].Index != 2 {
		t.Fatalf("faster = %+v", a.Faster)
	}
	if f := find(a.Findings, "2 resolvers are significantly faster"); f == nil || f.Severity != Warn {
		t.Errorf("missing 'faster' finding: %+v", a.Findings)
	}
	if f := find(a.Findings, "1 not answering"); f == nil {
		t.Errorf("missing overview of unusable resolvers: %+v", a.Findings)
	}
}

func TestAnalyzeSystemIsFastest(t *testing.T) {
	res := &bench.Result{Results: []bench.ResolverResult{
		measured("192.168.1.1", "Router", true, 10, 1),
		measured("1.1.1.1", "Cloudflare", false, 10.2, 2),
		measured("8.8.8.8", "Google", false, 25, 3),
	}}
	a := Analyze(res)
	if len(a.Faster) != 0 {
		t.Fatalf("faster = %+v, want none", a.Faster)
	}
	if f := find(a.Findings, "as fast as any resolver tested"); f == nil || f.Severity != Good {
		t.Errorf("findings = %+v", a.Findings)
	}
}

func TestAnalyzeProblems(t *testing.T) {
	sys := measured("192.168.1.1", "ISP", true, 20, 1)
	sys.Status.Redirects = bench.Redirects{Tested: true, DotCom: true, To: netip.MustParseAddr("198.51.100.7")}
	sys.Status.Rebinding = bench.Rebinding{Tested: true, Results: []bench.RebindResult{{Target: netip.MustParseAddr("10.0.0.1"), Blocked: true}}}
	sys.Status.DNSSEC = &bench.DNSSEC{}
	flaky := measured("8.8.8.8", "Flaky", false, 15, 2)
	flaky.Cached.Sent, flaky.Cached.Lost = 60, 10
	res := &bench.Result{Results: []bench.ResolverResult{sys, flaky}}
	a := Analyze(res)
	for substr, sev := range map[string]Severity{
		"NXDOMAIN hijacking":            Bad,
		"blocks DNS rebinding":          Good,
		"does not validate DNSSEC":      Info,
		"Flaky (8.8.8.8) answered only": Warn,
	} {
		if f := find(a.Findings, substr); f == nil || f.Severity != sev {
			t.Errorf("finding %q: got %+v", substr, f)
		}
	}
}

func TestInconclusiveDNSSECIsNotReported(t *testing.T) {
	sys := measured("192.168.1.1", "Router", true, 20, 1)
	sys.Status.DNSSEC = &bench.DNSSEC{Unknown: true}
	a := Analyze(&bench.Result{Results: []bench.ResolverResult{sys}})
	if f := find(a.Findings, "DNSSEC"); f != nil {
		t.Errorf("inconclusive DNSSEC test reported: %+v", f)
	}
}

func TestAnalyzeNoSystem(t *testing.T) {
	res := &bench.Result{Results: []bench.ResolverResult{measured("1.1.1.1", "Cloudflare", false, 10, 2)}}
	a := Analyze(res)
	if a.Baseline != -1 || find(a.Findings, "The fastest resolver is Cloudflare") == nil {
		t.Errorf("analysis = %+v", a)
	}
}

func TestCompare(t *testing.T) {
	a := &bench.Result{Results: []bench.ResolverResult{
		measured("1.1.1.1", "Cloudflare", false, 10, 1),
		measured("8.8.8.8", "Google", false, 20, 2),
		measured("9.9.9.9", "Quad9", false, 12, 3),
	}}
	b := &bench.Result{Results: []bench.ResolverResult{
		measured("1.1.1.1", "Cloudflare", false, 10.1, 4), // unchanged
		measured("8.8.8.8", "Google", false, 8, 5),        // much faster
		measured("tls://dns.google", "Google", false, 30, 6),
	}}
	d := Compare(a, b)
	if len(d) != 4 {
		t.Fatalf("got %d deltas: %+v", len(d), d)
	}
	if d[0].Spec != "8.8.8.8" || !d[0].Significant || d[0].Change > -10 {
		t.Errorf("first delta = %+v", d[0])
	}
	if d[1].Spec != "1.1.1.1" || d[1].Significant {
		t.Errorf("second delta = %+v", d[1])
	}
	// Then the resolvers measured in only one run.
	for _, x := range d[2:] {
		if x.InA == x.InB {
			t.Errorf("one-sided delta = %+v", x)
		}
	}
}

func slicesEqual(a, b []int) bool {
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
