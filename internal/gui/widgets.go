package gui

import (
	"image/color"
	"math"
	"slices"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/bench"
)

// Chrome heights.
const (
	headerH  = 48 // the window's header
	stripH   = 64 // a workspace's summary strip
	toolbarH = 42 // a workspace's toolbar
	footerH  = 30 // the chart's legend
)

// fixedWidth is a layout that stacks its objects at a set width and the
// height of the tallest.
type fixedWidth float32

func (w fixedWidth) MinSize(objs []fyne.CanvasObject) fyne.Size {
	h := float32(0)
	for _, o := range objs {
		if o.Visible() {
			h = max(h, o.MinSize().Height)
		}
	}
	return fyne.NewSize(float32(w), h)
}

func (fixedWidth) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	for _, o := range objs {
		o.Move(fyne.Position{})
		o.Resize(size)
	}
}

// vcenter is a layout that stretches its objects across the width and
// centers them vertically at their own height.
type vcenter struct{}

func (vcenter) MinSize(objs []fyne.CanvasObject) fyne.Size {
	var s fyne.Size
	for _, o := range objs {
		if o.Visible() {
			s = s.Max(o.MinSize())
		}
	}
	return s
}

func (vcenter) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	for _, o := range objs {
		h := min(o.MinSize().Height, size.Height)
		o.Move(fyne.NewPos(0, (size.Height-h)/2))
		o.Resize(fyne.NewSize(size.Width, h))
	}
}

// inlineFit is a layout that sets objects side by side, gap apart and
// centered vertically, giving the first whatever width the others leave,
// up to its natural width. It keeps a badge right after a title that
// shortens itself to fit.
type inlineFit float32

// naturalSizer is an object that can say how wide it would like to be
// when its MinSize does not, such as text that shortens to fit.
type naturalSizer interface{ naturalWidth() float32 }

func (g inlineFit) MinSize(objs []fyne.CanvasObject) fyne.Size {
	var w, h float32
	n := 0
	for _, o := range objs {
		if !o.Visible() {
			continue
		}
		m := o.MinSize()
		w, h = w+m.Width, max(h, m.Height)
		n++
	}
	if n > 1 {
		w += float32(n-1) * float32(g)
	}
	return fyne.NewSize(w, h)
}

func (g inlineFit) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	var rest float32
	first := true
	for _, o := range objs {
		if !o.Visible() {
			continue
		}
		if !first {
			rest += o.MinSize().Width + float32(g)
		}
		first = false
	}
	x := float32(0)
	first = true
	for _, o := range objs {
		if !o.Visible() {
			continue
		}
		m := o.MinSize()
		w := m.Width
		if first {
			natural := m.Width
			if ns, ok := o.(naturalSizer); ok {
				natural = max(natural, ns.naturalWidth())
			}
			w = max(min(natural, size.Width-rest), 0)
		}
		h := min(m.Height, size.Height)
		o.Move(fyne.NewPos(x, (size.Height-h)/2))
		o.Resize(fyne.NewSize(w, h))
		x += w + float32(g)
		first = false
	}
}

// bulletLayout sets a small mark before a block of lines: the mark
// centered on the first line, and every line from one left edge, gap
// after the mark. Its objects are the mark, then the block.
type bulletLayout struct {
	first fyne.CanvasObject // the block's first line
	gap   float32
}

func (l bulletLayout) MinSize(objs []fyne.CanvasObject) fyne.Size {
	if len(objs) < 2 {
		return fyne.Size{}
	}
	mark, block := objs[0].MinSize(), objs[1].MinSize()
	return fyne.NewSize(mark.Width+l.gap+block.Width, max(mark.Height, block.Height))
}

func (l bulletLayout) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	if len(objs) < 2 {
		return
	}
	mark, block := objs[0], objs[1]
	m := mark.MinSize()
	mark.Move(fyne.NewPos(0, (l.first.MinSize().Height-m.Height)/2))
	mark.Resize(m)
	x := m.Width + l.gap
	block.Move(fyne.NewPos(x, 0))
	block.Resize(fyne.NewSize(max(size.Width-x, 0), size.Height))
}

// flushBorder is a border layout without padding, so that strips, bars
// and panes meet edge to edge at their hairlines. Any edge may be nil; the
// other objects fill the center.
type flushBorder struct{ top, bottom, left, right fyne.CanvasObject }

// newFlushBorder lays out center within top, bottom, left and right, as
// container.NewBorder does but without the padding between them.
func newFlushBorder(top, bottom, left, right fyne.CanvasObject, center ...fyne.CanvasObject) *fyne.Container {
	objs := center
	for _, o := range []fyne.CanvasObject{top, bottom, left, right} {
		if o != nil {
			objs = append(objs, o)
		}
	}
	return container.New(flushBorder{top, bottom, left, right}, objs...)
}

