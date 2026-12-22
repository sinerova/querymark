package gui

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/bench"
)

// inspectorW is the width of the resolver inspector.
const inspectorW = 320

// copiedFor is how long the Copy button says "Copied".
const copiedFor = 1500 * time.Millisecond

// inspectorStats are the rows of the inspector's statistics grid.
var inspectorStats = []struct {
	name string
	text func(t *bench.Timing) string
}{
	{"Mean", func(t *bench.Timing) string { return numText(t.Mean, t.N) }},
	{"±95% CI", func(t *bench.Timing) string { return numText(t.CI95, t.N-1) }}, // takes two samples
	{"Median", func(t *bench.Timing) string { return numText(t.Median, t.N) }},
	{"p95", func(t *bench.Timing) string { return numText(t.P95, t.N) }},
	{"p99", func(t *bench.Timing) string { return numText(t.P99, t.N) }},
	{"Min", func(t *bench.Timing) string { return numText(t.Min, t.N) }},
	{"Max", func(t *bench.Timing) string { return numText(t.Max, t.N) }},
	{"Std dev", func(t *bench.Timing) string { return numText(t.StdDev, t.N-1) }},
	{"Answered", func(t *bench.Timing) string {
		if t.Sent == 0 {
			return "—"
		}
		return fmt.Sprintf("%d/%d", t.Answered, t.Sent)
	}},
	{"Lost", func(t *bench.Timing) string {
		if t.Sent == 0 {
			return "—"
		}
		return strconv.Itoa(t.Lost)
	}},
}

// resolverInspector shows everything measured for one resolver: how it
// compares with the user's own, its round-trip times in the order they
// were taken, every statistic and the outcome of its checks. Every widget
// is built once and updated in place, so live updates stay cheap.
type resolverInspector struct {
	root    fyne.CanvasObject
	empty   *fyne.Container
	content *fyne.Container
	row     *resolverRow
	mode    int // index into kindModes: 0 = All, 1..3 = Cached/Uncached/.com

	title     *themedText
	system    *pillBadge
	spec      *themedText
	copyBtn   *uiButton
	copyTimer *time.Timer
	copyGen   uint64 // counts each start and end of the Copied feedback
	closed    bool   // the window has closed; no feedback may outlive it
	meta      *themedText
	state     *secondaryText // why a resolver was not measured

	callout                  *fyne.Container
	calloutDot               *themedRect
	calloutHead, calloutBody *themedText
	kinds                    *segmented
	spark                    *sparkline
	sparkNote                *themedText
	cells                    [][3]*themedText
	nx, rebind, sec, conn    *checkRow
}

