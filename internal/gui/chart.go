package gui

import (
	"fmt"
	"image/color"
	"math"
	"slices"
	"strconv"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/bench"
)

// Chart geometry, in device-independent pixels.
const (
	chartPadX     = 12 // left margin
	chartRankW    = 26 // rank column
	chartGap      = 16 // between the label, plot and value columns
	chartValueW   = 72 // value column
	chartPadRight = 18 // room for the overlay scroll bar
	chartRowH     = 44
	chartAxisH    = 24
	chartPadY     = 4
)

// chartData is what the chart shows.
type chartData struct {
	rows []chartRow
	// kinds are drawn top to bottom in each row; each keeps its own color.
	kinds []bench.Kind
	// valueKind is printed in the value column and orders the rows.
	valueKind bench.Kind
	// fullScale fits the scale to the slowest bar. Otherwise the scale fits
	// most rows, and the few slow bars past it are drawn broken.
	fullScale bool

	// Cached scale/max values, invalidated if rows/kinds/fullScale change.
	cacheReady bool
	cacheFull  bool
	cacheRows  int
	cacheKinds int
	cacheMax   float64
	cacheScale float64
}

// chartRow is one resolver in the chart.
type chartRow struct {
	key      string // stable identity, to keep hover across updates
	rank     int
	title    string
	subtitle string
	system   bool
	mean, ci [3]float64 // per bench.Kind, in ms
	n        [3]int
	answered float64 // fraction of queries answered
	note     string  // a notable trait, e.g. redirection
}

func (d *chartData) ensureScale() {
	if d.cacheReady && d.cacheFull == d.fullScale && d.cacheRows == len(d.rows) && d.cacheKinds == len(d.kinds) {
		return
	}
	m := 0.0
	for _, r := range d.rows {
		for _, k := range d.kinds {
			if r.n[k] > 0 {
				m = math.Max(m, r.mean[k])
			}
		}
	}
	sc := m
	if !d.fullScale && len(d.rows) >= 8 && m > 0 {
		extents := make([]float64, 0, len(d.rows))
		for _, r := range d.rows {
			e := 0.0
			for _, k := range d.kinds {
				if r.n[k] > 0 {
					e = math.Max(e, r.mean[k])
				}
			}
			extents = append(extents, e)
		}
		slices.Sort(extents)
		target := extents[(len(extents)-1)*3/4] * 1.25
		if target > 0 && m > target*1.4 {
			sc = target
		}
	}
	d.cacheReady = true
	d.cacheFull = d.fullScale
	d.cacheRows = len(d.rows)
	d.cacheKinds = len(d.kinds)
	d.cacheMax = m
	d.cacheScale = sc
}

// scale is the value the axis must reach. A long tail of slow resolvers
// would squeeze every other bar into a sliver, so unless fullScale is set
// the scale fits three quarters of the rows with room to spare, and bars
// past it are drawn broken.
func (d *chartData) scale() float64 {
	d.ensureScale()
	return d.cacheScale
}

// clips reports whether some bars run past the scale.
func (d *chartData) clips() bool {
	d.ensureScale()
	return d.cacheScale < d.cacheMax
}

func (d *chartData) max() float64 {
	d.ensureScale()
	return d.cacheMax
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
	barH, barGap     float32
}

func newGeom(width float32, kinds int, dataMax float64) chartGeom {
	var g chartGeom
	g.rankX1 = chartPadX + chartRankW
	g.labelX0 = g.rankX1 + 10
	g.labelX1 = g.labelX0 + clamp(width*0.26, 150, 260)
	g.valueX1 = width - chartPadRight
	g.plotX0 = g.labelX1 + chartGap
	g.plotX1 = max(g.valueX1-chartValueW-chartGap, g.plotX0+40)
	g.ticks, g.max = niceTicks(dataMax, int((g.plotX1-g.plotX0)/80))
	if kinds > 1 {
		g.barH, g.barGap = 6, 2
	} else {
		g.barH = 14
	}
	return g
}

