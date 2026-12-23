package gui

import (
	"image/color"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// Querymark's controls. Every one is drawn by Querymark on the same
// metrics: controlH tall and controlRadius corners, with the same hover,
// focus and disabled states, so that buttons, inputs, drop-downs, check
// boxes and segmented controls read as one set wherever they meet. Their
// edges are hairlines in colorBorder, or none, so that they sit in the
// surface rather than on it. With the focus, each draws a focusRing-wide
// edge in theme.ColorNameFocus.

// focusRing is the stroke width of a focused control's outline.
const focusRing = 1.5

// over composites the translucent color top over base, as the hover and
// pressed overlays are drawn.
func over(base, top color.Color) color.NRGBA {
	t := color.NRGBAModel.Convert(top).(color.NRGBA)
	return mix(base, color.NRGBA{R: t.R, G: t.G, B: t.B, A: 0xff}, float64(t.A)/0xff)
}

// requestFocus focuses o in its window, if it is in one.
func requestFocus(o fyne.Focusable) {
	if c := fyne.CurrentApp().Driver().CanvasForObject(o.(fyne.CanvasObject)); c != nil {
		c.Focus(o)
	}
}

// unfocus takes the focus from o, if it has it, as when o is disabled or
// hidden, so that keys stop going to a control that shows no focus.
func unfocus(o fyne.Focusable) {
	if c := fyne.CurrentApp().Driver().CanvasForObject(o.(fyne.CanvasObject)); c != nil && c.Focused() == o {
		c.Unfocus()
	}
}

// passKey hands a key that focused control o has no use for on to its
// window's key handler, which gets the keys pressed while nothing has the
// focus. Every control passes such keys on, so that Escape, say, closes a
// dialog whichever control in it has the focus.
func passKey(o fyne.CanvasObject, e *fyne.KeyEvent) {
	if c := fyne.CurrentApp().Driver().CanvasForObject(o); c != nil {
		if f := c.OnTypedKey(); f != nil {
			f(e)
		}
	}
}

// hoverable is the part of a widget that follows the pointer, and redraws
// it as the pointer comes and goes. A disabled widget ignores the pointer.
type hoverable struct {
	widget.BaseWidget
	hovered  bool
	pressed  bool // the mouse button is down on it
	disabled bool
}

var _ desktop.Hoverable = (*hoverable)(nil)

func (h *hoverable) MouseIn(*desktop.MouseEvent)    { h.setHovered(true) }
func (h *hoverable) MouseMoved(*desktop.MouseEvent) {}
func (h *hoverable) MouseOut() {
	h.pressed = false
	h.setHovered(false)
}

func (h *hoverable) setHovered(on bool) {
	if !h.disabled && h.hovered != on {
		h.hovered = on
		h.Refresh()
	}
}

// Hide hides the widget, which forgets the pointer: shown again, perhaps
// for another row of a list, it is not left hovered or pressed.
func (h *hoverable) Hide() {
	h.hovered, h.pressed = false, false
	h.BaseWidget.Hide()
}

// presser is a control with a pressable part.
type presser interface {
	fyne.Widget
	fyne.Focusable
	press() // does what the control is for
}

// pressable is the part of a control that has it pressed: by a click, or
// with the focus by Space or Return. Disabled, it gives up the focus, so
// that keys stop going to a control that shows none.
type pressable struct {
	hoverable
	focused bool
	self    presser // the control
}

var (
	_ fyne.Tappable      = (*pressable)(nil)
	_ fyne.Focusable     = (*pressable)(nil)
	_ fyne.Disableable   = (*pressable)(nil)
	_ desktop.Cursorable = (*pressable)(nil)
)

// ExtendBaseWidget makes p part of w, which must be a presser.
func (p *pressable) ExtendBaseWidget(w fyne.Widget) {
	p.self = w.(presser)
	p.hoverable.ExtendBaseWidget(w)
}

func (p *pressable) Tapped(*fyne.PointEvent) {
	if !p.disabled {
		p.self.press()
	}
}

func (p *pressable) Cursor() desktop.Cursor {
	if p.disabled {
		return desktop.DefaultCursor
	}
	return desktop.PointerCursor
}

func (p *pressable) FocusGained()   { p.focused = true; p.Refresh() }
func (p *pressable) FocusLost()     { p.focused = false; p.Refresh() }
func (p *pressable) TypedRune(rune) {}
func (p *pressable) TypedKey(e *fyne.KeyEvent) {
	switch e.Name {
	case fyne.KeySpace, fyne.KeyReturn, fyne.KeyEnter:
		p.Tapped(nil)
	default:
		passKey(p.self, e)
	}
}

func (p *pressable) Enable()        { p.setDisabled(false) }
func (p *pressable) Disable()       { p.setDisabled(true) }
func (p *pressable) Disabled() bool { return p.disabled }

func (p *pressable) setDisabled(on bool) {
	if p.disabled == on {
		return
	}
	p.disabled = on
	p.hovered, p.pressed = false, false
	if on {
		p.focused = false
		unfocus(p.self)
	}
	p.Refresh()
}

// btnVariant is how prominent a button is.
type btnVariant int

const (
	btnSecondary btnVariant = iota // a quiet raised button for ordinary actions
	btnPrimary                     // the one main action in view, in ink
	btnGhost                       // a quiet button with no chrome until hovered
	btnDanger                      // an action that stops or destroys
)

// Button metrics.
const (
	btnPadX    = 10
	btnIconGap = 6
)

// uiButton is a push button with an optional icon. With focus, Space or
// Return presses it. A ghost button can be toggled, to show that what it
// switches is on.
type uiButton struct {
	pressable
	text     string
	icon     *icon
	variant  btnVariant
	toggled  bool
	height   float32 // of the chrome, and the width when there is no text
	minWidth float32 // the least width, so a changing label does not shift neighbors
	OnTapped func()
}

var (
	_ presser           = (*uiButton)(nil)
	_ desktop.Mouseable = (*uiButton)(nil)
)

func newButton(text string, ic *icon, v btnVariant, onTapped func()) *uiButton {
	b := &uiButton{text: text, icon: ic, variant: v, height: controlH, OnTapped: onTapped}
	b.ExtendBaseWidget(b)
	return b
}

// newIconButton is a square ghost button showing only ic.
func newIconButton(ic *icon, onTapped func()) *uiButton {
	return newButton("", ic, btnGhost, onTapped)
}

// newCopyButton is a ghost button that copies text, and says so through f.
// It keeps room to say "Copied", so that its feedback neither overflows it
// nor shifts its neighbors.
func newCopyButton(f *copyFeedback, text func() string) *uiButton {
	var b *uiButton
	b = newButton("Copied", iconCheck, btnGhost, func() { f.copy(b, text()) })
	b.minWidth = b.MinSize().Width
	b.SetText("Copy")
	b.SetIcon(iconCopy)
	return b
}

// copiedFor is how long a Copy button says "Copied".
const copiedFor = 1500 * time.Millisecond

// copyFeedback has a Copy button say "Copied" for a moment after it copied.
// Buttons that share one say it one at a time.
type copyFeedback struct {
	button *uiButton   // the button saying it, or nil
	timer  *time.Timer // ends it
	ended  int         // how often it has ended
}

// copy copies text, and has b say so.
func (f *copyFeedback) copy(b *uiButton, text string) {
	fyne.CurrentApp().Clipboard().SetContent(text)
	f.end()
	b.SetText("Copied")
	b.SetIcon(iconCheck)
	f.button = b
	ended := f.ended
	// The timer's own goroutine only hands over to the UI goroutine, which
	// owns the fields.
	f.timer = time.AfterFunc(copiedFor, func() { fyne.Do(func() { f.expire(ended) }) })
}

// expire ends the feedback that started after it had ended so many times.
// A timer can fire just as the feedback ends, too late to be stopped: it
// must not cut a newer one short.
func (f *copyFeedback) expire(ended int) {
	if f.ended == ended {
		f.end()
	}
}

// end has the button, if any, say Copy again.
func (f *copyFeedback) end() {
	if f.button == nil {
		return
	}
	f.timer.Stop()
	f.button.SetText("Copy")
	f.button.SetIcon(iconCopy)
	f.button, f.timer = nil, nil
	f.ended++
}

// Text is the button's label.
func (b *uiButton) Text() string { return b.text }

func (b *uiButton) SetText(s string) {
	if b.text != s {
		b.text = s
		b.Refresh()
	}
}

func (b *uiButton) SetIcon(ic *icon) {
	if b.icon != ic {
		b.icon = ic
		b.Refresh()
	}
}

func (b *uiButton) SetVariant(v btnVariant) {
	if b.variant != v {
		b.variant = v
		b.Refresh()
	}
}

// SetToggled shows the button as on or off.
func (b *uiButton) SetToggled(on bool) {
	if b.toggled != on {
		b.toggled = on
		b.Refresh()
	}
}

func (b *uiButton) press() {
	if b.OnTapped != nil {
		b.OnTapped()
	}
}

func (b *uiButton) MouseDown(e *desktop.MouseEvent) {
	// Only the primary button taps, so only it shows a press.
	if !b.disabled && e.Button == desktop.MouseButtonPrimary {
		b.pressed = true
		b.Refresh()
	}
}

func (b *uiButton) MouseUp(*desktop.MouseEvent) {
	if b.pressed {
		b.pressed = false
		b.Refresh()
	}
}

func (b *uiButton) CreateRenderer() fyne.WidgetRenderer {
	r := &uiButtonRenderer{
		b:    b,
		bg:   canvas.NewRectangle(color.Transparent),
		img:  newIconImage(),
		text: canvas.NewText("", color.Transparent),
	}
	r.style()
	return r
}

type uiButtonRenderer struct {
	b    *uiButton
	bg   *canvas.Rectangle
	img  *canvas.Image
	text *canvas.Text
}

// colors resolves the button's fill, edge and ink for its variant and
// state. A nil edge draws none.
func (r *uiButtonRenderer) colors(th fyne.Theme) (fill, edge, ink color.Color) {
	b := r.b
	c := func(n fyne.ThemeColorName) color.Color { return themeColor(th, n) }
	switch b.variant {
	case btnPrimary, btnDanger:
		// The main action is drawn in ink, in high contrast, so that the
		// accent stays for focus, selection and data.
		hover := c(colorCTAHover)
		fill, ink = c(colorCTABg), c(colorCTAFg)
		if b.variant == btnDanger {
			fill, hover, ink = c(theme.ColorNameError), c(colorDangerHover), c(theme.ColorNameForegroundOnError)
		}
		switch {
		case b.disabled:
			fill, ink = c(colorPanel), c(theme.ColorNameDisabled)
		case b.pressed:
			fill = mix(hover, ink, 0.12) // a step past hover, toward the ink
		case b.hovered:
			fill = hover
		}
	case btnSecondary:
		fill, edge, ink = c(colorPanel), c(colorBorder), c(theme.ColorNameForeground)
		switch {
		case b.disabled:
			ink = c(theme.ColorNameDisabled)
		case b.pressed:
			fill = over(fill, c(theme.ColorNamePressed))
		case b.hovered:
			fill = over(fill, c(theme.ColorNameHover))
		}
	default: // btnGhost
		fill, ink = color.Transparent, c(colorTextSecondary)
		if b.toggled {
			// On, it is raised a step, with no edge.
			fill, ink = c(colorPanel), c(theme.ColorNameForeground)
		}
		switch {
		case b.disabled:
			ink = c(theme.ColorNameDisabled)
		case b.pressed:
			fill, ink = over(c(colorHover), c(theme.ColorNamePressed)), c(theme.ColorNameForeground)
		case b.hovered:
			fill, ink = c(colorHover), c(theme.ColorNameForeground)
		}
	}
	return fill, edge, ink
}

func (r *uiButtonRenderer) style() {
	b := r.b
	th := b.Theme()
	fill, edge, ink := r.colors(th)
	r.bg.FillColor, r.bg.CornerRadius = fill, controlRadius
	r.bg.StrokeColor, r.bg.StrokeWidth = edge, 0
	if edge != nil {
		r.bg.StrokeWidth = 1
	}
	if b.focused && !b.disabled {
		r.bg.StrokeColor, r.bg.StrokeWidth = themeColor(th, theme.ColorNameFocus), focusRing
	}
	r.text.Text, r.text.Color = b.text, ink
	r.text.TextSize = th.Size(theme.SizeNameText)
	r.text.TextStyle.Bold = b.variant == btnPrimary || b.variant == btnDanger
	r.text.Hidden = b.text == ""
	if setIcon(r.img, b.icon, ink) {
		r.img.Refresh()
	}
}

// contentWidth is the width of the icon and the label together.
func (r *uiButtonRenderer) contentWidth() float32 {
	w := float32(0)
	if r.b.icon != nil {
		w += iconSize
	}
	if r.b.text != "" {
		if w > 0 {
			w += btnIconGap
		}
		w += r.text.MinSize().Width
	}
	return w
}

func (r *uiButtonRenderer) MinSize() fyne.Size {
	w := r.b.height
	if r.b.text != "" {
		w = r.contentWidth() + 2*btnPadX
	}
	return fyne.NewSize(max(w, r.b.minWidth), r.b.height)
}

func (r *uiButtonRenderer) Layout(size fyne.Size) {
	h := min(r.b.height, size.Height)
	top := (size.Height - h) / 2
	r.bg.Move(fyne.NewPos(0, top))
	r.bg.Resize(fyne.NewSize(size.Width, h))
	x := (size.Width - r.contentWidth()) / 2
	cy := size.Height / 2
	if r.b.icon != nil {
		r.img.Move(fyne.NewPos(x, cy-iconSize/2))
		r.img.Resize(fyne.NewSquareSize(iconSize))
		x += iconSize + btnIconGap
	}
	ts := r.text.MinSize()
	r.text.Move(fyne.NewPos(x, cy-ts.Height/2))
	r.text.Resize(ts)
}

func (r *uiButtonRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.bg, r.img, r.text}
}
func (r *uiButtonRenderer) Destroy() {}
func (r *uiButtonRenderer) Refresh() {
	r.style()
	r.Layout(r.b.Size())
	canvas.Refresh(r.b)
}

