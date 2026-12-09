package gui

import (
	"fmt"
	"slices"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/bench"
)

// liveResort is how often the chart re-sorts during a run. Re-sorting on
// every update would make rows jump about under the pointer.
const liveResort = 2 * time.Second

// showModes are the chart's views: all lookup kinds, or one of them.
var showModes = []string{"All lookups", "Cached", "Uncached", ".com"}

// resultsView is the Results tab: headline numbers and the chart.
type resultsView struct {
	root   fyne.CanvasObject
	tiles  [4]*statTile
	show   *segmented
	legend fyne.CanvasObject
	chart  *barChart
	card   fyne.CanvasObject // the chart in its card
	body   *fyne.Container   // the chart, or the empty state
	empty  *emptyState
	note   *secondaryText
	v      *view
	mode   int // index into showModes
	full   *widget.Check

	order  []string // row keys in the order last shown, during a run
	sorted time.Time
}

func newResultsView(onRun func()) *resultsView {
	r := &resultsView{
		chart:  newBarChart(true),
		legend: legend(bench.Kinds),
		note:   newSecondaryText("", theme.SizeNameCaptionText),
		empty:  newEmptyState(onRun),
	}
	r.card = card(r.chart)
	r.note.Wrapping = fyne.TextWrapWord
	for i, label := range []string{"Your DNS", "Fastest tested", "Faster than yours", "Resolvers measured"} {
		r.tiles[i] = newStatTile(label)
	}
	r.show = newSegmented(showModes, func(i int) {
		r.mode = i
		r.order = nil
		r.refresh()
	})
	r.full = widget.NewCheck("Full scale", func(bool) { r.refresh() })
	tiles := container.NewGridWithColumns(4)
	for _, t := range r.tiles {
		tiles.Add(t.root)
	}
	filters := container.NewBorder(nil, nil, container.NewHBox(r.show.root, r.full), container.NewCenter(r.legend))
	r.body = container.NewStack(r.empty.root)
	top := container.New(layout.NewCustomPaddedVBoxLayout(10), tiles, filters)
	r.root = container.NewBorder(top, r.note, nil, nil, r.body)
	r.refresh()
	return r
}

func (r *resultsView) set(v *view) {
	if r.v == nil || v == nil || !v.live || !r.v.live {
		r.order = nil
	}
	r.v = v
	r.refresh()
}

func (r *resultsView) kind() (bench.Kind, []bench.Kind) {
	if r.mode == 0 {
		return bench.Cached, bench.Kinds
	}
	k := bench.Kind(r.mode - 1)
	return k, []bench.Kind{k}
}

func (r *resultsView) refresh() {
	v := r.v
	r.refreshTiles()
	_, kinds := r.kind()
	if len(kinds) > 1 {
		r.legend.Show()
	} else {
		r.legend.Hide() // one series: the filter already names it
	}

	if v == nil || v.measured == 0 {
		r.empty.set(v)
		if len(r.body.Objects) != 1 || r.body.Objects[0] != r.empty.root {
			r.body.Objects = []fyne.CanvasObject{r.empty.root}
			r.body.Refresh()
		}
		r.note.Hide() // emptying wrapped rich text can leave a stale line
		return
	}
	r.empty.stop()
	data := r.chartData()
	r.chart.SetData(data)
	if len(r.body.Objects) != 1 || r.body.Objects[0] != r.card {
		r.body.Objects = []fyne.CanvasObject{r.card}
		r.body.Refresh()
	}

	note := "Bars: mean lookup time. Whiskers: 95% confidence interval. Hover a row, or click it and use the arrow keys, for every number."
	if kind, kinds := r.kind(); len(kinds) == 1 {
		note = kindLabel(kind) + " lookups: " + kindHelp(kind) + " " + note
	}
	if data.clips() {
		note += " Broken bars run past the scale; tick Full scale to see them whole."
	}
	if n := v.unusable(); n > 0 {
		note += fmt.Sprintf(" %d %s could not be measured; the Table tab says why.", n, plural(n, "resolver", "resolvers"))
	}
	if v.live {
		note = "Provisional until the run finishes. " + note
	}
	r.note.SetText(note)
	r.note.Show()
}

func (r *resultsView) refreshTiles() {
	v := r.v
	if v == nil || v.measured == 0 {
		for _, t := range r.tiles {
			t.set("—", "")
		}
		if v != nil {
			r.tiles[3].set(fmt.Sprintf("0 of %d", len(v.rows)), "")
		}
		return
	}
	so := ""
	if v.live {
		so = " so far"
	}
	an := v.doc.Analysis
	if base := v.baseline(); base != nil {
		r.tiles[0].set(msText(base.res.Cached.Mean), fmt.Sprintf("%s · ranked %d of %d%s", base.title, base.rank, v.measured, so))
		n := len(an.Faster)
		detail := "none faster with 95% confidence"
		if n > 0 {
			best := v.rows[slices.IndexFunc(v.rows, func(x *resolverRow) bool { return x.index == an.Faster[0].Index })]
			detail = fmt.Sprintf("best saves %s per lookup (%s)", msText(an.Faster[0].Saving), best.title)
		}
		r.tiles[2].set(fmt.Sprint(n), detail)
	} else {
		r.tiles[0].set("—", "Your system's resolvers were not measured")
		r.tiles[2].set("—", "Nothing to compare with")
	}
	best := v.rows[0]
	r.tiles[1].set(msText(best.res.Cached.Mean), best.title+" · cached lookups")
	detail := "all answered"
	if n := v.unusable(); n > 0 {
		detail = fmt.Sprintf("%d could not be measured", n)
	}
	if v.live {
		detail = "run in progress"
	}
	r.tiles[3].set(fmt.Sprintf("%d of %d", v.measured, len(v.rows)), detail)
}