func newResolverInspector() *resolverInspector {
	in := &resolverInspector{
		title:       title("").truncating(),
		system:      newPill("Your DNS", toneAccent),
		spec:        monoText("", colorTextSecondary, theme.SizeNameCaptionText).truncating(),
		meta:        newThemedText("", colorTextSecondary, theme.SizeNameCaptionText, fyne.TextStyle{}).truncating(),
		state:       caption(""),
		calloutDot:  newDot(toneNeutral),
		calloutHead: newThemedText("", theme.ColorNameForeground, theme.SizeNameText, fyne.TextStyle{Bold: true}).truncating(),
		calloutBody: newThemedText("", colorTextSecondary, theme.SizeNameCaptionText, fyne.TextStyle{}).truncating(),
		spark:       newSparkline(),
		sparkNote:   monoText("", colorTextMuted, theme.SizeNameCaptionText),
		nx:          newCheckRow("NXDOMAIN"),
		rebind:      newCheckRow("Rebinding"),
		sec:         newCheckRow("DNSSEC"),
		conn:        newCheckRow("Connection"),
	}
	in.copyBtn = newCopyButton(in.copySpec)
	in.kinds = newCompactSegmented(kindModes, func(i int) {
		in.mode = i
		in.refreshSamples()
	})

	// The comparison with the user's own resolver, open on the pane under
	// a hairline: a dot in its tone by the difference, centered on the
	// first line, and how sure it is under it, both lines from one edge.
	in.callout = container.New(layout.NewCustomPaddedVBoxLayout(6),
		padded(2, 0, 0, 0, newHairline(false)),
		padded(2, 2, 0, 0, container.New(bulletLayout{first: in.calloutHead, gap: 8}, in.calloutDot,
			container.New(layout.NewCustomPaddedVBoxLayout(2), in.calloutHead, in.calloutBody))),
	)

	header := container.New(layout.NewCustomPaddedVBoxLayout(2),
		container.New(inlineFit(8), in.title, in.system),
		// The address, centered on the Copy button's height beside it.
		container.NewBorder(nil, nil, nil, in.copyBtn, container.New(vcenter{}, in.spec)),
		in.meta,
		in.state,
	)

	grid := container.NewGridWithColumns(4, layout.NewSpacer())
	for _, k := range bench.Kinds {
		h := newThemedText(kindLabel(k), seriesColor(k), theme.SizeNameCaptionText, fyne.TextStyle{Bold: true})
		h.SetAlignment(fyne.TextAlignTrailing)
		grid.Add(h)
	}
	in.cells = make([][3]*themedText, len(inspectorStats))
	for i, s := range inspectorStats {
		// Each name sits on its figures' baseline.
		grid.Add(newThemedText(s.name, colorTextSecondary, theme.SizeNameCaptionText, fyne.TextStyle{}).onLine(theme.SizeNameText))
		for k := range in.cells[i] {
			c := monoText("—", theme.ColorNameForeground, theme.SizeNameText)
			c.SetAlignment(fyne.TextAlignTrailing)
			in.cells[i][k] = c
			grid.Add(c)
		}
	}

	in.content = container.New(layout.NewCustomPaddedVBoxLayout(6),
		header,
		in.callout,
		section("RTT samples", in.kinds),
		in.spark,
		in.sparkNote,
		section("Statistics", nil),
		grid,
		section("Checks", nil),
		container.New(layout.NewCustomPaddedVBoxLayout(2), in.nx.root, in.rebind.root, in.sec.root, in.conn.root),
	)
	note := caption("Select a resolver in the chart or table to inspect it.")
	note.seg.Style.Alignment = fyne.TextAlignCenter
	in.empty = container.NewCenter(container.New(fixedWidth(inspectorW-48), note))
	scroll := container.NewVScroll(padded(10, 12, 16, 16, in.content))
	in.root = container.New(fixedWidth(inspectorW), onFill(colorRail, container.NewStack(scroll, in.empty)))
	in.show(nil, "")
	return in
}

// section is a small heading over a hairline, with an optional control on
// the right.
func section(title string, control fyne.CanvasObject) fyne.CanvasObject {
	row := container.NewBorder(nil, nil, container.NewCenter(sectionLabel(title)), control)
	return container.New(layout.NewCustomPaddedVBoxLayout(6), padded(2, 0, 0, 0, newHairline(false)), row)
}

// show inspects the resolver with key in v, or nothing.
func (in *resolverInspector) show(v *view, key string) {
	var row *resolverRow
	if v != nil {
		row = v.row(key)
	}
	if in.row == nil || row == nil || in.row.key != row.key {
		in.resetCopy()
	}
	in.row = row
	setVisible(in.content, row != nil)
	setVisible(in.empty, row == nil)
	if row == nil {
		return
	}
	res := row.res

	// Showing or hiding a part changes the layout, and so does the title,
	// which is as wide as its text, up to the width there is. Other text
	// changes only resize, which the canvas handles.
	relayout := in.title.Text() != row.title
	in.title.SetText(row.title)
	show := func(o fyne.CanvasObject, on bool) {
		if setVisible(o, on) {
			relayout = true
		}
	}

	show(in.system, res.Resolver.System)
	in.spec.SetText(row.key)
	in.meta.SetText(inspectorMeta(row, v.measured))
	failed := row.rank == 0 && res.Status.State != bench.StatePending || res.Status.Sidelined
	show(in.state, failed)
	if failed {
		in.state.seg.Style.ColorName = stateTone(row).ink()
		in.state.SetText(stateText(row))
	}

	d, ok := v.deltaVsBaseline(row)
	show(in.callout, ok)
	if ok {
		in.calloutHead.SetText(deltaText(d.ms) + " per lookup vs Your DNS")
		switch {
		case d.faster:
			in.calloutDot.setFill(toneGood.color())
			in.calloutBody.SetText("Faster, 95% confidence · p " + pRelation(d.p))
		case d.slower:
			in.calloutDot.setFill(toneWarn.color())
			in.calloutBody.SetText("Slower, 95% confidence · p " + pRelation(d.p))
		default:
			in.calloutDot.setFill(toneNeutral.color())
			in.calloutBody.SetText("No significant difference · p " + pRelation(d.p))
		}
	}

	for i, s := range inspectorStats {
		for _, k := range bench.Kinds {
			in.cells[i][k].SetText(s.text(res.Timing(k)))
		}
	}

	pending := res.Status.State == bench.StatePending
	in.nx.set(redirectCheck(res.Status.Redirects, pending))
	in.rebind.set(rebindCheck(res.Status.Rebinding, pending))
	in.sec.set(dnssecCheck(res.Status.DNSSEC, v.doc.Result.Settings.DNSSEC, pending))
	encrypted := res.Resolver.Protocol.Encrypted() && res.Conn.Connects > 0
	show(in.conn.root, encrypted)
	if encrypted {
		in.conn.set(connCheck(res.Conn))
	}
	in.refreshSamples()
	if relayout {
		in.content.Refresh()
	}
}