func shown(o fyne.CanvasObject) bool { return o != nil && o.Visible() }

func (l flushBorder) isEdge(o fyne.CanvasObject) bool {
	return o == l.top || o == l.bottom || o == l.left || o == l.right
}

func (l flushBorder) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	var top, bottom, left, right float32
	if shown(l.top) {
		top = l.top.MinSize().Height
		l.top.Move(fyne.NewPos(0, 0))
		l.top.Resize(fyne.NewSize(size.Width, top))
	}
	if shown(l.bottom) {
		bottom = l.bottom.MinSize().Height
		l.bottom.Move(fyne.NewPos(0, size.Height-bottom))
		l.bottom.Resize(fyne.NewSize(size.Width, bottom))
	}
	middle := max(size.Height-top-bottom, 0)
	if shown(l.left) {
		left = l.left.MinSize().Width
		l.left.Move(fyne.NewPos(0, top))
		l.left.Resize(fyne.NewSize(left, middle))
	}
	if shown(l.right) {
		right = l.right.MinSize().Width
		l.right.Move(fyne.NewPos(size.Width-right, top))
		l.right.Resize(fyne.NewSize(right, middle))
	}
	for _, o := range objs {
		if !l.isEdge(o) {
			o.Move(fyne.NewPos(left, top))
			o.Resize(fyne.NewSize(max(size.Width-left-right, 0), middle))
		}
	}
}

func (l flushBorder) MinSize(objs []fyne.CanvasObject) fyne.Size {
	var center fyne.Size
	for _, o := range objs {
		if !l.isEdge(o) && o.Visible() {
			center = center.Max(o.MinSize())
		}
	}
	w, h := center.Width, center.Height
	if shown(l.left) {
		m := l.left.MinSize()
		w, h = w+m.Width, max(h, m.Height)
	}
	if shown(l.right) {
		m := l.right.MinSize()
		w, h = w+m.Width, max(h, m.Height)
	}
	for _, o := range []fyne.CanvasObject{l.top, l.bottom} {
		if shown(o) {
			m := o.MinSize()
			w, h = max(w, m.Width), h+m.Height
		}
	}
	return fyne.NewSize(w, h)
}

// flushVBox stacks objects with no gap between them.
func flushVBox(objs ...fyne.CanvasObject) *fyne.Container {
	return container.New(layout.NewCustomPaddedVBoxLayout(0), objs...)
}

// padded insets o by top, bottom, left and right.
func padded(top, bottom, left, right float32, o fyne.CanvasObject) *fyne.Container {
	return container.New(layout.NewCustomPaddedLayout(top, bottom, left, right), o)
}

// setVisible shows or hides o, reporting whether that changed anything.
// Its container must then be refreshed or laid out again.
func setVisible(o fyne.CanvasObject, on bool) bool {
	if on == o.Visible() {
		return false
	}
	if on {
		o.Show()
	} else {
		o.Hide()
	}
	return true
}

// relayout re-runs c's layout and repaints it without recursively
// refreshing hidden children.
func relayout(c *fyne.Container) {
	if c.Layout != nil {
		c.Layout.Layout(c.Objects, c.Size())
	}
	canvas.Refresh(c)
}

// rowList is a virtualized vertical list of uniform-height rows with no
// gap between them. It reuses row widgets across scroll and refresh
// without wrapping widget.List in a container.ThemeOverride (whose
// per-scope font caches duplicate and leak parsed font tables in Fyne).
type rowList struct {
	widget.BaseWidget
	rowH   float32
	length func() int
	create func() fyne.CanvasObject
	update func(id int, o fyne.CanvasObject)

	scroll *container.Scroll
	body   *rowListBody
}

func newRowList(rowH float32, length func() int, create func() fyne.CanvasObject, update func(int, fyne.CanvasObject)) *rowList {
	l := &rowList{rowH: rowH, length: length, create: create, update: update}
	l.body = &rowListBody{list: l}
	l.body.ExtendBaseWidget(l.body)
	l.scroll = container.NewVScroll(l.body)
	l.scroll.OnScrolled = func(fyne.Position) { l.body.Refresh() }
	l.ExtendBaseWidget(l)
	return l
}

func (l *rowList) CreateRenderer() fyne.WidgetRenderer {
	return &rowListRenderer{l: l}
}

type rowListRenderer struct {
	l       *rowList
	wantGen uint64
}

func (r *rowListRenderer) MinSize() fyne.Size {
	return fyne.NewSize(0, r.l.rowH)
}

func (r *rowListRenderer) Layout(size fyne.Size) {
	r.l.scroll.Move(fyne.Position{})
	r.l.scroll.Resize(size)
	r.clampOffset()
	r.l.body.Refresh()
}

func (r *rowListRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.l.scroll}
}

func (r *rowListRenderer) Destroy() {}

