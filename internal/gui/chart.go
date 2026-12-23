package gui

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/stats"
)

// Chart geometry, in device-independent pixels.
const (
	chartPadX     = 10 // left margin
	chartRankW    = 24 // rank column
	chartGap      = 14 // between the label, plot and value columns
	chartValueW   = 76 // value column
	chartPadRight = 16 // room for the overlay scroll bar
	chartRowH     = 40
	chartAxisH    = 26
	chartPadY     = 2
	chartKeepRows = 128 // rows' drawing objects kept for reuse, at least
	chartOverscan = 2   // extra rows laid out above and below the scroll viewport
)

// The marks. Showing every lookup kind, a row draws each kind's mean as a
// mark of its own shape and color, on a span from the fastest mean to the
// slowest. Showing a single kind, it draws the kind's distribution: a
// capsule from the fastest lookup to the 95th percentile, the 95%
// confidence interval as a core bar, the mean as a dot and the median as
// a tick. Marks past the scale are not drawn: their span or capsule is cut
// short of the plot's end, and a stub at the end stands for them.
const (
	markDot    = 8   // a solid dot: cached lookups' mean, or the one kind's
	markRing   = 8   // a hollow ring: uncached lookups' mean
	markSquare = 6.5 // a small rounded square: .com lookups' mean
	markHalo   = 14  // soft glow halo behind marks in dark mode
	ringStroke = 2   // the ring's line
	gradBarH   = 10  // translucent gradient bar height to primary mean
	spanH      = 2   // the color-blended span between a row's means
	capsuleH   = 6   // the spread, min to p95
	ciH        = 2.5 // the confidence interval's core bar
	medianW    = 1.5 // the median's tick
	medianH    = 12
	stubW      = 5  // the stub at the plot's end for marks past the scale
	stubGap    = 3  // the break before the stub
	stubLead   = 24 // the length of a span or capsule wholly past the scale
	dashLen    = 3  // the dashes of the line at the user's own resolver
	dashGap    = 3
)

// chartData is what the chart shows.
type chartData struct {
	rows []chartRow
	// kinds are drawn top to bottom in each row; each keeps its own color.
	// A single kind is drawn as a distribution.
	kinds []bench.Kind
	// valueKind is printed in the value column and orders the rows.
	valueKind bench.Kind
	// fullScale fits the scale to the slowest row. Otherwise the scale fits
	// most rows, and the few slow marks past it are drawn broken.
	fullScale bool
	// baselineVal is the user's own resolver's mean of valueKind, marked by
	// a dashed line down the rows; 0 when it has none.
	baselineVal float64

	// The scale, worked out once per data set.
	scaled          bool
	maxVal, scaleTo float64
}

// chartRow is one resolver in the chart.
type chartRow struct {
	key       string // stable identity, to keep the selection across updates
	rank      int
	title     string
	proto     string // the protocol, under the title, and a separator when the address follows
	address   string // after the protocol; empty when the title is the address
	system    bool
	t         [3]stats.Summary // per bench.Kind, in ms
	value     string           // valueKind's mean, formatted
	delta     string           // valueKind's difference from the user's DNS, "Sidelined", or ""
	deltaTone tone
}

// extent is how far a row's marks reach.
func (d *chartData) extent(r *chartRow) float64 {
	e := 0.0
	for _, k := range d.kinds {
		if t := &r.t[k]; t.N > 0 {
			e = math.Max(e, t.Mean)
			if len(d.kinds) == 1 {
				e = math.Max(e, t.P95)
			}
		}
	}
	return e
}

// ensureScale works out the scale. A long tail of slow resolvers would
// squeeze every other row into a sliver, so unless fullScale is set the
// scale fits three quarters of the rows with room to spare, and marks
// past it are drawn broken.
func (d *chartData) ensureScale() {
	if d.scaled {
		return
	}
	d.scaled = true
	extents := make([]float64, 0, len(d.rows))
	for i := range d.rows {
		e := d.extent(&d.rows[i])
		d.maxVal = math.Max(d.maxVal, e)
		extents = append(extents, e)
	}
	d.scaleTo = d.maxVal
	if d.fullScale || len(extents) < 8 || d.maxVal <= 0 {
		return
	}
	slices.Sort(extents)
	if target := extents[(len(extents)-1)*3/4] * 1.25; target > 0 && d.maxVal > target*1.4 {
		d.scaleTo = target
	}
}

// scale is the value the axis must reach.
func (d *chartData) scale() float64 {
	d.ensureScale()
	return d.scaleTo
}

// clips reports whether some marks run past the scale.
func (d *chartData) clips() bool { return d.scale() < d.max() }

// hasBaseline reports whether the chart marks the user's own resolver
// with a line: whether it was measured and its mean is on the scale.
func (d *chartData) hasBaseline() bool {
	return len(d.rows) > 0 && d.baselineVal > 0 && d.baselineVal <= d.scale()
}

// baselineX is where scale g puts the line at the user's own resolver, on
// a whole pixel so that the 1px line is crisp. ok is false when there is
// no line.
func (d *chartData) baselineX(g *chartGeom) (x float32, ok bool) {
	if !d.hasBaseline() {
		return 0, false
	}
	return float32(math.Round(float64(g.x(d.baselineVal)) - 0.5)), true
}

func (d *chartData) max() float64 {
	d.ensureScale()
	return d.maxVal
}

// buildChartData lays out v for the chart: rows ranked by kind, each
// drawing kinds. arrange, if set, may reorder or drop rows once they are
// ranked, so rank numbers never change with it.
func buildChartData(v *view, kind bench.Kind, kinds []bench.Kind, arrange func([]*resolverRow) []*resolverRow) chartData {
	rows := v.ranked(kind)
	rank := make(map[*resolverRow]int, len(rows))
	for i, row := range rows {
		rank[row] = i + 1
	}
	if arrange != nil {
		rows = arrange(rows)
	}
	base := v.baseline()
	d := chartData{kinds: kinds, valueKind: kind, rows: make([]chartRow, 0, len(rows))}
	if base != nil && base.res.Timing(kind).N > 0 {
		d.baselineVal = base.res.Timing(kind).Mean
	}
	for _, row := range rows {
		cr := chartRow{
			key:     row.key,
			rank:    rank[row],
			title:   row.title,
			proto:   row.res.Resolver.Protocol.Label(),
			address: displayAddress(row.address()),
			system:  row.res.Resolver.System,
		}
		if cr.address != "" {
			cr.proto += " · "
		}
		for _, k := range bench.Kinds {
			cr.t[k] = row.res.Timing(k).Summary
		}
		if t := cr.t[kind]; t.N > 0 {
			cr.value = msText(t.Mean)
			if row.res.Status.Sidelined && (base == nil || !base.res.Status.Sidelined) {
				cr.delta, cr.deltaTone = "Sidelined", toneWarn // why it ranks last
			} else if base != nil && base.index != row.index && base.res.Timing(kind).N > 0 {
				cr.delta = deltaText(t.Mean - base.res.Timing(kind).Mean)
				if dv, ok := v.deltaVsBaseline(row); ok && kind == bench.Cached && dv.faster {
					cr.deltaTone = toneGood
				}
			}
		}
		d.rows = append(d.rows, cr)
	}
	return d
}