// inspectorMeta sums up a resolver in one line: its rank, or its state
// when unranked; its protocol; and how reliably it answered.
func inspectorMeta(row *resolverRow, measured int) string {
	parts := []string{fmt.Sprintf("#%d of %d", row.rank, measured)}
	switch {
	case row.res.Status.State == bench.StatePending:
		parts[0] = "Not tested yet"
	case row.rank == 0:
		parts[0] = "Not measured"
	}
	parts = append(parts, row.res.Resolver.Protocol.Label())
	if row.res.Measured() {
		parts = append(parts, percentText(row.res.Reliability())+" answered")
	}
	return strings.Join(parts, " · ")
}

// setMode selects index i of kindModes (0 = All, 1..3 = single kind).
func (in *resolverInspector) setMode(i int) { in.kinds.Select(i) }

func (in *resolverInspector) refreshSamples() {
	if in.row == nil {
		return
	}
	if in.mode == 0 {
		// Draw .com, Uncached, then Cached so Cached sits cleanly on top.
		var series []sparkSeries
		var medians []string
		for _, k := range []bench.Kind{bench.DotCom, bench.Uncached, bench.Cached} {
			t := in.row.res.Timing(k)
			if len(t.Samples) > 0 {
				series = append(series, sparkSeries{
					samples: t.Samples, median: t.Median, p95: t.P95, color: seriesColor(k),
				})
			}
		}
		for _, k := range bench.Kinds {
			if t := in.row.res.Timing(k); t.N > 0 {
				medians = append(medians, fmt.Sprintf("%.1f", t.Median))
			}
		}
		in.spark.set(series)
		note := "no samples yet"
		if len(medians) > 0 {
			note = "median " + strings.Join(medians, " · ") + " ms"
		}
		in.sparkNote.SetText(note)
		return
	}

	k := bench.Kind(in.mode - 1)
	t := in.row.res.Timing(k)
	var series []sparkSeries
	if len(t.Samples) > 0 {
		series = []sparkSeries{{
			samples: t.Samples, median: t.Median, p95: t.P95, color: seriesColor(k),
		}}
	}
	in.spark.set(series)
	note := "no samples yet"
	if t.N > 0 {
		note = fmt.Sprintf("median %.1f · p95 %.1f · %d %s", t.Median, t.P95, t.N, plural(t.N, "sample", "samples"))
	}
	in.sparkNote.SetText(note)
}

func (in *resolverInspector) copySpec() {
	if in.row == nil {
		return
	}
	fyne.CurrentApp().Clipboard().SetContent(in.row.key)
	in.copyBtn.SetText("Copied")
	in.copyBtn.SetIcon(iconCheck)
	if in.copyTimer != nil {
		in.copyTimer.Stop()
	}
	in.copyGen++
	gen := in.copyGen
	// The timer's own goroutine only hands over to the UI goroutine, which
	// owns every field read there.
	in.copyTimer = time.AfterFunc(copiedFor, func() { fyne.Do(func() { in.endCopy(gen) }) })
}

// endCopy ends the Copied feedback that started as generation gen. A
// timer can fire just as a newer Copy stops it, too late: its callback is
// then stale, and must not end the newer feedback.
func (in *resolverInspector) endCopy(gen uint64) {
	if !in.closed && in.copyGen == gen {
		in.resetCopy()
	}
}

// close ends the Copy button's feedback for good, as the window closes.
func (in *resolverInspector) close() {
	in.closed = true
	in.resetCopy()
}

// resetCopy ends the Copy button's feedback.
func (in *resolverInspector) resetCopy() {
	in.copyGen++
	if in.copyTimer != nil {
		in.copyTimer.Stop()
		in.copyTimer = nil
	}
	in.copyBtn.SetText("Copy")
	in.copyBtn.SetIcon(iconCopy)
}

// pRelation formats a p-value after "p": "< 0.0001" or "= 0.0123".
func pRelation(p float64) string {
	text := pText(p)
	if text[0] == '<' {
		return text
	}
	return "= " + text
}

