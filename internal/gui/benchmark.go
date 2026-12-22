package gui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/bench"
)

// The Benchmark workspace's sub-views, one per page.
const (
	subChart    = pageChart
	subTable    = pageTable
	subFindings = pageFindings
)

// liveResort is how often the chart re-sorts during a run. Re-sorting on
// every update would make rows jump about under the pointer.
const liveResort = 2 * time.Second

// kindModes are the chart's lookup filters: every kind, or one of them.
var kindModes = []string{"All", "Cached", "Uncached", ".com"}

// The chart footer's notes on how to read the marks.
const (
	noteDots  = "Dots: mean · span: cached to .com"
	noteRange = "Capsule: min–p95 · dot: mean · tick: median"
)

// progress is a running benchmark's state, for the status displays.
type progress struct {
	step   int     // 1 to 3; 0 when stopping
	label  string  // what the step does
	detail string  // how far it has got, if known
	frac   float64 // 0 to 1; negative when unknown
}

// String is the full status: "Phase 3/3 · Measuring · 64% · ~14s left".
func (p progress) String() string {
	if p.step == 0 {
		return p.label
	}
	s := fmt.Sprintf("Phase %d/3 · %s", p.step, p.label)
	if p.detail != "" {
		s += " · " + p.detail
	}
	return s
}

// short is the status in a few characters: "Phase 3/3 · 64%".
func (p progress) short() string {
	if p.step == 0 {
		return p.label
	}
	return fmt.Sprintf("Phase %d/3 · %.0f%%", p.step, max(p.frac, 0)*100)
}

// benchmarkView is the Benchmark workspace: a verdict strip with the
// run's key figures over a toolbar, then the chart, table or findings,
// with the resolver inspector alongside the chart and table.
type benchmarkView struct {
	root fyne.CanvasObject
	v    *view

	selected string // the inspected resolver's key
	picked   bool   // the user chose selected; otherwise it follows the run
	count    int    // resolvers selected for the next run
	running  bool
	phase    progress

	// The verdict strip.
	strip                            *fyne.Container
	dot                              *themedRect
	eyebrow, headline                *themedText
	kpis                             *fyne.Container
	yours, fastest, saving, measured *kpi
	progress                         *thinProgress

	// The toolbar.
	body, work, toolbar   *fyne.Container
	chartTools, tableHint fyne.CanvasObject
	kinds                 *segmented
	full                  *uiCheck
	search                *uiInput
	inspectBtn            *uiButton

	// The chart's footer: its legend and how to read the marks.
	footer      *fyne.Container
	legendAll   fyne.CanvasObject
	legendOne   fyne.CanvasObject
	legendKey   *chartKey
	legendLabel *themedText
	legendBase  fyne.CanvasObject // the key to the line at the user's own resolver
	legendNote  *themedText

	chartPane, side *fyne.Container
	findingsPane    fyne.CanvasObject
	chart           *barChart
	table           *tableView
	findings        *findingsView
	inspector       *resolverInspector
	empty           *emptyState

	mode, kind    int // sub-view, and index into kindModes
	query         string
	showInspector bool
	dirty         [3]bool // sub-views that have not seen the latest run

	order  []string // row keys in the order last shown, during a run
	sorted time.Time
}