// chartGeom is the chart's horizontal layout for one width. The axis and
// the body compute it independently from the same inputs, so they line up.
type chartGeom struct {
	rankX1           float32 // right edge of the rank column
	labelX0, labelX1 float32
	plotX0, plotX1   float32
	valueX1          float32 // right edge of the value column
	max              float64
	ticks            []float64
}

func newGeom(width float32, dataMax float64) chartGeom {
	var g chartGeom
	g.rankX1 = chartPadX + chartRankW
	g.labelX0 = g.rankX1 + 10
	g.labelX1 = g.labelX0 + clamp(width*0.24, 170, 280)
	g.valueX1 = width - chartPadRight
	g.plotX0 = g.labelX1 + chartGap
	g.plotX1 = max(g.valueX1-chartValueW-chartGap, g.plotX0+40)
	g.ticks, g.max = niceTicks(dataMax, int((g.plotX1-g.plotX0)/80))
	return g
}

// x maps a value in ms to a horizontal position, clamped to the plot.
func (g *chartGeom) x(v float64) float32 {
	if g.max <= 0 {
		return g.plotX0
	}
	return g.plotX0 + clamp(float32(v/g.max), 0, 1)*(g.plotX1-g.plotX0)
}

func chartMinWidth() float32 {
	return chartPadX + chartRankW + 10 + 170 + chartGap + 40 + chartGap + chartValueW + chartPadRight
}

// niceTicks returns round tick values from 0 up to at least max, at most
// about maxTicks of them, and the last tick, which becomes the scale.
func niceTicks(max float64, maxTicks int) ([]float64, float64) {
	if max <= 0 || math.IsNaN(max) {
		max = 1
	}
	maxTicks = clampInt(maxTicks, 2, 10)
	raw := max / float64(maxTicks)
	mag := math.Pow(10, math.Floor(math.Log10(raw)))
	step := mag * 10
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if mag*m >= raw {
			step = mag * m
			break
		}
	}
	ticks := make([]float64, 1+int(math.Ceil(max/step-1e-9)))
	for i := range ticks {
		ticks[i] = float64(i) * step
	}
	return ticks, ticks[len(ticks)-1]
}

// tickLabel formats a tick's value as a float32, which rounds off the error
// in, say, 3 × 0.2.
func tickLabel(v float64) string { return strconv.FormatFloat(v, 'f', -1, 32) }

// barChart is the ranked chart of lookup times: one row per resolver with
// its rank, name, protocol and address, its marks against a shared scale,
// and the ranking time on the right. Clicking a row, or moving through the rows
// with the keyboard, selects it for the inspector.
type barChart struct {
	widget.BaseWidget
	data     chartData
	axis     *chartAxis
	body     *chartBody
	scroll   *container.Scroll // nil when the chart is rendered whole, for export
	selKey   string            // the selected resolver, kept while it is filtered out
	onSelect func(key string)
}

func newBarChart(scrolling bool) *barChart {
	c := &barChart{}
	c.axis = &chartAxis{chart: c}
	c.axis.ExtendBaseWidget(c.axis)
	c.body = &chartBody{chart: c, hover: -1, sel: -1}
	c.body.ExtendBaseWidget(c.body)
	if scrolling {
		c.scroll = container.NewVScroll(c.body)
		c.scroll.OnScrolled = func(fyne.Position) {
			c.body.setHover(-1)
			c.body.syncViewport()
		}
	}
	c.ExtendBaseWidget(c)
	return c
}

// SetData replaces what the chart shows, keeping the selected resolver.
// The hover stays on the row under the pointer, wherever that is.
func (c *barChart) SetData(d chartData) {
	c.data = d
	if c.body.hover >= len(d.rows) {
		c.body.hover = -1
	}
	c.body.sel = c.indexOf(c.selKey)
	c.clampScroll()
	c.axis.Refresh()
	c.body.wantGen++
	if c.scroll != nil {
		c.scroll.Refresh() // fits the body to the new rows first
	}
	if c.body.doneGen != c.body.wantGen {
		c.body.Refresh()
	}
}

// SetSelected selects the resolver with key, without notifying onSelect.
func (c *barChart) SetSelected(key string) {
	c.selKey = key
	c.body.setSelected(c.indexOf(key))
}

// selectRow selects row i on the user's behalf and notifies onSelect.
func (c *barChart) selectRow(i int) {
	if i < 0 || i >= len(c.data.rows) {
		return
	}
	c.body.setSelected(i)
	if key := c.data.rows[i].key; key != c.selKey {
		c.selKey = key
		if c.onSelect != nil {
			c.onSelect(key)
		}
	}
}

func (c *barChart) indexOf(key string) int {
	if key == "" {
		return -1
	}
	return slices.IndexFunc(c.data.rows, func(r chartRow) bool { return r.key == key })
}

func (c *barChart) CreateRenderer() fyne.WidgetRenderer {
	var content fyne.CanvasObject = c.body
	if c.scroll != nil {
		content = c.scroll
	}
	return &barChartRenderer{c: c, content: content}
}

type barChartRenderer struct {
	c       *barChart
	content fyne.CanvasObject
}

func (r *barChartRenderer) Layout(size fyne.Size) {
	r.c.axis.Move(fyne.NewPos(0, 0))
	r.c.axis.Resize(fyne.NewSize(size.Width, chartAxisH))
	r.content.Move(fyne.NewPos(0, chartAxisH))
	r.content.Resize(fyne.NewSize(size.Width, max(size.Height-chartAxisH, 0)))
	if r.c.scroll != nil {
		r.c.clampScroll()
		r.c.body.syncViewport()
	}
}

func (r *barChartRenderer) MinSize() fyne.Size {
	if r.c.scroll == nil {
		return fyne.NewSize(chartMinWidth(), chartAxisH+r.c.body.MinSize().Height)
	}
	return fyne.NewSize(chartMinWidth(), chartAxisH+3*chartRowH)
}

func (r *barChartRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.c.axis, r.content}
}

