package gui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/bench"
)

// themedRect is a rectangle whose fill and stroke follow theme colors, so
// it restyles itself when the theme or variant changes.
type themedRect struct {
	widget.BaseWidget
	fill, stroke fyne.ThemeColorName
	radius       float32
	rect         *canvas.Rectangle
}

func newThemedRect(fill, stroke fyne.ThemeColorName, radius float32) *themedRect {
	r := &themedRect{fill: fill, stroke: stroke, radius: radius, rect: canvas.NewRectangle(color.Transparent)}
	r.ExtendBaseWidget(r)
	return r
}

func (r *themedRect) CreateRenderer() fyne.WidgetRenderer {
	r.style()
	return &themedRectRenderer{r}
}

func (r *themedRect) style() {
	th, v := r.Theme(), variant()
	r.rect.CornerRadius = r.radius
	r.rect.FillColor = color.Transparent
	if r.fill != "" {
		r.rect.FillColor = th.Color(r.fill, v)
	}
	r.rect.StrokeWidth = 0
	if r.stroke != "" {
		r.rect.StrokeColor, r.rect.StrokeWidth = th.Color(r.stroke, v), 1
	}
}

type themedRectRenderer struct{ r *themedRect }

func (t *themedRectRenderer) Layout(s fyne.Size)           { t.r.rect.Resize(s) }
func (t *themedRectRenderer) MinSize() fyne.Size           { return fyne.NewSize(0, 0) }
func (t *themedRectRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{t.r.rect} }
func (t *themedRectRenderer) Destroy()                     {}
func (t *themedRectRenderer) Refresh() {
	t.r.style()
	t.r.rect.Refresh()
}

// card frames content on the surface with a hairline border.
func card(content fyne.CanvasObject) fyne.CanvasObject {
	return container.NewStack(
		newThemedRect(colorSurface, colorBorder, 10),
		container.New(layout.NewCustomPaddedLayout(6, 6, 6, 6), content),
	)
}

// panel puts content on a softly filled, borderless background.
func panel(content fyne.CanvasObject, pad float32) fyne.CanvasObject {
	return container.NewStack(
		newThemedRect(colorPanel, "", 10),
		container.New(layout.NewCustomPaddedLayout(pad, pad, pad, pad), content),
	)
}

// themedText is a canvas text in a theme color and size.
type themedText struct {
	widget.BaseWidget
	text  *canvas.Text
	color fyne.ThemeColorName
	size  fyne.ThemeSizeName
	scale float32
}

func newThemedText(s string, c fyne.ThemeColorName, size fyne.ThemeSizeName, scale float32, bold bool) *themedText {
	t := &themedText{text: canvas.NewText(s, color.Transparent), color: c, size: size, scale: scale}
	t.text.TextStyle = fyne.TextStyle{Bold: bold}
	t.ExtendBaseWidget(t)
	return t
}

func (t *themedText) SetText(s string) {
	t.text.Text = s
	t.Refresh()
}

func (t *themedText) CreateRenderer() fyne.WidgetRenderer {
	t.style()
	return &themedTextRenderer{t}
}

func (t *themedText) style() {
	th := t.Theme()
	t.text.Color = th.Color(t.color, variant())
	t.text.TextSize = th.Size(t.size) * t.scale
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

// secondaryText is a label in the secondary text color.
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
	l.seg.Text = s
	l.Refresh()
}

// statTile shows one headline number: a label, the value and a detail
// line.
type statTile struct {
	root          fyne.CanvasObject
	label, detail *secondaryText
	value         *themedText
}