// inputEntry is the Entry inside a uiInput: it strips Fyne's own box
// and border chrome so uiInput can draw the frame shared by every
// control, without needing a container.ThemeOverride (which would
// duplicate Fyne's font caches).
type inputEntry struct {
	widget.Entry
	onFocus    func(bool)
	onShortcut func(fyne.Shortcut)
}

func (e *inputEntry) CreateRenderer() fyne.WidgetRenderer {
	r := &bareEntryRenderer{WidgetRenderer: e.Entry.CreateRenderer()}
	r.strip()
	return r
}

// bareEntryRenderer wraps widget.Entry's renderer and hides its box and
// border rectangles so the surrounding uiInput frame is the only chrome.
type bareEntryRenderer struct {
	fyne.WidgetRenderer
}

func (r *bareEntryRenderer) strip() {
	objs := r.Objects()
	if len(objs) < 2 {
		return
	}
	if box, ok := objs[0].(*canvas.Rectangle); ok {
		box.FillColor = color.Transparent
		box.Hide()
	}
	if border, ok := objs[1].(*canvas.Rectangle); ok {
		border.FillColor = color.Transparent
		border.StrokeColor = color.Transparent
		border.StrokeWidth = 0
		border.Hide()
	}
}

func (r *bareEntryRenderer) Layout(size fyne.Size) {
	r.WidgetRenderer.Layout(size)
	r.strip()
}