func (r *barChartRenderer) Refresh() {
	r.c.axis.Refresh()
	r.c.body.Refresh()
}

func (r *barChartRenderer) Destroy() {}

func (c *barChart) clampScroll() {
	if c.scroll == nil {
		return
	}
	totalH := float32(2*chartPadY + len(c.data.rows)*chartRowH)
	viewH := c.scroll.Size().Height
	maxOff := max(totalH-viewH, 0)
	if c.scroll.Offset.Y > maxOff {
		c.scroll.Offset.Y = maxOff
	}
	if c.scroll.Offset.Y < 0 {
		c.scroll.Offset.Y = 0
	}
}

// ensureVisible scrolls row i into view.
func (c *barChart) ensureVisible(i int) {
	if c.scroll == nil || i < 0 {
		return
	}
	view := c.scroll.Size().Height
	if view <= 0 {
		return
	}
	top := float32(chartPadY + i*chartRowH)
	bottom := top + chartRowH
	switch off := c.scroll.Offset.Y; {
	case top < off:
		c.scroll.ScrollToOffset(fyne.NewPos(0, max(top-chartPadY, 0)))
	case bottom > off+view:
		c.scroll.ScrollToOffset(fyne.NewPos(0, bottom-view+chartPadY))
	default:
		return
	}
	c.body.syncViewport()
}

// chartAxis draws the column headings and the scale's tick labels, with
// a notch on its rule where the line at the user's own resolver starts.
type chartAxis struct {
	widget.BaseWidget
	chart *barChart
}

func (a *chartAxis) CreateRenderer() fyne.WidgetRenderer {
	r := &chartAxisRenderer{
		a:       a,
		rank:    canvas.NewText("#", color.Transparent),
		name:    canvas.NewText("Resolver", color.Transparent),
		heading: canvas.NewText("", color.Transparent),
		rule:    canvas.NewLine(color.Transparent),
		notch:   canvas.NewRectangle(color.Transparent),
	}
	r.rank.Alignment = fyne.TextAlignTrailing
	r.heading.Alignment = fyne.TextAlignTrailing
	return r
}

type chartAxisRenderer struct {
	a                   *chartAxis
	rank, name, heading *canvas.Text
	ticks               []*canvas.Text
	rule                *canvas.Line
	notch               *canvas.Rectangle
	objects             []fyne.CanvasObject
}

// Notch metrics: it rises from the axis's rule into the space under the
// tick labels, clear of their figures.
const (
	notchW = 3
	notchH = 4
)

func (r *chartAxisRenderer) Layout(size fyne.Size) {
	d := &r.a.chart.data
	g := newGeom(size.Width, d.scale())
	th := r.a.Theme()
	textSize := th.Size(theme.SizeNameCaptionText)
	muted := themeColor(th, colorTextMuted)
	bold := fyne.TextStyle{Bold: true}
	baseline := func(t *canvas.Text) float32 { return size.Height - t.MinSize().Height - 4 }

	for _, t := range []*canvas.Text{r.rank, r.name, r.heading} {
		t.TextSize, t.Color, t.TextStyle = textSize, muted, bold
	}
	r.rank.Move(fyne.NewPos(chartPadX, baseline(r.rank)))
	r.rank.Resize(fyne.NewSize(chartRankW, r.rank.MinSize().Height))
	r.name.Move(fyne.NewPos(g.labelX0, baseline(r.name)))
	r.name.Resize(r.name.MinSize())
	r.heading.Text = kindLabel(d.valueKind) + " ms"
	r.heading.Move(fyne.NewPos(g.valueX1-chartValueW, baseline(r.heading)))
	r.heading.Resize(fyne.NewSize(chartValueW, r.heading.MinSize().Height))

	r.ticks = reuse(r.ticks, len(g.ticks), 12, func() *canvas.Text {
		t := canvas.NewText("", color.Transparent)
		t.TextStyle.Monospace = true
		return t
	})
	for i, v := range g.ticks {
		t := r.ticks[i]
		t.Text = tickLabel(v)
		t.TextSize, t.Color = textSize, muted
		ts := t.MinSize()
		x := g.x(v) - ts.Width/2
		if i == 0 {
			x = g.x(v)
		}
		t.Move(fyne.NewPos(min(x, g.plotX1-ts.Width), size.Height-ts.Height-4))
		t.Resize(ts)
	}
	r.rule.StrokeColor, r.rule.StrokeWidth = themeColor(th, colorBorder), 1
	r.rule.Position1, r.rule.Position2 = fyne.NewPos(0, size.Height-0.5), fyne.NewPos(size.Width, size.Height-0.5)

	clear(r.objects)
	r.objects = append(r.objects[:0], r.rule, r.rank, r.name, r.heading)
	if len(d.rows) > 0 {
		for _, t := range r.ticks[:len(g.ticks)] {
			r.objects = append(r.objects, t)
		}
	}
	if x, ok := d.baselineX(&g); ok {
		r.notch.FillColor = themeColor(th, theme.ColorNamePrimary)
		r.notch.Move(fyne.NewPos(x-1, size.Height-1-notchH))
		r.notch.Resize(fyne.NewSize(notchW, notchH))
		r.objects = append(r.objects, r.notch)
	}
}

func (r *chartAxisRenderer) MinSize() fyne.Size { return fyne.NewSize(chartMinWidth(), chartAxisH) }

func (r *chartAxisRenderer) Objects() []fyne.CanvasObject { return r.objects }

func (r *chartAxisRenderer) Refresh() {
	r.Layout(r.a.Size())
	canvas.Refresh(r.a)
}

func (r *chartAxisRenderer) Destroy() {}

// chartBody draws the rows. It is the pointer and keyboard target.
type chartBody struct {
	widget.BaseWidget
	chart            *barChart
	hover            int // row under the pointer, or -1
	sel              int // selected row, or -1
	focused          bool
	wantGen, doneGen uint64
	rend             *chartBodyRenderer
}

var (
	_ desktop.Hoverable = (*chartBody)(nil)
	_ fyne.Focusable    = (*chartBody)(nil)
	_ fyne.Tappable     = (*chartBody)(nil)
)

func (b *chartBody) CreateRenderer() fyne.WidgetRenderer {
	b.rend = &chartBodyRenderer{
		b:    b,
		base: canvas.NewLine(color.Transparent),
		// Scaled by whole pixels, so that the dashes stay crisp.
		dash: &canvas.Image{ScaleMode: canvas.ImageScalePixels},
	}
	return b.rend
}

func (b *chartBody) rowAt(pos fyne.Position) int {
	i := int((pos.Y - chartPadY) / chartRowH)
	if pos.Y < chartPadY || i < 0 || i >= len(b.chart.data.rows) {
		return -1
	}
	return i
}

