package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"os"
	"slices"
	"strconv"
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/analysis"
	"github.com/sinerova/querymark/internal/history"
	"github.com/sinerova/querymark/internal/report"
	"github.com/sinerova/querymark/internal/resolver"
	"github.com/sinerova/querymark/internal/stats"
)

// History workspace metrics.
const (
	historySplit = 0.32 // the saved runs' share of the width
	runListMinW  = 260
	runRowH      = 52
	deltaRowH    = 30
	deltaPadX    = 14
	verdictInset = 16 // between the change and verdict columns
)

// deltaWidths are the widths of the comparison's columns after the first,
// which takes the rest: protocol, run A, run B, change and verdict.
var deltaWidths = []float32{56, 84, 84, 92, 128}

// historyView is the History workspace: the saved runs beside a
// comparison of two of them.
type historyView struct {
	root     fyne.CanvasObject
	u        *ui
	dir      string
	entries  []history.Entry
	labels   []string          // unique dropdown labels aligned with entries
	best     map[string]string // runs' fastest resolver and time, by path, as read
	list     *widget.List
	selected int
	loaded   string // the path of the run on show in Benchmark, if saved
	running  bool
	open     *uiButton
	remove   *uiButton
	empty    *secondaryText

	strip                   *fyne.Container
	saved, matched, changed *kpi

	selA, selB *uiSelect
	lastA      string
	lastB      string
	summary    *secondaryText
	deltas     []analysis.Delta
	table      *widget.List
	docCache   map[string]*report.Document

	// The fastest resolvers are read off the UI goroutine, by a reader for
	// each generation of the list: reload starts a generation, stopping the
	// reader of the last, and closing the window stops it for good.
	loadGen int             // the generation of the list
	reader  *fastestReader  // this generation's, once a row asks
	asked   map[string]bool // runs asked of this generation's reader, not yet read
	reads   sync.WaitGroup  // the readers' goroutines, of every generation
	closed  bool
}