// checkRow is one line of the inspector's checks: a name, a toned
// verdict and a detail.
type checkRow struct {
	root   *fyne.Container
	pill   *pillBadge
	detail *themedText
}

func newCheckRow(name string) *checkRow {
	c := &checkRow{
		pill:   newPill("", toneNeutral),
		detail: newThemedText("", colorTextMuted, theme.SizeNameCaptionText, fyne.TextStyle{}).truncating(),
	}
	label := container.New(fixedWidth(84), newThemedText(name, colorTextSecondary, theme.SizeNameCaptionText, fyne.TextStyle{}))
	c.root = container.NewBorder(nil, nil, hbox(0, container.NewCenter(label), padded(0, 0, 0, 4, c.pill)), nil, c.detail)
	return c
}

func (c *checkRow) set(verdict, detail string, t tone) {
	c.pill.set(verdict, t)
	c.detail.SetText(detail)
}

// untested is the verdict of a check that has not run.
func untested(pending bool) (string, string, tone) {
	if pending {
		return "Pending", "", toneNeutral
	}
	return "Not tested", "", toneNeutral
}

// redirectCheck sums up how a resolver answers for nonexistent names.
func redirectCheck(r bench.Redirects, pending bool) (string, string, tone) {
	switch {
	case !r.Tested:
		return untested(pending)
	case r.Any():
		detail := ""
		if r.To.IsValid() {
			detail = "→ " + r.To.String()
		}
		return "Redirects", detail, toneBad
	case r.NeverAnswers:
		return "No answer", "for made-up names", toneWarn
	}
	return "Clean", "reports NXDOMAIN", toneGood
}

// rebindCheck sums up whether a resolver blocks DNS rebinding.
func rebindCheck(r bench.Rebinding, pending bool) (string, string, tone) {
	switch {
	case !r.Tested:
		return untested(pending)
	case r.Unknown || len(r.Results) == 0:
		return "Unknown", "could not be tested", toneNeutral
	case r.Protected():
		return "Protected", fmt.Sprintf("%d/%d blocked", r.Blocked(), len(r.Results)), toneGood
	}
	return "Exposed", fmt.Sprintf("%d/%d blocked", r.Blocked(), len(r.Results)), toneWarn
}

// dnssecCheck sums up whether a resolver validates DNSSEC. enabled is
// whether the run tested it at all.
func dnssecCheck(d *bench.DNSSEC, enabled, pending bool) (string, string, tone) {
	switch {
	case !enabled:
		return "Off", "turn on in Settings", toneNeutral
	case d == nil:
		return untested(pending)
	case d.Unknown:
		return "Unknown", "no reply for a forged name", toneNeutral
	case d.Validates() && d.SetsAD:
		return "Validates", "+AD", toneGood
	case d.Validates():
		return "Validates", "", toneGood
	}
	return "No", "accepts forged answers", toneWarn
}

// connCheck sums up an encrypted resolver's connections.
func connCheck(c bench.Conn) (string, string, tone) {
	version := c.TLSVersion
	if version == "" {
		version = "Encrypted"
	}
	detail := fmt.Sprintf("%s · %d×", msText(c.Handshake.Median), c.Connects)
	if c.ALPN != "" {
		detail = c.ALPN + " · " + detail
	}
	return version, detail, toneNeutral
}

// sparkSeries is one lookup kind's samples drawn in the sparkline.
type sparkSeries struct {
	samples     []float64
	median, p95 float64
	color       fyne.ThemeColorName
}

// sparkline plots round-trip times as smooth anti-aliased spline curves,
// color-coded by lookup kind (Cached, Uncached, .com), open on the pane
// with no frame. In multi-series mode all measured kinds flow together
// across a shared scale with aligned focal nodes; in single-kind mode one
// luminous wave sits over a vertical gradient wash, a dashed median line
// and glowing dots at tail spikes past p95.
type sparkline struct {
	widget.BaseWidget
	series []sparkSeries
	rev    uint64
}

func newSparkline() *sparkline {
	s := &sparkline{}
	s.ExtendBaseWidget(s)
	return s
}

// equal reports whether s and o plot the same.
func (s sparkSeries) equal(o sparkSeries) bool {
	return s.median == o.median && s.p95 == o.p95 && s.color == o.color && slices.Equal(s.samples, o.samples)
}

// set plots series, whose sample slices the sparkline keeps read-only.
// Live updates often bring the same samples again; those draw nothing.
func (s *sparkline) set(series []sparkSeries) {
	if slices.EqualFunc(s.series, series, sparkSeries.equal) {
		return
	}
	s.series = series
	s.rev++
	s.Refresh()
}