func newStatTile(label string) *statTile {
	t := &statTile{
		label:  newSecondaryText(label, theme.SizeNameCaptionText),
		value:  newThemedText("—", theme.ColorNameForeground, theme.SizeNameHeadingText, 1, true),
		detail: newSecondaryText("", theme.SizeNameCaptionText),
	}
	t.label.Truncation = fyne.TextTruncateEllipsis
	t.detail.Truncation = fyne.TextTruncateEllipsis
	tight := layout.NewCustomPaddedVBoxLayout(0)
	value := container.New(layout.NewCustomPaddedLayout(0, 0, 8, 8), t.value)
	t.root = panel(container.New(tight, t.label, value, t.detail), 6)
	return t
}

func (t *statTile) set(value, detail string) {
	t.value.SetText(value)
	t.detail.SetText(detail)
}

// segmented is a row of mutually exclusive choices.
type segmented struct {
	root     fyne.CanvasObject
	buttons  []*widget.Button
	selected int
	onChange func(int)
}

func newSegmented(labels []string, onChange func(int)) *segmented {
	s := &segmented{onChange: onChange}
	box := container.New(layout.NewCustomPaddedHBoxLayout(2))
	for i, l := range labels {
		b := widget.NewButton(l, func() { s.Select(i) })
		s.buttons = append(s.buttons, b)
		box.Add(b)
	}
	s.root = panel(box, 2)
	s.style()
	return s
}

// Select chooses option i, calling onChange if it changed.
func (s *segmented) Select(i int) {
	if i == s.selected {
		return
	}
	s.selected = i
	s.style()
	if s.onChange != nil {
		s.onChange(i)
	}
}

func (s *segmented) style() {
	for i, b := range s.buttons {
		if i == s.selected {
			b.Importance = widget.MediumImportance
		} else {
			b.Importance = widget.LowImportance
		}
		b.Refresh()
	}
}

// legend names the chart's series, each keyed by a swatch the shape of
// its mark.
func legend(kinds []bench.Kind) fyne.CanvasObject {
	box := container.New(layout.NewCustomPaddedHBoxLayout(14))
	for _, k := range kinds {
		sw := newThemedRect(seriesColor(k), "", 2)
		swatch := container.NewGridWrap(fyne.NewSize(12, 12), sw)
		label := newSecondaryText(kindLabel(k), theme.SizeNameText)
		item := container.New(layout.NewCustomPaddedHBoxLayout(0), container.NewCenter(swatch), label)
		box.Add(item)
	}
	return box
}

// thinProgress is a slim progress line, quieter than Fyne's progress bar.
type thinProgress struct {
	widget.BaseWidget
	frac        float64 // 0 to 1; negative hides the bar
	track, fill *themedRect
}

func newThinProgress() *thinProgress {
	p := &thinProgress{
		frac:  -1,
		track: newThemedRect(theme.ColorNameInputBackground, "", 2),
		fill:  newThemedRect(theme.ColorNamePrimary, "", 2),
	}
	p.ExtendBaseWidget(p)
	return p
}

func (p *thinProgress) set(frac float64) {
	p.frac = min(frac, 1)
	p.Refresh()
}

func (p *thinProgress) CreateRenderer() fyne.WidgetRenderer { return &thinProgressRenderer{p} }

type thinProgressRenderer struct{ p *thinProgress }

func (r *thinProgressRenderer) Layout(s fyne.Size) {
	p := r.p
	p.track.Hidden, p.fill.Hidden = p.frac < 0, p.frac < 0
	p.track.Move(fyne.NewPos(0, (s.Height-4)/2))
	p.track.Resize(fyne.NewSize(s.Width, 4))
	p.fill.Move(fyne.NewPos(0, (s.Height-4)/2))
	p.fill.Resize(fyne.NewSize(s.Width*float32(max(p.frac, 0)), 4))
}

func (r *thinProgressRenderer) MinSize() fyne.Size { return fyne.NewSize(40, 6) }
func (r *thinProgressRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.p.track, r.p.fill}
}
func (r *thinProgressRenderer) Destroy() {}
func (r *thinProgressRenderer) Refresh() {
	r.Layout(r.p.Size())
	r.p.track.Refresh()
	r.p.fill.Refresh()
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