func newHistoryView(u *ui) *historyView {
	h := &historyView{
		u:        u,
		selected: -1,
		best:     make(map[string]string),
		summary:  newSecondaryText("", theme.SizeNameCaptionText),
		docCache: make(map[string]*report.Document),
		saved:    newKPI("Saved", 56),
		matched:  newKPI("Matched", 56),
		changed:  newKPI("Changed", 56),
	}
	h.dir, _ = history.Dir()
	h.summary.Truncation = fyne.TextTruncateEllipsis

	// The strip.
	h.strip = newSummaryStrip("History", "Every finished run is saved here. Compare two to see what changed.",
		kpiRow(h.saved, h.matched, h.changed))

	// The saved runs, with their actions docked below.
	h.list = widget.NewList(
		func() int { return len(h.entries) },
		func() fyne.CanvasObject { return newRunItem(h) },
		func(id widget.ListItemID, o fyne.CanvasObject) { o.(*runItem).show(id) },
	)
	h.list.HideSeparators = true
	h.list.OnSelected = func(id widget.ListItemID) {
		// The keyboard selects through the list; draw it as a click.
		h.list.Unselect(id)
		h.selectRun(id)
	}
	h.empty = caption("No saved runs yet. Every finished run is saved here automatically.")
	h.empty.seg.Style.Alignment = fyne.TextAlignCenter
	h.open = newButton("Load run", iconFolder, btnPrimary, h.openSelected)
	h.remove = newButton("Delete", iconDelete, btnGhost, h.deleteSelected)
	h.open.Disable()
	h.remove.Disable()
	actions := flushVBox(newHairline(false), padded(10, 10, 12, 12, hbox(6, h.open, h.remove)))
	runs := onFill(colorRail, newFlushBorder(nil, actions, nil, nil,
		container.NewThemeOverride(h.list, tightTheme{}),
		container.New(layout.NewCustomPaddedLayout(24, 0, 20, 20), container.NewVBox(h.empty))))

	// The comparison: two pickers and the verdict over the table.
	h.selA = newSelect(nil, h.onSelectA)
	h.selB = newSelect(nil, h.onSelectB)
	h.selA.PlaceHolder, h.selB.PlaceHolder = "Earlier run", "Later run"
	label := func(s string) fyne.CanvasObject {
		return container.NewCenter(newThemedText(s, colorTextSecondary, theme.SizeNameText, fyne.TextStyle{Bold: true}))
	}
	pickers := container.New(layout.NewGridLayoutWithColumns(2),
		container.NewBorder(nil, nil, label("Run A"), nil, h.selA.frame),
		container.NewBorder(nil, nil, padded(0, 0, 8, 0, label("Run B")), nil, h.selB.frame))
	pickerBg := newThemedRect(colorSurface, "", 0)
	pickerBg.min = fyne.NewSize(0, toolbarH)
	pickerBar := flushVBox(container.NewStack(pickerBg, padded(0, 0, deltaPadX, deltaPadX, container.New(vcenter{}, pickers))), newHairline(false))
	verdict := padded(4, 4, deltaPadX-6, deltaPadX, h.summary)
	trailing := fyne.TextAlignTrailing
	headings := padded(8, 8, deltaPadX, deltaPadX, container.New(columnsLayout(deltaWidths),
		columnHead("Resolver", fyne.TextAlignLeading), columnHead("Protocol", fyne.TextAlignLeading),
		columnHead("Run A ms", trailing), columnHead("Run B ms", trailing), columnHead("Change ms", trailing),
		padded(0, 0, verdictInset, 0, columnHead("Verdict", fyne.TextAlignLeading))))
	h.table = widget.NewList(
		func() int { return len(h.deltas) },
		func() fyne.CanvasObject { return newDeltaItem(h) },
		func(id widget.ListItemID, o fyne.CanvasObject) { o.(*deltaItem).show(id) },
	)
	h.table.HideSeparators = true
	compare := onFill(colorSurface, newFlushBorder(
		flushVBox(pickerBar, verdict, newHairline(false), headings, newHairline(false)),
		nil, nil, nil, container.NewThemeOverride(h.table, tightTheme{})))

	h.root = newFlushBorder(h.strip, nil, nil, nil,
		container.New(splitLayout{frac: historySplit, min: runListMinW}, runs, newHairline(true), compare))
	return h
}

func (h *historyView) setRunning(running bool) {
	h.running = running
	if running || h.selected < 0 {
		h.open.Disable()
	} else {
		h.open.Enable()
	}
}

// reload re-reads the saved runs.
func (h *historyView) reload() {
	entries, _ := history.List(h.dir)
	h.entries = entries
	// Keep the fastest resolvers already read for runs still saved; the
	// rest are read as their rows are drawn, in a new generation.
	best := make(map[string]string, len(entries))
	for _, e := range entries {
		if b, ok := h.best[e.Path]; ok {
			best[e.Path] = b
		}
	}
	h.best = best
	h.stopReading()
	h.loadGen++
	h.selected = -1
	h.list.Refresh()
	h.open.Disable()
	h.remove.Disable()
	h.u.setNavCount(pageHistory, len(entries))
	h.saved.set(strconv.Itoa(len(entries)), "", theme.ColorNameForeground)
	setVisible(h.empty, len(entries) == 0)

	labels := buildHistoryLabels(entries)
	h.labels = labels
	a, b := h.selA.Selected, h.selB.Selected
	h.selA.ClearSelected()
	h.selB.ClearSelected()
	if len(entries) < 2 {
		a, b = "", ""
		h.selA.Disable()
		h.selB.Disable()
	} else {
		h.selA.Enable()
		h.selB.Enable()
		if !slices.Contains(labels, a) || !slices.Contains(labels, b) || a == b {
			a, b = labels[1], labels[0]
		}
	}
	h.lastA, h.lastB = a, b
	h.selA.Selected, h.selB.Selected = a, b
	h.syncCompareOptions()
	h.compare()
}