func (r *bareEntryRenderer) Refresh() {
	r.WidgetRenderer.Refresh()
	r.strip()
}

func (e *inputEntry) FocusGained() {
	e.Entry.FocusGained()
	e.onFocus(true)
}

func (e *inputEntry) FocusLost() {
	e.Entry.FocusLost()
	e.onFocus(false)
}

// TypedKey edits the text, and passes Escape on, as the other controls do
// the keys they have no use for.
func (e *inputEntry) TypedKey(k *fyne.KeyEvent) {
	if k.Name == fyne.KeyEscape {
		passKey(e, k)
		return
	}
	e.Entry.TypedKey(k)
}

// TypedShortcut runs the text's own shortcuts, such as copying, and passes
// every one on: Fyne gives them to the control with the focus alone, if it
// takes any, and the window has some that text has no use for.
func (e *inputEntry) TypedShortcut(s fyne.Shortcut) {
	e.Entry.TypedShortcut(s)
	e.onShortcut(s)
}

func (e *inputEntry) Cursor() desktop.Cursor {
	if e.Disabled() {
		return desktop.DefaultCursor
	}
	return e.Entry.Cursor()
}

// Input metrics.
const (
	inputPadX  = 8
	clearSize  = 20
	clearInset = 4
)

// uiInput is a one-line text field: Fyne's own Entry, for its editing,
// selection and clipboard, in a recessed frame with an optional leading
// icon and a button that clears it.
type uiInput struct {
	widget.BaseWidget
	entry *inputEntry
	icon  *icon
	clear *uiButton

	focused bool

	OnChanged   func(string)
	OnSubmitted func(string)
	OnShortcut  func(fyne.Shortcut) // gets every shortcut typed in the text
}

