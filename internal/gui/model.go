package gui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/report"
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

// baseline returns the row of the user's own (fastest system) resolver.
func (v *view) baseline() *resolverRow {
	if v.doc.Analysis.Baseline < 0 {
		return nil
	}
	for _, r := range v.rows {
		if r.index == v.doc.Analysis.Baseline {
			return r
		}
	}
	return nil
}

// ranked returns the measured rows that have timings for kind, fastest
// first. For cached lookups this is the official ranking.
func (v *view) ranked(kind bench.Kind) []*resolverRow {
	out := slices.Clone(v.rows[:v.measured])
	out = slices.DeleteFunc(out, func(r *resolverRow) bool { return r.res.Timing(kind).N == 0 })
	if kind != bench.Cached {
		slices.SortStableFunc(out, func(a, b *resolverRow) int {
			return cmp.Compare(a.res.Timing(kind).Mean, b.res.Timing(kind).Mean)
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

// kindHelp explains a lookup kind in one sentence.
func kindHelp(k bench.Kind) string {
	switch k {
	case bench.Uncached:
		return "A random name under a popular domain: the resolver must ask that domain's own servers."
	case bench.DotCom:
		return "A random .com name: the resolver must ask the .com servers."
	}
	return "A popular name the resolver already has in its cache: what most browsing feels like."
}

// msText formats a duration in milliseconds.
func msText(v float64) string { return fmt.Sprintf("%.1f ms", v) }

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

func numText(v float64, n int) string {
	if n == 0 {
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
	text := strings.TrimSuffix(st.State.Describe(), ".")
	if st.Detail != "" {
		text += ": " + st.Detail
	}
	return text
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

// checksText is the Table tab's summary of a resolver's checks.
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