// fastestIn reads a saved run's fastest resolver and its cached time, as
// "8.9 ms · Cloudflare", or "" when there is none. history.Entry names the
// resolver but not its time, so the run is decoded once more, skipping
// everything else.
func fastestIn(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var doc struct {
		Result struct {
			Results []struct {
				Resolver resolver.Resolver       `json:"resolver"`
				Cached   struct{ stats.Summary } `json:"cached"`
			} `json:"results"`
		} `json:"result"`
		Analysis struct {
			Ranking []int `json:"ranking"`
		} `json:"analysis"`
	}
	if json.NewDecoder(f).Decode(&doc) != nil || len(doc.Analysis.Ranking) == 0 {
		return ""
	}
	i := doc.Analysis.Ranking[0]
	if i < 0 || i >= len(doc.Result.Results) {
		return ""
	}
	r := doc.Result.Results[i]
	name := r.Resolver.Name
	if name == "" {
		name = r.Resolver.Spec()
	}
	return msText(r.Cached.Mean) + " · " + name
}

// fastestLabel is the fastest resolver and time of the saved run at path,
// or "" until it has been read. The first time a row asks, the run is
// queued for this generation's reader, off the UI goroutine, and the row
// is drawn again when the answer comes. A run that cannot be read is
// remembered as "", so it is tried only once.
func (h *historyView) fastestLabel(path string) string {
	if b, ok := h.best[path]; ok || h.closed || h.asked[path] {
		return b
	}
	if h.reader == nil {
		gen := h.loadGen
		h.reader = newFastestReader(&h.reads, func(path, label string) {
			toUI(func() { h.gotFastest(gen, path, label) })
		})
		h.asked = make(map[string]bool)
	}
	h.asked[path] = true
	h.reader.read(path)
	return ""
}

// gotFastest keeps the fastest resolver of the run at path, read for
// generation gen, and draws it, unless the list has moved on to another
// generation or the window has closed.
func (h *historyView) gotFastest(gen int, path, label string) {
	if h.closed || gen != h.loadGen {
		return
	}
	delete(h.asked, path)
	h.best[path] = label
	h.list.Refresh()
}

// stopReading stops this generation's reader, dropping the runs it has
// yet to read.
func (h *historyView) stopReading() {
	if h.reader != nil {
		h.reader.stop()
		h.reader, h.asked = nil, nil
	}
}

// close stops reading for good, as the window closes.
func (h *historyView) close() {
	h.closed = true
	h.stopReading()
}

// toUI hands f to the UI goroutine, as fyne.Do does. Fyne's test driver
// runs fyne.Do at once, on the calling goroutine, so the tests point this
// at a queue they run on their own goroutine.
var toUI = fyne.Do

// fastestReader reads the fastest resolvers of saved runs on a goroutine
// of its own, one run at a time, in the order asked, and hands each to got.
// The goroutine runs only while there are runs to read, and stops early
// once the reader is stopped.
type fastestReader struct {
	ctx    context.Context
	cancel context.CancelFunc
	got    func(path, label string)
	wg     *sync.WaitGroup // counts the goroutine while it runs

	mu      sync.Mutex
	queue   []string
	running bool
}

func newFastestReader(wg *sync.WaitGroup, got func(path, label string)) *fastestReader {
	ctx, cancel := context.WithCancel(context.Background())
	return &fastestReader{ctx: ctx, cancel: cancel, got: got, wg: wg}
}

// read queues the run at path, starting the goroutine if it is idle. It
// never blocks.
func (r *fastestReader) read(path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx.Err() != nil {
		return
	}
	r.queue = append(r.queue, path)
	if !r.running {
		r.running = true
		r.wg.Add(1)
		go r.run()
	}
}

// stop drops the runs still queued. A run being read is still handed to
// got, which must check whether it is still wanted.
func (r *fastestReader) stop() {
	r.cancel()
	r.mu.Lock()
	r.queue = nil
	r.mu.Unlock()
}