func (s *sparkline) CreateRenderer() fyne.WidgetRenderer {
	text := func() *canvas.Text {
		t := canvas.NewText("", color.Transparent)
		t.TextStyle.Monospace = true
		t.Alignment = fyne.TextAlignTrailing
		return t
	}
	plot := &canvas.Image{
		FillMode:  canvas.ImageFillStretch,
		ScaleMode: canvas.ImageScaleSmooth,
	}
	return &sparklineRenderer{
		s:     s,
		guide: newRect(),
		mid:   newRect(),
		base:  newRect(),
		plot:  plot,
		hi:    text(),
		lo:    text(),
		none:  canvas.NewText("No samples yet", color.Transparent),
	}
}

// Sparkline metrics.
const (
	sparkH        = 78
	sparkGutter   = 40 // room for the axis labels
	sparkLabelGap = 8  // between the labels and the plot
	sparkScale    = 2  // 2x supersampling for crisp anti-aliased curves
	sparkMinPlot  = 8  // least plot width or height before drawing
	sparkMaxKnots = 16 // smooth control points along the wave
	sparkPadY     = 8  // top/bottom raster inset (in 2x pixels) so dots never clip
)

type sparkRenderKey struct {
	pw, ph int
	dark   bool
	rev    uint64
}

type sparklineRenderer struct {
	s                *sparkline
	guide, mid, base *canvas.Rectangle // horizontal guides at max, mid, min
	plot             *canvas.Image
	buf              *image.NRGBA
	key              sparkRenderKey
	hi, lo, none     *canvas.Text
	objects          []fyne.CanvasObject
}

func (r *sparklineRenderer) MinSize() fyne.Size           { return fyne.NewSize(0, sparkH) }
func (r *sparklineRenderer) Objects() []fyne.CanvasObject { return r.objects }
func (r *sparklineRenderer) Destroy()                     {}
func (r *sparklineRenderer) Refresh() {
	r.Layout(r.s.Size())
	canvas.Refresh(r.s)
}

func (r *sparklineRenderer) Layout(size fyne.Size) {
	s := r.s
	th := s.Theme()
	clear(r.objects) // so what is no longer drawn is not kept
	r.objects = r.objects[:0]
	muted := themeColor(th, colorTextMuted)
	small := th.Size(theme.SizeNameCaptionText)
	labelH := fyne.MeasureText("0", small, fyne.TextStyle{Monospace: true}).Height
	inset := float32(math.Ceil(float64(labelH) / 2))
	x0, x1 := float32(sparkGutter), size.Width
	y0, y1 := inset, float32(math.Floor(float64(size.Height-inset)))

	hasSamples := false
	for _, ser := range s.series {
		if len(ser.samples) > 0 {
			hasSamples = true
			break
		}
	}
	if !hasSamples || x1-x0 < sparkMinPlot || y1-y0 < sparkMinPlot {
		r.buf = nil
		r.plot.Image = nil
		r.key = sparkRenderKey{}
		if !hasSamples {
			r.none.Color, r.none.TextSize = muted, small
			ts := r.none.MinSize()
			r.none.Move(fyne.NewPos((size.Width-ts.Width)/2, (size.Height-ts.Height)/2))
			r.none.Resize(ts)
			r.objects = append(r.objects, r.none)
		}
		return
	}

	lo, hi := math.Inf(1), math.Inf(-1)
	for _, ser := range s.series {
		for _, v := range ser.samples {
			lo, hi = min(lo, v), max(hi, v)
		}
	}
	if hi-lo < 0.1 {
		lo, hi = lo-0.05, hi+0.05
	}

	// Open horizontal guides: top, midpoint and baseline on whole pixels.
	gridCol := themeColor(th, colorGrid)
	r.guide.FillColor = gridCol
	r.guide.Move(fyne.NewPos(x0, y0))
	r.guide.Resize(fyne.NewSize(x1-x0, 1))
	midY := float32(math.Floor(float64((y0 + y1) / 2)))
	r.mid.FillColor = gridCol
	r.mid.Move(fyne.NewPos(x0, midY))
	r.mid.Resize(fyne.NewSize(x1-x0, 1))
	r.base.FillColor = themeColor(th, colorAxis)
	r.base.Move(fyne.NewPos(x0, y1))
	r.base.Resize(fyne.NewSize(x1-x0, 1))
	r.objects = append(r.objects, r.guide, r.mid, r.base)

	// Rasterize the smooth curves at 2x resolution, reusing the buffer when
	// dimensions match and skipping work when size, theme and data are unchanged.
	padLogical := float32(sparkPadY) / sparkScale
	plotY := y0 - padLogical
	plotH := (y1 - y0) + 2*padLogical
	plotW := x1 - x0
	pw := max(int(math.Ceil(float64(plotW)))*sparkScale, 2)
	ph := max(int(math.Ceil(float64(plotH)))*sparkScale, 2)
	dark := isDark(th)
	key := sparkRenderKey{pw: pw, ph: ph, dark: dark, rev: s.rev}
	if r.buf == nil || r.key != key {
		if r.buf == nil || r.buf.Rect.Dx() != pw || r.buf.Rect.Dy() != ph {
			r.buf = image.NewNRGBA(image.Rect(0, 0, pw, ph))
			r.plot.Image = r.buf
		} else {
			clear(r.buf.Pix)
		}
		renderSparkImage(r.buf, s.series, lo, hi, th, dark)
		r.key = key
		r.plot.Refresh()
	}
	r.plot.Move(fyne.NewPos(x0, plotY))
	r.plot.Resize(fyne.NewSize(plotW, plotH))
	r.objects = append(r.objects, r.plot)

	for _, l := range []struct {
		t  *canvas.Text
		v  float64
		cy float32
	}{{r.hi, hi, y0 + 0.5}, {r.lo, lo, y1 + 0.5}} {
		l.t.Text = strconv.FormatFloat(l.v, 'f', 1, 64)
		l.t.Color, l.t.TextSize = muted, small
		l.t.Move(fyne.NewPos(0, l.cy-labelH/2))
		l.t.Resize(fyne.NewSize(sparkGutter-sparkLabelGap, labelH))
		r.objects = append(r.objects, l.t)
	}
}