var (
	_ fyne.Tappable      = (*uiInput)(nil)
	_ fyne.Disableable   = (*uiInput)(nil)
	_ desktop.Cursorable = (*uiInput)(nil)
)

// newInput is an empty input showing placeholder, led by ic if not nil.
func newInput(placeholder string, ic *icon) *uiInput {
	in := &uiInput{icon: ic}
	e := &inputEntry{onFocus: in.setFocused}
	e.Wrapping = fyne.TextWrap(fyne.TextTruncateClip)
	e.ExtendBaseWidget(e)
	e.PlaceHolder = placeholder
	e.OnChanged = func(s string) {
		in.Refresh() // the clear button comes and goes
		if in.OnChanged != nil {
			in.OnChanged(s)
		}
	}
	e.OnSubmitted = func(s string) {
		if in.OnSubmitted != nil {
			in.OnSubmitted(s)
		}
	}
	e.onShortcut = func(s fyne.Shortcut) {
		if in.OnShortcut != nil {
			in.OnShortcut(s)
		}
	}
	in.entry = e
	in.clear = newIconButton(iconClose, func() {
		in.SetText("")
		requestFocus(in.entry)
	})
	in.clear.height = clearSize
	in.ExtendBaseWidget(in)
	return in
}

// Text is the input's text.
func (in *uiInput) Text() string { return in.entry.Text }

// SetText replaces the input's text, calling OnChanged if it changed.
func (in *uiInput) SetText(s string) { in.entry.SetText(s) }

func (in *uiInput) setFocused(on bool) {
	in.focused = on
	in.Refresh()
}

func (in *uiInput) Enable()        { in.setDisabled(false) }
func (in *uiInput) Disable()       { in.setDisabled(true) }
func (in *uiInput) Disabled() bool { return in.entry.Disabled() }

func (in *uiInput) setDisabled(on bool) {
	if in.entry.Disabled() == on {
		return
	}
	if on {
		in.entry.Disable()
		in.focused = false
		unfocus(in.entry)
	} else {
		in.entry.Enable()
	}
	in.Refresh()
}

// Tapped focuses the text, for clicks on the frame around it.
func (in *uiInput) Tapped(*fyne.PointEvent) {
	if !in.Disabled() {
		requestFocus(in.entry)
	}
}

func (in *uiInput) Cursor() desktop.Cursor {
	if in.Disabled() {
		return desktop.DefaultCursor
	}
	return desktop.TextCursor
}

func (in *uiInput) CreateRenderer() fyne.WidgetRenderer {
	r := &uiInputRenderer{in: in, bg: canvas.NewRectangle(color.Transparent), img: newIconImage()}
	r.style()
	return r
}

type uiInputRenderer struct {
	in  *uiInput
	bg  *canvas.Rectangle
	img *canvas.Image
}

func (r *uiInputRenderer) style() {
	in := r.in
	th := in.Theme()
	disabled := in.entry.Disabled()
	// The well has the quiet hairline edge of the app's other controls;
	// disabled, it is flat and quiet, like a disabled button.
	r.bg.FillColor, r.bg.CornerRadius = themeColor(th, colorInput), controlRadius
	r.bg.StrokeColor, r.bg.StrokeWidth = themeColor(th, colorBorder), 1
	ink := themeColor(th, colorTextMuted)
	switch {
	case disabled:
		r.bg.FillColor = themeColor(th, colorPanel)
		ink = themeColor(th, theme.ColorNameDisabled)
	case in.focused:
		r.bg.StrokeColor, r.bg.StrokeWidth = themeColor(th, theme.ColorNameFocus), focusRing
	}
	if setIcon(r.img, in.icon, ink) {
		r.img.Refresh()
	}
	// Hiding the clear button, rather than setting Hidden, has it forget
	// the pointer, so it does not come back hovered.
	setVisible(in.clear, in.entry.Text != "" && !disabled)
}

func (r *uiInputRenderer) MinSize() fyne.Size {
	w := r.in.entry.MinSize().Width + 2*inputPadX
	if r.in.icon != nil {
		w += iconSize + 4
	}
	return fyne.NewSize(w+clearSize, controlH)
}

func (r *uiInputRenderer) Layout(size fyne.Size) {
	in := r.in
	h := min(float32(controlH), size.Height)
	top := (size.Height - h) / 2
	cy := size.Height / 2
	r.bg.Move(fyne.NewPos(0, top))
	r.bg.Resize(fyne.NewSize(size.Width, h))

	x := float32(1)
	if in.icon != nil {
		r.img.Move(fyne.NewPos(inputPadX, cy-iconSize/2))
		r.img.Resize(fyne.NewSquareSize(iconSize))
		x = inputPadX + iconSize + 2
	}
	right := size.Width - 1
	if !in.clear.Hidden {
		right = size.Width - clearInset - clearSize
		in.clear.Move(fyne.NewPos(right, cy-clearSize/2))
		in.clear.Resize(fyne.NewSquareSize(clearSize))
	}
	// The Entry at its own single-line height, centered inside the frame,
	// so Geist text is vertically centered without clipping.
	ih := float32(0)
	if h > 0 {
		ih = in.entry.MinSize().Height
	}
	in.entry.Move(fyne.NewPos(x, top+(h-ih)/2))
	in.entry.Resize(fyne.NewSize(max(right-x, 0), ih))
}

