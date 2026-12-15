package gui

import (
	"fmt"
	"image/color"
	"strconv"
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
	{"±95% CI", func(t *bench.Timing) string { return numText(t.CI95, t.N) }},
	{"Median", func(t *bench.Timing) string { return numText(t.Median, t.N) }},
	{"p95", func(t *bench.Timing) string { return numText(t.P95, t.N) }},
	{"p99", func(t *bench.Timing) string { return numText(t.P99, t.N) }},
	{"Min", func(t *bench.Timing) string { return numText(t.Min, t.N) }},
	{"Max", func(t *bench.Timing) string { return numText(t.Max, t.N) }},
	{"Std dev", func(t *bench.Timing) string { return numText(t.StdDev, t.N) }},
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
	kind    bench.Kind

	title               *widget.Label
	spec                *secondaryText
	copyBtn             *widget.Button
	copyTimer           *time.Timer
	closed              bool // the window has closed; no feedback may outlive it
	rank, proto, system *pillBadge
	state               *secondaryText

	callout         *fyne.Container
	calloutBar      *themedRect
	calloutHead     *themedText
	calloutBody     *themedText
	kinds           *segmented
	spark           *sparkline
	sparkNote       *themedText
	cells           [][3]*themedText
	nx, rebind, sec *checkRow
	conn            *checkRow
}

func newResolverInspector() *resolverInspector {
	in := &resolverInspector{
		title:       widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		spec:        newSecondaryText("", theme.SizeNameCaptionText),
		rank:        newPill("", toneNeutral, fyne.TextStyle{Monospace: true}),
		proto:       newPill("", toneNeutral, fyne.TextStyle{Bold: true}),
		system:      newPill("Your DNS", toneAccent, fyne.TextStyle{Bold: true}),
		state:       caption(""),
		calloutBar:  newThemedRect(colorTextMuted, "", 1),
		calloutHead: newThemedText("", theme.ColorNameForeground, theme.SizeNameText, fyne.TextStyle{Monospace: true, Bold: true}),
		calloutBody: newThemedText("", colorTextSecondary, theme.SizeNameCaptionText, fyne.TextStyle{}),
		spark:       newSparkline(),
		sparkNote:   monoText("", colorTextMuted, theme.SizeNameCaptionText),
		nx:          newCheckRow("NXDOMAIN"),
		rebind:      newCheckRow("Rebinding"),
		sec:         newCheckRow("DNSSEC"),
		conn:        newCheckRow("Connection"),
	}
	in.title.SizeName = theme.SizeNameSubHeadingText
	in.title.Truncation = fyne.TextTruncateEllipsis
	in.spec.seg.Style.TextStyle.Monospace = true
	in.spec.Truncation = fyne.TextTruncateEllipsis
	in.copyBtn = widget.NewButtonWithIcon("Copy", theme.ContentCopyIcon(), in.copySpec)
	in.copyBtn.Importance = widget.LowImportance
	in.kinds = newSegmented([]string{"Cached", "Uncached", ".com"}, func(i int) {
		in.kind = bench.Kind(i)
		in.refreshSamples()
	})

	in.calloutBar.min = fyne.NewSize(3, 0)
	in.callout = container.NewStack(
		newThemedRect(colorPanel, "", 4),
		container.NewBorder(nil, nil, in.calloutBar, nil,
			container.New(layout.NewCustomPaddedLayout(6, 6, 10, 8),
				container.New(layout.NewCustomPaddedVBoxLayout(2), in.calloutHead, in.calloutBody))),
	)

	header := container.New(layout.NewCustomPaddedVBoxLayout(4),
		in.title,
		container.NewBorder(nil, nil, nil, in.copyBtn, in.spec),
		container.New(layout.NewCustomPaddedHBoxLayout(4), in.rank, in.proto, in.system),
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
		grid.Add(newThemedText(s.name, colorTextSecondary, theme.SizeNameCaptionText, fyne.TextStyle{}))
		for k := range in.cells[i] {
			c := monoText("—", theme.ColorNameForeground, theme.SizeNameText)
			c.SetAlignment(fyne.TextAlignTrailing)
			in.cells[i][k] = c
			grid.Add(c)
		}
	}

	in.content = container.New(layout.NewCustomPaddedVBoxLayout(7),
		header,
		in.callout,
		section("RTT samples", in.kinds),
		in.spark,
		in.sparkNote,
		section("Statistics", nil),
		grid,
		section("Checks", nil),
		in.nx.root, in.rebind.root, in.sec.root, in.conn.root,
	)
	note := caption("Select a resolver in the chart or table to inspect it.")
	note.seg.Style.Alignment = fyne.TextAlignCenter
	in.empty = container.NewCenter(container.New(fixedWidth(inspectorW-48), note))
	scroll := container.NewVScroll(container.New(layout.NewCustomPaddedLayout(10, 12, 14, 14), in.content))
	in.root = container.New(fixedWidth(inspectorW), onFill(colorRail, container.NewStack(scroll, in.empty)))
	in.show(nil, "")
	return in
}