func (r *rowListRenderer) Refresh() {
	r.clampOffset()
	r.wantGen++
	r.l.body.wantGen = r.wantGen
	r.l.scroll.Refresh()
	if r.l.body.doneGen != r.wantGen {
		r.l.body.Refresh()
	}
}

func (r *rowListRenderer) clampOffset() {
	totalH := float32(r.l.length()) * r.l.rowH
	viewH := r.l.scroll.Size().Height
	maxOff := max(totalH-viewH, 0)
	if r.l.scroll.Offset.Y > maxOff {
		r.l.scroll.Offset.Y = maxOff
	}
	if r.l.scroll.Offset.Y < 0 {
		r.l.scroll.Offset.Y = 0
	}
}

type rowListBody struct {
	widget.BaseWidget
	list             *rowList
	wantGen, doneGen uint64
}

func (b *rowListBody) CreateRenderer() fyne.WidgetRenderer {
	return &rowListBodyRenderer{b: b}
}

const rowListKeepItems = 32

type rowListBodyRenderer struct {
	b       *rowListBody
	items   []fyne.CanvasObject
	objects []fyne.CanvasObject
	bound   rowListWindow // what items were last bound for
}

// rowListWindow is what a rowList's items are bound for: the rows in view,
// [first, last), at a width, for a generation of the data.
type rowListWindow struct {
	first, last int
	width       float32
	gen         uint64
}

func (r *rowListBodyRenderer) MinSize() fyne.Size {
	l := r.b.list
	return fyne.NewSize(0, float32(l.length())*l.rowH)
}

func (r *rowListBodyRenderer) Objects() []fyne.CanvasObject { return r.objects }
func (r *rowListBodyRenderer) Destroy()                     {}

func (r *rowListBodyRenderer) Layout(size fyne.Size) {
	r.b.doneGen = r.b.wantGen
	l := r.b.list
	n := l.length()
	viewH := l.scroll.Size().Height
	if n <= 0 || viewH <= 0 || size.Width <= 0 || l.rowH <= 0 {
		r.bound = rowListWindow{}
		clear(r.objects)
		r.objects = r.objects[:0]
		r.items = reuse(r.items, 0, rowListKeepItems, l.create)
		return
	}
	off := max(l.scroll.Offset.Y, 0)
	first := min(int(off/l.rowH), n)
	last := min(int(math.Ceil(float64((off+viewH)/l.rowH))), n)
	// Scrolling within the rows in view moves the body, not the rows.
	win := rowListWindow{first, last, size.Width, r.b.wantGen}
	if win == r.bound {
		return
	}
	r.bound = win
	count := max(last-first, 0)
	r.items = reuse(r.items, count, rowListKeepItems, l.create)
	clear(r.objects)
	r.objects = r.objects[:0]
	for k := range count {
		id := first + k
		it := r.items[k]
		it.Move(fyne.NewPos(0, float32(id)*l.rowH))
		it.Resize(fyne.NewSize(size.Width, l.rowH))
		l.update(id, it)
		r.objects = append(r.objects, it)
	}
}

func (r *rowListBodyRenderer) Refresh() {
	r.Layout(r.b.Size())
	canvas.Refresh(r.b)
}

// reuse returns s with at least n objects, made by mk as needed. Objects
// past n are kept for later, unless there are far more than needed, as
// after a long list is cleared: then the spare ones are let go, keeping
// keep at least.
func reuse[T any](s []T, n, keep int, mk func() T) []T {
	if len(s) > max(2*n, keep) {
		clear(s[n:])
		s = slices.Clone(s[:n])
	}
	for len(s) < n {
		s = append(s, mk())
	}
	return s
}

// newRect is a rectangle, to be styled when laid out.
func newRect() *canvas.Rectangle { return canvas.NewRectangle(color.Transparent) }

// themedRect is a rectangle whose fill and stroke follow theme colors, so
// it restyles itself when the theme or variant changes.
type themedRect struct {
	widget.BaseWidget
	fill, stroke fyne.ThemeColorName
	radius       float32
	min          fyne.Size
	rect         *canvas.Rectangle
}

func newThemedRect(fill, stroke fyne.ThemeColorName, radius float32) *themedRect {
	r := &themedRect{fill: fill, stroke: stroke, radius: radius, rect: canvas.NewRectangle(color.Transparent)}
	r.ExtendBaseWidget(r)
	return r
}

// newHairline is a 1px divider in the border color.
func newHairline(vertical bool) *themedRect {
	r := newThemedRect(colorBorder, "", 0)
	r.min = fyne.NewSize(0, 1)
	if vertical {
		r.min = fyne.NewSize(1, 0)
	}
	return r
}

// newDot is a small round status mark in tone t's color.
func newDot(t tone) *themedRect {
	r := newThemedRect(t.color(), "", 3)
	r.min = fyne.NewSize(6, 6)
	return r
}