func newBenchmarkView(onRun func()) *benchmarkView {
	b := &benchmarkView{
		dot:           newDot(toneNeutral),
		eyebrow:       newThemedText("", colorTextSecondary, theme.SizeNameCaptionText, fyne.TextStyle{}).truncating(),
		headline:      newThemedText("", theme.ColorNameForeground, sizeNameHeadline, fyne.TextStyle{Bold: true}).truncating(),
		yours:         newKPI("Your DNS", 76),
		fastest:       newKPI("Fastest", 76),
		saving:        newKPI("Saving", 76),
		measured:      newKPI("Measured", 64),
		progress:      newThinProgress(),
		chart:         newBarChart(true),
		table:         newTableView(),
		findings:      newFindingsView(),
		inspector:     newResolverInspector(),
		empty:         newEmptyState(onRun),
		showInspector: true,
	}
	b.chart.onSelect = b.selectResolver
	b.table.onSelect = b.selectResolver

	// The verdict strip: a status line over the verdict on the left, the
	// key figures on the right, and the progress line along the bottom.
	b.kpis = kpiRow(b.yours, b.fastest, b.saving, b.measured)
	status := container.NewBorder(nil, nil, padded(0, 0, 0, 3, b.dot), nil, b.eyebrow)
	lead := container.New(vcenter{}, container.New(layout.NewCustomPaddedVBoxLayout(2), status, b.headline))
	stripBg := newThemedRect(colorRail, "", 0)
	stripBg.min = fyne.NewSize(0, stripH)
	b.strip = flushVBox(
		container.NewStack(
			stripBg,
			padded(0, 0, 16, 2, container.NewBorder(nil, nil, nil, b.kpis, lead)),
			container.NewBorder(nil, b.progress, nil, nil),
		),
		newHairline(false))

	// The toolbar: the chart's lookup filter, or a hint for the table, on
	// the left; the resolver filter and the inspector's switch on the right.
	b.kinds = newSegmented(kindModes, b.setKind)
	b.full = newCheck("Full scale", func(bool) { b.invalidate(subChart) })
	b.chartTools = hbox(14, b.kinds, b.full)
	b.tableHint = newThemedText("Click a column heading to sort · timings in ms", colorTextMuted, theme.SizeNameCaptionText, fyne.TextStyle{})
	b.search = newInput("Filter resolvers", iconSearch)
	b.search.OnChanged = func(s string) {
		b.query = strings.ToLower(strings.TrimSpace(s))
		b.invalidate(subChart, subTable)
	}
	b.inspectBtn = newButton("Inspector", iconInspector, btnGhost, b.toggleInspector)
	b.inspectBtn.SetToggled(true)
	b.toolbar = newBar(
		container.NewStack(b.chartTools, b.tableHint),
		hbox(8, container.New(fixedWidth(200), b.search), b.inspectBtn))

	// The chart, over its legend: a key to each kind's marks, or the
	// distribution of one, and to the line at the user's own resolver.
	b.legendAll = legend(bench.Kinds)
	b.legendKey = newChartKey(bench.Cached, true)
	b.legendLabel = newThemedText("", colorTextSecondary, theme.SizeNameCaptionText, fyne.TextStyle{})
	b.legendOne = hbox(6, container.NewCenter(b.legendKey), container.NewCenter(b.legendLabel))
	b.legendBase = legendItem(newBaselineKey(), "Your DNS")
	b.legendNote = newThemedText(noteDots, colorTextMuted, theme.SizeNameCaptionText, fyne.TextStyle{})
	footBg := newThemedRect(colorRail, "", 0)
	footBg.min = fyne.NewSize(0, footerH-1)
	keys := hbox(14, container.NewStack(b.legendAll, b.legendOne), b.legendBase)
	b.footer = flushVBox(newHairline(false), container.NewStack(footBg, padded(0, 0, 16, 16,
		container.NewBorder(nil, nil, container.NewCenter(keys), container.NewCenter(b.legendNote)))))
	b.chartPane = newFlushBorder(nil, b.footer, nil, nil, onFill(colorSurface, b.chart))

	// The sub-views, the empty state, and the inspector beside them.
	b.findingsPane = b.findings.root
	b.side = newFlushBorder(nil, nil, newHairline(true), nil, b.inspector.root)
	b.work = newFlushBorder(nil, nil, nil, b.side, b.chartPane, b.table.root, b.findingsPane, b.empty.root)
	b.body = newFlushBorder(b.toolbar, nil, nil, nil, b.work)
	b.root = newFlushBorder(b.strip, nil, nil, nil, b.body)
	b.legendOne.Hide()
	b.set(nil)
	return b
}