func (r *uiInputRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.bg, r.img, r.in.entry, r.in.clear}
}
func (r *uiInputRenderer) Destroy() {}
func (r *uiInputRenderer) Refresh() {
	r.style()
	r.Layout(r.in.Size())
	canvas.Refresh(r.in)
}

// uiSelect is a drop-down list: Fyne's own Select, for its pop-up menu and
// its keys, drawn in a frame like a uiInput's, at the same height. The
// Select tells the frame when it gains or loses the focus and when it is
// enabled or disabled, and the frame shows that as the other controls do.
// Lay out the frame, not the Select.
type uiSelect struct {
	widget.Select
	frame   *selectFrame
	hovered bool
}

var (
	_ fyne.Disableable  = (*uiSelect)(nil)
	_ desktop.Hoverable = (*uiSelect)(nil)
)

// newSelect is a drop-down of options, calling onChanged with the option
// chosen.
func newSelect(options []string, onChanged func(string)) *uiSelect {
	s := &uiSelect{}
	s.Options, s.OnChanged = options, onChanged
	s.ExtendBaseWidget(s)
	s.frame = newSelectFrame(s)
	return s
}

func (s *uiSelect) CreateRenderer() fyne.WidgetRenderer {
	r := &bareSelectRenderer{WidgetRenderer: s.Select.CreateRenderer(), sel: s}
	r.strip()
	return r
}

func (s *uiSelect) MouseIn(e *desktop.MouseEvent) {
	s.hovered = true
	s.Select.MouseIn(e)
}

func (s *uiSelect) MouseOut() {
	s.hovered = false
	s.Select.MouseOut()
}

func (s *uiSelect) FocusGained() {
	s.Select.FocusGained()
	s.frame.setFocused(true)
}

func (s *uiSelect) FocusLost() {
	s.Select.FocusLost()
	s.frame.setFocused(false)
}

// Disable disables the drop-down, which gives up the focus, so that keys
// stop going to a control that shows none.
func (s *uiSelect) Disable() {
	s.hovered = false
	s.Select.Disable()
	unfocus(s)
}

// bareSelectRenderer wraps widget.Select's renderer so it draws no
// background of its own except a subtle hover fill, letting selectFrame
// draw the border, focus ring and disabled fill without a ThemeOverride.
type bareSelectRenderer struct {
	fyne.WidgetRenderer
	sel *uiSelect
}

func (r *bareSelectRenderer) strip() {
	objs := r.Objects()
	if len(objs) == 0 {
		return
	}
	if bg, ok := objs[0].(*canvas.Rectangle); ok {
		bg.CornerRadius = controlRadius - 1
		if r.sel.hovered && !r.sel.Disabled() && (r.sel.frame == nil || !r.sel.frame.focused) {
			bg.FillColor = themeColor(r.sel.Theme(), theme.ColorNameHover)
		} else {
			bg.FillColor = color.Transparent
		}
	}
}

func (r *bareSelectRenderer) MinSize() fyne.Size {
	m := r.WidgetRenderer.MinSize()
	return fyne.NewSize(m.Width, controlH-2)
}

func (r *bareSelectRenderer) Layout(size fyne.Size) {
	r.WidgetRenderer.Layout(size)
	r.strip()
}

func (r *bareSelectRenderer) Refresh() {
	r.WidgetRenderer.Refresh()
	r.strip()
}

// Refresh redraws the Select and its frame. Enable and Disable refresh
// through here, so the frame follows them.
func (s *uiSelect) Refresh() {
	s.Select.Refresh()
	if s.frame != nil {
		s.frame.Refresh()
	}
}

// TypedKey opens the list or steps through it, and passes on the keys
// a Select has no use for.
func (s *uiSelect) TypedKey(e *fyne.KeyEvent) {
	switch e.Name {
	case fyne.KeySpace, fyne.KeyUp, fyne.KeyDown, fyne.KeyLeft, fyne.KeyRight:
		s.Select.TypedKey(e)
	default:
		passKey(s, e)
	}
}

// selectFrame draws a uiSelect's frame: the recessed well and edge of a
// uiInput, the focus ring of every control when the Select has the focus,
// and flat and quiet when it is disabled.
type selectFrame struct {
	widget.BaseWidget
	sel     *uiSelect
	focused bool
}

func newSelectFrame(sel *uiSelect) *selectFrame {
	f := &selectFrame{sel: sel}
	f.ExtendBaseWidget(f)
	return f
}

func (f *selectFrame) setFocused(on bool) {
	if f.focused != on {
		f.focused = on
		f.Refresh()
	}
}

func (f *selectFrame) CreateRenderer() fyne.WidgetRenderer {
	r := &selectFrameRenderer{f: f, bg: canvas.NewRectangle(color.Transparent)}
	r.style()
	return r
}

type selectFrameRenderer struct {
	f  *selectFrame
	bg *canvas.Rectangle
}