func (r *fastestReader) run() {
	defer r.wg.Done()
	for {
		r.mu.Lock()
		if len(r.queue) == 0 || r.ctx.Err() != nil {
			r.queue, r.running = nil, false
			r.mu.Unlock()
			return
		}
		path := r.queue[0]
		r.queue = r.queue[1:]
		r.mu.Unlock()
		r.got(path, fastestIn(path))
	}
}

func (h *historyView) onSelectA(selected string) {
	if selected != "" && selected == h.selB.Selected {
		h.selA.Selected = h.lastA
		h.selA.Refresh()
		return
	}
	h.lastA = selected
	h.syncCompareOptions()
	h.compare()
}

func (h *historyView) onSelectB(selected string) {
	if selected != "" && selected == h.selA.Selected {
		h.selB.Selected = h.lastB
		h.selB.Refresh()
		return
	}
	h.lastB = selected
	h.syncCompareOptions()
	h.compare()
}

// syncCompareOptions keeps each picker's options mutually exclusive with the
// other's selection so the same run cannot be chosen for both A and B.
func (h *historyView) syncCompareOptions() {
	if len(h.labels) < 2 {
		h.selA.SetOptions(nil)
		h.selB.SetOptions(nil)
		return
	}
	h.selA.SetOptions(excludeLabel(h.labels, h.selB.Selected))
	h.selB.SetOptions(excludeLabel(h.labels, h.selA.Selected))
}

func excludeLabel(labels []string, skip string) []string {
	out := make([]string, 0, len(labels))
	for _, l := range labels {
		if l != skip {
			out = append(out, l)
		}
	}
	return out
}

// buildHistoryLabels generates unique dropdown labels for entries, adding
// seconds (and the file ID if needed) whenever two runs share the same label.
func buildHistoryLabels(entries []history.Entry) []string {
	labels := make([]string, len(entries))
	counts := make(map[string]int, len(entries))
	for i, e := range entries {
		labels[i] = fmt.Sprintf("%s (%d measured)", runTitle(e.Started), e.Measured)
		counts[labels[i]]++
	}
	secCounts := make(map[string]int)
	for i, e := range entries {
		if counts[labels[i]] > 1 {
			labels[i] = fmt.Sprintf("%s (%d measured)", e.Started.Local().Format("Mon Jan 2 2006, 15:04:05"), e.Measured)
			secCounts[labels[i]]++
		}
	}
	for i, e := range entries {
		if secCounts[labels[i]] > 1 {
			labels[i] = fmt.Sprintf("%s [%s]", labels[i], e.ID)
		}
	}
	return labels
}

func (h *historyView) indexOf(label string) int {
	if label == "" {
		return -1
	}
	return slices.Index(h.labels, label)
}

func (h *historyView) loadDoc(path string) (*report.Document, error) {
	if doc, ok := h.docCache[path]; ok {
		return doc, nil
	}
	doc, err := history.Load(path)
	if err != nil {
		return nil, err
	}
	// Keep the cache bounded so memory does not grow unboundedly.
	if len(h.docCache) >= 8 {
		clear(h.docCache)
	}
	h.docCache[path] = doc
	return doc, nil
}

// changedInk is the color of the Changed figure: good news if every
// resolver that changed got faster, a warning if every one got slower,
// muted if none changed, and plain when some did each.
func changedInk(faster, slower int) fyne.ThemeColorName {
	switch {
	case faster > 0 && slower == 0:
		return toneGood.ink()
	case slower > 0 && faster == 0:
		return toneWarn.ink()
	case faster == 0 && slower == 0:
		return colorTextMuted
	}
	return theme.ColorNameForeground
}

// setChanged shows how many resolvers changed, faster and slower, in the
// Changed figure.
func (h *historyView) setChanged(faster, slower int) {
	h.changed.set(strconv.Itoa(faster+slower), fmt.Sprintf("%d faster · %d slower", faster, slower), changedInk(faster, slower))
}

