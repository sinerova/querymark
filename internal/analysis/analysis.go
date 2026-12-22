// Package analysis turns benchmark results into a ranking and plain-English
// conclusions, as GRC's DNS Benchmark does on its Conclusions tab, and
// compares two runs.
package analysis

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/stats"
)

// Alpha is the significance level for "faster" claims: 95% confidence.
const Alpha = 0.05

// MinReliability is the answered fraction below which a resolver is
// flagged as unreliable.
const MinReliability = 0.99

// Noticeable is the saving per lookup, in ms, below which a faster resolver
// makes no difference anyone would feel.
const Noticeable = 5

// Severity grades a finding.
type Severity string

// Finding severities.
const (
	Good Severity = "good"
	Info Severity = "info"
	Warn Severity = "warn"
	Bad  Severity = "bad"
)

// Finding is one conclusion.
type Finding struct {
	Severity Severity `json:"severity"`
	Text     string   `json:"text"`
}

// Comparison describes a resolver measured against the baseline.
type Comparison struct {
	Index int `json:"index"`
	// Saving is how much faster, in ms, the resolver's mean cached lookup
	// is than the baseline's, or how much slower when negative.
	Saving float64 `json:"saving_ms"`
	// P is the p-value of that difference, adjusted for the number of
	// resolvers compared.
	P float64 `json:"p"`
}

// Significant reports whether the difference holds with 95% confidence.
func (c Comparison) Significant() bool { return c.P < Alpha }

// Analysis is the interpretation of a Result.
type Analysis struct {
	// Ranking lists measured resolvers fastest first, then those that
	// stopped answering during the run.
	Ranking []int `json:"ranking"`
	// Baseline is the fastest system resolver that kept answering, or -1.
	Baseline int `json:"baseline"`
	// Comparisons holds every resolver compared with the baseline, fastest
	// first.
	Comparisons []Comparison `json:"-"`
	// Faster lists resolvers significantly faster than the baseline at
	// cached lookups, fastest first.
	Faster   []Comparison `json:"faster,omitempty"`
	Findings []Finding    `json:"findings"`
}

// Rank orders measured resolvers by mean cached lookup time, breaking ties
// with uncached and then dotcom times, as GRC's benchmark does. Resolvers
// that stopped answering during the run come last: however fast they were
// until then, they are no use.
func Rank(res *bench.Result) []int {
	var idx []int
	for i := range res.Results {
		if res.Results[i].Measured() {
			idx = append(idx, i)
		}
	}
	slices.SortStableFunc(idx, func(a, b int) int {
		ra, rb := &res.Results[a], &res.Results[b]
		return cmp.Or(
			SidelinedLast(ra, rb),
			cmp.Compare(ra.Cached.Mean, rb.Cached.Mean),
			cmp.Compare(ra.Uncached.Mean, rb.Uncached.Mean),
			cmp.Compare(ra.DotCom.Mean, rb.DotCom.Mean),
		)
	})
	return idx
}

// SidelinedLast orders resolvers that stopped answering during the run after
// those that did not.
func SidelinedLast(a, b *bench.ResolverResult) int {
	switch {
	case a.Status.Sidelined == b.Status.Sidelined:
		return 0
	case b.Status.Sidelined:
		return -1
	}
	return 1
}