// renderSparkImage draws smooth anti-aliased color-coded spline waves into buf.
func renderSparkImage(buf *image.NRGBA, series []sparkSeries, lo, hi float64, th fyne.Theme, dark bool) {
	pw, ph := buf.Rect.Dx(), buf.Rect.Dy()
	padY := float64(sparkPadY)
	spanY := float64(ph) - 2*padY
	if spanY < 2 || pw < 2 {
		return
	}
	mapY := func(v float64) float64 {
		t := (v - lo) / (hi - lo)
		return min(max(padY+(1-t)*spanY, padY), float64(ph)-padY)
	}
	toNRGBA := func(c color.Color) color.NRGBA {
		return color.NRGBAModel.Convert(c).(color.NRGBA)
	}
	fg := toNRGBA(themeColor(th, theme.ColorNameForeground))
	bg := toNRGBA(themeColor(th, colorRail))

	// In single-kind mode, draw a quiet dashed median line across the plot.
	if len(series) == 1 && len(series[0].samples) > 1 {
		my := int(math.Round(mapY(series[0].median)))
		for x := 0; x < pw; x++ {
			if (x/6)%2 == 0 {
				blendPixel(buf, x, my, fg, 0x38/255.0)
				blendPixel(buf, x, my+1, fg, 0x1E/255.0)
			}
		}
	}

	curves := make([][]float64, len(series))
	colors := make([]color.NRGBA, len(series))
	for i, ser := range series {
		col := toNRGBA(themeColor(th, ser.color))
		colors[i] = col
		if len(ser.samples) == 0 {
			continue
		}
		if len(ser.samples) == 1 {
			drawGlowDot(buf, float64(pw)/2, mapY(ser.samples[0]), col, bg, dark)
			continue
		}
		knots := sampleKnots(ser.samples, ser.median, ser.p95)
		ys := evalSpline(knots, pw, mapY)
		curves[i] = ys

		// Translucent gradient wash under the wave.
		topAlpha := 0.20
		depth := float64(ph) - padY
		if len(series) > 1 {
			topAlpha = 0.11
			if !dark {
				topAlpha = 0.08
			}
		} else if !dark {
			topAlpha = 0.14
		}
		for x := 0; x < pw; x++ {
			cy := ys[x]
			yStart := int(math.Floor(cy))
			yEnd := int(math.Ceil(depth))
			maxDrop := depth - cy
			if len(series) > 1 {
				maxDrop = min(maxDrop, spanY*0.42)
				yEnd = min(yEnd, int(math.Ceil(cy+maxDrop)))
			}
			if maxDrop < 1 {
				continue
			}
			for py := max(yStart, 0); py < min(yEnd, ph); py++ {
				if float64(py) < cy {
					continue
				}
				t := (float64(py) - cy) / maxDrop
				if t >= 1 {
					break
				}
				blendPixel(buf, x, py, col, topAlpha*washFalloff(t))
			}
		}

		// Soft luminous optical glow behind the curve in dark mode.
		if dark {
			strokeSpline(buf, ys, col, 4.4, 0.22, true)
		}
		// Crisp anti-aliased spline stroke.
		strokeSpline(buf, ys, col, 1.65, 1.0, false)
	}

	// Focal anchor: draw a subtle vertical hairline at the peak crest of
	// the focal wave with aligned luminous dots sitting directly on each
	// curve (echoing Lunor's highlighted vertical slice, with no floating
	// detached dots).
	if len(series) > 1 {
		fx := focalColumn(curves[len(curves)-1], pw)
		for py := int(padY); py <= ph-int(padY); py++ {
			blendPixel(buf, fx, py, fg, 0x26/255.0)
			blendPixel(buf, fx+1, py, fg, 0x12/255.0)
		}
		for i, ys := range curves {
			if len(ys) == pw {
				drawGlowDot(buf, float64(fx), ys[fx], colors[i], bg, dark)
			}
		}
		return
	}
	if len(series) == 1 && len(curves[0]) == pw {
		fx := focalColumn(curves[0], pw)
		for py := int(padY); py <= ph-int(padY); py++ {
			blendPixel(buf, fx, py, fg, 0x24/255.0)
			blendPixel(buf, fx+1, py, fg, 0x10/255.0)
		}
		drawGlowDot(buf, float64(fx), curves[0][fx], colors[0], bg, dark)
	}
}