// compare compares the two chosen runs.
func (h *historyView) compare() {
	ia, ib := h.indexOf(h.selA.Selected), h.indexOf(h.selB.Selected)
	h.deltas = nil
	h.matched.set("—", "", colorTextMuted)
	h.changed.set("—", "", colorTextMuted)
	switch {
	case len(h.entries) < 2:
		h.summary.SetText("Compare runs taken at different times, or on different networks, once there are two saved runs.")
	case ia < 0 || ib < 0:
		h.summary.SetText("Choose two runs.")
	case ia == ib:
		h.summary.SetText("Choose two different runs.")
	default:
		a, errA := h.loadDoc(h.entries[ia].Path)
		b, errB := h.loadDoc(h.entries[ib].Path)
		if errA != nil || errB != nil {
			h.summary.SetText("One of these runs could not be read.")
			break
		}
		h.deltas = analysis.Compare(a.Result, b.Result)
		both, faster, slower := 0, 0, 0
		for _, d := range h.deltas {
			if d.InA && d.InB {
				both++
				if d.Significant {
					if d.Change < 0 {
						faster++
					} else {
						slower++
					}
				}
			}
		}
		h.matched.set(strconv.Itoa(both), "", theme.ColorNameForeground)
		h.setChanged(faster, slower)
		h.summary.SetText(fmt.Sprintf("Mean cached lookups, matched by resolver: of %d in both runs, %d clearly faster in run B and %d slower (95%% confidence)",
			both, faster, slower))
	}
	h.table.Refresh()
	h.strip.Refresh() // the figures may have changed width
}

// deltaVerdict says how a resolver changed from run A to run B, and its
// tone: a significant speed-up is good, a slow-down worth a look.
func deltaVerdict(d analysis.Delta) (string, tone) {
	switch {
	case !d.InA:
		return "Only in run B", toneNeutral
	case !d.InB:
		return "Only in run A", toneNeutral
	case d.Significant && d.Change < 0:
		return "Faster", toneGood
	case d.Significant:
		return "Slower", toneWarn
	}
	return "About the same", toneNeutral
}

// deltaNumbers formats a delta's run A, run B and change columns.
func deltaNumbers(d analysis.Delta) (a, b, change string) {
	a, b, change = "—", "—", "—"
	if d.InA {
		a = fmt.Sprintf("%.1f", d.A)
	}
	if d.InB {
		b = fmt.Sprintf("%.1f", d.B)
	}
	if d.InA && d.InB {
		switch {
		case d.Change < -0.05:
			change = fmt.Sprintf("−%.1f", -d.Change)
		case d.Change > 0.05:
			change = fmt.Sprintf("+%.1f", d.Change)
		default:
			change = "±0.0"
		}
	}
	return a, b, change
}

// selectRun selects saved run i for the actions below the list.
func (h *historyView) selectRun(i int) {
	if i < 0 || i >= len(h.entries) || i == h.selected {
		return
	}
	h.selected = i
	if !h.running {
		h.open.Enable()
	}
	h.remove.Enable()
	h.list.Refresh()
}

// setLoaded marks the saved run at path as the one on show in Benchmark;
// an empty path marks none, as for a run in progress.
func (h *historyView) setLoaded(path string) {
	if h.loaded != path {
		h.loaded = path
		h.list.Refresh()
	}
}

// show opens saved run e in Benchmark.
func (h *historyView) show(e history.Entry) error {
	doc, err := h.loadDoc(e.Path)
	if err != nil {
		return err
	}
	h.u.showDoc(doc, false)
	h.setLoaded(e.Path)
	return nil
}

// showLatest opens the newest saved run, reporting whether there was one.
func (h *historyView) showLatest() bool {
	return len(h.entries) > 0 && h.show(h.entries[0]) == nil
}