// onFill puts content on a flat themed background.
func onFill(fill fyne.ThemeColorName, content fyne.CanvasObject) *fyne.Container {
	return container.NewStack(newThemedRect(fill, "", 0), content)
}

func (r *themedRect) setFill(fill fyne.ThemeColorName) {
	if r.fill != fill {
		r.fill = fill
		r.Refresh()
	}
}

func (r *themedRect) CreateRenderer() fyne.WidgetRenderer {
	r.style()
	return &themedRectRenderer{r}
}

func (r *themedRect) style() {
	th := r.Theme()
	r.rect.CornerRadius = r.radius
	r.rect.FillColor = color.Transparent
	if r.fill != "" {
		r.rect.FillColor = themeColor(th, r.fill)
	}
	r.rect.StrokeWidth = 0
	if r.stroke != "" {
		r.rect.StrokeColor, r.rect.StrokeWidth = themeColor(th, r.stroke), 1
	}
}

type themedRectRenderer struct{ r *themedRect }

// Layout draws the rectangle across the space, except that a small round
// mark keeps its size, centered, so it stays round in any row.
func (t *themedRectRenderer) Layout(s fyne.Size) {
	if m := t.r.min; m.Width > 0 && m.Height > 0 && t.r.radius*2 >= m.Height {
		t.r.rect.Move(fyne.NewPos((s.Width-m.Width)/2, (s.Height-m.Height)/2))
		t.r.rect.Resize(m)
		return
	}
	t.r.rect.Move(fyne.Position{})
	t.r.rect.Resize(s)
}

func (t *themedRectRenderer) MinSize() fyne.Size           { return t.r.min }
func (t *themedRectRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{t.r.rect} }
func (t *themedRectRenderer) Destroy()                     {}
func (t *themedRectRenderer) Refresh() {
	t.r.style()
	t.Layout(t.r.Size())
	t.r.rect.Refresh()
}

// themedText is one line of canvas text in a theme color and size. Text
// that truncates asks for no width, and shortens itself with an ellipsis
// to whatever it is given.
type themedText struct {
	widget.BaseWidget
	text     *canvas.Text
	full     string // the whole text; text.Text may be shortened to fit
	color    fyne.ThemeColorName
	size     fyne.ThemeSizeName
	line     fyne.ThemeSizeName // if set, the size of the text whose baseline it sits on
	truncate bool
	fitted   textFit
}

func newThemedText(s string, c fyne.ThemeColorName, size fyne.ThemeSizeName, style fyne.TextStyle) *themedText {
	t := &themedText{text: canvas.NewText(s, color.Transparent), full: s, color: c, size: size}
	t.text.TextStyle = style
	t.ExtendBaseWidget(t)
	return t
}

// monoText is themedText in the monospace face, for figures and addresses.
func monoText(s string, c fyne.ThemeColorName, size fyne.ThemeSizeName) *themedText {
	return newThemedText(s, c, size, fyne.TextStyle{Monospace: true})
}

// truncating makes t shorten itself to fit, and returns it.
func (t *themedText) truncating() *themedText {
	t.truncate = true
	return t
}

// onLine sets t on the baseline of text in size beside it, as a small
// label beside larger figures, rather than centered beside them; it takes
// that text's height. It returns t.
func (t *themedText) onLine(size fyne.ThemeSizeName) *themedText {
	t.line = size
	return t
}

// Text is the whole text, however much of it is drawn.
func (t *themedText) Text() string { return t.full }

func (t *themedText) SetText(s string) {
	if t.full != s {
		t.full = s
		t.Refresh()
	}
}

func (t *themedText) SetColor(c fyne.ThemeColorName) {
	if t.color != c {
		t.color = c
		t.Refresh()
	}
}

func (t *themedText) SetAlignment(a fyne.TextAlign) {
	t.text.Alignment = a
	t.Refresh()
}

func (t *themedText) naturalWidth() float32 {
	return fyne.MeasureText(t.full, t.Theme().Size(t.size), t.text.TextStyle).Width
}

func (t *themedText) CreateRenderer() fyne.WidgetRenderer {
	t.style()
	return &themedTextRenderer{t}
}

func (t *themedText) style() {
	th := t.Theme()
	t.text.Color = themeColor(th, t.color)
	t.text.TextSize = th.Size(t.size)
	if !t.truncate {
		t.text.Text = t.full
	}
}

type themedTextRenderer struct{ t *themedText }

func (r *themedTextRenderer) Layout(s fyne.Size) {
	t := r.t
	if t.truncate {
		t.fitted.fit(t.text, t.full, s.Width)
	}
	if t.line == "" {
		t.text.Move(fyne.Position{})
		t.text.Resize(s)
		return
	}
	// On the line's baseline, wherever the line sits in s: canvas text is
	// centered in its height.
	d := fyne.CurrentApp().Driver()
	ls, lb := d.RenderedTextSize("Ag", t.Theme().Size(t.line), t.text.TextStyle, nil)
	ts, tb := d.RenderedTextSize("Ag", t.text.TextSize, t.text.TextStyle, nil)
	t.text.Move(fyne.NewPos(0, (s.Height-ls.Height)/2+lb-tb))
	t.text.Resize(fyne.NewSize(s.Width, ts.Height))
}

