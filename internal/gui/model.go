package gui

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/sinerova/querymark/internal/analysis"
	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/report"
	"github.com/sinerova/querymark/internal/stats"
)

// view is one run prepared for display: either a finished or saved run, or
// a snapshot of one in progress.
type view struct {
	doc  *report.Document
	live bool // a run in progress: statistics are provisional
	// rows lists every resolver: the measured ones in rank order, then
	// the rest in list order.
	rows []*resolverRow
	// measured is how many of rows were measured.
	measured int
}

// resolverRow is one resolver of a run, with display text worked out.
type resolverRow struct {
	index    int // into doc.Result.Results
	rank     int // 1-based rank by cached time; 0 when not measured
	res      *bench.ResolverResult
	key      string // the resolver's spec: stable across runs and updates
	title    string // provider name, or the address when unnamed
	subtitle string // address and protocol
}

func newView(doc *report.Document, live bool) *view {
	v := &view{doc: doc, live: live}
	res := doc.Result
	ranked := make(map[int]bool, len(doc.Analysis.Ranking))
	for rank, i := range doc.Analysis.Ranking {
		ranked[i] = true
		v.rows = append(v.rows, newRow(res, i, rank+1))
	}
	v.measured = len(v.rows)
	for i := range res.Results {
		if !ranked[i] {
			v.rows = append(v.rows, newRow(res, i, 0))
		}
	}
	return v
}

func newRow(res *bench.Result, i, rank int) *resolverRow {
	r := &res.Results[i]
	row := &resolverRow{index: i, rank: rank, res: r, key: r.Resolver.Spec()}
	proto := r.Resolver.Protocol.Label()
	if r.Resolver.Name != "" {
		row.title = r.Resolver.Name
		row.subtitle = row.key + " · " + proto
	} else {
		row.title = row.key
		row.subtitle = proto
	}
	return row
}

// address is the line shown under the title: the resolver's spec, or
// nothing when the title already is the spec.
func (r *resolverRow) address() string {
	if r.title == r.key {
		return ""
	}
	return r.key
}

// matches reports whether the row's name or address contains query, which
// must be lower case.
func (r *resolverRow) matches(query string) bool {
	return query == "" ||
		strings.Contains(strings.ToLower(r.title), query) ||
		strings.Contains(strings.ToLower(r.key), query)
}

// row returns the row of the resolver with key, or nil.
func (v *view) row(key string) *resolverRow {
	for _, r := range v.rows {
		if r.key == key {
			return r
		}
	}
	return nil
}

// rowAt returns the row of doc.Result.Results[index].
func (v *view) rowAt(index int) *resolverRow {
	for _, r := range v.rows {
		if r.index == index {
			return r
		}
	}
	return nil
}

// baseline returns the row of the user's own (fastest system) resolver.
func (v *view) baseline() *resolverRow {
	if v.doc.Analysis.Baseline < 0 {
		return nil
	}
	return v.rowAt(v.doc.Analysis.Baseline)
}

// ranked returns the measured rows that have timings for kind, fastest
// first, then those sidelined during the run. For cached lookups this is
// the official ranking.
func (v *view) ranked(kind bench.Kind) []*resolverRow {
	out := slices.Clone(v.rows[:v.measured])
	out = slices.DeleteFunc(out, func(r *resolverRow) bool { return r.res.Timing(kind).N == 0 })
	if kind != bench.Cached {
		slices.SortStableFunc(out, func(a, b *resolverRow) int {
			return cmp.Or(analysis.SidelinedLast(a.res, b.res),
				cmp.Compare(a.res.Timing(kind).Mean, b.res.Timing(kind).Mean))
		})
	}
	return out
}

// unusable counts the resolvers that could not be measured.
func (v *view) unusable() int {
	n := 0
	for _, r := range v.rows[v.measured:] {
		if r.res.Status.State != bench.StatePending {
			n++
		}
	}
	return n
}

// baselineDelta compares a resolver's cached lookups with the user's own
// resolver's.
type baselineDelta struct {
	ms     float64 // mean difference; negative when the resolver is faster
	faster bool    // faster with 95% confidence (Welch's t-test)
	slower bool    // slower with 95% confidence
	p      float64 // one-sided p-value for the direction of ms
}

// deltaVsBaseline compares r with the user's own resolver. ok is false
// when there is no baseline, r is the baseline, or r has no cached timings
// or was sidelined, which the analysis does not compare. Faster resolvers
// are those of the analysis, so the two always agree.
func (v *view) deltaVsBaseline(r *resolverRow) (d baselineDelta, ok bool) {
	base := v.baseline()
	if base == nil || r == nil || r.index == base.index || r.res.Cached.N == 0 ||
		analysis.SidelinedLast(r.res, base.res) > 0 {
		return d, false
	}
	d.ms = r.res.Cached.Mean - base.res.Cached.Mean
	for _, f := range v.doc.Analysis.Faster {
		if f.Index == r.index {
			d.faster, d.p = true, f.P
			return d, true
		}
	}
	if d.ms > 0 {
		d.slower, d.p = stats.WelchFaster(base.res.Cached.Summary, r.res.Cached.Summary, analysis.Alpha)
	} else {
		_, d.p = stats.WelchFaster(r.res.Cached.Summary, base.res.Cached.Summary, analysis.Alpha)
	}
	return d, true
}