// x maps a value in ms to a horizontal position.
func (g *chartGeom) x(v float64) float32 {
	if g.max <= 0 {
		return g.plotX0
	}
	return g.plotX0 + clamp(float32(v/g.max), 0, 1)*(g.plotX1-g.plotX0)
}

func chartMinWidth() float32 {
	return chartPadX + chartRankW + 10 + 150 + chartGap + 40 + chartGap + chartValueW + chartPadRight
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

// barChart is the ranked horizontal bar chart of lookup times: one row per
// resolver, a thin bar per lookup kind growing from a shared baseline, a
// whisker for each mean's 95% confidence interval, and the ranking time in
// a column on the right. Hovering a row, or moving through the rows with
// the keyboard, shows all of its numbers in a tooltip.
type barChart struct {
	widget.BaseWidget
	data   chartData
	axis   *chartAxis
	body   *chartBody
	scroll *container.Scroll // nil when the chart is rendered whole, for export
	tip    *chartTip
	tipPos fyne.Position // last anchor in body coordinates
}

func newBarChart(scrolling bool) *barChart {
	c := &barChart{tip: newChartTip()}
	c.axis = &chartAxis{chart: c}
	c.axis.ExtendBaseWidget(c.axis)
	c.body = &chartBody{chart: c, hover: -1}
	c.body.ExtendBaseWidget(c.body)
	if scrolling {
		c.scroll = container.NewVScroll(c.body)
		c.scroll.OnScrolled = func(fyne.Position) {
			if !c.body.focused {
				c.body.setHover(-1)
				c.tip.Hide()
			}
		}
	}
	c.ExtendBaseWidget(c)
	return c
}

// SetData replaces what the chart shows, keeping the hovered resolver.
func (c *barChart) SetData(d chartData) {
	hoverKey := ""
	if h := c.body.hover; h >= 0 && h < len(c.data.rows) {
		hoverKey = c.data.rows[h].key
	}
	c.data = d
	c.body.hover = -1
	for i, r := range d.rows {
		if r.key == hoverKey {
			c.body.hover = i
		}
	}
	if c.body.hover < 0 {
		c.tip.Hide()
	} else if c.tip.box.Visible() {
		c.showTip(c.body.hover, c.tipPos)
	}
	c.axis.Refresh()
	c.body.Refresh()
	if c.scroll != nil {
		c.scroll.Refresh()
	}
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
	return []fyne.CanvasObject{r.c.axis, r.content, r.c.tip.box}
}

func (r *barChartRenderer) Refresh() {
	r.c.axis.Refresh()
	r.c.body.Refresh()
	if r.c.tip.box.Visible() && r.c.body.hover >= 0 && r.c.body.hover < len(r.c.data.rows) {
		r.c.showTip(r.c.body.hover, r.c.tipPos)
	}
}

func (r *barChartRenderer) Destroy() {}

// showTip shows the tooltip for row i, near pos in body coordinates.
func (c *barChart) showTip(i int, pos fyne.Position) {
	if c.scroll == nil || i < 0 || i >= len(c.data.rows) {
		c.tip.Hide()
		return
	}
	c.tipPos = pos
	c.tip.set(&c.data.rows[i], len(c.data.rows))
	size := c.tip.box.Size()
	at := fyne.NewPos(pos.X-c.scroll.Offset.X, pos.Y-c.scroll.Offset.Y+chartAxisH)
	x, y := at.X+16, at.Y+14
	if x+size.Width > c.Size().Width-6 {
		x = at.X - 16 - size.Width
	}
	if y+size.Height > c.Size().Height-6 {
		y = c.Size().Height - 6 - size.Height
	}
	c.tip.box.Move(fyne.NewPos(max(x, 6), max(y, chartAxisH)))
	c.tip.box.Show()
	c.tip.box.Refresh()
}

// ensureVisible scrolls row i into view.
func (c *barChart) ensureVisible(i int) {
	if c.scroll == nil {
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

// chartAxis draws the tick labels above the plot, and the value column's
// heading.
type chartAxis struct {
	widget.BaseWidget
	chart *barChart
}

func (a *chartAxis) CreateRenderer() fyne.WidgetRenderer {
	return &chartAxisRenderer{a: a, heading: canvas.NewText("", color.Transparent)}
}

type chartAxisRenderer struct {
	a       *chartAxis
	ticks   []*canvas.Text
	heading *canvas.Text
	objects []fyne.CanvasObject
}

func (r *chartAxisRenderer) Layout(size fyne.Size) {
	d := &r.a.chart.data
	g := newGeom(size.Width, len(d.kinds), d.scale())
	th := r.a.Theme()
	textSize := th.Size(theme.SizeNameCaptionText)
	for len(r.ticks) < len(g.ticks) {
		r.ticks = append(r.ticks, canvas.NewText("", color.Transparent))
	}
	r.ticks = r.ticks[:len(g.ticks)]
	ink := th.Color(colorTextSecondary, variant())
	for i, v := range g.ticks {
		t := r.ticks[i]
		t.Text = tickLabel(v)
		if i == 0 {
			t.Text += " ms"
		}
		t.TextSize, t.Color = textSize, ink
		ts := t.MinSize()
		x := g.x(v) - ts.Width/2
		if i == 0 {
			x = g.x(v) - 3
		}
		t.Move(fyne.NewPos(min(x, g.plotX1+chartGap-ts.Width), size.Height-ts.Height-3))
		t.Resize(ts)
	}
	r.heading.Text = kindLabel(d.valueKind)
	r.heading.TextSize, r.heading.Color = textSize, ink
	r.heading.TextStyle = fyne.TextStyle{Bold: true}
	r.heading.Alignment = fyne.TextAlignTrailing
	hs := r.heading.MinSize()
	r.heading.Move(fyne.NewPos(g.valueX1-chartValueW, size.Height-hs.Height-3))
	r.heading.Resize(fyne.NewSize(chartValueW, hs.Height))
	if len(d.rows) == 0 {
		r.objects = nil
		return
	}
	r.objects = r.objects[:0]
	for _, t := range r.ticks {
		r.objects = append(r.objects, t)
	}
	r.objects = append(r.objects, r.heading)
}

func (r *chartAxisRenderer) MinSize() fyne.Size { return fyne.NewSize(chartMinWidth(), chartAxisH) }

func (r *chartAxisRenderer) Objects() []fyne.CanvasObject { return r.objects }

func (r *chartAxisRenderer) Refresh() {
	r.Layout(r.a.Size())
	canvas.Refresh(r.a)
}

func (r *chartAxisRenderer) Destroy() {}

// chartBody draws the rows. It is the hover and keyboard target.
type chartBody struct {
	widget.BaseWidget
	chart   *barChart
	hover   int // row under the pointer or keyboard focus, or -1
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

func (b *chartBody) MouseIn(e *desktop.MouseEvent) { b.MouseMoved(e) }

func (b *chartBody) MouseMoved(e *desktop.MouseEvent) {
	i := b.rowAt(e.Position)
	b.setHover(i)
	if i < 0 {
		b.chart.tip.Hide()
		return
	}
	b.chart.showTip(i, e.Position)
}

func (b *chartBody) MouseOut() {
	if b.focused {
		b.showFocusTip()
		return
	}
	b.setHover(-1)
	b.chart.tip.Hide()
}

func (b *chartBody) Tapped(e *fyne.PointEvent) {
	if c := fyne.CurrentApp().Driver().CanvasForObject(b); c != nil {
		c.Focus(b)
	}
	if i := b.rowAt(e.Position); i >= 0 {
		b.setHover(i)
		b.chart.showTip(i, e.Position)
	}
}

func (b *chartBody) FocusGained() {
	b.focused = true
	if b.hover < 0 && len(b.chart.data.rows) > 0 {
		b.setHover(0)
	}
	b.refreshRow(b.hover)
	b.showFocusTip()
}

func (b *chartBody) FocusLost() {
	b.focused = false
	b.refreshRow(b.hover)
	b.setHover(-1)
	b.chart.tip.Hide()
}

func (b *chartBody) TypedRune(rune) {}

func (b *chartBody) TypedKey(e *fyne.KeyEvent) {
	n := len(b.chart.data.rows)
	if n == 0 {
		return
	}
	i := b.hover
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
	case fyne.KeyEscape:
		b.chart.tip.Hide()
		return
	default:
		return
	}
	b.setHover(clampInt(i, 0, n-1))
	b.chart.ensureVisible(b.hover)
	b.showFocusTip()
}

// showFocusTip anchors the tooltip to the hovered row's bars.
func (b *chartBody) showFocusTip() {
	if b.hover < 0 || b.rend == nil {
		return
	}
	g := b.rend.geom
	row := &b.chart.data.rows[b.hover]
	end := g.plotX0
	for _, k := range b.chart.data.kinds {
		if row.n[k] > 0 {
			end = max(end, g.x(row.mean[k]))
		}
	}
	b.chart.showTip(b.hover, fyne.NewPos(end, float32(chartPadY+b.hover*chartRowH)+chartRowH/2))
}

func (b *chartBody) setHover(i int) {
	if i == b.hover {
		return
	}
	old := b.hover
	b.hover = i
	b.refreshRow(old)
	b.refreshRow(i)
}

func (b *chartBody) refreshRow(i int) {
	if b.rend == nil || i < 0 || i >= len(b.rend.rows) {
		return
	}
	b.rend.styleRowBackground(i)
	b.rend.rows[i].bg.Refresh()
}

// rowObjects are the canvas objects of one chart row.
type rowObjects struct {
	bg                    *canvas.Rectangle
	bars, stubs           [3]*canvas.Rectangle // a stub ends a bar broken by the scale
	whisker, capL, capR   [3]*canvas.Line
	rank, title, subtitle *canvas.Text
	badge                 *canvas.Rectangle
	badgeText, value      *canvas.Text

	// Cached text truncation to skip repeated shaping when layout inputs match.
	rawTitle, rawSub   string
	titleMaxW, subMaxW float32
	titleFont, subFont float32
	titleSize, subSize fyne.Size
}

func newRowObjects() *rowObjects {
	o := &rowObjects{
		bg:        canvas.NewRectangle(color.Transparent),
		rank:      canvas.NewText("", color.Transparent),
		title:     canvas.NewText("", color.Transparent),
		subtitle:  canvas.NewText("", color.Transparent),
		badge:     canvas.NewRectangle(color.Transparent),
		badgeText: canvas.NewText("Your DNS", color.Transparent),
		value:     canvas.NewText("", color.Transparent),
	}
	o.bg.CornerRadius = 6
	o.badge.CornerRadius = 4
	o.rank.Alignment = fyne.TextAlignTrailing
	o.value.Alignment = fyne.TextAlignTrailing
	for k := range 3 {
		o.bars[k] = canvas.NewRectangle(color.Transparent)
		o.stubs[k] = canvas.NewRectangle(color.Transparent)
		o.whisker[k] = canvas.NewLine(color.Transparent)
		o.capL[k] = canvas.NewLine(color.Transparent)
		o.capR[k] = canvas.NewLine(color.Transparent)
	}
	return o
}

func (o *rowObjects) appendVisible(dst []fyne.CanvasObject) []fyne.CanvasObject {
	dst = append(dst, o.bg)
	for k := range 3 {
		if !o.bars[k].Hidden {
			dst = append(dst, o.bars[k])
		}
		if !o.stubs[k].Hidden {
			dst = append(dst, o.stubs[k])
		}
	}
	for k := range 3 {
		if !o.whisker[k].Hidden {
			dst = append(dst, o.whisker[k])
		}
		if !o.capL[k].Hidden {
			dst = append(dst, o.capL[k])
		}
		if !o.capR[k].Hidden {
			dst = append(dst, o.capR[k])
		}
	}
	dst = append(dst, o.rank, o.title)
	if !o.badge.Hidden {
		dst = append(dst, o.badge, o.badgeText)
	}
	return append(dst, o.subtitle, o.value)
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

func (r *chartBodyRenderer) ensureRows(n int) {
	if cap(r.rows) >= n && len(r.rows) < n {
		old := len(r.rows)
		r.rows = r.rows[:n]
		for i := old; i < n; i++ {
			if r.rows[i] == nil {
				r.rows[i] = newRowObjects()
			}
		}
		return
	}
	for len(r.rows) < n {
		r.rows = append(r.rows, newRowObjects())
	}
	r.rows = r.rows[:n]
}

func (r *chartBodyRenderer) Refresh() {
	r.Layout(r.b.Size())
	canvas.Refresh(r.b)
}

func (r *chartBodyRenderer) Layout(size fyne.Size) {
	d := &r.b.chart.data
	r.ensureRows(len(d.rows))
	g := newGeom(size.Width, len(d.kinds), d.scale())
	r.geom = g
	th := r.b.Theme()
	v := variant()

	// Gridlines at each tick, then the baseline, under everything else.
	for len(r.grid) < len(g.ticks) {
		r.grid = append(r.grid, canvas.NewLine(color.Transparent))
	}
	r.grid = r.grid[:len(g.ticks)]
	r.objects = r.objects[:0]
	if len(d.rows) == 0 {
		return
	}
	for i, t := range g.ticks {
		l := r.grid[i]
		l.StrokeColor, l.StrokeWidth = th.Color(colorGrid, v), 1
		x := g.x(t)
		l.Position1, l.Position2 = fyne.NewPos(x, 0), fyne.NewPos(x, size.Height)
		if i > 0 {
			r.objects = append(r.objects, l)
		}
	}
	r.base.StrokeColor, r.base.StrokeWidth = th.Color(colorAxis, v), 1
	r.base.Position1, r.base.Position2 = fyne.NewPos(g.plotX0, 0), fyne.NewPos(g.plotX0, size.Height)
	r.objects = append(r.objects, r.base)

	textSize := th.Size(theme.SizeNameText)
	smallSize := th.Size(theme.SizeNameCaptionText)
	ink := th.Color(theme.ColorNameForeground, v)
	ink2 := th.Color(colorTextSecondary, v)
	whiskerInk := withAlpha(ink, 0x99)
	radius := min(float32(4), g.barH/2)

	// Measure shared font metrics once per layout rather than per row.
	titleH := fyne.MeasureText("Ag", textSize, fyne.TextStyle{}).Height
	subH := fyne.MeasureText("Ag", smallSize, fyne.TextStyle{}).Height
	badgeTextSz := fyne.MeasureText("Your DNS", smallSize, fyne.TextStyle{Bold: true})
	badgeWFull := badgeTextSz.Width + 12
	badgeH := badgeTextSz.Height + 2
	badgeFill := th.Color(theme.ColorNameSelection, v)
	labelW := g.labelX1 - g.labelX0
	var seriesInk [3]color.Color
	for _, k := range d.kinds {
		seriesInk[k] = th.Color(seriesColor(k), v)
	}

	for i := range d.rows {
		row := &d.rows[i]
		o := r.rows[i]
		y0 := float32(chartPadY + i*chartRowH)
		r.styleRowBackground(i)
		o.bg.Move(fyne.NewPos(4, y0+1))
		o.bg.Resize(fyne.NewSize(size.Width-8, chartRowH-2))

		// Rank, title (with the "Your DNS" badge) and subtitle.
		o.rank.Text, o.rank.TextSize, o.rank.Color = strconv.Itoa(row.rank), smallSize, ink2
		o.title.TextSize, o.title.Color = textSize, ink
		o.subtitle.TextSize, o.subtitle.Color = smallSize, ink2
		top := y0 + (chartRowH-titleH-subH)/2
		badgeW := float32(0)
		if row.system {
			o.badgeText.TextSize, o.badgeText.Color = smallSize, ink
			o.badgeText.TextStyle = fyne.TextStyle{Bold: true}
			badgeW = badgeWFull
		}
		titleMaxW := labelW - badgeW - 6*sign(badgeW)
		if o.rawTitle != row.title || o.titleMaxW != titleMaxW || o.titleFont != textSize {
			o.title.Text = ellipsize(row.title, textSize, fyne.TextStyle{}, titleMaxW)
			o.titleSize = o.title.MinSize()
			o.rawTitle, o.titleMaxW, o.titleFont = row.title, titleMaxW, textSize
		}
		o.title.Move(fyne.NewPos(g.labelX0, top))
		o.title.Resize(o.titleSize)
		o.badge.Hidden, o.badgeText.Hidden = !row.system, !row.system
		if row.system {
			bx := g.labelX0 + o.titleSize.Width + 6
			o.badge.FillColor = badgeFill
			o.badge.Move(fyne.NewPos(bx, top+(titleH-badgeH)/2))
			o.badge.Resize(fyne.NewSize(badgeW, badgeH))
			o.badgeText.Move(fyne.NewPos(bx+6, top+(titleH-badgeH)/2+1))
			o.badgeText.Resize(badgeTextSz)
		}
		if o.rawSub != row.subtitle || o.subMaxW != labelW || o.subFont != smallSize {
			o.subtitle.Text = ellipsize(row.subtitle, smallSize, fyne.TextStyle{}, labelW)
			o.subSize = o.subtitle.MinSize()
			o.rawSub, o.subMaxW, o.subFont = row.subtitle, labelW, smallSize
		}
		o.subtitle.Move(fyne.NewPos(g.labelX0, top+titleH))
		o.subtitle.Resize(o.subSize)
		o.rank.Move(fyne.NewPos(chartPadX, top+(titleH-subH)/2+1))
		o.rank.Resize(fyne.NewSize(chartRankW, subH))

		// One bar per kind, top to bottom, each square at the baseline and
		// rounded at its data end, with its confidence whisker.
		groupH := float32(len(d.kinds))*g.barH + float32(len(d.kinds)-1)*g.barGap
		gy := y0 + (chartRowH-groupH)/2
		for k := range 3 {
			o.bars[k].Hidden, o.stubs[k].Hidden = true, true
			o.whisker[k].Hidden, o.capL[k].Hidden, o.capR[k].Hidden = true, true, true
		}
		for j, k := range d.kinds {
			if row.n[k] == 0 {
				continue
			}
			by := gy + float32(j)*(g.barH+g.barGap)
			bar := o.bars[k]
			w := max(g.x(row.mean[k])-g.plotX0, 2)
			bar.FillColor = seriesInk[k]
			rad := min(radius, w/2)
			broken := row.mean[k] > g.max
			if broken {
				// Past the scale: a gap breaks the bar near its end, and
				// the cut end is square, not rounded like a data end.
				const stubW, gapW = 6, 2
				w -= stubW + gapW
				rad = 0
				stub := o.stubs[k]
				stub.FillColor = bar.FillColor
				stub.Move(fyne.NewPos(g.plotX1-stubW, by))
				stub.Resize(fyne.NewSize(stubW, g.barH))
				stub.Hidden = false
			}
			bar.TopRightCornerRadius, bar.BottomRightCornerRadius = rad, rad
			bar.Move(fyne.NewPos(g.plotX0, by))
			bar.Resize(fyne.NewSize(w, g.barH))
			bar.Hidden = false

			if broken || row.n[k] < 2 || row.ci[k] <= 0 {
				continue
			}
			loVal, hiVal := row.mean[k]-row.ci[k], row.mean[k]+row.ci[k]
			xl, xr := g.x(loVal), g.x(hiVal)
			if xr-xl < 4 {
				continue // too narrow to read; the tooltip has it
			}
			cy := by + g.barH/2
			capH := min(g.barH/2+1, 5)
			o.whisker[k].StrokeColor, o.whisker[k].StrokeWidth, o.whisker[k].Hidden = whiskerInk, 1, false
			o.whisker[k].Position1, o.whisker[k].Position2 = fyne.NewPos(xl, cy), fyne.NewPos(xr, cy)
			if loVal >= 0 {
				o.capL[k].StrokeColor, o.capL[k].StrokeWidth, o.capL[k].Hidden = whiskerInk, 1, false
				o.capL[k].Position1, o.capL[k].Position2 = fyne.NewPos(xl, cy-capH), fyne.NewPos(xl, cy+capH)
			}
			if hiVal <= g.max {
				o.capR[k].StrokeColor, o.capR[k].StrokeWidth, o.capR[k].Hidden = whiskerInk, 1, false
				o.capR[k].Position1, o.capR[k].Position2 = fyne.NewPos(xr, cy-capH), fyne.NewPos(xr, cy+capH)
			}
		}

		// The value column: one number, the mean the rows are ranked by.
		o.value.Text = "—"
		if vk := d.valueKind; row.n[vk] > 0 {
			o.value.Text = msText(row.mean[vk])
		}
		o.value.TextSize, o.value.Color = textSize, ink
		o.value.Move(fyne.NewPos(g.valueX1-chartValueW, y0+(chartRowH-titleH)/2))
		o.value.Resize(fyne.NewSize(chartValueW, titleH))

		r.objects = o.appendVisible(r.objects)
	}
}

// styleRowBackground colors row i's background for its state: hovered or
// focused, the user's own resolver, or plain.
func (r *chartBodyRenderer) styleRowBackground(i int) {
	if i < 0 || i >= len(r.rows) || i >= len(r.b.chart.data.rows) {
		return
	}
	th, v := r.b.Theme(), variant()
	bg := r.rows[i].bg
	bg.StrokeWidth = 0
	switch {
	case i == r.b.hover:
		bg.FillColor = th.Color(theme.ColorNameHover, v)
		if r.b.focused {
			bg.StrokeColor, bg.StrokeWidth = th.Color(theme.ColorNameFocus, v), 2
		}
	case r.b.chart.data.rows[i].system:
		bg.FillColor = th.Color(colorHighlight, v)
	default:
		bg.FillColor = color.Transparent
	}
}

// chartTip is the chart's tooltip: every number for one resolver. Values
// lead and labels follow, each keyed by a short stroke of its series color.
type chartTip struct {
	box             *fyne.Container
	bg              *canvas.Rectangle
	title, subtitle *canvas.Text
	keys            [3]*canvas.Rectangle
	values, labels  [3]*canvas.Text
	foot, note      *canvas.Text
}

func newChartTip() *chartTip {
	t := &chartTip{
		bg:       canvas.NewRectangle(color.Transparent),
		title:    canvas.NewText("", color.Transparent),
		subtitle: canvas.NewText("", color.Transparent),
		foot:     canvas.NewText("", color.Transparent),
		note:     canvas.NewText("", color.Transparent),
	}
	t.bg.CornerRadius = 8
	t.title.TextStyle = fyne.TextStyle{Bold: true}
	objs := []fyne.CanvasObject{t.bg, t.title, t.subtitle}
	for k := range 3 {
		t.keys[k] = canvas.NewRectangle(color.Transparent)
		t.values[k] = canvas.NewText("", color.Transparent)
		t.values[k].TextStyle = fyne.TextStyle{Bold: true}
		t.labels[k] = canvas.NewText("", color.Transparent)
		objs = append(objs, t.keys[k], t.values[k], t.labels[k])
	}
	objs = append(objs, t.foot, t.note)
	t.box = container.NewWithoutLayout(objs...)
	t.box.Hide()
	return t
}

func (t *chartTip) Hide() {
	if t.box.Visible() {
		t.box.Hide()
	}
}

// set fills the tooltip for row and sizes it.
func (t *chartTip) set(row *chartRow, total int) {
	th, v := theme.Current(), variant()
	ink, ink2 := th.Color(theme.ColorNameForeground, v), th.Color(colorTextSecondary, v)
	textSize, smallSize := th.Size(theme.SizeNameText), th.Size(theme.SizeNameCaptionText)
	const pad, keyW, lineGap = 12, 12, 4

	t.bg.FillColor = th.Color(theme.ColorNameOverlayBackground, v)
	t.bg.StrokeColor, t.bg.StrokeWidth = th.Color(colorBorder, v), 1

	y := float32(pad)
	width := float32(0)
	place := func(o *canvas.Text, x float32, text string, size float32, c color.Color) fyne.Size {
		o.Text, o.TextSize, o.Color = text, size, c
		s := o.MinSize()
		o.Move(fyne.NewPos(x, y))
		o.Resize(s)
		width = max(width, x+s.Width)
		return s
	}
	y += place(t.title, pad, row.title, textSize, ink).Height
	y += place(t.subtitle, pad, row.subtitle, smallSize, ink2).Height + 8

	lineH := fyne.MeasureText("Ag", textSize, fyne.TextStyle{Bold: true}).Height
	for k := range 3 {
		kind := bench.Kind(k)
		key := t.keys[k]
		key.FillColor = th.Color(seriesColor(kind), v)
		key.CornerRadius = 1
		key.Move(fyne.NewPos(pad, y+lineH/2-1.5))
		key.Resize(fyne.NewSize(keyW, 3))
		val, label := "—", "no answers · "+kindLabel(kind)
		if row.n[k] > 0 {
			val = msText(row.mean[k])
			if row.n[k] > 1 {
				label = fmt.Sprintf("±%.1f · %s", row.ci[k], kindLabel(kind))
			} else {
				label = kindLabel(kind)
			}
		}
		s := place(t.values[k], pad+keyW+8, val, textSize, ink)
		ls := place(t.labels[k], pad+keyW+8+s.Width+6, label, smallSize, ink2)
		t.labels[k].Move(fyne.NewPos(t.labels[k].Position().X, y+(s.Height-ls.Height)/2+1))
		y += s.Height + lineGap
	}
	y += 4
	foot := fmt.Sprintf("Rank %d of %d · %s answered", row.rank, total, percentText(row.answered))
	y += place(t.foot, pad, foot, smallSize, ink2).Height
	t.note.Hidden = row.note == ""
	if row.note != "" {
		y += place(t.note, pad, row.note, smallSize, ink2).Height
	}
	size := fyne.NewSize(width+pad, y+pad)
	t.bg.Move(fyne.NewPos(0, 0))
	t.bg.Resize(size)
	t.box.Resize(size)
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

// variant is the theme variant in effect.
func variant() fyne.ThemeVariant {
	if a := fyne.CurrentApp(); a != nil {
		return a.Settings().ThemeVariant()
	}
	return theme.VariantLight
}

func withAlpha(c color.Color, a uint8) color.NRGBA {
	n := color.NRGBAModel.Convert(c).(color.NRGBA)
	n.A = a
	return n
}

func clamp(v, lo, hi float32) float32 { return min(max(v, lo), hi) }

func clampInt(v, lo, hi int) int { return min(max(v, lo), hi) }

func sign(v float32) float32 {
	if v > 0 {
		return 1
	}
	return 0
}