// set shows run v, or the state before any run when nil. Only the visible
// sub-view is brought up to date; the others catch up when shown.
func (b *benchmarkView) set(v *view) {
	prev := b.v
	if prev == nil || v == nil || !v.live || !prev.live {
		b.order = nil
	}
	b.v = v
	if v != nil && (!b.picked || v.row(b.selected) == nil) {
		b.selected, b.picked = defaultSelection(v), false
	}
	b.dirty[subChart], b.dirty[subTable] = true, true
	if v == nil || !v.live || prev == nil || !prev.live {
		b.dirty[subFindings] = true // the findings of a live run never change
	}
	b.refreshStrip()
	b.refreshSubView()
	b.table.selectKey(b.selected)
	b.chart.SetSelected(b.selected)
	b.inspector.show(v, b.selected)
	if v == nil || v.measured == 0 {
		b.empty.set(v)
	} else {
		b.empty.stop()
	}
	b.arrange()
}

// close stops the workspace's timers and animation, as the window closes.
func (b *benchmarkView) close() {
	b.inspector.copied.end()
	b.findings.copied.end()
	b.empty.stop()
}

// setCount tells the ready headline how many resolvers the next run tests.
func (b *benchmarkView) setCount(n int) {
	b.count = n
	b.refreshStrip()
}

func (b *benchmarkView) setRunning(on bool) {
	b.running = on
	if !on {
		b.progress.set(-1)
	}
	b.refreshStrip()
}

// setProgress shows how far the run has got, on the status and progress
// lines. The key figures change only with the run on show.
func (b *benchmarkView) setProgress(p progress) {
	b.phase = p
	b.progress.set(p.frac)
	b.refreshStatus()
}

// refreshStrip brings the verdict strip up to date: the status line and
// verdict, and the key figures of the run on show.
func (b *benchmarkView) refreshStrip() {
	b.refreshStatus()
	v := b.v
	// The status and verdict fit themselves to their space; only the
	// figures can change the strip's layout. Lay it out again only then,
	// as live runs update it many times a second.
	figures := b.kpis.MinSize()
	relayout := setVisible(b.kpis, v != nil)
	if v != nil {
		b.setKPIs(v)
		relayout = relayout || b.kpis.MinSize() != figures
	}
	if relayout {
		b.strip.Refresh()
	}
}

// refreshStatus brings the strip's status line and verdict up to date.
func (b *benchmarkView) refreshStatus() {
	v := b.v
	t := toneNeutral
	var status, verdict string
	switch {
	case b.running:
		t, status, verdict = toneAccent, b.phase.String(), liveHeadline(v)
	case v == nil:
		status = "No run yet" // the header names the shortcut
		verdict = fmt.Sprintf("Ready to benchmark · %d %s selected", b.count, plural(b.count, "resolver", "resolvers"))
	default:
		text, sev := v.verdictSummary()
		t, status, verdict = severityTone(sev), runStatus(v), text
	}
	b.dot.setFill(t.color())
	b.eyebrow.SetText(status)
	b.headline.SetText(verdict)
}

// liveHeadline is the verdict line while a run is in progress: what is
// being checked, or which resolver leads so far.
func liveHeadline(v *view) string {
	switch {
	case v == nil:
		return "Starting…"
	case v.measured == 0:
		return fmt.Sprintf("Checking %d %s…", len(v.rows), plural(len(v.rows), "resolver", "resolvers"))
	}
	best := v.rows[0]
	return fmt.Sprintf("%s leads at %s so far", best.title, msText(best.res.Cached.Mean))
}

// runStatus is the status line of a run on show: how it ended, its size
// and length, and when it ran.
func runStatus(v *view) string {
	res := v.doc.Result
	state := "Completed"
	switch {
	case v.live:
		state = "In progress"
	case res.Interrupted:
		state = "Stopped early"
	}
	parts := []string{state, fmt.Sprintf("%d %s", res.Settings.Rounds, plural(res.Settings.Rounds, "round", "rounds"))}
	if !res.Finished.IsZero() {
		parts = append(parts, durationText(res.Finished.Sub(res.Started)))
	}
	return strings.Join(append(parts, runTitle(res.Started)), " · ")
}