func (r *themedTextRenderer) MinSize() fyne.Size {
	t := r.t
	s := t.text.MinSize()
	if t.truncate {
		s = fyne.NewSize(0, fyne.MeasureText("Ag", t.text.TextSize, t.text.TextStyle).Height)
	}
	if t.line != "" {
		s.Height = max(s.Height, fyne.MeasureText("Ag", t.Theme().Size(t.line), t.text.TextStyle).Height)
	}
	return s
}

func (r *themedTextRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{r.t.text} }
func (r *themedTextRenderer) Destroy()                     {}
func (r *themedTextRenderer) Refresh() {
	r.t.style()
	r.Layout(r.t.Size())
	r.t.text.Refresh()
}

// secondaryText is a label in the secondary text color that can wrap.
type secondaryText struct {
	widget.RichText
	seg *widget.TextSegment
}

func newSecondaryText(text string, size fyne.ThemeSizeName) *secondaryText {
	l := &secondaryText{seg: &widget.TextSegment{Text: text, Style: widget.RichTextStyle{
		ColorName: colorTextSecondary, SizeName: size, Inline: true,
	}}}
	l.Segments, l.Scroll = []widget.RichTextSegment{l.seg}, container.ScrollNone
	// Extended, it redraws itself as it is on show. Otherwise the RichText
	// in it redraws a copy of its own, and lines come and go unseen.
	l.ExtendBaseWidget(l)
	return l
}

func (l *secondaryText) SetText(s string) {
	if l.seg.Text != s {
		l.seg.Text = s
		l.Refresh()
	}
}

// caption is wrapped secondary text.
func caption(text string) *secondaryText {
	l := newSecondaryText(text, theme.SizeNameCaptionText)
	l.Wrapping = fyne.TextWrapWord
	return l
}

// title is a bold title in the subheading size.
func title(text string) *themedText {
	return newThemedText(text, theme.ColorNameForeground, theme.SizeNameSubHeadingText, fyne.TextStyle{Bold: true})
}

// sectionLabel is the small heading of a section.
func sectionLabel(text string) *themedText {
	return newThemedText(text, colorTextSecondary, theme.SizeNameCaptionText, fyne.TextStyle{Bold: true})
}

// columnHead is a table's column heading, aligned with its column.
func columnHead(text string, align fyne.TextAlign) *themedText {
	t := newThemedText(text, colorTextMuted, theme.SizeNameCaptionText, fyne.TextStyle{Bold: true})
	t.text.Alignment = align
	return t
}

// textFit is how a canvas text was last fitted: from what whole text, to
// what width, in what size and style, and the size of the text it shows.
type textFit struct {
	text        string
	width, size float32
	style       fyne.TextStyle
	shown       fyne.Size
}

// fit has t show s, shortened with an ellipsis to width, and returns the
// size of the text it shows. Unchanged, it measures nothing.
func (f *textFit) fit(t *canvas.Text, s string, width float32) fyne.Size {
	if s != f.text || width != f.width || t.TextSize != f.size || t.TextStyle != f.style {
		t.Text = ellipsize(s, t.TextSize, t.TextStyle, width)
		*f = textFit{s, width, t.TextSize, t.TextStyle, t.MinSize()}
	}
	return f.shown
}

// spacer is an empty gap of height h in a vertical layout.
func spacer(h float32) fyne.CanvasObject {
	r := newThemedRect("", "", 0)
	r.min = fyne.NewSize(0, h)
	return r
}

// tone is the meaning a badge, dot or figure carries. Color never
// carries it alone: every toned element also says what it means in words.
type tone int

const (
	toneNeutral tone = iota
	toneAccent
	toneGood
	toneWarn
	toneBad
)

// color is the color name of t's marks: dots, fills and bars.
func (t tone) color() fyne.ThemeColorName {
	switch t {
	case toneAccent:
		return theme.ColorNamePrimary
	case toneGood:
		return theme.ColorNameSuccess
	case toneWarn:
		return theme.ColorNameWarning
	case toneBad:
		return theme.ColorNameError
	}
	return colorTextMuted
}

// ink is the color name of t as text, which in the dark palette is a
// step lighter than its marks, for contrast.
func (t tone) ink() fyne.ThemeColorName {
	switch t {
	case toneAccent:
		return theme.ColorNameHyperlink
	case toneGood:
		return colorGoodInk
	case toneWarn:
		return colorWarnInk
	case toneBad:
		return colorBadInk
	}
	return colorTextSecondary
}