// sampleKnots reduces raw RTT samples into at most sparkMaxKnots smooth,
// spike-preserving control points for Catmull-Rom interpolation.
func sampleKnots(samples []float64, median, p95 float64) []float64 {
	n := len(samples)
	var pts []float64
	if n <= sparkMaxKnots {
		pts = make([]float64, n)
		copy(pts, samples)
	} else {
		pts = make([]float64, sparkMaxKnots)
		for i := range sparkMaxKnots {
			a := i * n / sparkMaxKnots
			b := max((i+1)*n/sparkMaxKnots, a+1)
			sum := 0.0
			ext := samples[a]
			extDist := math.Abs(ext - median)
			for _, v := range samples[a:b] {
				sum += v
				if d := math.Abs(v - median); d > extDist {
					ext, extDist = v, d
				}
			}
			mean := sum / float64(b-a)
			// Weight bins with tail spikes higher so peaks swell honestly.
			wExt := 0.40
			if p95 > 0 && ext > p95 {
				wExt = 0.72
			}
			pts[i] = (1-wExt)*mean + wExt*ext
		}
	}
	if len(pts) >= 4 {
		sm := make([]float64, len(pts))
		sm[0], sm[len(pts)-1] = pts[0], pts[len(pts)-1]
		for i := 1; i < len(pts)-1; i++ {
			sm[i] = 0.14*pts[i-1] + 0.72*pts[i] + 0.14*pts[i+1]
		}
		pts = sm
	}
	return pts
}

// evalSpline samples a clamped Catmull-Rom spline through knots across pw pixels.
func evalSpline(knots []float64, pw int, mapY func(float64) float64) []float64 {
	ys := make([]float64, pw)
	m := len(knots)
	kLo, kHi := knots[0], knots[0]
	for _, v := range knots {
		kLo, kHi = min(kLo, v), max(kHi, v)
	}
	for x := range pw {
		u := float64(x) * float64(m-1) / float64(max(pw-1, 1))
		i := min(int(math.Floor(u)), m-2)
		t := u - float64(i)
		p0 := knots[max(i-1, 0)]
		p1 := knots[i]
		p2 := knots[min(i+1, m-1)]
		p3 := knots[min(i+2, m-1)]
		t2 := t * t
		t3 := t2 * t
		v := 0.5 * ((2 * p1) +
			(-p0+p2)*t +
			(2*p0-5*p1+4*p2-p3)*t2 +
			(-p0+3*p1-3*p2+p3)*t3)
		// Clamp overshoot to the knots' own range so splines stay honest.
		v = min(max(v, kLo), kHi)
		ys[x] = mapY(v)
	}
	return ys
}

