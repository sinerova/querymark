package gui

import (
	"image/color"
	"math"
	"slices"
	"strconv"
	"strings"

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
	chartRowH     = 38
	chartAxisH    = 26
	chartPadY     = 2
)

// Mark sizes: three stacked bars per row when showing every lookup kind,
// or one distribution when showing a single kind.
const (
	stackBarH   = 5
	stackBarGap = 2
	rangeTrackH = 12
	rangeBarH   = 6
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
	// most rows, and the few slow bars past it are drawn broken.
	fullScale bool

	// The scale, worked out once per data set.
	scaled          bool
	maxVal, scaleTo float64
}

// chartRow is one resolver in the chart.
type chartRow struct {
	key       string // stable identity, to keep the selection across updates
	rank      int
	title     string
	address   string // under the title; empty when the title is the address
	proto     string
	system    bool
	t         [3]stats.Summary // per bench.Kind, in ms
	value     string           // valueKind's mean, formatted
	delta     string           // valueKind's difference from the user's DNS, or ""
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
	for _, row := range rows {
		cr := chartRow{
			key:     row.key,
			rank:    rank[row],
			title:   row.title,
			address: row.address(),
			proto:   row.res.Resolver.Protocol.Label(),
			system:  row.res.Resolver.System,
		}
		for _, k := range bench.Kinds {
			cr.t[k] = row.res.Timing(k).Summary
		}
		if t := cr.t[kind]; t.N > 0 {
			cr.value = msText(t.Mean)
			if base != nil && base.index != row.index && base.res.Timing(kind).N > 0 {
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
	top := math.Ceil(max/step-1e-9) * step
	var ticks []float64
	for v := 0.0; v <= top+step/2; v += step {
		ticks = append(ticks, v)
	}
	return ticks, top
}

func tickLabel(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// barChart is the ranked chart of lookup times: one row per resolver with
// its rank, name and protocol, its marks against a shared scale, and the
// ranking time on the right. Clicking a row, or moving through the rows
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
		c.scroll.OnScrolled = func(fyne.Position) { c.body.setHover(-1) }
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
	c.axis.Refresh()
	if c.scroll != nil {
		c.scroll.Refresh() // fits the body to the new rows first
	}
	c.body.Refresh()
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

// ensureVisible scrolls row i into view.
func (c *barChart) ensureVisible(i int) {
	if c.scroll == nil || i < 0 {
		return
	}
	top := float32(chartPadY + i*chartRowH)
	bottom := top + chartRowH
	view := c.scroll.Size().Height
	switch off := c.scroll.Offset.Y; {
	case top < off:
		c.scroll.ScrollToOffset(fyne.NewPos(0, max(top-chartPadY, 0)))
	case bottom > off+view:
		c.scroll.ScrollToOffset(fyne.NewPos(0, bottom-view+chartPadY))
	}
}

// chartAxis draws the column headings and the scale's tick labels.
type chartAxis struct {
	widget.BaseWidget
	chart *barChart
}

func (a *chartAxis) CreateRenderer() fyne.WidgetRenderer {
	r := &chartAxisRenderer{
		a:       a,
		rank:    canvas.NewText("#", color.Transparent),
		name:    canvas.NewText("RESOLVER", color.Transparent),
		heading: canvas.NewText("", color.Transparent),
		rule:    canvas.NewLine(color.Transparent),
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
	objects             []fyne.CanvasObject
}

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
	r.heading.Text = strings.ToUpper(kindLabel(d.valueKind)) + " MS"
	r.heading.Move(fyne.NewPos(g.valueX1-chartValueW, baseline(r.heading)))
	r.heading.Resize(fyne.NewSize(chartValueW, r.heading.MinSize().Height))

	for len(r.ticks) < len(g.ticks) {
		t := canvas.NewText("", color.Transparent)
		t.TextStyle.Monospace = true
		r.ticks = append(r.ticks, t)
	}
	r.ticks = r.ticks[:len(g.ticks)]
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

	r.objects = append(r.objects[:0], r.rule, r.rank, r.name, r.heading)
	if len(d.rows) > 0 {
		for _, t := range r.ticks {
			r.objects = append(r.objects, t)
		}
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
	chart   *barChart
	hover   int // row under the pointer, or -1
	sel     int // selected row, or -1
	focused bool
	rend    *chartBodyRenderer
}

var (
	_ desktop.Hoverable = (*chartBody)(nil)
	_ fyne.Focusable    = (*chartBody)(nil)
	_ fyne.Tappable     = (*chartBody)(nil)
)

func (b *chartBody) CreateRenderer() fyne.WidgetRenderer {
	b.rend = &chartBodyRenderer{b: b, base: canvas.NewLine(color.Transparent)}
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

// refreshRow restyles row i's background for hover and selection.
func (b *chartBody) refreshRow(i int) {
	if b.rend == nil || i < 0 || i >= len(b.rend.rows) || i >= len(b.chart.data.rows) {
		return
	}
	o := b.rend.rows[i]
	b.rend.styleRow(i)
	o.bg.Refresh()
	o.accent.Refresh()
}

// rowObjects are the canvas objects of one chart row, reused across
// updates.
type rowObjects struct {
	bg, accent           *canvas.Rectangle
	rank, title, address *canvas.Text
	protoBg, sysBg       *canvas.Rectangle
	protoText, sysText   *canvas.Text
	value, delta         *canvas.Text
	track                *canvas.Rectangle // a single kind's spread, min to p95
	median               *canvas.Line      // a single kind's median
	bars, stubs          [3]*canvas.Rectangle
	whisker, capL, capR  [3]*canvas.Line

	// The last ellipsized texts, to skip re-measuring unchanged ones.
	rawTitle, rawAddr   string
	titleMaxW, addrMaxW float32
}

func newRowObjects() *rowObjects {
	text := func(s string, style fyne.TextStyle) *canvas.Text {
		t := canvas.NewText(s, color.Transparent)
		t.TextStyle = style
		return t
	}
	mono := fyne.TextStyle{Monospace: true}
	o := &rowObjects{
		bg:        canvas.NewRectangle(color.Transparent),
		accent:    canvas.NewRectangle(color.Transparent),
		rank:      text("", mono),
		title:     text("", fyne.TextStyle{}),
		address:   text("", mono),
		protoBg:   canvas.NewRectangle(color.Transparent),
		protoText: text("", fyne.TextStyle{Bold: true}),
		sysBg:     canvas.NewRectangle(color.Transparent),
		sysText:   text("Your DNS", fyne.TextStyle{Bold: true}),
		value:     text("", mono),
		delta:     text("", mono),
		track:     canvas.NewRectangle(color.Transparent),
		median:    canvas.NewLine(color.Transparent),
	}
	o.rank.Alignment = fyne.TextAlignTrailing
	o.value.Alignment = fyne.TextAlignTrailing
	o.delta.Alignment = fyne.TextAlignTrailing
	o.track.CornerRadius = 2
	for k := range 3 {
		o.bars[k] = canvas.NewRectangle(color.Transparent)
		o.stubs[k] = canvas.NewRectangle(color.Transparent)
		o.whisker[k] = canvas.NewLine(color.Transparent)
		o.capL[k] = canvas.NewLine(color.Transparent)
		o.capR[k] = canvas.NewLine(color.Transparent)
	}
	return o
}

// hideMarks hides every mark, before layout shows the ones in use.
func (o *rowObjects) hideMarks() {
	o.track.Hidden, o.median.Hidden = true, true
	for k := range 3 {
		o.bars[k].Hidden, o.stubs[k].Hidden = true, true
		o.whisker[k].Hidden, o.capL[k].Hidden, o.capR[k].Hidden = true, true, true
	}
}

// appendTo adds the row's objects to dst, leaving out marks not in use.
// The background and accent stay in, as selection toggles them.
func (o *rowObjects) appendTo(dst []fyne.CanvasObject) []fyne.CanvasObject {
	dst = append(dst, o.bg, o.accent)
	for _, m := range []fyne.CanvasObject{o.track, o.bars[0], o.bars[1], o.bars[2], o.stubs[0], o.stubs[1], o.stubs[2]} {
		if m.Visible() {
			dst = append(dst, m)
		}
	}
	for k := range 3 {
		for _, l := range []*canvas.Line{o.whisker[k], o.capL[k], o.capR[k]} {
			if !l.Hidden {
				dst = append(dst, l)
			}
		}
	}
	if !o.median.Hidden {
		dst = append(dst, o.median)
	}
	dst = append(dst, o.rank, o.title, o.address, o.protoBg, o.protoText)
	if !o.sysBg.Hidden {
		dst = append(dst, o.sysBg, o.sysText)
	}
	return append(dst, o.value, o.delta)
}

type chartBodyRenderer struct {
	b       *chartBody
	geom    chartGeom
	grid    []*canvas.Line
	base    *canvas.Line
	rows    []*rowObjects
	objects []fyne.CanvasObject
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

// rowInk is the theme's colors for one layout pass.
type rowInk struct {
	ink, ink2, muted, whisker color.Color
	series                    [3]color.Color
	textSize, smallSize       float32
	titleH, addrH             float32
}

func (r *chartBodyRenderer) Layout(size fyne.Size) {
	d := &r.b.chart.data
	for len(r.rows) < len(d.rows) {
		r.rows = append(r.rows, newRowObjects())
	}
	g := newGeom(size.Width, d.scale())
	r.geom = g
	th := r.b.Theme()
	r.objects = r.objects[:0]
	if len(d.rows) == 0 {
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

	ink := themeColor(th, theme.ColorNameForeground)
	p := rowInk{
		ink:       ink,
		ink2:      themeColor(th, colorTextSecondary),
		muted:     themeColor(th, colorTextMuted),
		whisker:   withAlpha(ink, 0x99),
		textSize:  th.Size(theme.SizeNameText),
		smallSize: th.Size(theme.SizeNameCaptionText),
	}
	p.titleH = fyne.MeasureText("Ag", p.textSize, fyne.TextStyle{}).Height
	p.addrH = fyne.MeasureText("Ag", p.smallSize, fyne.TextStyle{Monospace: true}).Height
	for _, k := range bench.Kinds {
		p.series[k] = themeColor(th, seriesColor(k))
	}
	for i := range d.rows {
		r.layoutRow(i, size, &g, &p)
		r.objects = r.rows[i].appendTo(r.objects)
	}
}

func (r *chartBodyRenderer) layoutRow(i int, size fyne.Size, g *chartGeom, p *rowInk) {
	d := &r.b.chart.data
	th := r.b.Theme()
	row := &d.rows[i]
	o := r.rows[i]
	y0 := float32(chartPadY + i*chartRowH)
	cy := y0 + chartRowH/2

	r.styleRow(i)
	o.bg.Move(fyne.NewPos(0, y0))
	o.bg.Resize(fyne.NewSize(size.Width, chartRowH))
	o.accent.Move(fyne.NewPos(0, y0))
	o.accent.Resize(fyne.NewSize(accentW, chartRowH))

	// Rank, then the title with its pills, over the address.
	o.rank.Text, o.rank.TextSize, o.rank.Color = strconv.Itoa(row.rank), p.smallSize, p.muted
	o.rank.Move(fyne.NewPos(chartPadX, cy-p.addrH/2))
	o.rank.Resize(fyne.NewSize(chartRankW, p.addrH))

	top := cy - p.titleH/2
	if row.address != "" {
		top = cy - (p.titleH+p.addrH)/2
	}
	o.protoText.Text = row.proto
	stylePill(th, o.protoBg, o.protoText, toneNeutral)
	o.sysBg.Hidden, o.sysText.Hidden = !row.system, !row.system
	pills := o.protoText.MinSize().Width + 2*pillPadX + 6
	if row.system {
		stylePill(th, o.sysBg, o.sysText, toneAccent)
		pills += o.sysText.MinSize().Width + 2*pillPadX + 4
	}
	labelW := g.labelX1 - g.labelX0
	o.title.TextSize, o.title.Color = p.textSize, p.ink
	if maxW := labelW - pills; o.rawTitle != row.title || o.titleMaxW != maxW {
		o.title.Text = ellipsize(row.title, p.textSize, fyne.TextStyle{}, maxW)
		o.rawTitle, o.titleMaxW = row.title, maxW
	}
	ts := o.title.MinSize()
	o.title.Move(fyne.NewPos(g.labelX0, top))
	o.title.Resize(ts)
	x := g.labelX0 + ts.Width + 6
	x += placePill(o.protoBg, o.protoText, x, top+p.titleH/2).Width + 4
	if row.system {
		placePill(o.sysBg, o.sysText, x, top+p.titleH/2)
	}
	o.address.TextSize, o.address.Color = p.smallSize, p.muted
	if o.rawAddr != row.address || o.addrMaxW != labelW {
		o.address.Text = ellipsize(row.address, p.smallSize, o.address.TextStyle, labelW)
		o.rawAddr, o.addrMaxW = row.address, labelW
	}
	o.address.Move(fyne.NewPos(g.labelX0, top+p.titleH))
	o.address.Resize(o.address.MinSize())

	o.hideMarks()
	if len(d.kinds) == 1 {
		k := d.kinds[0]
		layoutRange(o, k, &row.t[k], p.series[k], cy, g, p)
	} else {
		groupH := float32(len(d.kinds))*stackBarH + float32(len(d.kinds)-1)*stackBarGap
		for j, k := range d.kinds {
			if row.t[k].N > 0 {
				by := cy - groupH/2 + float32(j)*(stackBarH+stackBarGap)
				layoutBar(o, k, &row.t[k], p.series[k], by, stackBarH, g, p.whisker)
			}
		}
	}

	// The value column: the mean the rows are ranked by, and how it
	// compares with the user's own resolver.
	o.value.Text, o.value.TextSize, o.value.Color = row.value, p.textSize, p.ink
	if row.value == "" {
		o.value.Text = "—"
	}
	o.delta.Text, o.delta.TextSize, o.delta.Color = row.delta, p.smallSize, p.muted
	if row.deltaTone != toneNeutral {
		o.delta.Color = themeColor(th, row.deltaTone.color())
	}
	vy := cy - p.titleH/2
	if row.delta != "" {
		vy = cy - (p.titleH+p.addrH)/2
	}
	o.value.Move(fyne.NewPos(g.valueX1-chartValueW, vy))
	o.value.Resize(fyne.NewSize(chartValueW, p.titleH))
	o.delta.Move(fyne.NewPos(g.valueX1-chartValueW, vy+p.titleH))
	o.delta.Resize(fyne.NewSize(chartValueW, p.addrH))
}

// layoutBar draws kind k's mean as a bar from the baseline, top at y,
// with its 95% confidence whisker. A bar past the scale is drawn broken.
func layoutBar(o *rowObjects, k bench.Kind, t *stats.Summary, fill color.Color, y, h float32, g *chartGeom, whisker color.Color) {
	bar := o.bars[k]
	w := max(g.x(t.Mean)-g.plotX0, 2)
	bar.FillColor = fill
	rad := min(2, w/2)
	broken := t.Mean > g.max
	if broken {
		// A gap breaks the bar near its end, and the cut end is square,
		// not rounded like a data end.
		const stubW, gapW = 6, 2
		w -= stubW + gapW
		rad = 0
		stub := o.stubs[k]
		stub.FillColor = fill
		stub.Move(fyne.NewPos(g.plotX1-stubW, y))
		stub.Resize(fyne.NewSize(stubW, h))
		stub.Hidden = false
	}
	bar.TopRightCornerRadius, bar.BottomRightCornerRadius = rad, rad
	bar.Move(fyne.NewPos(g.plotX0, y))
	bar.Resize(fyne.NewSize(w, h))
	bar.Hidden = false

	if broken || t.N < 2 || t.CI95 <= 0 {
		return
	}
	lo, hi := t.Mean-t.CI95, t.Mean+t.CI95
	xl, xr := g.x(lo), g.x(hi)
	if xr-xl < 4 {
		return // too narrow to read; the inspector has it
	}
	cy := y + h/2
	capH := min(h/2+2, 5)
	line := func(l *canvas.Line, a, b fyne.Position) {
		l.StrokeColor, l.StrokeWidth, l.Hidden = whisker, 1, false
		l.Position1, l.Position2 = a, b
	}
	line(o.whisker[k], fyne.NewPos(xl, cy), fyne.NewPos(xr, cy))
	if lo >= 0 {
		line(o.capL[k], fyne.NewPos(xl, cy-capH), fyne.NewPos(xl, cy+capH))
	}
	if hi <= g.max {
		line(o.capR[k], fyne.NewPos(xr, cy-capH), fyne.NewPos(xr, cy+capH))
	}
}

// layoutRange draws one kind's distribution around cy: a faint track
// from the fastest lookup to the 95th percentile, the mean as a solid bar
// with its confidence whisker, and a tick at the median.
func layoutRange(o *rowObjects, k bench.Kind, t *stats.Summary, fill color.Color, cy float32, g *chartGeom, p *rowInk) {
	if t.N == 0 {
		return
	}
	x0, x1 := g.x(t.Min), g.x(t.P95)
	o.track.FillColor = withAlpha(fill, 0x40)
	o.track.Move(fyne.NewPos(x0, cy-rangeTrackH/2))
	o.track.Resize(fyne.NewSize(max(x1-x0, 2), rangeTrackH))
	o.track.Hidden = false
	layoutBar(o, k, t, fill, cy-rangeBarH/2, rangeBarH, g, p.whisker)

	if t.Median <= g.max {
		mx := g.x(t.Median)
		o.median.StrokeColor, o.median.StrokeWidth, o.median.Hidden = p.ink, 1.5, false
		o.median.Position1 = fyne.NewPos(mx, cy-rangeTrackH/2-2)
		o.median.Position2 = fyne.NewPos(mx, cy+rangeTrackH/2+2)
	}
}

// styleRow colors row i's background and accent for its state: selected,
// hovered, the user's own resolver, or plain.
func (r *chartBodyRenderer) styleRow(i int) {
	th := r.b.Theme()
	o := r.rows[i]
	o.bg.StrokeWidth = 0
	switch {
	case i == r.b.sel:
		o.bg.FillColor = themeColor(th, theme.ColorNameSelection)
		if r.b.focused {
			o.bg.StrokeColor, o.bg.StrokeWidth = themeColor(th, theme.ColorNameFocus), 1
		}
	case i == r.b.hover:
		o.bg.FillColor = themeColor(th, colorHover)
	case r.b.chart.data.rows[i].system:
		o.bg.FillColor = themeColor(th, colorHighlight)
	default:
		o.bg.FillColor = color.Transparent
	}
	o.accent.FillColor = themeColor(th, theme.ColorNamePrimary)
	o.accent.Hidden = i != r.b.sel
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