// Analyze ranks the resolvers and draws conclusions.
func Analyze(res *bench.Result) *Analysis {
	a := &Analysis{Ranking: Rank(res), Baseline: -1}
	// Compare the resolvers that kept answering. If none did, it was the
	// connection that went down, and all their times are worth comparing.
	compared := a.Ranking
	if n := slices.IndexFunc(compared, func(i int) bool { return res.Results[i].Status.Sidelined }); n > 0 {
		compared = compared[:n]
	}
	for _, i := range compared {
		if res.Results[i].Resolver.System {
			a.Baseline = i
			break
		}
	}
	a.Findings = append(a.Findings, overview(res, a))
	if a.Baseline >= 0 {
		a.Comparisons = compareToBaseline(res, a.Baseline, compared)
		for _, c := range a.Comparisons {
			if c.Saving > 0 && c.Significant() {
				a.Faster = append(a.Faster, c)
			}
		}
		a.Findings = append(a.Findings, baselineFindings(res, a)...)
	} else if len(a.Ranking) > 0 {
		best := &res.Results[a.Ranking[0]]
		why := "Your system's resolvers were not part of this run"
		if slices.ContainsFunc(res.Results, func(r bench.ResolverResult) bool { return r.Resolver.System }) {
			why = "Your system's resolvers were not measured to the end of this run"
		}
		a.Findings = append(a.Findings, Finding{Info, fmt.Sprintf(
			"The fastest resolver is %s, averaging %s for cached lookups. %s, so there is nothing to compare it with.",
			label(best), msec(best.Cached.Mean), why)})
	}
	a.Findings = append(a.Findings, problemFindings(res, a)...)
	return a
}

// compareToBaseline compares resolvers with the baseline by Welch's t-test.
// A run has dozens of them, so a few would pass it by luck: the p-values are
// adjusted for how many there are.
func compareToBaseline(res *bench.Result, baseline int, resolvers []int) []Comparison {
	base := &res.Results[baseline].Cached
	var out []Comparison
	var faster, slower []float64
	for _, i := range resolvers {
		if i == baseline {
			continue
		}
		r := &res.Results[i].Cached
		out = append(out, Comparison{Index: i, Saving: base.Mean - r.Mean})
		faster = append(faster, stats.WelchFaster(r.Summary, base.Summary))
		slower = append(slower, stats.WelchFaster(base.Summary, r.Summary))
	}
	faster, slower = stats.BenjaminiHochberg(faster), stats.BenjaminiHochberg(slower)
	for i := range out {
		out[i].P = faster[i]
		if out[i].Saving < 0 {
			out[i].P = slower[i]
		}
	}
	return out
}

func overview(res *bench.Result, a *Analysis) Finding {
	counts := make(map[bench.State]int)
	sidelined := 0
	for _, r := range res.Results {
		counts[r.Status.State]++
		if r.Status.Sidelined {
			sidelined++
		}
	}
	text := fmt.Sprintf("Tested %d %s; %d %s measured.",
		len(res.Results), plural(len(res.Results), "resolver", "resolvers"),
		len(a.Ranking), plural(len(a.Ranking), "was", "were"))
	var unusable []string
	for _, s := range []bench.State{bench.StateDead, bench.StateRefused, bench.StateNoRecursion, bench.StateInvalid, bench.StateError} {
		if n := counts[s]; n > 0 {
			unusable = append(unusable, fmt.Sprintf("%d %s", n, stateNoun(s)))
		}
	}
	if len(unusable) > 0 {
		text += " Not usable: " + strings.Join(unusable, ", ") + "."
	}
	if sidelined > 0 {
		text += fmt.Sprintf(" %d stopped answering during the test and %s sidelined.", sidelined, plural(sidelined, "was", "were"))
	}
	if res.Interrupted {
		text += " The run did not finish, so these results are partial."
	}
	return Finding{Info, text}
}

func stateNoun(s bench.State) string {
	switch s {
	case bench.StateDead:
		return "not answering"
	case bench.StateRefused:
		return "refusing queries"
	case bench.StateNoRecursion:
		return "not offering lookups"
	case bench.StateInvalid:
		return "sending invalid replies"
	case bench.StateError:
		return "unreachable"
	}
	return string(s)
}