// colors resolves t to a badge's fill and text colors.
func (t tone) colors(th fyne.Theme) (fill, ink color.Color) {
	if t == toneNeutral {
		return themeColor(th, colorPanel), themeColor(th, colorTextSecondary)
	}
	return withAlpha(themeColor(th, t.color()), 0x22), themeColor(th, t.ink())
}

// Pill metrics.
const (
	pillPadX   = 6
	pillPadY   = 2
	pillRadius = 4
)

// stylePill colors and sizes a pill's background and label for t.
func stylePill(th fyne.Theme, bg *canvas.Rectangle, text *canvas.Text, t tone) {
	bg.FillColor, text.Color = t.colors(th)
	bg.CornerRadius = pillRadius
	text.TextSize = th.Size(theme.SizeNameCaptionText)
	text.TextStyle = fyne.TextStyle{Bold: true}
}

// pillSize is the size of a pill around text.
func pillSize(text *canvas.Text) fyne.Size {
	ts := text.MinSize()
	return fyne.NewSize(ts.Width+2*pillPadX, ts.Height+2*pillPadY)
}

// placePill lays out a styled pill with its left edge at x, centered on
// cy, and returns its size.
func placePill(bg *canvas.Rectangle, text *canvas.Text, x, cy float32) fyne.Size {
	ts := text.MinSize()
	s := pillSize(text)
	bg.Move(fyne.NewPos(x, cy-s.Height/2))
	bg.Resize(s)
	text.Move(fyne.NewPos(x+pillPadX, cy-ts.Height/2))
	text.Resize(ts)
	return s
}

// pillBadge is a compact rounded label, such as a finding's severity or a
// check's outcome. It draws at its natural size at the left of its space,
// centered vertically.
type pillBadge struct {
	widget.BaseWidget
	label string
	tone  tone
}

func newPill(label string, t tone) *pillBadge {
	p := &pillBadge{label: label, tone: t}
	p.ExtendBaseWidget(p)
	return p
}

func (p *pillBadge) set(label string, t tone) {
	if p.label != label || p.tone != t {
		p.label, p.tone = label, t
		p.Refresh()
	}
}

func (p *pillBadge) CreateRenderer() fyne.WidgetRenderer {
	r := &pillRenderer{p: p, bg: canvas.NewRectangle(color.Transparent), text: canvas.NewText("", color.Transparent)}
	r.style()
	return r
}

type pillRenderer struct {
	p    *pillBadge
	bg   *canvas.Rectangle
	text *canvas.Text
}

func (r *pillRenderer) style() {
	r.text.Text = r.p.label
	stylePill(r.p.Theme(), r.bg, r.text, r.p.tone)
}

func (r *pillRenderer) Layout(s fyne.Size)           { placePill(r.bg, r.text, 0, s.Height/2) }
func (r *pillRenderer) MinSize() fyne.Size           { return pillSize(r.text) }
func (r *pillRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{r.bg, r.text} }
func (r *pillRenderer) Destroy()                     {}
func (r *pillRenderer) Refresh() {
	r.style()
	r.Layout(r.p.Size())
	canvas.Refresh(r.p)
}

// progressH is the thickness of a thinProgress line.
const progressH = 2

// thinProgress is a precise 2px progress line along the bottom of its
// space.
type thinProgress struct {
	widget.BaseWidget
	frac float64 // 0 to 1; negative hides the line
}

func newThinProgress() *thinProgress {
	p := &thinProgress{frac: -1}
	p.ExtendBaseWidget(p)
	return p
}

func (p *thinProgress) set(frac float64) {
	if frac = min(frac, 1); frac != p.frac {
		p.frac = frac
		p.Refresh()
	}
}

func (p *thinProgress) CreateRenderer() fyne.WidgetRenderer {
	return &thinProgressRenderer{p: p, track: canvas.NewRectangle(color.Transparent), fill: canvas.NewRectangle(color.Transparent)}
}

type thinProgressRenderer struct {
	p           *thinProgress
	track, fill *canvas.Rectangle
}

func (r *thinProgressRenderer) Layout(s fyne.Size) {
	th, frac := r.p.Theme(), r.p.frac
	r.track.Hidden, r.fill.Hidden = frac < 0, frac < 0
	r.track.FillColor = themeColor(th, colorBorder)
	r.fill.FillColor = themeColor(th, theme.ColorNamePrimary)
	y := s.Height - progressH
	r.track.Move(fyne.NewPos(0, y))
	r.track.Resize(fyne.NewSize(s.Width, progressH))
	r.fill.Move(fyne.NewPos(0, y))
	r.fill.Resize(fyne.NewSize(s.Width*float32(max(frac, 0)), progressH))
}

func (r *thinProgressRenderer) MinSize() fyne.Size { return fyne.NewSize(0, progressH) }
func (r *thinProgressRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.track, r.fill}
}
func (r *thinProgressRenderer) Destroy() {}
func (r *thinProgressRenderer) Refresh() {
	r.Layout(r.p.Size())
	canvas.Refresh(r.p)
}