func (b *chartBody) MouseIn(e *desktop.MouseEvent)    { b.MouseMoved(e) }
func (b *chartBody) MouseMoved(e *desktop.MouseEvent) { b.setHover(b.rowAt(e.Position)) }
func (b *chartBody) MouseOut()                        { b.setHover(-1) }

func (b *chartBody) Tapped(e *fyne.PointEvent) {
	b.chart.selectRow(b.rowAt(e.Position))
	if c := fyne.CurrentApp().Driver().CanvasForObject(b); c != nil {
		c.Focus(b)
	}
}

func (b *chartBody) FocusGained() {
	b.focused = true
	if b.sel < 0 {
		b.chart.selectRow(0)
	}
	b.refreshRow(b.sel)
}

func (b *chartBody) FocusLost() {
	b.focused = false
	b.refreshRow(b.sel)
}

func (b *chartBody) TypedRune(rune) {}

func (b *chartBody) TypedKey(e *fyne.KeyEvent) {
	n := len(b.chart.data.rows)
	if n == 0 {
		return
	}
	i := b.sel
	switch e.Name {
	case fyne.KeyDown:
		i++
	case fyne.KeyUp:
		i--
	case fyne.KeyPageDown:
		i += 10
	case fyne.KeyPageUp:
		i -= 10
	case fyne.KeyHome:
		i = 0
	case fyne.KeyEnd:
		i = n - 1
	default:
		return
	}
	b.chart.selectRow(clampInt(i, 0, n-1))
}

func (b *chartBody) setHover(i int) {
	if i != b.hover {
		old := b.hover
		b.hover = i
		b.refreshRow(old)
		b.refreshRow(i)
	}
}

// setSelected selects row i, scrolling to it if the selection changed.
// Live updates re-select the same row, and must not undo the user's
// scrolling.
func (b *chartBody) setSelected(i int) {
	if i == b.sel {
		return
	}
	old := b.sel
	b.sel = i
	b.refreshRow(old)
	b.refreshRow(i)
	b.chart.ensureVisible(i)
}

// syncViewport re-lays out the body when scrolling or resizing moves the
// visible viewport outside the currently laid-out rows or baseline dashes.
func (b *chartBody) syncViewport() {
	r := b.rend
	if r == nil || b.chart.scroll == nil {
		return
	}
	n := len(b.chart.data.rows)
	if n == 0 {
		if len(r.objects) > 0 {
			b.Refresh()
		}
		return
	}
	visFirst, visLast := r.visibleRows(n, 0)
	if visFirst < r.first || visLast > r.last {
		b.Refresh()
		return
	}
	wantFirst, wantLast := r.visibleRows(n, chartOverscan)
	if (r.last-r.first)-(wantLast-wantFirst) > 2*chartOverscan {
		b.Refresh()
		return
	}
	if b.chart.data.hasBaseline() {
		dFirst, dLast := r.visibleDashes(b.Size().Height, 0)
		if dFirst < r.dashFirst || dLast > r.dashLast {
			b.Refresh()
			return
		}
	}
}

// refreshRow restyles row i for hover and selection.
func (b *chartBody) refreshRow(i int) {
	if b.rend == nil || i < 0 || i >= len(b.chart.data.rows) {
		return
	}
	o := b.rend.rowObj(i)
	if o == nil {
		return
	}
	b.rend.styleRow(i, o) // refreshes the spans whose gradients change
	o.bg.Refresh()
	o.marks[bench.Uncached].Refresh()
}

// rowObjects are the canvas objects of one chart row, reused across
// updates.
type rowObjects struct {
	bg, rule       *canvas.Rectangle // rule divides the row from the next
	rank, title    *canvas.Text
	proto, address *canvas.Text // the line under the title
	sysBg          *canvas.Rectangle
	sysText        *canvas.Text
	value, delta   *canvas.Text

	// Translucent Lunor-inspired gradient wash from 0 to the primary mean.
	wash *canvas.Image
	// Every kind's marks: color-blended spans between consecutive means,
	// optional dark-mode glow halos, and each mean's mark.
	spans    [2]*canvas.Image
	spanCol  [2][2]color.Color // endpoint colors for hover/select restyling
	spanLead bool              // spans[0] is an off-scale fade lead-in
	halos    [3]*canvas.Rectangle
	marks    [3]*canvas.Rectangle
	// A single kind's distribution.
	capsule, ci, dotHalo, dot, median *canvas.Rectangle
	// The stub at the end of the plot that stands for marks past the scale.
	stub *canvas.Rectangle

	// How the texts were last laid out, to skip re-measuring unchanged ones.
	titleFit, protoFit, addrFit textFit
}

// textFit is how a row's text was last laid out: from what raw text, at
// what size and to what width, and the size of the text shown.
type textFit struct {
	raw        string
	size, maxW float32
	shown      fyne.Size
}

// fit shows raw on t at size, ellipsized to maxW, and returns the size of
// the text shown. Unchanged, it measures nothing.
func (f *textFit) fit(t *canvas.Text, raw string, size, maxW float32) fyne.Size {
	if raw != f.raw || size != f.size || maxW != f.maxW {
		t.Text, t.TextSize = ellipsize(raw, size, t.TextStyle, maxW), size
		*f = textFit{raw: raw, size: size, maxW: maxW, shown: t.MinSize()}
	}
	return f.shown
}

func newRowObjects() *rowObjects {
	text := func(style fyne.TextStyle) *canvas.Text {
		t := canvas.NewText("", color.Transparent)
		t.TextStyle = style
		return t
	}
	mono := fyne.TextStyle{Monospace: true}
	o := &rowObjects{
		bg:      newRect(),
		rule:    newRect(),
		rank:    text(mono),
		title:   text(fyne.TextStyle{}),
		proto:   text(fyne.TextStyle{}),
		address: text(mono),
		sysBg:   newRect(),
		sysText: text(fyne.TextStyle{Bold: true}),
		value:   text(mono),
		delta:   text(mono),
		wash:    newGradientImage(),
		capsule: newRect(),
		ci:      newRect(),
		dotHalo: newRect(),
		dot:     newRect(),
		median:  newRect(),
		stub:    newRect(),
	}
	o.sysText.Text = "Your DNS"
	o.rank.Alignment = fyne.TextAlignTrailing
	o.value.Alignment = fyne.TextAlignTrailing
	o.delta.Alignment = fyne.TextAlignTrailing
	for j := range o.spans {
		o.spans[j] = newGradientImage()
	}
	for k := range o.marks {
		o.halos[k] = newRect()
		o.marks[k] = newRect()
	}
	return o
}