// verdictSummary is the run's outcome in one line, and how good the news
// is.
func (v *view) verdictSummary() (string, analysis.Severity) {
	an := v.doc.Analysis
	var text string
	sev := analysis.Info
	switch base := v.baseline(); {
	case v.measured == 0:
		return "No resolver could be measured · check the connection, then run again", analysis.Bad
	case base == nil:
		yours := "was not measured"
		if slices.ContainsFunc(v.rows, func(r *resolverRow) bool { return r.res.Resolver.System && r.res.Status.Sidelined }) {
			yours, sev = "stopped answering", analysis.Bad
		}
		best := v.rows[0]
		text = fmt.Sprintf("Fastest: %s at %s · your DNS %s", best.title, msText(best.res.Cached.Mean), yours)
	case len(an.Faster) == 0:
		best := v.rows[0]
		if saving := base.res.Cached.Mean - best.res.Cached.Mean; saving >= analysis.Noticeable {
			text = fmt.Sprintf("%s may be %s faster than your DNS · more rounds would tell", best.title, msText(saving))
			break
		}
		text, sev = "Your DNS is as fast as any resolver tested · no speed reason to switch", analysis.Good
	default:
		best := an.Faster[0]
		text = fmt.Sprintf("%s is %s faster than your DNS per cached lookup", v.rowAt(best.Index).title, msText(best.Saving))
		sev = analysis.Warn
		if best.Saving < analysis.Noticeable {
			text += " · too small to notice"
			sev = analysis.Info
		}
	}
	if v.doc.Result.Interrupted {
		text = "Partial run · " + text
		if sev == analysis.Good {
			sev = analysis.Warn
		}
	}
	return text, sev
}

// severityTone gives a finding's severity its tone.
func severityTone(s analysis.Severity) tone {
	switch s {
	case analysis.Good:
		return toneGood
	case analysis.Warn:
		return toneWarn
	case analysis.Bad:
		return toneBad
	}
	return toneAccent
}

// kindLabel names a lookup kind for display.
func kindLabel(k bench.Kind) string {
	switch k {
	case bench.Uncached:
		return "Uncached"
	case bench.DotCom:
		return ".com"
	}
	return "Cached"
}

// msText formats a duration in milliseconds.
func msText(v float64) string { return fmt.Sprintf("%.1f ms", v) }

// deltaText formats a difference in milliseconds with its sign.
func deltaText(v float64) string {
	switch {
	case v < -0.05:
		return fmt.Sprintf("−%.1f ms", -v)
	case v > 0.05:
		return fmt.Sprintf("+%.1f ms", v)
	}
	return "±0.0 ms"
}

// meanText formats a timing as "12.3 ±0.4", "12.3" for a single sample,
// or a dash when unmeasured.
func meanText(t *bench.Timing) string {
	if t.N == 0 {
		return "—"
	}
	if t.N == 1 {
		return fmt.Sprintf("%.1f", t.Mean)
	}
	return fmt.Sprintf("%.1f ±%.1f", t.Mean, t.CI95)
}

// numText formats a statistic of n samples, or a dash when there are none.
func numText(v float64, n int) string {
	if n <= 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f", v)
}

func percentText(f float64) string {
	if f >= 0.9995 {
		return "100%"
	}
	return fmt.Sprintf("%.1f%%", f*100)
}

// pText formats a p-value.
func pText(p float64) string {
	if p < 0.0001 {
		return "< 0.0001"
	}
	return fmt.Sprintf("%.4f", math.Min(p, 1))
}

// stateText describes a resolver's state briefly.
func stateText(r *resolverRow) string {
	st := r.res.Status
	switch st.State {
	case bench.StateOK:
		if st.Sidelined {
			return "Sidelined: stopped answering"
		}
		if r.rank == 0 {
			return "Answering"
		}
		return "Measured"
	case bench.StatePending:
		return "Not tested yet"
	}
	return strings.TrimSuffix(st.Describe(), ".")
}

// stateTone is how much a resolver's state calls for attention: one
// sidelined mid-run is worth a look, one that failed is a problem.
func stateTone(r *resolverRow) tone {
	switch st := r.res.Status; {
	case st.Sidelined:
		return toneWarn
	case st.State == bench.StatePending, st.State == bench.StateOK:
		return toneNeutral
	}
	return toneBad
}

// badges lists a resolver's notable traits, briefly.
func badges(r *resolverRow) []string {
	st := r.res.Status
	var out []string
	if r.res.Resolver.System {
		out = append(out, "Your DNS")
	}
	if st.Redirects.Any() {
		out = append(out, "Redirects")
	}
	if st.Rebinding.Protected() {
		out = append(out, "Rebind-safe")
	}
	if st.DNSSEC.Validates() {
		out = append(out, "DNSSEC")
	}
	if st.Sidelined {
		out = append(out, "Sidelined")
	}
	return out
}

// checksText is the table's summary of a resolver's checks.
func checksText(r *resolverRow) string {
	if r.rank == 0 {
		return stateText(r)
	}
	return strings.Join(badges(r), " · ")
}

// runTitle names a run by when it started.
func runTitle(t time.Time) string {
	return t.Local().Format("Mon Jan 2 2006, 15:04")
}

// durationText formats a duration for humans: "1m 52s", "45s".
func durationText(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm %02ds", int(d.Minutes()), int(d.Seconds())%60)
}

// plural picks the singular or plural form of a noun for n.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
