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
	// is than the baseline's.
	Saving float64 `json:"saving_ms"`
	P      float64 `json:"p"`
}

// Analysis is the interpretation of a Result.
type Analysis struct {
	// Ranking lists measured resolvers fastest first.
	Ranking []int `json:"ranking"`
	// Baseline is the fastest measured system resolver, or -1.
	Baseline int `json:"baseline"`
	// Faster lists resolvers significantly faster than the baseline at
	// cached lookups, fastest first.
	Faster   []Comparison `json:"faster,omitempty"`
	Findings []Finding    `json:"findings"`
}

// Rank orders measured resolvers by mean cached lookup time, breaking ties
// with uncached and then dotcom times, as GRC's benchmark does.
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
			cmp.Compare(ra.Cached.Mean, rb.Cached.Mean),
			cmp.Compare(ra.Uncached.Mean, rb.Uncached.Mean),
			cmp.Compare(ra.DotCom.Mean, rb.DotCom.Mean),
		)
	})
	return idx
}

// Analyze ranks the resolvers and draws conclusions.
func Analyze(res *bench.Result) *Analysis {
	a := &Analysis{Ranking: Rank(res), Baseline: -1}
	for _, i := range a.Ranking {
		if res.Results[i].Resolver.System {
			a.Baseline = i
			break
		}
	}
	a.Findings = append(a.Findings, overview(res, a))
	if a.Baseline >= 0 {
		base := &res.Results[a.Baseline]
		for _, i := range a.Ranking {
			if i == a.Baseline {
				continue
			}
			r := &res.Results[i]
			if faster, p := stats.WelchFaster(r.Cached.Summary, base.Cached.Summary, Alpha); faster {
				a.Faster = append(a.Faster, Comparison{Index: i, Saving: base.Cached.Mean - r.Cached.Mean, P: p})
			}
		}
		a.Findings = append(a.Findings, baselineFindings(res, a)...)
	} else if len(a.Ranking) > 0 {
		best := &res.Results[a.Ranking[0]]
		a.Findings = append(a.Findings, Finding{Info, fmt.Sprintf(
			"The fastest resolver is %s, averaging %s for cached lookups. Your system's resolvers were not part of this run, so there is nothing to compare it with.",
			label(best), msec(best.Cached.Mean))})
	}
	a.Findings = append(a.Findings, problemFindings(res, a)...)
	return a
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
	text := fmt.Sprintf("Tested %d resolvers; %d were measured.", len(res.Results), len(a.Ranking))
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
		text += fmt.Sprintf(" %d stopped answering during the test and were sidelined.", sidelined)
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
		return []Finding{{Good, fmt.Sprintf(
			"Your system's resolver %s (ranked %d of %d, %s cached) is as fast as any resolver tested: none is faster with 95%% confidence. There is no speed reason to change.",
			label(base), rank, len(a.Ranking), msec(base.Cached.Mean))}}
	}
	best := &res.Results[a.Faster[0].Index]
	f := Finding{Warn, fmt.Sprintf(
		"%d %s significantly faster than your system's resolver %s (95%% confidence). The fastest, %s, answers cached lookups in %s on average versus %s, saving %s per lookup.",
		len(a.Faster), plural(len(a.Faster), "resolver is", "resolvers are"), label(base),
		label(best), msec(best.Cached.Mean), msec(base.Cached.Mean), msec(a.Faster[0].Saving))}
	if a.Faster[0].Saving < 5 {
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
			if r.Resolver.System {
				out = append(out, Finding{Bad, fmt.Sprintf("Your system's resolver %s is not usable: %s", label(r), strings.TrimSuffix(st.State.Describe(), "."))})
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
			out = append(out, Finding{Warn, fmt.Sprintf("%s stopped answering during the test and was sidelined.", label(r))})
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