func baselineFindings(res *bench.Result, a *Analysis) []Finding {
	base := &res.Results[a.Baseline]
	rank := slices.Index(a.Ranking, a.Baseline) + 1
	if len(a.Faster) == 0 {
		if best := &res.Results[a.Ranking[0]]; base.Cached.Mean-best.Cached.Mean >= Noticeable {
			return []Finding{{Info, fmt.Sprintf(
				"%s averaged %s less than your system's resolver %s for cached lookups, but not with 95%% confidence: the times are too few or vary too much. A run with more rounds may tell.",
				label(best), msec(base.Cached.Mean-best.Cached.Mean), label(base))}}
		}
		return []Finding{{Good, fmt.Sprintf(
			"Your system's resolver %s (ranked %d of %d, %s cached) is as fast as any resolver tested: none is faster with 95%% confidence. There is no speed reason to change.",
			label(base), rank, len(a.Ranking), msec(base.Cached.Mean))}}
	}
	best := &res.Results[a.Faster[0].Index]
	f := Finding{Warn, fmt.Sprintf(
		"%d %s significantly faster than your system's resolver %s (95%% confidence). The fastest, %s, answers cached lookups in %s on average versus %s, saving %s per lookup.",
		len(a.Faster), plural(len(a.Faster), "resolver is", "resolvers are"), label(base),
		label(best), msec(best.Cached.Mean), msec(base.Cached.Mean), msec(a.Faster[0].Saving))}
	if a.Faster[0].Saving < Noticeable {
		f.Severity = Info
		f.Text += " That difference is too small to notice in everyday browsing."
	}
	out := []Finding{f}
	if best.Uncached.N > 0 && base.Uncached.N > 0 && best.Uncached.Mean > base.Uncached.Mean*1.2 {
		out = append(out, Finding{Info, fmt.Sprintf(
			"%s is slower than your current resolver for uncached lookups (%s versus %s), which matter for less popular sites.",
			label(best), msec(best.Uncached.Mean), msec(base.Uncached.Mean))})
	}
	return out
}

func problemFindings(res *bench.Result, a *Analysis) []Finding {
	var out []Finding
	var redirectors []string
	for i := range res.Results {
		r := &res.Results[i]
		st := r.Status
		if st.State != bench.StateOK {
			switch {
			case !r.Resolver.System:
			case st.State == bench.StatePending:
				out = append(out, Finding{Info, fmt.Sprintf("The run ended before your system's resolver %s was tested.", label(r))})
			default:
				out = append(out, Finding{Bad, fmt.Sprintf("Your system's resolver %s is not usable. %s", label(r), st.Describe())})
			}
			continue
		}
		if st.Redirects.Any() {
			if r.Resolver.System {
				out = append(out, Finding{Bad, fmt.Sprintf(
					"Your system's resolver %s redirects lookups of nonexistent domains to %s instead of reporting that they do not exist (NXDOMAIN hijacking). This breaks some software and can expose you to ads or tracking.",
					label(r), st.Redirects.To)})
			} else {
				redirectors = append(redirectors, label(r))
			}
		}
		if st.Sidelined {
			f := Finding{Warn, fmt.Sprintf("%s stopped answering during the test and was sidelined.", label(r))}
			if r.Resolver.System {
				f = Finding{Bad, "Your system's resolver " + f.Text}
			}
			out = append(out, f)
		} else if rel := r.Reliability(); r.Measured() && rel < MinReliability {
			out = append(out, Finding{Warn, fmt.Sprintf("%s answered only %.1f%% of queries in time.", label(r), rel*100)})
		}
		if r.Resolver.System {
			if st.Rebinding.Protected() {
				out = append(out, Finding{Good, fmt.Sprintf("Your system's resolver %s blocks DNS rebinding (it will not return private network addresses for public names).", label(r))})
			}
			if st.DNSSEC.NotValidating() {
				out = append(out, Finding{Info, fmt.Sprintf("Your system's resolver %s does not validate DNSSEC signatures.", label(r))})
			}
		}
	}
	if len(redirectors) > 0 {
		out = append(out, Finding{Warn, fmt.Sprintf("%d %s nonexistent domains: %s.",
			len(redirectors), plural(len(redirectors), "resolver redirects", "resolvers redirect"), strings.Join(redirectors, ", "))})
	}
	return out
}

// label names a resolver for display.
func label(r *bench.ResolverResult) string {
	if r.Resolver.Name != "" {
		return fmt.Sprintf("%s (%s)", r.Resolver.Name, r.Resolver.Spec())
	}
	return r.Resolver.Spec()
}

func msec(v float64) string { return fmt.Sprintf("%.1f ms", v) }

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