func (h *historyView) openSelected() {
	if h.running || h.u.cancel != nil || h.selected < 0 || h.selected >= len(h.entries) {
		return
	}
	if err := h.show(h.entries[h.selected]); err != nil {
		dialog.ShowError(err, h.u.win)
		return
	}
	h.u.showPage(pageChart)
}

func (h *historyView) deleteSelected() {
	if h.selected < 0 || h.selected >= len(h.entries) {
		return
	}
	e := h.entries[h.selected]
	dialog.ShowConfirm("Delete saved run?",
		fmt.Sprintf("The run of %s will be deleted from this computer.", runTitle(e.Started)),
		func(ok bool) {
			if !ok {
				return
			}
			delete(h.docCache, e.Path)
			delete(h.best, e.Path)
			if err := os.Remove(e.Path); err != nil {
				dialog.ShowError(err, h.u.win)
			}
			h.reload()
		}, h.u.win)
}

// splitLayout lays out a pane, a divider and another pane side by side,
// the first taking frac of the width but no less than min.
type splitLayout struct {
	frac, min float32
}

func (l splitLayout) MinSize(objs []fyne.CanvasObject) fyne.Size {
	w, h := float32(0), float32(0)
	for i, o := range objs {
		m := o.MinSize()
		if i == 0 {
			m.Width = max(m.Width, l.min)
		}
		w, h = w+m.Width, max(h, m.Height)
	}
	return fyne.NewSize(w, h)
}

func (l splitLayout) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	left, divider, right := objs[0], objs[1], objs[2]
	lw := max(size.Width*l.frac, l.min)
	dw := divider.MinSize().Width
	left.Move(fyne.NewPos(0, 0))
	left.Resize(fyne.NewSize(lw, size.Height))
	divider.Move(fyne.NewPos(lw, 0))
	divider.Resize(fyne.NewSize(dw, size.Height))
	right.Move(fyne.NewPos(lw+dw, 0))
	right.Resize(fyne.NewSize(max(size.Width-lw-dw, 0), size.Height))
}

// runItem is one saved run in the list: when it started, its fastest
// resolver and how many were measured. The run on show is marked with a
// pill.
type runItem struct {
	widget.BaseWidget
	h       *historyView
	id      int
	hovered bool
}

var (
	_ fyne.Tappable       = (*runItem)(nil)
	_ fyne.DoubleTappable = (*runItem)(nil)
	_ desktop.Hoverable   = (*runItem)(nil)
)

func newRunItem(h *historyView) *runItem {
	it := &runItem{h: h}
	it.ExtendBaseWidget(it)
	return it
}

func (it *runItem) show(id int) {
	it.id = id
	it.Refresh()
}

func (it *runItem) Tapped(*fyne.PointEvent) { it.h.selectRun(it.id) }

// DoubleTapped loads the run.
func (it *runItem) DoubleTapped(*fyne.PointEvent) {
	it.h.selectRun(it.id)
	it.h.openSelected()
}

func (it *runItem) MouseIn(*desktop.MouseEvent)    { it.setHovered(true) }
func (it *runItem) MouseMoved(*desktop.MouseEvent) {}
func (it *runItem) MouseOut()                      { it.setHovered(false) }

func (it *runItem) setHovered(on bool) {
	if it.hovered != on {
		it.hovered = on
		it.Refresh()
	}
}

func (it *runItem) CreateRenderer() fyne.WidgetRenderer {
	r := &runItemRenderer{
		it:       it,
		bg:       canvas.NewRectangle(color.Transparent),
		rule:     canvas.NewRectangle(color.Transparent),
		title:    canvas.NewText("", color.Transparent),
		best:     canvas.NewText("", color.Transparent),
		measured: canvas.NewText("", color.Transparent),
		pillBg:   canvas.NewRectangle(color.Transparent),
		pillText: canvas.NewText("On show", color.Transparent),
	}
	r.measured.Alignment = fyne.TextAlignTrailing
	r.objects = []fyne.CanvasObject{r.bg, r.rule, r.title, r.pillBg, r.pillText, r.best, r.measured}
	return r
}

