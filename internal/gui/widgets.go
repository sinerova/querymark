package gui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/bench"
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

// accentW is the width of the bar that marks a selected or active row.
const accentW = 3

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
	middle := size.Height - top - bottom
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
			o.Resize(fyne.NewSize(size.Width-left-right, middle))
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

// setVisible shows or hides o, reporting whether that changed anything.
// Its container must then be refreshed to lay out again.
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

func (t *themedRectRenderer) Layout(s fyne.Size)           { t.r.rect.Resize(s) }
func (t *themedRectRenderer) MinSize() fyne.Size           { return t.r.min }
func (t *themedRectRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{t.r.rect} }
func (t *themedRectRenderer) Destroy()                     {}
func (t *themedRectRenderer) Refresh() {
	t.r.style()
	t.r.rect.Refresh()
}

// themedText is one line of canvas text in a theme color and size.
type themedText struct {
	widget.BaseWidget
	text  *canvas.Text
	color fyne.ThemeColorName
	size  fyne.ThemeSizeName
}

func newThemedText(s string, c fyne.ThemeColorName, size fyne.ThemeSizeName, style fyne.TextStyle) *themedText {
	t := &themedText{text: canvas.NewText(s, color.Transparent), color: c, size: size}
	t.text.TextStyle = style
	t.ExtendBaseWidget(t)
	return t
}

// monoText is themedText in the monospace face, for numbers and addresses.
func monoText(s string, c fyne.ThemeColorName, size fyne.ThemeSizeName) *themedText {
	return newThemedText(s, c, size, fyne.TextStyle{Monospace: true})
}