// strokeSpline draws an anti-aliased curve along ys using exact perpendicular
// distance to each local tangent. When glow is true, opacity falls off smoothly
// from center to halfW.
func strokeSpline(buf *image.NRGBA, ys []float64, col color.NRGBA, halfW, strength float64, glow bool) {
	pw, ph := buf.Rect.Dx(), buf.Rect.Dy()
	for x := range pw {
		cy := ys[x]
		dy := 0.5 * (ys[min(x+1, pw-1)] - ys[max(x-1, 0)])
		sec := math.Hypot(1, dy)
		invSec := 1 / sec
		reach := halfW*sec + 1.5
		y0 := max(int(math.Floor(cy-reach)), 0)
		y1 := min(int(math.Ceil(cy+reach)), ph-1)
		for py := y0; py <= y1; py++ {
			dist := math.Abs(float64(py)-cy) * invSec
			var cov float64
			if glow {
				if dist >= halfW {
					continue
				}
				u := 1 - dist/halfW
				cov = u * u * strength
			} else {
				cov = min(max(halfW+0.5-dist, 0), 1) * strength
			}
			if cov > 0 {
				blendPixel(buf, x, py, col, cov)
			}
		}
	}
}

// focalColumn picks the peak crest (lowest screen Y) inside the plot's
// safe inner margin for the aligned focal hairline and node dots.
func focalColumn(ys []float64, pw int) int {
	if len(ys) < pw || pw < 4 {
		return pw / 2
	}
	margin := max(pw/7, 12)
	if 2*margin >= pw {
		return pw / 2
	}
	best := margin
	for x := margin + 1; x < pw-margin; x++ {
		if ys[x] < ys[best] {
			best = x
		}
	}
	return best
}

// drawGlowDot draws a crisp anti-aliased luminous dot centered at (cx, cy).
func drawGlowDot(buf *image.NRGBA, cx, cy float64, col, bg color.NRGBA, dark bool) {
	pw, ph := buf.Rect.Dx(), buf.Rect.Dy()
	outer := 6.6
	if dark {
		outer = 10.5
	}
	x0 := max(int(math.Floor(cx-outer-1)), 0)
	x1 := min(int(math.Ceil(cx+outer+1)), pw-1)
	y0 := max(int(math.Floor(cy-outer-1)), 0)
	y1 := min(int(math.Ceil(cy+outer+1)), ph-1)
	for py := y0; py <= y1; py++ {
		for px := x0; px <= x1; px++ {
			d := math.Hypot(float64(px)-cx, float64(py)-cy)
			if dark && d < outer {
				u := 1 - d/outer
				blendPixel(buf, px, py, col, u*u*0.32)
			}
			// Crisp surface halo ring separating the bead from the wave.
			if d < 6.4 {
				cov := min(max(6.4-d, 0), 1)
				blendPixel(buf, px, py, bg, cov*0.92)
			}
			// Crisp luminous core bead.
			if d < 4.7 {
				cov := min(max(4.7-d, 0), 1)
				blendPixel(buf, px, py, col, cov)
			}
		}
	}
}

// washLUT is the gradient wash's opacity curve in 256 steps, so the raster
// need not call math.Pow for every pixel under the waves.
var washLUT = func() (lut [256]float64) {
	for i := range lut {
		lut[i] = math.Pow(1-float64(i)/255, 1.65)
	}
	return lut
}()

// washFalloff is the wash's opacity at depth t in [0, 1] below the wave,
// relative to its top: (1-t)^1.65, to within 0.0033.
func washFalloff(t float64) float64 { return washLUT[int(t*255+0.5)] }

// blendPixel composites col at opacity alpha over buf[x,y] using Porter-Duff SrcOver.
func blendPixel(buf *image.NRGBA, x, y int, c color.NRGBA, alpha float64) {
	if alpha <= 0 || c.A == 0 || x < 0 || y < 0 || x >= buf.Rect.Dx() || y >= buf.Rect.Dy() {
		return
	}
	sa := min(alpha, 1) * float64(c.A) / 255
	i := buf.PixOffset(x, y)
	p := buf.Pix[i : i+4 : i+4]
	if p[3] == 0 {
		p[0], p[1], p[2], p[3] = c.R, c.G, c.B, uint8(sa*255+0.5)
		return
	}
	// The weights of source and destination sum to the result's opacity,
	// so every channel stays within 0..255 without clamping.
	db := float64(p[3]) / 255 * (1 - sa)
	oa := sa + db
	inv := 1 / oa
	p[0] = uint8((float64(c.R)*sa+float64(p[0])*db)*inv + 0.5)
	p[1] = uint8((float64(c.G)*sa+float64(p[1])*db)*inv + 0.5)
	p[2] = uint8((float64(c.B)*sa+float64(p[2])*db)*inv + 0.5)
	p[3] = uint8(oa*255 + 0.5)
}