func (r *resultsView) chartData() chartData {
	kind, kinds := r.kind()
	var order func([]*resolverRow) []*resolverRow
	if r.v.live {
		order = r.stableOrder
	}
	d := buildChartData(r.v, kind, kinds, order)
	d.fullScale = r.full.Checked
	return d
}

// buildChartData lays out v for the chart: rows ranked by kind, each
// drawing kinds, optionally reordered by order.
func buildChartData(v *view, kind bench.Kind, kinds []bench.Kind, order func([]*resolverRow) []*resolverRow) chartData {
	rows := v.ranked(kind)
	rank := make(map[*resolverRow]int, len(rows))
	for i, row := range rows {
		rank[row] = i + 1
	}
	if order != nil {
		rows = order(rows)
	}
	d := chartData{kinds: kinds, valueKind: kind}
	for _, row := range rows {
		cr := chartRow{
			key:      row.key,
			rank:     row.rank,
			title:    row.title,
			subtitle: row.subtitle,
			system:   row.res.Resolver.System,
			answered: row.res.Reliability(),
		}
		if kind != bench.Cached {
			cr.rank = rank[row]
		}
		for _, k := range bench.Kinds {
			t := row.res.Timing(k)
			cr.mean[k], cr.ci[k], cr.n[k] = t.Mean, t.CI95, t.N
		}
		switch st := row.res.Status; {
		case st.Sidelined:
			cr.note = "Stopped answering and was sidelined"
		case st.Redirects.Any():
			cr.note = "Redirects lookups of nonexistent domains"
		}
		d.rows = append(d.rows, cr)
	}
	return d
}

// stableOrder keeps rows in the order last shown for a while, so a live
// chart does not reshuffle on every update.
func (r *resultsView) stableOrder(rows []*resolverRow) []*resolverRow {
	if r.order == nil || time.Since(r.sorted) >= liveResort {
		r.order = r.order[:0]
		for _, row := range rows {
			r.order = append(r.order, row.key)
		}
		r.sorted = time.Now()
		return rows
	}
	pos := make(map[string]int, len(r.order))
	for i, k := range r.order {
		pos[k] = i
	}
	out := slices.Clone(rows)
	slices.SortStableFunc(out, func(a, b *resolverRow) int {
		pa, oka := pos[a.key]
		pb, okb := pos[b.key]
		switch {
		case oka && okb:
			return pa - pb
		case oka:
			return -1
		case okb:
			return 1
		}
		return 0
	})
	return out
}

// emptyState explains the app before the first run, and what is
// happening before the first results arrive.
type emptyState struct {
	root        fyne.CanvasObject
	title       *widget.Label
	body        *secondaryText
	run         *widget.Button
	activity    *widget.Activity
	activityBox *fyne.Container
	spinning    bool
}

func newEmptyState(onRun func()) *emptyState {
	e := &emptyState{
		title:    heading(""),
		body:     newSecondaryText("", theme.SizeNameText),
		run:      widget.NewButtonWithIcon("Run benchmark", theme.MediaPlayIcon(), onRun),
		activity: widget.NewActivity(),
	}
	e.title.Alignment = fyne.TextAlignCenter
	e.body.Wrapping = fyne.TextWrapWord
	e.body.seg.Style.Alignment = fyne.TextAlignCenter
	e.run.Importance = widget.HighImportance
	e.activityBox = container.NewCenter(e.activity)
	content := container.NewVBox(e.activityBox, e.title, e.body, container.NewCenter(e.run))
	e.root = container.NewCenter(container.NewGridWrap(fyne.NewSize(520, 220), content))
	e.set(nil)
	return e
}

func (e *emptyState) stop() {
	if e.spinning {
		e.activity.Stop()
		e.spinning = false
	}
}

func (e *emptyState) set(v *view) {
	if v != nil && v.live {
		e.title.SetText("Checking resolvers…")
		e.body.SetText("Querymark first checks that each resolver answers, and how it handles nonexistent names, private addresses and DNSSEC. Then it warms their caches and starts timing. Bars appear here as soon as timings arrive.")
		e.run.Hide()
		e.activityBox.Show()
		if !e.spinning {
			e.activity.Start()
			e.spinning = true
		}
		return
	}
	e.stop()
	e.activityBox.Hide()
	e.run.Show()
	if v != nil {
		e.title.SetText("No resolver could be measured")
		e.body.SetText("None of the resolvers answered. Check the Internet connection, or the Table tab for each resolver's error, then run the benchmark again.")
		return
	}
	e.title.SetText("Find the fastest DNS for this computer")
	e.body.SetText("Querymark times your current DNS resolver against public alternatives over IPv4, IPv6, DNS over TLS, HTTPS and QUIC, then tells you whether switching would make browsing faster.")
}