func (r *selectFrameRenderer) style() {
	f := r.f
	th := f.Theme()
	r.bg.CornerRadius = controlRadius
	r.bg.FillColor, r.bg.StrokeColor, r.bg.StrokeWidth = themeColor(th, colorInput), themeColor(th, colorBorder), 1
	switch {
	case f.sel.Disabled():
		r.bg.FillColor = themeColor(th, colorPanel)
	case f.focused:
		r.bg.StrokeColor, r.bg.StrokeWidth = themeColor(th, theme.ColorNameFocus), focusRing
	}
}

func (r *selectFrameRenderer) MinSize() fyne.Size {
	return fyne.NewSize(r.f.sel.MinSize().Width+2, controlH)
}

func (r *selectFrameRenderer) Layout(size fyne.Size) {
	h := min(float32(controlH), size.Height)
	top := (size.Height - h) / 2
	r.bg.Move(fyne.NewPos(0, top))
	r.bg.Resize(fyne.NewSize(size.Width, h))
	r.f.sel.Move(fyne.NewPos(1, top+1))
	r.f.sel.Resize(fyne.NewSize(max(size.Width-2, 0), max(h-2, 0)))
}

func (r *selectFrameRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.bg, r.f.sel}
}
func (r *selectFrameRenderer) Destroy() {}
func (r *selectFrameRenderer) Refresh() {
	r.style()
	r.Layout(r.f.Size())
	canvas.Refresh(r.f)
}

// Check box metrics.
const (
	checkBox    = 14
	checkRadius = 3.5
	checkGap    = 8
	checkInset  = 2 // room for the focus ring
)

// iconTick is the check box's mark, drawn heavier than the line icons.
var iconTick = &icon{"tick", `<path stroke-width="3" d="M5.5 12.5 L10 17 L18.5 7.5"/>`}

// uiCheck is a check box with an optional label. Clicking it, or Space
// with focus, switches it.
type uiCheck struct {
	pressable
	Text      string
	Checked   bool
	OnChanged func(bool)
}

var _ presser = (*uiCheck)(nil)

func newCheck(label string, onChanged func(bool)) *uiCheck {
	c := &uiCheck{Text: label, OnChanged: onChanged}
	c.ExtendBaseWidget(c)
	return c
}

// SetChecked checks or unchecks the box, calling OnChanged if that
// changed it.
func (c *uiCheck) SetChecked(on bool) {
	if c.Checked == on {
		return
	}
	c.Checked = on
	c.Refresh()
	if c.OnChanged != nil {
		c.OnChanged(on)
	}
}

func (c *uiCheck) press() { c.SetChecked(!c.Checked) }

func (c *uiCheck) CreateRenderer() fyne.WidgetRenderer {
	r := &uiCheckRenderer{
		c:     c,
		ring:  canvas.NewRectangle(color.Transparent),
		box:   canvas.NewRectangle(color.Transparent),
		mark:  newIconImage(),
		label: canvas.NewText("", color.Transparent),
	}
	r.style()
	return r
}

type uiCheckRenderer struct {
	c         *uiCheck
	ring, box *canvas.Rectangle
	mark      *canvas.Image
	label     *canvas.Text
}

func (r *uiCheckRenderer) style() {
	c := r.c
	th := c.Theme()
	col := func(n fyne.ThemeColorName) color.Color { return themeColor(th, n) }
	r.box.CornerRadius, r.box.StrokeWidth = checkRadius, 1
	switch {
	case c.Checked && c.disabled:
		r.box.FillColor = withAlpha(col(theme.ColorNamePrimary), 0x55)
		r.box.StrokeColor = color.Transparent
	case c.Checked:
		r.box.FillColor, r.box.StrokeColor = col(theme.ColorNamePrimary), col(theme.ColorNamePrimary)
		if c.hovered {
			r.box.FillColor, r.box.StrokeColor = col(colorPrimaryHover), col(colorPrimaryHover)
		}
	case c.disabled:
		r.box.FillColor, r.box.StrokeColor = col(colorPanel), col(colorBorder)
	default:
		r.box.FillColor, r.box.StrokeColor = col(colorInput), col(colorBorderStrong)
		if c.hovered {
			r.box.StrokeColor = col(colorTextMuted)
		}
	}
	r.ring.CornerRadius = checkRadius + checkInset
	r.ring.StrokeColor, r.ring.StrokeWidth = col(theme.ColorNameFocus), focusRing
	r.ring.Hidden = !c.focused || c.disabled

	var tick *icon
	if c.Checked {
		tick = iconTick
	}
	if setIcon(r.mark, tick, col(theme.ColorNameForegroundOnPrimary)) {
		r.mark.Refresh()
	}

	r.label.Text = c.Text
	r.label.TextSize = th.Size(theme.SizeNameText)
	r.label.Color = col(theme.ColorNameForeground)
	if c.disabled {
		r.label.Color = col(theme.ColorNameDisabled)
	}
	r.label.Hidden = c.Text == ""
}

func (r *uiCheckRenderer) MinSize() fyne.Size {
	w := float32(checkBox + 2*checkInset)
	if r.c.Text != "" {
		w += checkGap - checkInset + r.label.MinSize().Width
	}
	return fyne.NewSize(w, controlH)
}

func (r *uiCheckRenderer) Layout(size fyne.Size) {
	cy := size.Height / 2
	box := fyne.NewPos(checkInset, cy-checkBox/2)
	r.box.Move(box)
	r.box.Resize(fyne.NewSquareSize(checkBox))
	r.mark.Move(box.AddXY(1, 1))
	r.mark.Resize(fyne.NewSquareSize(checkBox - 2))
	r.ring.Move(box.SubtractXY(checkInset, checkInset))
	r.ring.Resize(fyne.NewSquareSize(checkBox + 2*checkInset))
	ls := r.label.MinSize()
	r.label.Move(fyne.NewPos(checkInset+checkBox+checkGap, cy-ls.Height/2))
	r.label.Resize(ls)
}