func (t *themedText) SetText(s string) {
	if t.text.Text != s {
		t.text.Text = s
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

func (t *themedText) CreateRenderer() fyne.WidgetRenderer {
	t.style()
	return &themedTextRenderer{t}
}

func (t *themedText) style() {
	th := t.Theme()
	t.text.Color = themeColor(th, t.color)
	t.text.TextSize = th.Size(t.size)
}

type themedTextRenderer struct{ t *themedText }

func (r *themedTextRenderer) Layout(s fyne.Size)           { r.t.text.Resize(s) }
func (r *themedTextRenderer) MinSize() fyne.Size           { return r.t.text.MinSize() }
func (r *themedTextRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{r.t.text} }
func (r *themedTextRenderer) Destroy()                     {}
func (r *themedTextRenderer) Refresh() {
	r.t.style()
	r.t.text.Refresh()
}

// secondaryText is a label in the secondary text color that can wrap.
type secondaryText struct {
	*widget.RichText
	seg *widget.TextSegment
}

func newSecondaryText(text string, size fyne.ThemeSizeName) *secondaryText {
	seg := &widget.TextSegment{Text: text, Style: widget.RichTextStyle{
		ColorName: colorTextSecondary, SizeName: size, Inline: true,
	}}
	return &secondaryText{RichText: widget.NewRichText(seg), seg: seg}
}

func (l *secondaryText) SetText(s string) {
	if l.seg.Text != s {
		l.seg.Text = s
		l.Refresh()
	}
}

// readout is a strip's labeled figure: a small capitalized label, then
// its value in the monospace face.
func readout(label string) (*fyne.Container, *themedText) {
	value := monoText("—", theme.ColorNameForeground, theme.SizeNameText)
	name := newThemedText(label, colorTextMuted, theme.SizeNameCaptionText, fyne.TextStyle{Bold: true})
	return container.New(layout.NewCustomPaddedHBoxLayout(6), container.NewCenter(name), container.NewCenter(value)), value
}

// newStrip is a workspace's title strip: its title on the left and
// figures on the right, on the rail color over a hairline. Refresh it when
// a figure changes width.
func newStrip(title string, right fyne.CanvasObject) *fyne.Container {
	bg := newThemedRect(colorRail, "", 0)
	bg.min = fyne.NewSize(0, stripH)
	name := newThemedText(title, theme.ColorNameForeground, theme.SizeNameSubHeadingText, fyne.TextStyle{Bold: true})
	content := container.New(layout.NewCustomPaddedLayout(0, 0, 16, 16),
		container.NewBorder(nil, nil, container.NewCenter(name), right))
	return flushVBox(container.NewStack(bg, content), newHairline(false))
}

// newBar is a workspace's toolbar: controls on the surface, over a
// hairline.
func newBar(content fyne.CanvasObject) *fyne.Container {
	bg := newThemedRect(colorSurface, "", 0)
	bg.min = fyne.NewSize(0, toolbarH)
	return flushVBox(
		container.NewStack(bg, container.New(layout.NewCustomPaddedLayout(0, 0, 10, 10), content)),
		newHairline(false))
}

// fitKey is what an ellipsized text depends on.
type fitKey struct {
	text  string
	width float32
	size  float32
	style fyne.TextStyle
}

// fit sets t's text to s, shortened with an ellipsis to width. k holds
// what t was last fitted for, so unchanged text is not measured again.
func fit(t *canvas.Text, k *fitKey, s string, width float32) {
	if n := (fitKey{s, width, t.TextSize, t.TextStyle}); n != *k {
		t.Text = ellipsize(s, n.size, n.style, width)
		*k = n
	}
}

// spacer is an empty gap of height h in a vertical layout.
func spacer(h float32) fyne.CanvasObject {
	r := newThemedRect("", "", 0)
	r.min = fyne.NewSize(0, h)
	return r
}

// sectionLabel is the small muted heading of a section.
func sectionLabel(title string) *themedText {
	return newThemedText(title, colorTextMuted, theme.SizeNameCaptionText, fyne.TextStyle{Bold: true})
}

// heading is a section title.
func heading(text string) *widget.Label {
	l := widget.NewLabelWithStyle(text, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	l.SizeName = theme.SizeNameSubHeadingText
	return l
}

// caption is wrapped secondary text.
func caption(text string) *secondaryText {
	l := newSecondaryText(text, theme.SizeNameCaptionText)
	l.Wrapping = fyne.TextWrapWord
	return l
}

// tone is the meaning a badge or accent carries. Color never carries it
// alone: every toned element also says what it means in words.
type tone int

const (
	toneNeutral tone = iota
	toneAccent
	toneGood
	toneWarn
	toneBad
)

// color is the color name of t's accents.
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

// colors resolves t to a badge's fill and text colors.
func (t tone) colors(th fyne.Theme) (fill, ink color.Color) {
	switch t {
	case toneNeutral:
		return themeColor(th, colorPanel), themeColor(th, colorTextSecondary)
	case toneAccent:
		// The hyperlink teal is a step darker in light mode, for contrast
		// on the tint.
		return withAlpha(themeColor(th, theme.ColorNamePrimary), 0x24), themeColor(th, theme.ColorNameHyperlink)
	}
	ink = themeColor(th, t.color())
	return withAlpha(ink, 0x24), ink
}

// Pill metrics.
const (
	pillPadX   = 6
	pillPadY   = 1
	pillRadius = 3
)

// stylePill colors and sizes a pill's background and label for t.
func stylePill(th fyne.Theme, bg *canvas.Rectangle, text *canvas.Text, t tone) {
	bg.FillColor, text.Color = t.colors(th)
	bg.CornerRadius = pillRadius
	text.TextSize = th.Size(theme.SizeNameCaptionText)
}

// placePill lays out a styled pill with its left edge at x, centered on
// cy, and returns its size.
func placePill(bg *canvas.Rectangle, text *canvas.Text, x, cy float32) fyne.Size {
	ts := text.MinSize()
	s := fyne.NewSize(ts.Width+2*pillPadX, ts.Height+2*pillPadY)
	bg.Move(fyne.NewPos(x, cy-s.Height/2))
	bg.Resize(s)
	text.Move(fyne.NewPos(x+pillPadX, cy-ts.Height/2))
	text.Resize(ts)
	return s
}

// pillBadge is a compact rounded label, such as a protocol or a check's
// outcome. It draws at its natural size at the left of its space.
type pillBadge struct {
	widget.BaseWidget
	label string
	tone  tone
	style fyne.TextStyle
}

func newPill(label string, t tone, style fyne.TextStyle) *pillBadge {
	p := &pillBadge{label: label, tone: t, style: style}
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
	r.text.TextStyle = p.style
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

func (r *pillRenderer) Layout(s fyne.Size) { placePill(r.bg, r.text, 0, s.Height/2) }

func (r *pillRenderer) MinSize() fyne.Size {
	ts := r.text.MinSize()
	return fyne.NewSize(ts.Width+2*pillPadX, ts.Height+2*pillPadY)
}

func (r *pillRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{r.bg, r.text} }
func (r *pillRenderer) Destroy()                     {}
func (r *pillRenderer) Refresh() {
	r.style()
	r.Layout(r.p.Size())
	canvas.Refresh(r.p)
}

// Segmented control metrics.
const (
	segInset = 2
	segPadX  = 10
	segPadY  = 3
)

// segmented is a compact row of mutually exclusive choices on a track,
// the chosen one raised on a thumb. With focus, the arrow keys, Home and
// End move the choice.
type segmented struct {
	widget.BaseWidget
	labels   []string
	selected int
	hovered  int
	focused  bool
	onChange func(int)
	edges    []float32 // right edge of each segment, set by layout
}

var (
	_ fyne.Tappable      = (*segmented)(nil)
	_ fyne.Focusable     = (*segmented)(nil)
	_ desktop.Hoverable  = (*segmented)(nil)
	_ desktop.Cursorable = (*segmented)(nil)
)

func newSegmented(labels []string, onChange func(int)) *segmented {
	s := &segmented{labels: labels, hovered: -1, onChange: onChange}
	s.ExtendBaseWidget(s)
	return s
}

// Select chooses option i, calling onChange if it changed.
func (s *segmented) Select(i int) {
	if i < 0 || i >= len(s.labels) || i == s.selected {
		return
	}
	s.selected = i
	s.Refresh()
	if s.onChange != nil {
		s.onChange(i)
	}
}

func (s *segmented) segmentAt(x float32) int {
	for i, e := range s.edges {
		if x < e {
			return i
		}
	}
	return -1
}

func (s *segmented) Tapped(e *fyne.PointEvent) {
	s.Select(s.segmentAt(e.Position.X))
	if c := fyne.CurrentApp().Driver().CanvasForObject(s); c != nil {
		c.Focus(s)
	}
}

func (s *segmented) FocusGained() {
	s.focused = true
	s.Refresh()
}

func (s *segmented) FocusLost() {
	s.focused = false
	s.Refresh()
}

func (s *segmented) TypedRune(rune) {}

func (s *segmented) TypedKey(e *fyne.KeyEvent) {
	switch e.Name {
	case fyne.KeyLeft:
		s.Select(s.selected - 1)
	case fyne.KeyRight:
		s.Select(s.selected + 1)
	case fyne.KeyHome:
		s.Select(0)
	case fyne.KeyEnd:
		s.Select(len(s.labels) - 1)
	}
}

func (s *segmented) MouseIn(e *desktop.MouseEvent) { s.MouseMoved(e) }

func (s *segmented) MouseMoved(e *desktop.MouseEvent) {
	if i := s.segmentAt(e.Position.X); i != s.hovered {
		s.hovered = i
		s.Refresh()
	}
}

func (s *segmented) MouseOut() {
	s.hovered = -1
	s.Refresh()
}

func (s *segmented) Cursor() desktop.Cursor { return desktop.PointerCursor }

func (s *segmented) CreateRenderer() fyne.WidgetRenderer {
	r := &segmentedRenderer{
		s:     s,
		track: canvas.NewRectangle(color.Transparent),
		thumb: canvas.NewRectangle(color.Transparent),
	}
	r.objects = []fyne.CanvasObject{r.track, r.thumb}
	for _, l := range s.labels {
		t := canvas.NewText(l, color.Transparent)
		r.texts = append(r.texts, t)
		r.objects = append(r.objects, t)
	}
	return r
}

type segmentedRenderer struct {
	s            *segmented
	track, thumb *canvas.Rectangle
	texts        []*canvas.Text
	objects      []fyne.CanvasObject
}

// segmentWidth is the width of segment i: its label in bold, so that
// choosing it does not shift its neighbors.
func (r *segmentedRenderer) segmentWidth(i int, size float32) float32 {
	return fyne.MeasureText(r.s.labels[i], size, fyne.TextStyle{Bold: true}).Width + 2*segPadX
}

func (r *segmentedRenderer) MinSize() fyne.Size {
	size := r.s.Theme().Size(theme.SizeNameText)
	w := float32(2 * segInset)
	for i := range r.texts {
		w += r.segmentWidth(i, size)
	}
	h := fyne.MeasureText("Ag", size, fyne.TextStyle{}).Height
	return fyne.NewSize(w, h+2*segPadY+2*segInset)
}

func (r *segmentedRenderer) Layout(size fyne.Size) {
	s := r.s
	th := s.Theme()
	textSize := th.Size(theme.SizeNameText)
	natural := r.MinSize()
	y := (size.Height - natural.Height) / 2
	r.track.Move(fyne.NewPos(0, y))
	r.track.Resize(natural)
	r.track.FillColor = themeColor(th, colorPanel)
	r.track.StrokeColor, r.track.StrokeWidth = themeColor(th, colorBorder), 1
	if s.focused {
		r.track.StrokeColor, r.track.StrokeWidth = themeColor(th, theme.ColorNameFocus), 1.5
	}
	r.track.CornerRadius = 5
	r.thumb.FillColor = themeColor(th, colorThumb)
	r.thumb.StrokeColor, r.thumb.StrokeWidth = themeColor(th, colorBorder), 1
	r.thumb.CornerRadius = 4

	s.edges = s.edges[:0]
	x := float32(segInset)
	inner := natural.Height - 2*segInset
	for i, t := range r.texts {
		w := r.segmentWidth(i, textSize)
		t.TextSize = textSize
		t.TextStyle.Bold = i == s.selected
		switch {
		case i == s.selected:
			t.Color = themeColor(th, theme.ColorNameForeground)
			r.thumb.Move(fyne.NewPos(x, y+segInset))
			r.thumb.Resize(fyne.NewSize(w, inner))
		case i == s.hovered:
			t.Color = themeColor(th, theme.ColorNameForeground)
		default:
			t.Color = themeColor(th, colorTextSecondary)
		}
		ts := t.MinSize()
		t.Move(fyne.NewPos(x+(w-ts.Width)/2, y+(natural.Height-ts.Height)/2))
		t.Resize(ts)
		x += w
		s.edges = append(s.edges, x)
	}
}

func (r *segmentedRenderer) Objects() []fyne.CanvasObject { return r.objects }
func (r *segmentedRenderer) Destroy()                     {}
func (r *segmentedRenderer) Refresh() {
	r.Layout(r.s.Size())
	canvas.Refresh(r.s)
}

// navItem is a row of the navigation rail: a label with an optional count,
// marked by an accent bar when active.
type navItem struct {
	widget.BaseWidget
	label   string
	count   string // badge text; empty hides the badge
	active  bool
	hovered bool
	onTap   func()
}

var (
	_ fyne.Tappable      = (*navItem)(nil)
	_ desktop.Hoverable  = (*navItem)(nil)
	_ desktop.Cursorable = (*navItem)(nil)
)

func newNavItem(label string, onTap func()) *navItem {
	n := &navItem{label: label, onTap: onTap}
	n.ExtendBaseWidget(n)
	return n
}

func (n *navItem) setActive(on bool) {
	if n.active != on {
		n.active = on
		n.Refresh()
	}
}

func (n *navItem) setCount(s string) {
	if n.count != s {
		n.count = s
		n.Refresh()
	}
}

func (n *navItem) Tapped(*fyne.PointEvent) {
	if n.onTap != nil {
		n.onTap()
	}
}

func (n *navItem) MouseIn(*desktop.MouseEvent)    { n.setHovered(true) }
func (n *navItem) MouseMoved(*desktop.MouseEvent) {}
func (n *navItem) MouseOut()                      { n.setHovered(false) }
func (n *navItem) Cursor() desktop.Cursor         { return desktop.PointerCursor }

func (n *navItem) setHovered(on bool) {
	n.hovered = on
	n.Refresh()
}

func (n *navItem) CreateRenderer() fyne.WidgetRenderer {
	r := &navItemRenderer{
		n:         n,
		bg:        canvas.NewRectangle(color.Transparent),
		accent:    canvas.NewRectangle(color.Transparent),
		text:      canvas.NewText(n.label, color.Transparent),
		badge:     canvas.NewRectangle(color.Transparent),
		badgeText: canvas.NewText("", color.Transparent),
	}
	r.badgeText.TextStyle.Monospace = true
	r.objects = []fyne.CanvasObject{r.bg, r.accent, r.text, r.badge, r.badgeText}
	return r
}

const navItemH = 30

type navItemRenderer struct {
	n                 *navItem
	bg, accent, badge *canvas.Rectangle
	text, badgeText   *canvas.Text
	objects           []fyne.CanvasObject
}

func (r *navItemRenderer) MinSize() fyne.Size {
	ts := fyne.MeasureText(r.n.label, r.n.Theme().Size(theme.SizeNameText), fyne.TextStyle{Bold: true})
	return fyne.NewSize(ts.Width+56, navItemH)
}

func (r *navItemRenderer) Layout(size fyne.Size) {
	n := r.n
	th := n.Theme()
	r.bg.CornerRadius = 4
	switch {
	case n.active:
		r.bg.FillColor = themeColor(th, colorPanel)
	case n.hovered:
		r.bg.FillColor = themeColor(th, colorHover)
	default:
		r.bg.FillColor = color.Transparent
	}
	r.bg.Resize(size)

	r.accent.Hidden = !n.active
	r.accent.FillColor = themeColor(th, theme.ColorNamePrimary)
	r.accent.CornerRadius = 1
	r.accent.Move(fyne.NewPos(0, 7))
	r.accent.Resize(fyne.NewSize(accentW, size.Height-14))

	r.text.TextSize = th.Size(theme.SizeNameText)
	r.text.TextStyle.Bold = n.active
	r.text.Color = themeColor(th, colorTextSecondary)
	if n.active || n.hovered {
		r.text.Color = themeColor(th, theme.ColorNameForeground)
	}
	ts := r.text.MinSize()
	r.text.Move(fyne.NewPos(12, (size.Height-ts.Height)/2))
	r.text.Resize(ts)

	r.badge.Hidden, r.badgeText.Hidden = n.count == "", n.count == ""
	if n.count != "" {
		t := toneNeutral
		if n.active {
			t = toneAccent
		}
		r.badgeText.Text = n.count
		stylePill(th, r.badge, r.badgeText, t)
		w := r.badgeText.MinSize().Width + 2*pillPadX
		placePill(r.badge, r.badgeText, size.Width-8-w, size.Height/2)
	}
}

func (r *navItemRenderer) Objects() []fyne.CanvasObject { return r.objects }
func (r *navItemRenderer) Destroy()                     {}
func (r *navItemRenderer) Refresh() {
	r.Layout(r.n.Size())
	canvas.Refresh(r.n)
}

// progressH is the thickness of a thinProgress line.
const progressH = 3

// thinProgress is a precise 3px progress line.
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
	r.track.FillColor = themeColor(th, colorPanel)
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

// legend names the chart's series, each keyed by a swatch of its color.
func legend(kinds []bench.Kind) fyne.CanvasObject {
	box := container.New(layout.NewCustomPaddedHBoxLayout(12))
	for _, k := range kinds {
		sw := newThemedRect(seriesColor(k), "", 2)
		sw.min = fyne.NewSize(8, 8)
		label := newThemedText(kindLabel(k), colorTextSecondary, theme.SizeNameCaptionText, fyne.TextStyle{})
		box.Add(container.New(layout.NewCustomPaddedHBoxLayout(5), container.NewCenter(sw), container.NewCenter(label)))
	}
	return box
}