// hideMarks hides every mark, before layout shows the ones in use.
func (o *rowObjects) hideMarks() {
	o.spanLead = false
	for _, m := range o.drawOrder() {
		m.Hide()
	}
}

// drawOrder is the row's marks from the bottom up. A ring's hollow hides
// the span under it, and the cached mean, the figure that matters most,
// is drawn last, so that it is never covered.
func (o *rowObjects) drawOrder() [15]fyne.CanvasObject {
	return [...]fyne.CanvasObject{
		o.wash, o.spans[0], o.spans[1], o.capsule, o.stub, o.ci, o.median,
		o.dotHalo, o.dot,
		o.halos[bench.DotCom], o.marks[bench.DotCom],
		o.halos[bench.Uncached], o.marks[bench.Uncached],
		o.halos[bench.Cached], o.marks[bench.Cached],
	}
}

// appendFront adds the row's marks and text to dst, leaving out the ones
// not in use. Its background and rule go under every row's marks, and
// under the line at the user's own resolver, so they are added apart.
func (o *rowObjects) appendFront(dst []fyne.CanvasObject) []fyne.CanvasObject {
	for _, m := range o.drawOrder() {
		if m != nil && m.Visible() {
			dst = append(dst, m)
		}
	}
	dst = append(dst, o.rank, o.title, o.proto)
	if o.address.Text != "" {
		dst = append(dst, o.address)
	}
	if !o.sysBg.Hidden {
		dst = append(dst, o.sysBg, o.sysText)
	}
	return append(dst, o.value, o.delta)
}

type chartBodyRenderer struct {
	b                   *chartBody
	geom                chartGeom
	grid                []*canvas.Line
	base                *canvas.Line
	rows                []*rowObjects
	first, last         int           // half-open data row range currently in rows
	dash                *canvas.Image // the line at the user's own resolver, where it is in view
	dashFirst, dashLast int           // half-open dash index range currently in dash
	objects             []fyne.CanvasObject
}

// rowObj returns the drawing objects for data row i if it is within the
// currently laid-out range, or nil otherwise.
func (r *chartBodyRenderer) rowObj(i int) *rowObjects {
	if i < r.first || i >= r.last {
		return nil
	}
	return r.rows[i-r.first]
}

// visibleRows returns the half-open range [first, last) of rows intersecting
// the scroll viewport, padded by overscan rows on each side. When rendered
// whole (for PNG export, with scroll == nil), it returns [0, n).
func (r *chartBodyRenderer) visibleRows(n, overscan int) (first, last int) {
	if n <= 0 {
		return 0, 0
	}
	s := r.b.chart.scroll
	if s == nil {
		return 0, n
	}
	viewH := s.Size().Height
	if viewH <= 0 {
		return 0, 0
	}
	off := s.Offset.Y
	first = int(math.Floor(float64((off-chartPadY)/chartRowH))) - overscan
	last = int(math.Ceil(float64((off+viewH-chartPadY)/chartRowH))) + overscan
	first = clampInt(first, 0, n)
	last = clampInt(last, first, n)
	return first, last
}

// visibleDashes returns the half-open index range [first, last) of baseline
// dashes intersecting the scroll viewport, padded by overscanPx on each side.
func (r *chartBodyRenderer) visibleDashes(height, overscanPx float32) (first, last int) {
	if height <= 0 {
		return 0, 0
	}
	step := float64(dashLen + dashGap)
	total := int(math.Ceil(float64(height) / step))
	s := r.b.chart.scroll
	if s == nil {
		return 0, total
	}
	viewH := s.Size().Height
	if viewH <= 0 {
		return 0, 0
	}
	lo := max(float64(s.Offset.Y-overscanPx), 0)
	hi := min(float64(s.Offset.Y+viewH+overscanPx), float64(height))
	first = clampInt(int(math.Floor(lo/step)), 0, total)
	last = clampInt(int(math.Ceil(hi/step)), first, total)
	return first, last
}

func (r *chartBodyRenderer) MinSize() fyne.Size {
	n := len(r.b.chart.data.rows)
	return fyne.NewSize(chartMinWidth(), float32(2*chartPadY+n*chartRowH))
}

func (r *chartBodyRenderer) Objects() []fyne.CanvasObject { return r.objects }

func (r *chartBodyRenderer) Destroy() {}

func (r *chartBodyRenderer) Refresh() {
	r.Layout(r.b.Size())
	canvas.Refresh(r.b)
}

// rowInk is the theme's colors and text metrics for one layout pass.
type rowInk struct {
	ink, muted, rule     color.Color
	series               [3]color.Color
	dark                 bool
	tint                 uint8 // the opacity of a distribution's capsule
	washEnd              uint8 // the leading opacity of the gradient wash
	textSize, smallSize  float32
	titleH, addrH        float32 // the heights of the title's line and the line under it
	titleBase, smallBase float32 // the baselines of text and of small figures
}

func newRowInk(th fyne.Theme) rowInk {
	ink := themeColor(th, theme.ColorNameForeground)
	dark := isDark(th)
	p := rowInk{
		ink:       ink,
		muted:     themeColor(th, colorTextMuted),
		rule:      themeColor(th, colorGrid),
		dark:      dark,
		tint:      0x22,
		washEnd:   0x1E,
		textSize:  th.Size(theme.SizeNameText),
		smallSize: th.Size(theme.SizeNameCaptionText),
	}
	if dark {
		p.tint = 0x26
		p.washEnd = 0x2E
	}
	for _, k := range bench.Kinds {
		p.series[k] = themeColor(th, seriesColor(k))
	}
	d := fyne.CurrentApp().Driver()
	var title, small fyne.Size
	title, p.titleBase = d.RenderedTextSize("Ag", p.textSize, fyne.TextStyle{}, nil)
	small, p.smallBase = d.RenderedTextSize("Ag", p.smallSize, fyne.TextStyle{Monospace: true}, nil)
	p.titleH, p.addrH = title.Height, small.Height
	return p
}