func (r *uiCheckRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.ring, r.box, r.mark, r.label}
}
func (r *uiCheckRenderer) Destroy() {}
func (r *uiCheckRenderer) Refresh() {
	r.style()
	r.Layout(r.c.Size())
	canvas.Refresh(r.c)
}

// Segmented control metrics.
const (
	segInset       = 2
	segPadX        = 12
	segCompactH    = 24 // the height of a compact control
	segCompactPadX = 6
)

// segmented is a compact row of mutually exclusive choices on a recessed
// track, the chosen one raised on a thumb. Neither has an edge: the
// thumb stands out by its fill alone. With focus, the arrow keys, Home and
// End move the choice.
type segmented struct {
	widget.BaseWidget
	compact  bool    // smaller, in caption text, to sit beside a section heading
	padX     float32 // each label's inset within its segment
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
	s := &segmented{padX: segPadX, labels: labels, hovered: -1, onChange: onChange}
	s.ExtendBaseWidget(s)
	return s
}

// newCompactSegmented is a smaller segmented control, segCompactH tall in
// caption text, for a narrow pane.
func newCompactSegmented(labels []string, onChange func(int)) *segmented {
	s := newSegmented(labels, onChange)
	s.compact, s.padX = true, segCompactPadX
	return s
}

// metrics are the control's height and the size of its labels.
func (s *segmented) metrics() (height, textSize float32) {
	th := s.Theme()
	if s.compact {
		return segCompactH, th.Size(theme.SizeNameCaptionText)
	}
	return controlH, th.Size(theme.SizeNameText)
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
	requestFocus(s)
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
	default:
		passKey(s, e)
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
	return fyne.MeasureText(r.s.labels[i], size, fyne.TextStyle{Bold: true}).Width + 2*r.s.padX
}

func (r *segmentedRenderer) MinSize() fyne.Size {
	h, textSize := r.s.metrics()
	w := float32(2 * segInset)
	for i := range r.texts {
		w += r.segmentWidth(i, textSize)
	}
	return fyne.NewSize(w, h)
}

func (r *segmentedRenderer) Layout(size fyne.Size) {
	s := r.s
	th := s.Theme()
	_, textSize := s.metrics()
	natural := r.MinSize()
	y := (size.Height - natural.Height) / 2
	r.track.Move(fyne.NewPos(0, y))
	r.track.Resize(natural)
	r.track.FillColor = themeColor(th, colorTrack)
	r.track.StrokeColor, r.track.StrokeWidth = nil, 0
	if s.focused {
		r.track.StrokeColor, r.track.StrokeWidth = themeColor(th, theme.ColorNameFocus), focusRing
	}
	r.track.CornerRadius = controlRadius
	r.thumb.FillColor = themeColor(th, colorThumb)
	r.thumb.CornerRadius = controlRadius - segInset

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

// togglePill switches something on or off, such as a protocol: a label
// with a count in a chip, tinted when on. With focus, Space switches it.
type togglePill struct {
	pressable
	label, count string
	on           bool
	onToggle     func(on bool)
}

var _ presser = (*togglePill)(nil)

func newTogglePill(label string, on bool, onToggle func(bool)) *togglePill {
	p := &togglePill{label: label, on: on, onToggle: onToggle}
	p.ExtendBaseWidget(p)
	return p
}

// set shows the pill on or off with count, without calling onToggle.
func (p *togglePill) set(on bool, count string) {
	if p.on != on || p.count != count {
		p.on, p.count = on, count
		p.Refresh()
	}
}

func (p *togglePill) press() {
	p.on = !p.on
	p.Refresh()
	if p.onToggle != nil {
		p.onToggle(p.on)
	}
}

func (p *togglePill) CreateRenderer() fyne.WidgetRenderer {
	r := &togglePillRenderer{
		p:     p,
		bg:    canvas.NewRectangle(color.Transparent),
		label: canvas.NewText(p.label, color.Transparent),
		count: canvas.NewText("", color.Transparent),
	}
	r.count.TextStyle.Monospace = true
	return r
}

// Toggle pill metrics.
const (
	togglePadX = 10
	toggleGap  = 6
)

type togglePillRenderer struct {
	p            *togglePill
	bg           *canvas.Rectangle
	label, count *canvas.Text
}

func (r *togglePillRenderer) MinSize() fyne.Size {
	th := r.p.Theme()
	w := fyne.MeasureText(r.p.label, th.Size(theme.SizeNameText), r.label.TextStyle).Width +
		toggleGap + fyne.MeasureText(r.p.count, th.Size(theme.SizeNameCaptionText), r.count.TextStyle).Width
	return fyne.NewSize(w+2*togglePadX, controlH)
}

func (r *togglePillRenderer) Layout(size fyne.Size) {
	p := r.p
	th := p.Theme()
	h := min(float32(controlH), size.Height)
	top := (size.Height - h) / 2
	r.bg.CornerRadius = controlRadius
	r.bg.Move(fyne.NewPos(0, top))
	r.bg.Resize(fyne.NewSize(size.Width, h))
	r.bg.StrokeWidth = 1
	primary := themeColor(th, theme.ColorNamePrimary)
	if p.on {
		// On, it is tinted, its edge no stronger than an off pill's.
		r.bg.FillColor = withAlpha(primary, 0x1F)
		r.bg.StrokeColor = withAlpha(primary, 0x2E)
		r.label.Color = themeColor(th, theme.ColorNameHyperlink)
		r.count.Color = withAlpha(r.label.Color, 0xB0)
	} else {
		r.bg.FillColor = color.Transparent
		if p.hovered {
			r.bg.FillColor = themeColor(th, colorHover)
		}
		r.bg.StrokeColor = themeColor(th, colorBorder)
		r.label.Color = themeColor(th, colorTextSecondary)
		r.count.Color = themeColor(th, colorTextMuted)
	}
	if p.focused {
		r.bg.StrokeColor, r.bg.StrokeWidth = themeColor(th, theme.ColorNameFocus), focusRing
	}
	r.label.TextSize, r.count.TextSize = th.Size(theme.SizeNameText), th.Size(theme.SizeNameCaptionText)
	r.count.Text = p.count
	ls, cs := r.label.MinSize(), r.count.MinSize()
	cy := size.Height / 2
	r.label.Move(fyne.NewPos(togglePadX, cy-ls.Height/2))
	r.label.Resize(ls)
	r.count.Move(fyne.NewPos(togglePadX+ls.Width+toggleGap, cy-cs.Height/2))
	r.count.Resize(cs)
}

func (r *togglePillRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.bg, r.label, r.count}
}
func (r *togglePillRenderer) Destroy() {}
func (r *togglePillRenderer) Refresh() {
	r.Layout(r.p.Size())
	canvas.Refresh(r.p)
}

