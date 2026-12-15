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

// The Benchmark workspace's sub-views.
const (
	subChart = iota
	subTable
	subFindings
)

// liveResort is how often the chart re-sorts during a run. Re-sorting on
// every update would make rows jump about under the pointer.
const liveResort = 2 * time.Second

// Strip and toolbar heights.
const (
	stripH   = 46
	toolbarH = 42
)

// kindModes are the chart's lookup filters: every kind, or one of them.
var kindModes = []string{"All", "Cached", "Uncached", ".com"}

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

// benchmarkView is the Benchmark workspace: a verdict strip over a
// toolbar, then the chart, table or findings with the resolver inspector
// alongside.
type benchmarkView struct {
	root fyne.CanvasObject
	v    *view

	selected string // the inspected resolver's key
	picked   bool   // the user chose selected; otherwise it follows the run
	count    int    // resolvers selected for the next run
	running  bool
	phase    progress

	strip                    *fyne.Container
	accent                   *themedRect
	headline                 *widget.Label
	readouts                 *fyne.Container
	yours, fastest, measured *themedText
	progress                 *thinProgress

	body, toolbar, chartTools *fyne.Container
	modes, kinds              *segmented
	full                      *widget.Check
	legend                    fyne.CanvasObject
	search                    *widget.Entry
	searchBox                 *fyne.Container
	inspectBtn                *widget.Button

	chartPane, findingsPane, side *fyne.Container
	chart                         *barChart
	table                         *tableView
	findings                      *findingsView
	inspector                     *resolverInspector
	empty                         *emptyState

	mode, kind    int // sub-view, and index into kindModes
	query         string
	showInspector bool
	dirty         [3]bool // sub-views that have not seen the latest run

	order  []string // row keys in the order last shown, during a run
	sorted time.Time
}

func newBenchmarkView(onRun func()) *benchmarkView {
	b := &benchmarkView{
		accent:        newThemedRect(colorTextMuted, "", 0),
		headline:      widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		progress:      newThinProgress(),
		chart:         newBarChart(true),
		table:         newTableView(),
		findings:      newFindingsView(),
		inspector:     newResolverInspector(),
		empty:         newEmptyState(onRun),
		legend:        legend(bench.Kinds),
		showInspector: true,
	}
	b.headline.Truncation = fyne.TextTruncateEllipsis
	b.chart.onSelect = b.selectResolver
	b.table.onSelect = b.selectResolver

	// The verdict strip, with its accent on the left and the progress line
	// along its bottom edge.
	b.accent.min = fyne.NewSize(accentW, 0)
	yours, yoursValue := readout("YOUR DNS")
	fastest, fastestValue := readout("FASTEST")
	measured, measuredValue := readout("MEASURED")
	b.yours, b.fastest, b.measured = yoursValue, fastestValue, measuredValue
	b.readouts = container.New(layout.NewCustomPaddedHBoxLayout(20), yours, fastest, measured)
	stripBg := newThemedRect(colorRail, "", 0)
	stripBg.min = fyne.NewSize(0, stripH)
	b.strip = container.NewStack(
		stripBg,
		container.NewBorder(nil, nil, b.accent,
			container.New(layout.NewCustomPaddedLayout(0, 0, 0, 16), b.readouts),
			container.New(layout.NewCustomPaddedLayout(0, 0, 8, 12),
				container.NewVBox(layout.NewSpacer(), b.headline, layout.NewSpacer()))),
		container.NewBorder(nil, b.progress, nil, nil),
	)

	// The toolbar.
	b.modes = newSegmented([]string{"Chart", "Table", "Findings"}, b.setMode)
	b.kinds = newSegmented(kindModes, b.setKind)
	b.full = widget.NewCheck("Full scale", func(bool) { b.invalidate(subChart) })
	b.chartTools = container.NewHBox(
		container.New(layout.NewCustomPaddedLayout(8, 8, 6, 6), newHairline(true)),
		b.kinds, b.full)
	b.search = widget.NewEntry()
	b.search.SetPlaceHolder("Filter resolvers")
	b.search.ActionItem = widget.NewIcon(theme.SearchIcon())
	b.search.OnChanged = func(s string) {
		b.query = strings.ToLower(strings.TrimSpace(s))
		b.invalidate(subChart, subTable)
	}
	b.searchBox = container.NewCenter(container.New(fixedWidth(200), b.search))
	b.inspectBtn = widget.NewButtonWithIcon("Inspector", theme.VisibilityIcon(), b.toggleInspector)
	b.inspectBtn.Importance = widget.LowImportance
	b.toolbar = newBar(container.NewBorder(nil, nil,
		container.NewHBox(b.modes, b.chartTools),
		container.NewHBox(container.NewCenter(b.legend), b.searchBox, b.inspectBtn)))

	// The sub-views, the empty state, and the inspector beside them.
	b.chartPane = onFill(colorSurface, b.chart)
	b.findingsPane = onFill(colorSurface, b.findings.root)
	b.side = newFlushBorder(nil, nil, newHairline(true), nil, b.inspector.root)
	work := newFlushBorder(nil, nil, nil, b.side, b.chartPane, b.table.root, b.findingsPane, b.empty.root)
	b.body = newFlushBorder(b.toolbar, nil, nil, nil, work)
	b.root = newFlushBorder(flushVBox(b.strip, newHairline(false)), nil, nil, nil, b.body)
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
	b.inspector.close()
	b.findings.close()
	b.empty.stop()
}