// legend names the marks of the chart of every kind, each keyed by the
// mark itself.
func legend(kinds []bench.Kind) *fyne.Container {
	box := container.New(layout.NewCustomPaddedHBoxLayout(14))
	for _, k := range kinds {
		box.Add(legendItem(newChartKey(k, false), kindLabel(k)))
	}
	return box
}

// legendItem is a legend's key and its label.
func legendItem(key fyne.CanvasObject, label string) *fyne.Container {
	text := newThemedText(label, colorTextSecondary, theme.SizeNameCaptionText, fyne.TextStyle{})
	return hbox(6, container.NewCenter(key), container.NewCenter(text))
}

// Legend key metrics: room for the largest mark, and for the dashes of the
// line at the user's own resolver.
const (
	keyW      = markDot + 2
	keyDashes = 3
	keyH      = keyDashes*dashLen + (keyDashes-1)*dashGap
)

// chartKey is a legend's key: the mark the chart draws for a lookup kind,
// or the dashed line it draws at the user's own resolver.
type chartKey struct {
	widget.BaseWidget
	kind     bench.Kind
	single   bool // the mean's dot of a chart of one kind, not the kind's own mark
	baseline bool // the line at the user's own resolver, not a mark
}

// newChartKey keys kind k's mark: its own in the chart of every kind, or
// in the chart of k alone, the dot of its mean.
func newChartKey(k bench.Kind, single bool) *chartKey {
	c := &chartKey{kind: k, single: single}
	c.ExtendBaseWidget(c)
	return c
}

// newBaselineKey keys the line at the user's own resolver.
func newBaselineKey() *chartKey {
	c := &chartKey{baseline: true}
	c.ExtendBaseWidget(c)
	return c
}

// setKind keys kind k instead.
func (c *chartKey) setKind(k bench.Kind) {
	if c.kind != k {
		c.kind = k
		c.Refresh()
	}
}

func (c *chartKey) CreateRenderer() fyne.WidgetRenderer {
	r := &chartKeyRenderer{c: c, mark: newRect()}
	for i := range r.dashes {
		r.dashes[i] = newRect()
	}
	return r
}

type chartKeyRenderer struct {
	c      *chartKey
	mark   *canvas.Rectangle
	dashes [keyDashes]*canvas.Rectangle
}

func (r *chartKeyRenderer) MinSize() fyne.Size { return fyne.NewSize(keyW, keyH) }

func (r *chartKeyRenderer) Layout(size fyne.Size) {
	c := r.c
	th := c.Theme()
	r.mark.Hidden = c.baseline
	for _, d := range r.dashes {
		d.Hidden = !c.baseline
	}
	if c.baseline {
		ink := withAlpha(themeColor(th, theme.ColorNamePrimary), 0x68)
		x := float32(int((size.Width - 1) / 2))
		y := (size.Height - keyH) / 2
		for i, d := range r.dashes {
			d.FillColor = ink
			d.Move(fyne.NewPos(x, y+float32(i*(dashLen+dashGap))))
			d.Resize(fyne.NewSize(1, dashLen))
		}
		return
	}
	series := themeColor(th, seriesColor(c.kind))
	var s float32
	if c.single {
		s = styleDot(r.mark, series)
	} else {
		s = styleMark(r.mark, c.kind, series)
		if c.kind == bench.Uncached {
			r.mark.FillColor = color.Transparent // the ring's hollow: nothing runs under it here
		}
	}
	place(r.mark, size.Width/2, size.Height/2, s)
}

func (r *chartKeyRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.mark, r.dashes[0], r.dashes[1], r.dashes[2]}
}
func (r *chartKeyRenderer) Destroy() {}
func (r *chartKeyRenderer) Refresh() {
	r.Layout(r.c.Size())
	canvas.Refresh(r.c)
}

// kpiGap is the space between a KPI's value and its unit.
const kpiGap = 4

// kpi is a summary figure: a small muted label over a large figure in
// Geist SemiBold, with an optional unit or note after it on the same
// baseline. It asks for at least minW, so live updates do not shift the
// figures beside it.
type kpi struct {
	widget.BaseWidget
	label, value, unit string
	ink                fyne.ThemeColorName
	minW               float32
}

func newKPI(label string, minW float32) *kpi {
	k := &kpi{label: label, value: "—", ink: theme.ColorNameForeground, minW: minW}
	k.ExtendBaseWidget(k)
	return k
}

// set shows value, followed by unit, with the value in ink.
func (k *kpi) set(value, unit string, ink fyne.ThemeColorName) {
	if k.value != value || k.unit != unit || k.ink != ink {
		k.value, k.unit, k.ink = value, unit, ink
		k.Refresh()
	}
}