// setKPIs shows v's key figures: the user's own resolver's cached time,
// the fastest, the saving from switching, and how many were measured.
func (b *benchmarkView) setKPIs(v *view) {
	ms := func(k *kpi, r *resolverRow) {
		if r == nil || r.res.Cached.N == 0 {
			k.set("—", "", colorTextMuted)
			return
		}
		k.set(fmt.Sprintf("%.1f", r.res.Cached.Mean), "ms", theme.ColorNameForeground)
	}
	ms(b.yours, v.baseline())
	var best *resolverRow
	if v.measured > 0 {
		best = v.rows[0]
	}
	ms(b.fastest, best)
	b.saving.set("—", "", colorTextMuted)
	if faster := v.doc.Analysis.Faster; v.baseline() != nil && len(faster) > 0 {
		b.saving.set(fmt.Sprintf("%.1f", faster[0].Saving), "ms", toneGood.ink())
	}
	ink := theme.ColorNameForeground
	if v.unusable() > 0 {
		ink = toneWarn.ink()
	}
	b.measured.set(fmt.Sprintf("%d/%d", v.measured, len(v.rows)), "", ink)
}

// arrange shows the toolbar controls, panes and inspector that fit the
// sub-view and the run on show.
func (b *benchmarkView) arrange() {
	hasRun := b.v != nil
	emptyChart := !hasRun || (b.mode == subChart && b.v.measured == 0)
	changed := false
	for _, s := range []struct {
		o  fyne.CanvasObject
		on bool
	}{
		{b.toolbar, hasRun && b.mode != subFindings},
		{b.chartTools, b.mode == subChart},
		{b.tableHint, b.mode == subTable},
		{b.empty.root, emptyChart},
		{b.chartPane, b.mode == subChart && !emptyChart},
		{b.table.root, hasRun && b.mode == subTable},
		{b.findingsPane, hasRun && b.mode == subFindings},
		{b.side, hasRun && b.showInspector && b.mode != subFindings},
	} {
		if setVisible(s.o, s.on) {
			changed = true
		}
	}
	if changed {
		relayout(b.body)
		relayout(b.work)
	}
}

// setMode shows sub-view i: the chart, the table or the findings.
func (b *benchmarkView) setMode(i int) {
	b.mode = i
	b.refreshSubView()
	b.arrange()
}

// setKind filters the chart to lookup kind i of kindModes, and keys its
// legend to match.
func (b *benchmarkView) setKind(i int) {
	b.kind = i
	b.order = nil
	b.inspector.setMode(i)
	setVisible(b.legendAll, i == 0)
	setVisible(b.legendOne, i != 0)
	b.legendNote.SetText(noteDots)
	if i > 0 {
		k := bench.Kind(i - 1)
		b.legendKey.setKind(k)
		b.legendLabel.SetText(kindLabel(k) + " lookups")
		b.legendNote.SetText(noteRange)
	}
	b.invalidate(subChart)
	b.footer.Refresh() // the legend changed
}

func (b *benchmarkView) toggleInspector() {
	b.showInspector = !b.showInspector
	b.inspectBtn.SetToggled(b.showInspector)
	b.arrange()
}

// invalidate marks sub-views out of date, and refreshes the visible one.
func (b *benchmarkView) invalidate(subs ...int) {
	for _, s := range subs {
		b.dirty[s] = true
	}
	b.refreshSubView()
}

// refreshSubView brings the visible sub-view up to date.
func (b *benchmarkView) refreshSubView() {
	if b.v == nil || !b.dirty[b.mode] {
		return
	}
	b.dirty[b.mode] = false
	switch b.mode {
	case subChart:
		kind, kinds := b.chartKinds()
		d := buildChartData(b.v, kind, kinds, b.arrangeRows)
		d.fullScale = b.full.Checked
		// Full scale only matters while some marks are broken.
		if d.clips() || b.full.Checked {
			b.full.Enable()
		} else {
			b.full.Disable()
		}
		b.chart.SetData(d)
		if setVisible(b.legendBase, d.hasBaseline()) {
			b.footer.Refresh()
		}
	case subTable:
		b.table.set(b.v, b.query)
	case subFindings:
		b.findings.set(b.v)
	}
}