func (r *chartBodyRenderer) Layout(size fyne.Size) {
	r.b.doneGen = r.b.wantGen
	d := &r.b.chart.data
	g := newGeom(size.Width, d.scale())
	r.geom = g
	th := r.b.Theme()
	clear(r.objects) // so what is no longer drawn is not kept
	r.objects = r.objects[:0]
	first, last := r.visibleRows(len(d.rows), chartOverscan)
	r.first, r.last = first, last
	vis := last - first
	// Far fewer rows than once drawn, as after a long imported list is
	// removed or filtered away, lets the spare ones go.
	r.rows = reuse(r.rows, vis, chartKeepRows, newRowObjects)
	if vis == 0 {
		r.dashFirst, r.dashLast = 0, 0
		return
	}

	// Gridlines at each tick, then the baseline, under everything else.
	for len(r.grid) < len(g.ticks) {
		r.grid = append(r.grid, canvas.NewLine(color.Transparent))
	}
	gridInk := themeColor(th, colorGrid)
	for i, t := range g.ticks[1:] {
		l := r.grid[i]
		l.StrokeColor, l.StrokeWidth = gridInk, 1
		x := g.x(t)
		l.Position1, l.Position2 = fyne.NewPos(x, 0), fyne.NewPos(x, size.Height)
		r.objects = append(r.objects, l)
	}
	r.base.StrokeColor, r.base.StrokeWidth = themeColor(th, colorAxis), 1
	r.base.Position1, r.base.Position2 = fyne.NewPos(g.plotX0, 0), fyne.NewPos(g.plotX0, size.Height)
	r.objects = append(r.objects, r.base)

	// The rows' backgrounds and rules, then the line at the user's own
	// resolver over them, then the rows' marks and text.
	p := newRowInk(th)
	for i := first; i < last; i++ {
		o := r.rows[i-first]
		r.layoutRow(i, o, size, &g, &p)
		r.objects = append(r.objects, o.bg, o.rule)
	}
	r.layoutBaseline(size.Height, &g)
	for i := first; i < last; i++ {
		r.objects = r.rows[i-first].appendFront(r.objects)
	}
}

// layoutBaseline draws a dashed line down the chart at the user's own
// resolver's mean, if it has one on the scale: one image of the dashes in
// view, from a whole dash step down the chart, so that they keep their
// places as it scrolls.
func (r *chartBodyRenderer) layoutBaseline(height float32, g *chartGeom) {
	x, ok := r.b.chart.data.baselineX(g)
	first, last := 0, 0
	if ok && height > 0 {
		first, last = r.visibleDashes(height, chartOverscan*chartRowH)
	}
	r.dashFirst, r.dashLast = first, last
	if first == last {
		return
	}
	top := float32(first * (dashLen + dashGap))
	h := min(float32(last*(dashLen+dashGap)), height) - top
	ink := withAlpha(themeColor(r.b.Theme(), theme.ColorNamePrimary), 0x68)
	// Its pixels are redrawn only for a new length or ink: its first is
	// always a dash's.
	rows := int(math.Ceil(float64(h)))
	if img, _ := r.dash.Image.(*image.NRGBA); img == nil || img.Rect.Dy() != rows || img.NRGBAAt(0, 0) != ink {
		r.dash.Image = dashedLine(rows, ink)
		r.dash.Refresh()
	}
	r.dash.Move(fyne.NewPos(x, top))
	r.dash.Resize(fyne.NewSize(1, h))
	r.objects = append(r.objects, r.dash)
}

// dashedLine is a vertical dashed line in ink, a pixel wide and rows tall,
// a pixel to a device-independent pixel: a dash at the top, then a gap,
// and so on.
func dashedLine(rows int, ink color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 1, rows))
	for y := range rows {
		if y%(dashLen+dashGap) < dashLen {
			img.SetNRGBA(0, y, ink)
		}
	}
	return img
}

func (r *chartBodyRenderer) layoutRow(i int, o *rowObjects, size fyne.Size, g *chartGeom, p *rowInk) {
	d := &r.b.chart.data
	th := r.b.Theme()
	row := &d.rows[i]
	y0 := float32(chartPadY + i*chartRowH)
	cy := y0 + chartRowH/2

	o.bg.Move(fyne.NewPos(0, y0))
	o.bg.Resize(fyne.NewSize(size.Width, chartRowH))
	o.rule.FillColor = p.rule
	o.rule.Move(fyne.NewPos(0, y0+chartRowH-1))
	o.rule.Resize(fyne.NewSize(size.Width, 1))

	// The title and the line under it, centered in the row together. The
	// rank and the value sit on the title's baseline, and the delta on the
	// protocol's, so every row reads as two lines across.
	top := float32(math.Round(float64(cy - (p.titleH+p.addrH)/2)))
	sub := top + p.titleH
	o.rank.Text, o.rank.TextSize, o.rank.Color = strconv.Itoa(row.rank), p.smallSize, p.muted
	o.rank.Move(fyne.NewPos(chartPadX, top+p.titleBase-p.smallBase))
	o.rank.Resize(fyne.NewSize(chartRankW, p.addrH))

	labelW := g.labelX1 - g.labelX0
	o.sysBg.Hidden, o.sysText.Hidden = !row.system, !row.system
	pill := float32(0)
	if row.system {
		stylePill(th, o.sysBg, o.sysText, toneAccent)
		pill = pillSize(o.sysText).Width + 6
	}
	o.title.Color = p.ink
	ts := o.titleFit.fit(o.title, row.title, p.textSize, labelW-pill)
	o.title.Move(fyne.NewPos(g.labelX0, top))
	o.title.Resize(ts)
	if row.system {
		// The pill's label and the title share a middle: Geist centers its
		// capitals in its line.
		placePill(o.sysBg, o.sysText, g.labelX0+ts.Width+6, top+p.titleH/2)
	}

	o.proto.Color, o.address.Color = p.muted, p.muted
	ps := o.protoFit.fit(o.proto, row.proto, p.smallSize, math.MaxFloat32) // never cut short
	o.proto.Move(fyne.NewPos(g.labelX0, sub+(p.addrH-ps.Height)/2))
	o.proto.Resize(ps)
	o.address.Move(fyne.NewPos(g.labelX0+ps.Width, sub))
	o.address.Resize(o.addrFit.fit(o.address, row.address, p.smallSize, labelW-ps.Width))

	o.hideMarks()
	if len(d.kinds) == 1 {
		k := d.kinds[0]
		layoutDistribution(o, &row.t[k], p.series[k], cy, g, p)
	} else {
		layoutSpan(o, row, d.kinds, cy, g, p)
	}

	// The value column: the mean the rows are ranked by, and how it
	// compares with the user's own resolver.
	o.value.Text, o.value.TextSize, o.value.Color = row.value, p.textSize, p.ink
	if row.value == "" {
		o.value.Text = "—"
	}
	o.delta.Text, o.delta.TextSize, o.delta.Color = row.delta, p.smallSize, p.muted
	if row.deltaTone != toneNeutral {
		o.delta.Color = themeColor(th, row.deltaTone.ink())
	}
	o.value.Move(fyne.NewPos(g.valueX1-chartValueW, top))
	o.value.Resize(fyne.NewSize(chartValueW, p.titleH))
	o.delta.Move(fyne.NewPos(g.valueX1-chartValueW, sub))
	o.delta.Resize(fyne.NewSize(chartValueW, p.addrH))

	r.styleRow(i, o)
}