func (k *kpi) CreateRenderer() fyne.WidgetRenderer {
	r := &kpiRenderer{
		k:     k,
		label: canvas.NewText("", color.Transparent),
		value: canvas.NewText("", color.Transparent),
		unit:  canvas.NewText("", color.Transparent),
	}
	r.value.TextStyle = fyne.TextStyle{Bold: true}
	r.style()
	return r
}

type kpiRenderer struct {
	k                  *kpi
	label, value, unit *canvas.Text
}

func (r *kpiRenderer) style() {
	k := r.k
	th := k.Theme()
	r.label.Text, r.value.Text, r.unit.Text = k.label, k.value, k.unit
	r.label.TextSize, r.label.Color = th.Size(theme.SizeNameCaptionText), themeColor(th, colorTextMuted)
	r.value.TextSize, r.value.Color = th.Size(theme.SizeNameHeadingText), themeColor(th, k.ink)
	r.unit.TextSize, r.unit.Color = th.Size(theme.SizeNameCaptionText), themeColor(th, colorTextMuted)
	r.unit.Hidden = k.unit == ""
}

// figureWidth is the width of the value and its unit.
func (r *kpiRenderer) figureWidth() float32 {
	w := r.value.MinSize().Width
	if r.k.unit != "" {
		w += kpiGap + r.unit.MinSize().Width
	}
	return w
}

func (r *kpiRenderer) MinSize() fyne.Size {
	w := max(r.k.minW, r.label.MinSize().Width, r.figureWidth())
	return fyne.NewSize(w, r.label.MinSize().Height+2+r.value.MinSize().Height)
}

func (r *kpiRenderer) Layout(size fyne.Size) {
	ls, vs := r.label.MinSize(), r.value.MinSize()
	top := (size.Height - (ls.Height + 2 + vs.Height)) / 2
	r.label.Move(fyne.NewPos(0, top))
	r.label.Resize(ls)
	vy := top + ls.Height + 2
	r.value.Move(fyne.NewPos(0, vy))
	r.value.Resize(vs)
	if r.k.unit != "" {
		// The unit sits on the value's baseline.
		d := fyne.CurrentApp().Driver()
		_, vb := d.RenderedTextSize(r.value.Text, r.value.TextSize, r.value.TextStyle, nil)
		us, ub := d.RenderedTextSize(r.unit.Text, r.unit.TextSize, r.unit.TextStyle, nil)
		r.unit.Move(fyne.NewPos(vs.Width+kpiGap, vy+vb-ub))
		r.unit.Resize(us)
	}
}

func (r *kpiRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.label, r.value, r.unit}
}
func (r *kpiRenderer) Destroy() {}
func (r *kpiRenderer) Refresh() {
	r.style()
	r.Layout(r.k.Size())
	canvas.Refresh(r.k)
}

// kpiRow sets KPI figures side by side, divided by short vertical
// hairlines.
func kpiRow(figures ...fyne.CanvasObject) *fyne.Container {
	row := container.New(layout.NewCustomPaddedHBoxLayout(0))
	for i, f := range figures {
		if i > 0 {
			row.Add(padded(16, 16, 0, 0, newHairline(true)))
		}
		row.Add(padded(0, 0, 18, 18, f))
	}
	return row
}

// newSummaryStrip is a workspace's summary: its title over a line about it
// on the left and KPI figures on the right, on the chrome color over a
// hairline. Refresh it when a figure changes width.
func newSummaryStrip(name, about string, right fyne.CanvasObject) *fyne.Container {
	bg := newThemedRect(colorRail, "", 0)
	bg.min = fyne.NewSize(0, stripH)
	sub := newThemedText(about, colorTextSecondary, theme.SizeNameCaptionText, fyne.TextStyle{}).truncating()
	left := container.New(vcenter{}, container.New(layout.NewCustomPaddedVBoxLayout(3), title(name), sub))
	content := padded(0, 0, 16, 2, container.NewBorder(nil, nil, nil, right, left))
	return flushVBox(container.NewStack(bg, content), newHairline(false))
}

// newBar is a workspace's toolbar: controls on the left and the right,
// centered on the surface, over a hairline.
func newBar(left, right fyne.CanvasObject) *fyne.Container {
	bg := newThemedRect(colorSurface, "", 0)
	bg.min = fyne.NewSize(0, toolbarH)
	var l, r fyne.CanvasObject
	if left != nil {
		l = container.NewCenter(left)
	}
	if right != nil {
		r = container.NewCenter(right)
	}
	return flushVBox(
		container.NewStack(bg, padded(0, 0, 16, 16, container.NewBorder(nil, nil, l, r))),
		newHairline(false))
}

// hbox sets objects side by side, gap apart.
func hbox(gap float32, objs ...fyne.CanvasObject) *fyne.Container {
	return container.New(layout.NewCustomPaddedHBoxLayout(gap), objs...)
}