// section is a small uppercase heading over a hairline, with an optional
// control on the right.
func section(title string, control fyne.CanvasObject) fyne.CanvasObject {
	row := container.NewBorder(nil, nil, container.NewCenter(sectionLabel(title)), control)
	return container.New(layout.NewCustomPaddedVBoxLayout(6), newHairline(false), row)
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

	// Showing or hiding a part changes the layout; text changes only
	// resize, which the canvas handles.
	relayout := false
	show := func(o fyne.CanvasObject, on bool) {
		if setVisible(o, on) {
			relayout = true
		}
	}

	in.title.SetText(row.title)
	in.spec.SetText(row.key)
	show(in.rank, row.rank > 0)
	in.rank.set(fmt.Sprintf("#%d of %d", row.rank, v.measured), toneNeutral)
	in.proto.set(res.Resolver.Protocol.Label(), toneNeutral)
	show(in.system, res.Resolver.System)
	state := stateText(row)
	if res.Measured() {
		state += " · " + percentText(res.Reliability()) + " answered"
	}
	in.state.SetText(state)

	d, ok := v.deltaVsBaseline(row)
	show(in.callout, ok)
	if ok {
		in.calloutHead.SetText(deltaText(d.ms) + " per lookup vs Your DNS")
		switch {
		case d.faster:
			in.calloutBar.setFill(toneGood.color())
			in.calloutBody.SetText("Faster, 95% confidence · p " + pRelation(d.p))
		case d.slower:
			in.calloutBar.setFill(toneWarn.color())
			in.calloutBody.SetText("Slower, 95% confidence · p " + pRelation(d.p))
		default:
			in.calloutBar.setFill(toneNeutral.color())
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

// setKind shows the samples of lookup kind k.
func (in *resolverInspector) setKind(k bench.Kind) { in.kinds.Select(int(k)) }

func (in *resolverInspector) refreshSamples() {
	if in.row == nil {
		return
	}
	t := in.row.res.Timing(in.kind)
	in.spark.set(t.Samples, t.Median, t.P95, seriesColor(in.kind))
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
	in.copyBtn.SetIcon(theme.ConfirmIcon())
	if in.copyTimer != nil {
		in.copyTimer.Stop()
	}
	// The timer's own goroutine only hands over to the UI goroutine, which
	// owns every field read here.
	in.copyTimer = time.AfterFunc(copiedFor, func() {
		fyne.Do(func() {
			if !in.closed {
				in.resetCopy()
			}
		})
	})
}

// close ends the Copy button's feedback for good, as the window closes.
func (in *resolverInspector) close() {
	in.closed = true
	in.resetCopy()
}

// resetCopy ends the Copy button's feedback.
func (in *resolverInspector) resetCopy() {
	if in.copyTimer != nil {
		in.copyTimer.Stop()
		in.copyTimer = nil
	}
	if in.copyBtn.Text != "Copy" {
		in.copyBtn.SetText("Copy")
		in.copyBtn.SetIcon(theme.ContentCopyIcon())
	}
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
		pill:   newPill("", toneNeutral, fyne.TextStyle{Bold: true}),
		detail: monoText("", colorTextMuted, theme.SizeNameCaptionText),
	}
	label := container.New(fixedWidth(84), newThemedText(name, colorTextSecondary, theme.SizeNameCaptionText, fyne.TextStyle{}))
	c.root = container.NewBorder(nil, nil, container.NewCenter(label), nil,
		container.New(layout.NewCustomPaddedHBoxLayout(8), c.pill, container.NewCenter(c.detail)))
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

// sparkline plots round-trip times in the order they were taken, against
// a dashed median line and a p95 line over a shaded tail band.
type sparkline struct {
	widget.BaseWidget
	samples     []float64
	median, p95 float64
	series      fyne.ThemeColorName
}

func newSparkline() *sparkline {
	s := &sparkline{series: colorSeriesCached}
	s.ExtendBaseWidget(s)
	return s
}

// set plots samples, which the sparkline keeps and must not change.
func (s *sparkline) set(samples []float64, median, p95 float64, series fyne.ThemeColorName) {
	s.samples, s.median, s.p95, s.series = samples, median, p95, series
	s.Refresh()
}

func (s *sparkline) CreateRenderer() fyne.WidgetRenderer {
	text := func() *canvas.Text {
		t := canvas.NewText("", color.Transparent)
		t.TextStyle.Monospace = true
		t.Alignment = fyne.TextAlignTrailing
		return t
	}
	return &sparklineRenderer{
		s:     s,
		frame: canvas.NewRectangle(color.Transparent),
		band:  canvas.NewRectangle(color.Transparent),
		dot:   canvas.NewCircle(color.Transparent),
		p95:   canvas.NewLine(color.Transparent),
		hi:    text(),
		lo:    text(),
		none:  canvas.NewText("No samples yet", color.Transparent),
	}
}

// Sparkline metrics.
const (
	sparkH      = 76
	sparkGutter = 40 // room for the axis labels
	sparkPad    = 6
	sparkDash   = 3
)

type sparklineRenderer struct {
	s            *sparkline
	frame, band  *canvas.Rectangle // band shades the tail above p95
	trace        []*canvas.Line    // one segment between each pair of samples
	dashes       []*canvas.Line    // the median line
	dot          *canvas.Circle    // a lone sample
	p95          *canvas.Line
	hi, lo, none *canvas.Text
	objects      []fyne.CanvasObject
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
	r.frame.FillColor = themeColor(th, colorSurface)
	r.frame.StrokeColor, r.frame.StrokeWidth = themeColor(th, colorBorder), 1
	r.frame.CornerRadius = 4
	r.frame.Resize(size)
	r.objects = append(r.objects[:0], r.frame)

	muted := themeColor(th, colorTextMuted)
	small := th.Size(theme.SizeNameCaptionText)
	n := len(s.samples)
	if size.Width <= sparkGutter+sparkPad {
		return // not laid out yet
	}
	if n == 0 {
		r.none.Color, r.none.TextSize = muted, small
		ts := r.none.MinSize()
		r.none.Move(fyne.NewPos((size.Width-ts.Width)/2, (size.Height-ts.Height)/2))
		r.none.Resize(ts)
		r.objects = append(r.objects, r.none)
		return
	}

	lo, hi := s.samples[0], s.samples[0]
	for _, v := range s.samples {
		lo, hi = min(lo, v), max(hi, v)
	}
	if hi-lo < 0.1 {
		lo, hi = lo-0.05, hi+0.05
	}
	x0, x1 := float32(sparkGutter), size.Width-sparkPad
	y0, y1 := float32(sparkPad), size.Height-sparkPad
	y := func(v float64) float32 { return clamp(y1-float32((v-lo)/(hi-lo))*(y1-y0), y0, y1) }

	labelH := fyne.MeasureText("0", small, fyne.TextStyle{Monospace: true}).Height
	for _, l := range []struct {
		t   *canvas.Text
		v   float64
		top float32
	}{{r.hi, hi, y0 - 2}, {r.lo, lo, y1 - labelH + 2}} {
		l.t.Text = strconv.FormatFloat(l.v, 'f', 1, 64)
		l.t.Color, l.t.TextSize = muted, small
		l.t.Move(fyne.NewPos(0, l.top))
		l.t.Resize(fyne.NewSize(sparkGutter-6, labelH))
		r.objects = append(r.objects, l.t)
	}

	// The tail band and p95 line, then the dashed median, under the trace.
	series := themeColor(th, s.series)
	py := y(s.p95)
	r.band.FillColor = withAlpha(series, 0x16)
	r.band.Move(fyne.NewPos(x0, y0))
	r.band.Resize(fyne.NewSize(x1-x0, py-y0))
	r.p95.StrokeColor, r.p95.StrokeWidth = withAlpha(series, 0x66), 1
	r.p95.Position1, r.p95.Position2 = fyne.NewPos(x0, py), fyne.NewPos(x1, py)
	r.objects = append(r.objects, r.band, r.p95)
	my := y(s.median)
	ink := withAlpha(themeColor(th, theme.ColorNameForeground), 0x80)
	nd := int((x1-x0)/(2*sparkDash)) + 1
	for len(r.dashes) < nd {
		r.dashes = append(r.dashes, canvas.NewLine(color.Transparent))
	}
	for i, d := range r.dashes[:nd] {
		dx := x0 + float32(i*2*sparkDash)
		d.StrokeColor, d.StrokeWidth = ink, 1
		d.Position1, d.Position2 = fyne.NewPos(dx, my), fyne.NewPos(min(dx+sparkDash, x1), my)
		r.objects = append(r.objects, d)
	}

	if n == 1 {
		r.dot.FillColor = series
		r.dot.Move(fyne.NewPos((x0+x1)/2-2.5, y(s.samples[0])-2.5))
		r.dot.Resize(fyne.NewSize(5, 5))
		r.objects = append(r.objects, r.dot)
		return
	}
	for len(r.trace) < n-1 {
		r.trace = append(r.trace, canvas.NewLine(color.Transparent))
	}
	step := (x1 - x0) / float32(n-1)
	prev := fyne.NewPos(x0, y(s.samples[0]))
	for i, l := range r.trace[:n-1] {
		next := fyne.NewPos(x0+float32(i+1)*step, y(s.samples[i+1]))
		l.StrokeColor, l.StrokeWidth = series, 1.25
		l.Position1, l.Position2 = prev, next
		r.objects = append(r.objects, l)
		prev = next
	}
}