// styleMark styles m as kind k's mark in the chart of every kind, in
// series, and returns its size: a solid dot for cached lookups, a hollow
// ring for uncached ones, a small rounded square for .com ones, told apart
// by shape as well as color. The ring's hollow is left to styleRow.
func styleMark(m *canvas.Rectangle, k bench.Kind, series color.Color) float32 {
	switch k {
	case bench.Uncached:
		m.StrokeColor, m.StrokeWidth, m.CornerRadius = series, ringStroke, markRing/2
		return markRing
	case bench.DotCom:
		m.FillColor, m.StrokeWidth, m.CornerRadius = series, 0, 2
		return markSquare
	}
	return styleDot(m, series)
}

// styleDot styles m as a solid dot in series, and returns its size.
func styleDot(m *canvas.Rectangle, series color.Color) float32 {
	m.FillColor, m.StrokeWidth, m.CornerRadius = series, 0, markDot/2
	return markDot
}

// place centers m, of size, on (x, cy), and shows it.
func place(m *canvas.Rectangle, x, cy, size float32) {
	m.Move(fyne.NewPos(x-size/2, cy-size/2))
	m.Resize(fyne.NewSquareSize(size))
	m.Hidden = false
}

// placeHalo centers a soft glow halo behind a luminous mark in dark mode.
func placeHalo(m *canvas.Rectangle, x, cy float32, series color.Color) {
	m.FillColor, m.StrokeWidth, m.CornerRadius = withAlpha(series, 0x26), 0, markHalo/2
	place(m, x, cy, markHalo)
}

// gradientW is the width of a gradient strip, in pixels. Fyne draws a
// gradient by sampling its pixels' centers, so a strip of it stretched with
// linear filtering draws the same ramp, but for half a strip pixel at
// either end.
const gradientW = 64

// gradients holds the horizontal gradient strips drawn so far. It stays
// small: a few series colors at a few opacities, in two palettes.
var gradients = struct {
	sync.Mutex
	m map[[2]color.NRGBA]image.Image
}{m: make(map[[2]color.NRGBA]image.Image)}

// gradient is a strip of the horizontal gradient from start to end,
// premultiplied as the GPU takes it.
func gradient(start, end color.NRGBA) image.Image {
	key := [2]color.NRGBA{start, end}
	gradients.Lock()
	defer gradients.Unlock()
	if img, ok := gradients.m[key]; ok {
		return img
	}
	img := image.NewRGBA(image.Rect(0, 0, gradientW, 1))
	draw.Draw(img, img.Rect, canvas.NewHorizontalGradient(start, end).Generate(gradientW, 1), image.Point{}, draw.Src)
	gradients.m[key] = img
	return img
}

// newGradientImage is an image for setGradient, stretched by the GPU alone.
func newGradientImage() *canvas.Image {
	return &canvas.Image{ScaleMode: canvas.ImageScaleFastest}
}

// setGradient stretches the gradient from start to end over m. A
// canvas.LinearGradient is rasterized afresh, at its full size, whenever
// the chart refreshes or it resizes; m only uploads its strip again, and
// only when its gradient or size changes.
func setGradient(m *canvas.Image, start, end color.NRGBA) {
	if img := gradient(start, end); m.Image != img {
		m.Image = img
		m.Refresh()
	}
}

// layoutWash draws a translucent Lunor-inspired horizontal gradient bar from
// the chart baseline to x1, fading in toward the primary mean mark.
func layoutWash(o *rowObjects, series color.Color, x1, cy float32, g *chartGeom, p *rowInk) {
	w := x1 - g.plotX0
	if w < 2 {
		return
	}
	setGradient(o.wash, withAlpha(series, 0x04), withAlpha(series, p.washEnd))
	o.wash.Move(fyne.NewPos(g.plotX0, cy-gradBarH/2))
	o.wash.Resize(fyne.NewSize(w, gradBarH))
	o.wash.Show()
}

// setRadii rounds m's left and right ends.
func setRadii(m *canvas.Rectangle, left, right float32) {
	m.CornerRadius = 0
	m.TopLeftCornerRadius, m.BottomLeftCornerRadius = left, left
	m.TopRightCornerRadius, m.BottomRightCornerRadius = right, right
}

// layoutStub draws the stub at the end of the plot that stands for marks
// past the scale, in ink, around cy.
func layoutStub(o *rowObjects, ink color.Color, cy float32, g *chartGeom) {
	o.stub.FillColor = ink
	setRadii(o.stub, 0, capsuleH/2)
	o.stub.Move(fyne.NewPos(g.plotX1-stubW, cy-capsuleH/2))
	o.stub.Resize(fyne.NewSize(stubW, capsuleH))
	o.stub.Hidden = false
}

// cut is where a span or capsule past the scale ends, a gap short of the
// stub at the end of the plot.
func (g *chartGeom) cut() float32 { return g.plotX1 - stubW - stubGap }

