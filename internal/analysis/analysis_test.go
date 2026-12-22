package analysis

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"slices"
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
	if want := []int{1, 2, 0, 3}; !slices.Equal(a.Ranking, want) {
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

// TestManyResolvers checks that a run of many resolvers just as fast as the
// user's own rarely calls any of them faster or slower, though a few always
// look it, and that one among them that is faster is still found.
func TestManyResolvers(t *testing.T) {
	const runs, twins = 400, 40
	run := func(seed uint64, more ...bench.ResolverResult) *Analysis {
		res := &bench.Result{Results: append(more, measured("192.168.1.1", "", true, 20, seed))}
		for i := range uint64(twins) {
			res.Results = append(res.Results, measured(fmt.Sprintf("10.0.0.%d", i), "", false, 20, seed+i+1))
		}
		return Analyze(res)
	}
	faster, slower := 0, 0
	for i := range uint64(runs) {
		a := run(100 * i)
		if len(a.Faster) > 0 {
			faster++
		}
		if slices.ContainsFunc(a.Comparisons, func(c Comparison) bool { return c.Saving < 0 && c.Significant() }) {
			slower++
		}
	}
	if faster > runs/20 || slower > runs/20 {
		t.Errorf("of %d runs without a difference, %d found a faster resolver and %d a slower one; want at most %d", runs, faster, slower, runs/20)
	}
	if a := run(1, measured("1.1.1.1", "Cloudflare", false, 18, 99)); len(a.Faster) != 1 || a.Faster[0].Index != 0 {
		t.Errorf("faster = %+v, want only Cloudflare", a.Faster)
	}
}

// TestSidelinedResolvers checks that a resolver that stopped answering is
// neither recommended nor compared with, however fast it had been, unless
// they all stopped: then the connection went down, not the resolvers.
func TestSidelinedResolvers(t *testing.T) {
	const router, lucky, steady = 0, 1, 2
	for _, tt := range []struct {
		name      string
		sidelined []int
		ranking   []int
		baseline  int
		faster    []int
		finding   string
		severity  Severity
	}{
		{"none", nil, []int{lucky, steady, router}, router, []int{lucky, steady},
			"2 resolvers are significantly faster", Warn},
		{"another", []int{lucky}, []int{steady, router, lucky}, router, []int{steady},
			"Lucky (9.9.9.9) stopped answering", Warn},
		{"yours", []int{router}, []int{lucky, steady, router}, -1, nil,
			"Your system's resolver Router (192.168.1.1) stopped answering", Bad},
		{"all", []int{router, lucky, steady}, []int{lucky, steady, router}, router, []int{lucky, steady},
			"2 resolvers are significantly faster", Warn},
	} {
		t.Run(tt.name, func(t *testing.T) {
			res := &bench.Result{Results: []bench.ResolverResult{
				router: measured("192.168.1.1", "Router", true, 30, 1),
				lucky:  measured("9.9.9.9", "Lucky", false, 5, 2),
				steady: measured("1.1.1.1", "Steady", false, 10, 3),
			}}
			for _, i := range tt.sidelined {
				res.Results[i].Status.Sidelined = true
			}
			a := Analyze(res)
			var faster []int
			for _, c := range a.Faster {
				faster = append(faster, c.Index)
			}
			if !slices.Equal(a.Ranking, tt.ranking) || a.Baseline != tt.baseline || !slices.Equal(faster, tt.faster) {
				t.Errorf("ranking %v, baseline %d, faster %v; want %v, %d, %v", a.Ranking, a.Baseline, faster, tt.ranking, tt.baseline, tt.faster)
			}
			if f := find(a.Findings, tt.finding); f == nil || f.Severity != tt.severity {
				t.Errorf("no %s finding %q in %+v", tt.severity, tt.finding, a.Findings)
			}
		})
	}
}

// TestInconclusive checks that a resolver with a much lower average that
// may be down to chance does not make the user's own the best there is.
func TestInconclusive(t *testing.T) {
	yours := measured("192.168.1.1", "Router", true, 30, 1)
	yours.Cached.Summary = stats.Summarize([]float64{30}) // the run was stopped at once
	a := Analyze(&bench.Result{Results: []bench.ResolverResult{yours, measured("1.1.1.1", "Cloudflare", false, 10, 2)}})
	if f := find(a.Findings, "Cloudflare (1.1.1.1) averaged "); f == nil || f.Severity != Info {
		t.Errorf("no finding about Cloudflare's lower average in %+v", a.Findings)
	}
	if f := find(a.Findings, "as fast as any"); f != nil {
		t.Errorf("one answer was enough to find that %s", f.Text)
	}
}

// TestSystemNotMeasured checks what is said of a system resolver without
// timings: that it failed, and how, or only that the run ended too soon.
func TestSystemNotMeasured(t *testing.T) {
	for _, tt := range []struct {
		status bench.Status
		want   Finding
	}{
		{bench.Status{State: bench.StatePending},
			Finding{Info, "The run ended before your system's resolver 192.168.1.1 was tested."}},
		{bench.Status{State: bench.StateDead},
			Finding{Bad, "Your system's resolver 192.168.1.1 is not usable. DNS queries are not being answered here."}},
		{bench.Status{State: bench.StateError, Detail: "host unreachable"},
			Finding{Bad, "Your system's resolver 192.168.1.1 is not usable. Could not connect to this server: host unreachable."}},
	} {
		r, _ := resolver.ParseSpec("192.168.1.1")
		r.System = true
		a := Analyze(&bench.Result{Results: []bench.ResolverResult{
			{Resolver: r, Status: tt.status}, measured("1.1.1.1", "Cloudflare", false, 10, 2)}})
		if !slices.Contains(a.Findings, tt.want) {
			t.Errorf("%s: findings %+v lack %+v", tt.status.State, a.Findings, tt.want)
		}
		if f := find(a.Findings, "not part of this run"); f != nil {
			t.Errorf("%s: %s", tt.status.State, f.Text)
		}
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

// TestCompareFalseAlarms checks that a resolver that did not change is said
// to have in no more than the 5% of comparisons that 95% confidence allows.
func TestCompareFalseAlarms(t *testing.T) {
	const comparisons = 4000
	alarms := 0
	for i := range uint64(comparisons) {
		a := &bench.Result{Results: []bench.ResolverResult{measured("1.1.1.1", "", false, 20, 2*i)}}
		b := &bench.Result{Results: []bench.ResolverResult{measured("1.1.1.1", "", false, 20, 2*i+1)}}
		if Compare(a, b)[0].Significant {
			alarms++
		}
	}
	if rate := float64(alarms) / comparisons; rate < 0.035 || rate > 0.065 {
		t.Errorf("%.1f%% of comparisons found a change, want about 5%%", 100*rate)
	}
}
