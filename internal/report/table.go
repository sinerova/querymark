package report

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/sinerova/querymark/internal/analysis"
	"github.com/sinerova/querymark/internal/bench"
)

// Table writes a human-readable report: the ranking, unusable resolvers,
// a legend and the conclusions.
func Table(w io.Writer, doc *Document) error {
	res, an := doc.Result, doc.Analysis
	ew := &errWriter{w: w}

	fmt.Fprintf(ew, "Querymark %s: %d rounds, %s pacing, %s timeout, %s\n\n",
		doc.Version, res.Settings.Rounds, res.Settings.Interval, res.Settings.Timeout,
		res.Started.Local().Format("2006-01-02 15:04"))

	if len(an.Ranking) > 0 {
		// Text columns are left-aligned by the tabwriter; numeric cells are
		// padded so they line up on the right.
		tw := tabwriter.NewWriter(ew, 0, 0, 2, ' ', 0)
		fmt.Fprintf(tw, "%3s\t%s\t%s\t%13s\t%13s\t%13s\t%7s\t%s\n",
			"#", "Resolver", "Proto", "Cached ms", "Uncached ms", "DotCom ms", "Reliab.", "Flags")
		for rank, i := range an.Ranking {
			r := &res.Results[i]
			fmt.Fprintf(tw, "%3d\t%s\t%s\t%13s\t%13s\t%13s\t%7s\t%s\n",
				rank+1, trim(displayName(r), 48), r.Resolver.Protocol.Label(),
				timing(r.Cached), timing(r.Uncached), timing(r.DotCom),
				percent(r.Reliability()), flags(r))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	} else {
		fmt.Fprintln(ew, "No resolver could be measured.")
	}

	var unusable []int
	for i := range res.Results {
		if !res.Results[i].Measured() {
			unusable = append(unusable, i)
		}
	}
	if len(unusable) > 0 {
		fmt.Fprintln(ew, "\nNot measured:")
		tw := tabwriter.NewWriter(ew, 0, 0, 2, ' ', 0)
		for _, i := range unusable {
			r := &res.Results[i]
			why := r.Status.State.Describe()
			if r.Status.Detail != "" {
				why = strings.TrimSuffix(why, ".") + ": " + r.Status.Detail
			}
			fmt.Fprintf(tw, "  %s\t%s\n", trim(displayName(r), 60), why)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}

	fmt.Fprintln(ew, "\nTimes are means with 95% confidence intervals.")
	fmt.Fprintln(ew, "Flags: S system resolver  R redirects nonexistent names  B blocks DNS rebinding  D validates DNSSEC  ! sidelined")

	if len(an.Findings) > 0 {
		fmt.Fprintln(ew, "\nConclusions:")
		for _, f := range an.Findings {
			fmt.Fprintf(ew, "  %s %s\n", marker(f.Severity), f.Text)
		}
	}
	return ew.err
}

func displayName(r *bench.ResolverResult) string {
	if r.Resolver.Name == "" {
		return r.Resolver.Spec()
	}
	return r.Resolver.Name + "  " + r.Resolver.Spec()
}

func timing(t bench.Timing) string {
	if t.N == 0 {
		return "-"
	}
	if t.N == 1 {
		return fmt.Sprintf("%.1f", t.Mean)
	}
	return fmt.Sprintf("%.1f ±%.1f", t.Mean, t.CI95)
}

func percent(f float64) string { return fmt.Sprintf("%.1f%%", f*100) }

func flags(r *bench.ResolverResult) string {
	var b strings.Builder
	st := r.Status
	add := func(on bool, c byte) {
		if on {
			b.WriteByte(c)
		} else {
			b.WriteByte('.')
		}
	}
	add(r.Resolver.System, 'S')
	add(st.Redirects.Any(), 'R')
	add(st.Rebinding.Protected(), 'B')
	add(st.DNSSEC.Validates(), 'D')
	add(st.Sidelined, '!')
	return b.String()
}

func marker(s analysis.Severity) string {
	switch s {
	case analysis.Good:
		return "[ok]"
	case analysis.Warn:
		return "[!!]"
	case analysis.Bad:
		return "[XX]"
	}
	return "[--]"
}

func trim(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	if n <= 1 {
		return "…"
	}
	return string(runes[:n-1]) + "…"
}

// errWriter remembers the first write error so formatting code stays flat.
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) Write(p []byte) (int, error) {
	if e.err != nil {
		return 0, e.err
	}
	n, err := e.w.Write(p)
	e.err = err
	return n, err
}

// CompareTable writes a comparison of two runs.
func CompareTable(w io.Writer, a, b *Document, deltas []analysis.Delta) error {
	ew := &errWriter{w: w}
	fmt.Fprintf(ew, "A: %s (%d resolvers)\nB: %s (%d resolvers)\n\n",
		a.Result.Started.Local().Format("2006-01-02 15:04"), len(a.Result.Results),
		b.Result.Started.Local().Format("2006-01-02 15:04"), len(b.Result.Results))
	tw := tabwriter.NewWriter(ew, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "%s\t%s\t%11s\t%11s\t%9s\t%s\n", "Resolver", "Proto", "A cached ms", "B cached ms", "Change", "Significant")
	for _, d := range deltas {
		name := d.Spec
		if d.Name != "" {
			name = d.Name + "  " + d.Spec
		}
		av, bv, change, sig := "-", "-", "", ""
		if d.InA {
			av = fmt.Sprintf("%.1f", d.A)
		}
		if d.InB {
			bv = fmt.Sprintf("%.1f", d.B)
		}
		switch {
		case d.InA && d.InB:
			change = fmt.Sprintf("%+.1f", d.Change)
			if d.Significant {
				sig = "yes"
			} else {
				sig = "no"
			}
		case d.InA:
			change = "only in A"
		default:
			change = "only in B"
		}
		fmt.Fprintf(tw, "%s\t%s\t%11s\t%11s\t%9s\t%s\n", trim(name, 48), d.Protocol.Label(), av, bv, change, sig)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(ew, "\nNegative change means faster in B. Significant: the difference holds with 95% confidence.")
	return ew.err
}