// layoutSpan draws a row's means of kinds as luminous color-coded marks on
// color-blended spans from the fastest mean to the slowest, backed by a
// translucent gradient wash from 0 to the cached mean. A mean past the
// scale is not drawn: the span runs on to the cut, and the stub stands for
// the fastest such mean, in its color.
func layoutSpan(o *rowObjects, row *chartRow, kinds []bench.Kind, cy float32, g *chartGeom, p *rowInk) {
	var measured [3]bench.Kind
	nm := 0
	past := -1 // the fastest kind past the scale
	for _, k := range kinds {
		t := &row.t[k]
		if t.N == 0 {
			continue
		}
		measured[nm] = k
		nm++
		if t.Mean > g.max {
			if past < 0 || t.Mean < row.t[past].Mean {
				past = int(k)
			}
			continue
		}
		x := g.x(t.Mean)
		place(o.marks[k], x, cy, styleMark(o.marks[k], k, p.series[k]))
		if p.dark {
			placeHalo(o.halos[k], x, cy, p.series[k])
		}
	}
	if nm == 0 {
		return // nothing measured
	}
	// Order measured kinds by mean ascending (at most 3 items).
	order := measured[:nm]
	for i := 1; i < len(order); i++ {
		for j := i; j > 0 && row.t[order[j]].Mean < row.t[order[j-1]].Mean; j-- {
			order[j], order[j-1] = order[j-1], order[j]
		}
	}

	// Translucent gradient wash to the cached mean when it is on the scale.
	if ct := &row.t[bench.Cached]; ct.N > 0 && ct.Mean <= g.max {
		layoutWash(o, p.series[bench.Cached], g.x(ct.Mean), cy, g, p)
	}

	if past >= 0 {
		layoutStub(o, p.series[past], cy, g)
	}
	// If every measured kind is past the scale, draw a short fade lead-in to the cut.
	if row.t[order[0]].Mean > g.max {
		x1 := g.cut()
		x0 := max(g.plotX0, x1-stubLead)
		if x1-x0 >= 1 {
			o.spanLead = true
			o.spanCol[0] = [2]color.Color{p.series[order[0]], p.series[order[0]]}
			o.spans[0].Move(fyne.NewPos(x0, cy-spanH/2))
			o.spans[0].Resize(fyne.NewSize(x1-x0, spanH))
			o.spans[0].Show()
		}
		return
	}

	// Draw color-blended connecting segments between consecutive measured kinds.
	si := 0
	for i := 0; i+1 < len(order) && si < len(o.spans); i++ {
		a, b := order[i], order[i+1]
		ma, mb := row.t[a].Mean, row.t[b].Mean
		if ma > g.max {
			break
		}
		xa, xb := g.x(ma), g.x(mb)
		if mb > g.max {
			xb = g.cut()
		}
		if xb-xa < 1 {
			continue
		}
		o.spanCol[si] = [2]color.Color{p.series[a], p.series[b]}
		o.spans[si].Move(fyne.NewPos(xa, cy-spanH/2))
		o.spans[si].Resize(fyne.NewSize(xb-xa, spanH))
		o.spans[si].Show()
		si++
	}
}

// layoutDistribution draws one kind's distribution around cy: a translucent
// gradient wash to the mean, a capsule from the fastest lookup to the 95th
// percentile in a tint of series, the 95% confidence interval as a core
// bar, the mean as a glowing dot and the median as a tick. A capsule past
// the scale is cut square, and the stub stands for its end: solid if the
// mean is past the scale too.
func layoutDistribution(o *rowObjects, t *stats.Summary, series color.Color, cy float32, g *chartGeom, p *rowInk) {
	if t.N == 0 {
		return
	}
	tint := withAlpha(series, p.tint)
	x0, x1 := g.x(t.Min), g.x(t.P95)
	right := float32(capsuleH / 2)
	if t.P95 > g.max {
		x1, right = g.cut(), 0
		if t.Min > g.max {
			x0 = x1 - stubLead
		} else {
			// A Min right next to the scale edge must not push the cut
			// capsule across the break gap or into the stub.
			x0 = min(x0, max(g.plotX0, x1-capsuleH))
		}
		stub := color.Color(tint)
		if t.Mean > g.max {
			stub = series
		}
		layoutStub(o, stub, cy, g)
	}
	o.capsule.FillColor = tint
	setRadii(o.capsule, capsuleH/2, right)
	o.capsule.Move(fyne.NewPos(x0, cy-capsuleH/2))
	o.capsule.Resize(fyne.NewSize(max(x1-x0, capsuleH), capsuleH))
	o.capsule.Hidden = false

	if t.Mean > g.max {
		return
	}
	mx := g.x(t.Mean)
	layoutWash(o, series, mx, cy, g, p)
	if t.N >= 2 && t.CI95 > 0 {
		cl, cr := g.x(math.Max(t.Mean-t.CI95, 0)), min(g.x(t.Mean+t.CI95), x1)
		if cr-cl >= 3 {
			o.ci.FillColor, o.ci.CornerRadius = withAlpha(series, 0x99), ciH/2
			o.ci.Move(fyne.NewPos(cl, cy-ciH/2))
			o.ci.Resize(fyne.NewSize(cr-cl, ciH))
			o.ci.Hidden = false
		}
	}
	if t.Median <= g.max {
		o.median.FillColor = withAlpha(p.ink, 0xCC)
		o.median.Move(fyne.NewPos(g.x(t.Median)-medianW/2, cy-medianH/2))
		o.median.Resize(fyne.NewSize(medianW, medianH))
		o.median.Hidden = false
	}
	if p.dark {
		placeHalo(o.dotHalo, mx, cy, series)
	}
	place(o.dot, mx, cy, styleDot(o.dot, series))
}

// styleRow colors what row i's state changes: its background, for the
// selected row (outlined when the chart has focus), the hovered one, the
// user's own resolver's, or none; its color-blended spans, which strengthen
// with the selection or the pointer; and the hollow of its ring, which
// shows the background, so that the span does not run through the ring.
func (r *chartBodyRenderer) styleRow(i int, o *rowObjects) {
	th := r.b.Theme()
	var bg color.Color = color.Transparent
	spanA := uint8(0x70)
	o.bg.StrokeWidth = 0
	switch {
	case i == r.b.sel:
		bg, spanA = themeColor(th, theme.ColorNameSelection), 0xB8
		if r.b.focused {
			o.bg.StrokeColor, o.bg.StrokeWidth = themeColor(th, theme.ColorNameFocus), 1
		}
	case i == r.b.hover:
		bg, spanA = themeColor(th, colorHover), 0xB8
	case r.b.chart.data.rows[i].system:
		bg = themeColor(th, colorHighlight)
	}
	o.bg.FillColor = bg
	for j, sp := range o.spans {
		if sp.Visible() && o.spanCol[j][0] != nil {
			startA := spanA
			if j == 0 && o.spanLead {
				startA = 0x10
			}
			setGradient(sp, withAlpha(o.spanCol[j][0], startA), withAlpha(o.spanCol[j][1], spanA))
		}
	}
	o.marks[bench.Uncached].FillColor = over(themeColor(th, colorSurface), bg)
}

// displayAddress is a resolver's spec as shown beside its protocol: the
// scheme, which the protocol already names, left off.
func displayAddress(spec string) string {
	if _, rest, ok := strings.Cut(spec, "://"); ok {
		return rest
	}
	return spec
}

// ellipsize shortens text with an ellipsis to fit width.
func ellipsize(text string, size float32, style fyne.TextStyle, width float32) string {
	if width <= 0 {
		return ""
	}
	if fyne.MeasureText(text, size, style).Width <= width {
		return text
	}
	runes := []rune(text)
	lo, hi := 0, len(runes)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if fyne.MeasureText(string(runes[:mid])+"…", size, style).Width <= width {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return string(runes[:lo]) + "…"
}

func clamp(v, lo, hi float32) float32 { return min(max(v, lo), hi) }

func clampInt(v, lo, hi int) int { return min(max(v, lo), hi) }