type runItemRenderer struct {
	it                    *runItem
	bg, rule, pillBg      *canvas.Rectangle
	title, best, measured *canvas.Text
	pillText              *canvas.Text
	objects               []fyne.CanvasObject
	fitTitle, fitBest     fitKey
}

func (r *runItemRenderer) MinSize() fyne.Size           { return fyne.NewSize(0, runRowH) }
func (r *runItemRenderer) Objects() []fyne.CanvasObject { return r.objects }
func (r *runItemRenderer) Destroy()                     {}
func (r *runItemRenderer) Refresh() {
	r.Layout(r.it.Size())
	canvas.Refresh(r.it)
}

func (r *runItemRenderer) Layout(size fyne.Size) {
	it, h := r.it, r.it.h
	if it.id < 0 || it.id >= len(h.entries) {
		return
	}
	th := it.Theme()
	e := h.entries[it.id]
	loaded := e.Path == h.loaded
	switch {
	case it.id == h.selected:
		r.bg.FillColor = themeColor(th, theme.ColorNameSelection)
	case it.hovered:
		r.bg.FillColor = themeColor(th, colorHover)
	default:
		r.bg.FillColor = color.Transparent
	}
	r.bg.Resize(size)
	r.rule.FillColor = themeColor(th, colorBorder)
	r.rule.Move(fyne.NewPos(0, size.Height-1))
	r.rule.Resize(fyne.NewSize(size.Width, 1))

	const padX = 16
	textSize, small := th.Size(theme.SizeNameText), th.Size(theme.SizeNameCaptionText)
	r.measured.Text = fmt.Sprintf("%d/%d measured", e.Measured, e.Tested)
	r.measured.TextSize, r.measured.Color = small, themeColor(th, colorTextMuted)
	ms := r.measured.MinSize()

	r.title.TextSize, r.title.Color = textSize, themeColor(th, theme.ColorNameForeground)
	r.title.TextStyle.Bold = loaded
	r.pillBg.Hidden, r.pillText.Hidden = !loaded, !loaded
	pillW := float32(0)
	if loaded {
		stylePill(th, r.pillBg, r.pillText, toneAccent)
		pillW = pillSize(r.pillText).Width + 8
	}
	titleH := r.title.MinSize().Height
	bestH := fyne.MeasureText("0", small, r.best.TextStyle).Height
	top := (size.Height - titleH - bestH - 2) / 2
	fit(r.title, &r.fitTitle, runTitle(e.Started), max(size.Width-2*padX-pillW, 0))
	ts := r.title.MinSize()
	r.title.Move(fyne.NewPos(padX, top))
	r.title.Resize(ts)
	if loaded {
		placePill(r.pillBg, r.pillText, padX+ts.Width+8, top+titleH/2)
	}

	r.best.TextSize, r.best.Color = small, themeColor(th, colorTextSecondary)
	fit(r.best, &r.fitBest, h.fastestLabel(e.Path), max(size.Width-2*padX-ms.Width-12, 0))
	r.best.Move(fyne.NewPos(padX, top+titleH+2))
	r.best.Resize(r.best.MinSize())
	r.measured.Move(fyne.NewPos(size.Width-padX-ms.Width, top+titleH+2))
	r.measured.Resize(ms)
}

// deltaItem is one row of the comparison: a resolver, its cached mean in
// each run, the change and its verdict.
type deltaItem struct {
	widget.BaseWidget
	h  *historyView
	id int
}

func newDeltaItem(h *historyView) *deltaItem {
	it := &deltaItem{h: h}
	it.ExtendBaseWidget(it)
	return it
}

func (it *deltaItem) show(id int) {
	it.id = id
	it.Refresh()
}