// Tab metrics.
const (
	tabPadX       = 10
	tabCountGap   = 6
	tabIndicatorH = 2
)

// navTab is one of the header's tabs: a label with an optional quiet
// count, underlined when active.
type navTab struct {
	hoverable
	label  string
	count  string // empty hides the count
	active bool
	onTap  func()
}

var (
	_ fyne.Tappable      = (*navTab)(nil)
	_ desktop.Cursorable = (*navTab)(nil)
)

func newNavTab(label string, onTap func()) *navTab {
	n := &navTab{label: label, onTap: onTap}
	n.ExtendBaseWidget(n)
	return n
}

func (n *navTab) setActive(on bool) {
	if n.active != on {
		n.active = on
		n.Refresh()
	}
}

func (n *navTab) setCount(s string) {
	if n.count != s {
		n.count = s
		n.Refresh()
	}
}

func (n *navTab) Tapped(*fyne.PointEvent) {
	if n.onTap != nil {
		n.onTap()
	}
}

func (n *navTab) Cursor() desktop.Cursor { return desktop.PointerCursor }

func (n *navTab) CreateRenderer() fyne.WidgetRenderer {
	r := &navTabRenderer{
		n:         n,
		text:      canvas.NewText(n.label, color.Transparent),
		count:     canvas.NewText("", color.Transparent),
		indicator: canvas.NewRectangle(color.Transparent),
	}
	return r
}

type navTabRenderer struct {
	n           *navTab
	text, count *canvas.Text
	indicator   *canvas.Rectangle
}

// labelWidth is the label's width in bold, so that activating a tab does
// not shift its neighbors.
func (r *navTabRenderer) labelWidth(th fyne.Theme) float32 {
	return fyne.MeasureText(r.n.label, th.Size(theme.SizeNameText), fyne.TextStyle{Bold: true}).Width
}

func (r *navTabRenderer) MinSize() fyne.Size {
	th := r.n.Theme()
	w := r.labelWidth(th)
	if r.n.count != "" {
		w += tabCountGap + fyne.MeasureText(r.n.count, th.Size(theme.SizeNameCaptionText), fyne.TextStyle{}).Width
	}
	return fyne.NewSize(w+2*tabPadX, headerH-1)
}

func (r *navTabRenderer) Layout(size fyne.Size) {
	n := r.n
	th := n.Theme()
	r.text.TextSize = th.Size(theme.SizeNameText)
	r.text.TextStyle.Bold = n.active
	r.text.Color = themeColor(th, colorTextSecondary)
	if n.active || n.hovered {
		r.text.Color = themeColor(th, theme.ColorNameForeground)
	}
	ts := r.text.MinSize()
	lw := r.labelWidth(th)
	top := (size.Height - ts.Height) / 2
	r.text.Move(fyne.NewPos(tabPadX+(lw-ts.Width)/2, top))
	r.text.Resize(ts)

	r.count.Hidden = n.count == ""
	r.count.Text = n.count
	r.count.TextSize = th.Size(theme.SizeNameCaptionText)
	r.count.Color = themeColor(th, colorTextMuted)
	if !r.count.Hidden {
		// The count sits on the label's baseline.
		d := fyne.CurrentApp().Driver()
		_, tb := d.RenderedTextSize(r.text.Text, r.text.TextSize, r.text.TextStyle, nil)
		cs, cb := d.RenderedTextSize(r.count.Text, r.count.TextSize, r.count.TextStyle, nil)
		r.count.Move(fyne.NewPos(tabPadX+lw+tabCountGap, top+tb-cb))
		r.count.Resize(cs)
	}

	r.indicator.Hidden = !n.active
	r.indicator.FillColor = themeColor(th, theme.ColorNamePrimary)
	r.indicator.Move(fyne.NewPos(tabPadX-4, size.Height-tabIndicatorH))
	r.indicator.Resize(fyne.NewSize(max(size.Width-2*(tabPadX-4), 0), tabIndicatorH))
}

func (r *navTabRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.text, r.count, r.indicator}
}
func (r *navTabRenderer) Destroy() {}
func (r *navTabRenderer) Refresh() {
	r.Layout(r.n.Size())
	canvas.Refresh(r.n)
}