// setCount tells the ready banner how many resolvers the next run tests.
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

func (b *benchmarkView) setProgress(p progress) {
	b.phase = p
	b.progress.set(p.frac)
	b.refreshStrip()
}

func (b *benchmarkView) refreshStrip() {
	t := toneNeutral
	switch {
	case b.running:
		b.headline.SetText(b.phase.String())
		t = toneAccent
	case b.v == nil:
		b.headline.SetText(fmt.Sprintf("Ready to benchmark · %d %s selected", b.count, plural(b.count, "resolver", "resolvers")))
	default:
		text, sev := b.v.verdictSummary()
		b.headline.SetText(text)
		t = severityTone(sev)
	}
	b.accent.setFill(t.color())

	v := b.v
	setVisible(b.readouts, v != nil)
	if v != nil {
		b.setReadouts(v)
	}
	b.strip.Refresh() // the readouts may have changed width
}

// setReadouts shows v's headline numbers in the strip.
func (b *benchmarkView) setReadouts(v *view) {
	b.yours.SetText("—")
	if base := v.baseline(); base != nil {
		b.yours.SetText(msText(base.res.Cached.Mean))
	}
	b.fastest.SetText("—")
	if v.measured > 0 {
		b.fastest.SetText(msText(v.rows[0].res.Cached.Mean))
	}
	b.measured.SetText(fmt.Sprintf("%d/%d", v.measured, len(v.rows)))
	b.measured.SetColor(theme.ColorNameForeground)
	if v.unusable() > 0 {
		b.measured.SetColor(toneWarn.color())
	}
}

// arrange shows the toolbar controls, panes and inspector that fit the
// sub-view and the run on show.
func (b *benchmarkView) arrange() {
	hasRun := b.v != nil
	chartMode := b.mode == subChart
	emptyChart := !hasRun || (chartMode && b.v.measured == 0)
	changed := false
	for _, s := range []struct {
		o  fyne.CanvasObject
		on bool
	}{
		{b.toolbar, hasRun},
		{b.chartTools, chartMode},
		{b.legend, chartMode && b.kind == 0},
		{b.searchBox, b.mode != subFindings},
		{b.inspectBtn, b.mode != subFindings},
		{b.empty.root, emptyChart},
		{b.chartPane, chartMode && !emptyChart},
		{b.table.root, hasRun && b.mode == subTable},
		{b.findingsPane, hasRun && b.mode == subFindings},
		{b.side, hasRun && b.showInspector && b.mode != subFindings},
	} {
		if setVisible(s.o, s.on) {
			changed = true
		}
	}
	if changed {
		b.body.Refresh()
	}
}

func (b *benchmarkView) setMode(i int) {
	b.mode = i
	b.refreshSubView()
	b.arrange()
}

func (b *benchmarkView) setKind(i int) {
	b.kind = i
	b.order = nil
	if i > 0 {
		b.inspector.setKind(bench.Kind(i - 1))
	}
	b.invalidate(subChart)
	b.arrange()
}

func (b *benchmarkView) toggleInspector() {
	b.showInspector = !b.showInspector
	b.inspectBtn.SetIcon(theme.VisibilityIcon())
	if !b.showInspector {
		b.inspectBtn.SetIcon(theme.VisibilityOffIcon())
	}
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
		// Full scale only matters while some bars are broken.
		if d.clips() || b.full.Checked {
			b.full.Enable()
		} else {
			b.full.Disable()
		}
		b.chart.SetData(d)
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
	e.activityBox = container.NewCenter(container.New(fixedWidth(32), e.activity))
	content := container.New(layout.NewCustomPaddedVBoxLayout(8),
		e.activityBox, e.title, e.body, container.NewCenter(e.run))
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
		e.body.SetText("None of the resolvers answered. Check the Internet connection, or the Table for each resolver's error, then run the benchmark again.")
		return
	}
	e.title.SetText("Find the fastest DNS for this computer")
	e.body.SetText("Querymark times your current DNS resolver against public alternatives over IPv4, IPv6, DNS over TLS, HTTPS and QUIC, then tells you whether switching would make browsing faster.")
}