func (it *deltaItem) CreateRenderer() fyne.WidgetRenderer {
	r := &deltaItemRenderer{it: it, rule: canvas.NewRectangle(color.Transparent)}
	for i := range r.cells {
		r.cells[i] = canvas.NewText("", color.Transparent)
		r.cells[i].TextStyle.Monospace = i >= 2 && i <= 4
	}
	r.spec = canvas.NewText("", color.Transparent)
	r.spec.TextStyle.Monospace = true
	for _, i := range []int{2, 3, 4} {
		r.cells[i].Alignment = fyne.TextAlignTrailing
	}
	r.objects = append([]fyne.CanvasObject{r.rule, r.spec}, r.cells[0], r.cells[1], r.cells[2], r.cells[3], r.cells[4], r.cells[5])
	return r
}

type deltaItemRenderer struct {
	it      *deltaItem
	rule    *canvas.Rectangle
	cells   [6]*canvas.Text // name, protocol, run A, run B, change, verdict
	spec    *canvas.Text    // the address, after the name
	objects []fyne.CanvasObject
	fits    [3]fitKey // name, spec, protocol
}

func (r *deltaItemRenderer) MinSize() fyne.Size           { return fyne.NewSize(0, deltaRowH) }
func (r *deltaItemRenderer) Objects() []fyne.CanvasObject { return r.objects }
func (r *deltaItemRenderer) Destroy()                     {}
func (r *deltaItemRenderer) Refresh() {
	r.Layout(r.it.Size())
	canvas.Refresh(r.it)
}

func (r *deltaItemRenderer) Layout(size fyne.Size) {
	it, h := r.it, r.it.h
	if it.id < 0 || it.id >= len(h.deltas) {
		return
	}
	th := it.Theme()
	d := h.deltas[it.id]
	r.rule.FillColor = themeColor(th, colorBorder)
	r.rule.Move(fyne.NewPos(0, size.Height-1))
	r.rule.Resize(fyne.NewSize(size.Width, 1))

	verdict, t := deltaVerdict(d)
	a, b, change := deltaNumbers(d)
	ink := themeColor(th, theme.ColorNameForeground)
	muted := themeColor(th, colorTextMuted)
	toned := muted
	if t != toneNeutral {
		toned = themeColor(th, t.ink())
	}
	colors := [6]color.Color{ink, themeColor(th, colorTextSecondary), ink, ink, toned, toned}
	texts := [6]string{d.Name, d.Protocol.Label(), a, b, change, verdict}
	if d.Name == "" {
		texts[0] = d.Spec
	}

	// The columns from the right, as columnsLayout lays out the headings.
	inner := size.Width - 2*deltaPadX
	x := deltaPadX + inner
	edges := [7]float32{}
	edges[6] = x
	for i := len(deltaWidths) - 1; i >= 0; i-- {
		x -= deltaWidths[i]
		edges[i+1] = x
	}
	edges[0] = deltaPadX
	textSize := th.Size(theme.SizeNameText)
	for i, c := range r.cells {
		c.TextSize, c.Color = textSize, colors[i]
		x0, w := edges[i], edges[i+1]-edges[i]
		if i == 5 {
			x0, w = x0+verdictInset, w-verdictInset
		}
		if i == 0 || i == 1 {
			w -= 8
			fit(c, &r.fits[i*2], texts[i], max(w, 0))
		} else {
			c.Text = texts[i]
		}
		ch := c.MinSize().Height
		c.Move(fyne.NewPos(x0, (size.Height-ch)/2))
		c.Resize(fyne.NewSize(w, ch))
	}

	// The address follows a named resolver, as far as it fits.
	name := r.cells[0]
	r.spec.Hidden = d.Name == ""
	r.spec.TextSize, r.spec.Color = th.Size(theme.SizeNameCaptionText), muted
	nameW := name.MinSize().Width
	specX := edges[0] + nameW + 8
	fit(r.spec, &r.fits[1], displayAddress(d.Spec), max(edges[1]-8-specX, 0))
	sh := r.spec.MinSize().Height
	r.spec.Move(fyne.NewPos(specX, (size.Height-sh)/2))
	r.spec.Resize(r.spec.MinSize())
}