// chartKinds is the lookup kind the chart ranks by, and the kinds it
// draws.
func (b *benchmarkView) chartKinds() (bench.Kind, []bench.Kind) {
	if b.kind == 0 {
		return bench.Cached, bench.Kinds
	}
	k := bench.Kind(b.kind - 1)
	return k, []bench.Kind{k}
}

// defaultSelection is the resolver to inspect until the user picks one:
// their own, or else the fastest so far.
func defaultSelection(v *view) string {
	if base := v.baseline(); base != nil {
		return base.key
	}
	if v.measured > 0 {
		return v.rows[0].key
	}
	return ""
}

// selectResolver inspects the resolver with key, selecting it everywhere.
func (b *benchmarkView) selectResolver(key string) {
	b.picked = true
	if key == b.selected {
		return
	}
	b.selected = key
	b.chart.SetSelected(key)
	b.table.selectKey(key)
	b.inspector.show(b.v, key)
}

// arrangeRows filters the chart's ranked rows by the search query and,
// during a run, keeps them in a stable order.
func (b *benchmarkView) arrangeRows(rows []*resolverRow) []*resolverRow {
	if b.query != "" {
		rows = slices.DeleteFunc(rows, func(r *resolverRow) bool { return !r.matches(b.query) })
	}
	if b.v.live {
		rows = b.stableOrder(rows)
	}
	return rows
}

// stableOrder keeps rows in the order last shown for a while, so a live
// chart does not reshuffle on every update.
func (b *benchmarkView) stableOrder(rows []*resolverRow) []*resolverRow {
	if b.order == nil || time.Since(b.sorted) >= liveResort {
		b.order = b.order[:0]
		for _, row := range rows {
			b.order = append(b.order, row.key)
		}
		b.sorted = time.Now()
		return rows
	}
	pos := make(map[string]int, len(b.order))
	for i, k := range b.order {
		pos[k] = i
	}
	slices.SortStableFunc(rows, func(x, y *resolverRow) int {
		px, okx := pos[x.key]
		py, oky := pos[y.key]
		switch {
		case okx && oky:
			return px - py
		case okx:
			return -1
		case oky:
			return 1
		}
		return 0
	})
	return rows
}

// emptyState explains the app before the first run, and what is
// happening before the first timings arrive.
type emptyState struct {
	root        *fyne.Container
	title       *themedText
	body        *secondaryText
	run         *uiButton
	activity    *widget.Activity
	activityBox *fyne.Container
	spinning    bool
}

func newEmptyState(onRun func()) *emptyState {
	e := &emptyState{
		title:    title(""),
		body:     newSecondaryText("", theme.SizeNameText),
		run:      newButton("Run benchmark", iconPlay, btnPrimary, onRun),
		activity: widget.NewActivity(),
	}
	e.title.text.Alignment = fyne.TextAlignCenter
	e.body.Wrapping = fyne.TextWrapWord
	e.body.seg.Style.Alignment = fyne.TextAlignCenter
	e.activityBox = container.NewCenter(container.New(fixedWidth(32), e.activity))
	content := container.New(layout.NewCustomPaddedVBoxLayout(10),
		e.activityBox, e.title, e.body, spacer(2), container.NewCenter(e.run))
	e.root = onFill(colorSurface, container.NewCenter(container.New(fixedWidth(460), content)))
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
		e.body.SetText("Each resolver is checked for how it handles nonexistent names, private addresses and DNSSEC, then its cache is warmed. Timings appear here as soon as they arrive.")
		e.run.Hide()
		unfocus(e.run)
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
	switch {
	case v == nil:
		e.title.SetText("Find the fastest DNS for this computer")
		e.body.SetText("Querymark times your current DNS resolver against public alternatives over IPv4, IPv6, DNS over TLS, HTTPS and QUIC, then tells you whether switching would make browsing faster.")
	case v.doc.Result.Stopped():
		e.title.SetText("The run was stopped early")
		e.body.SetText("It had not measured any resolver yet. Run the benchmark again to see how they compare.")
	default:
		e.title.SetText("No resolver could be measured")
		e.body.SetText("None of the resolvers gave a usable answer. Check the Internet connection, or the Table for what went wrong with each, then run the benchmark again.")
	}
}
