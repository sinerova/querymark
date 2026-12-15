package gui

import (
	"fmt"
	"image/color"
	"io"
	"slices"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/resolver"
	"github.com/sinerova/querymark/internal/sysdns"
)

// catalog is every resolver the user can test: the system's own, the
// built-in list and any they added, with which protocols and resolvers are
// switched on. It persists in the app's preferences.
type catalog struct {
	s         settings
	system    []resolver.Resolver
	sysErr    error
	builtin   []resolver.Resolver
	custom    []resolver.Resolver
	customSet map[string]bool // by spec
	disabled  map[string]bool // by spec
	protocols map[resolver.Protocol]bool
}

func newCatalog(s settings, system []resolver.Resolver, sysErr error) *catalog {
	c := &catalog{
		s:         s,
		system:    system,
		sysErr:    sysErr,
		builtin:   resolver.Builtin(),
		customSet: make(map[string]bool),
		disabled:  make(map[string]bool),
		protocols: s.protocols(),
	}
	c.custom, _, _ = resolver.ParseList(strings.NewReader(s.p.String(prefCustom)))
	for _, r := range c.custom {
		c.customSet[r.Spec()] = true
	}
	for _, spec := range strings.Split(s.p.String(prefDisabled), "\n") {
		if spec = strings.TrimSpace(spec); spec != "" {
			c.disabled[spec] = true
		}
	}
	return c
}

// systemResolvers reads the OS's configured resolvers.
func systemResolvers() ([]resolver.Resolver, error) {
	addrs, err := sysdns.Servers()
	var out []resolver.Resolver
	for _, ip := range addrs {
		r := resolver.Plain(ip)
		r.System = true
		out = append(out, r)
	}
	return out, err
}

// all lists every resolver: the system's first, then the built-in list,
// then the user's own.
func (c *catalog) all() []resolver.Resolver {
	var list []resolver.Resolver
	if c.s.includeSystem() {
		list = append(list, c.system...)
	}
	list = resolver.Merge(list, c.builtin...)
	return resolver.Merge(list, c.custom...)
}

// visible lists the resolvers whose protocol is switched on.
func (c *catalog) visible() []resolver.Resolver {
	var on []resolver.Protocol
	for _, p := range resolver.AllProtocols {
		if c.protocols[p] {
			on = append(on, p)
		}
	}
	if len(on) == 0 {
		return nil
	}
	return resolver.Filter(c.all(), on)
}

// selected lists the resolvers to benchmark.
func (c *catalog) selected() []resolver.Resolver {
	return slices.DeleteFunc(c.visible(), func(r resolver.Resolver) bool { return c.disabled[r.Spec()] })
}

func (c *catalog) isCustom(spec string) bool {
	return c.customSet[spec]
}

// addCustom adds resolvers not already in the catalog, returning how many
// were new. Existing resolvers in rs are re-enabled without duplicating them
// into the custom list.
func (c *catalog) addCustom(rs ...resolver.Resolver) int {
	known := make(map[string]bool)
	for _, r := range c.all() {
		known[r.Spec()] = true
	}
	var toAdd []resolver.Resolver
	for _, r := range rs {
		spec := r.Spec()
		delete(c.disabled, spec)
		if !known[spec] {
			known[spec] = true
			toAdd = append(toAdd, r)
		}
	}
	if len(toAdd) > 0 {
		c.custom = resolver.Merge(c.custom, toAdd...)
		for _, r := range toAdd {
			c.customSet[r.Spec()] = true
		}
	}
	c.save()
	return len(toAdd)
}

func (c *catalog) removeCustom(spec string) {
	c.custom = slices.DeleteFunc(c.custom, func(r resolver.Resolver) bool { return r.Spec() == spec })
	delete(c.customSet, spec)
	delete(c.disabled, spec)
	c.save()
}

func (c *catalog) setEnabled(spec string, on bool) {
	if on {
		delete(c.disabled, spec)
	} else {
		c.disabled[spec] = true
	}
	c.save()
}

func (c *catalog) setManyEnabled(specs []string, on bool) {
	for _, spec := range specs {
		if on {
			delete(c.disabled, spec)
		} else {
			c.disabled[spec] = true
		}
	}
	c.save()
}

func (c *catalog) setProtocol(p resolver.Protocol, on bool) {
	c.protocols[p] = on
	c.s.setProtocols(c.protocols)
}

func (c *catalog) save() {
	var b strings.Builder
	for _, r := range c.custom {
		b.WriteString(r.Spec())
		if r.Name != "" {
			b.WriteString(" " + r.Name)
		}
		b.WriteString("\n")
	}
	c.s.p.SetString(prefCustom, b.String())
	var dis []string
	for spec := range c.disabled {
		dis = append(dis, spec)
	}
	slices.Sort(dis)
	c.s.p.SetString(prefDisabled, strings.Join(dis, "\n"))
}

// Resolvers workspace metrics.
const (
	resolverRowH = 40
	rowStatusW   = 176 // the run status column
	rowRemoveW   = 30  // the delete button, reserved on every row
)

// resolversView is the Resolvers workspace: what to test. A strip sums up
// the selection, a bar filters the list by protocol and text, and a bar
// docked at the foot adds resolvers.
type resolversView struct {
	root     fyne.CanvasObject
	u        *ui
	c        *catalog
	strip    *fyne.Container
	controls *fyne.Container
	list     *widget.List
	entries  []resolver.Resolver
	query    string
	status   map[string]*resolverRow
	protos   map[resolver.Protocol]*togglePill
	selected *themedText
	estimate *themedText
	none     *secondaryText // says why the list is empty
	addSpec  *widget.Entry
	addName  *widget.Entry
	notice   *secondaryText // the outcome of adding, when worth saying
}

func newResolversView(u *ui, c *catalog) *resolversView {
	r := &resolversView{u: u, c: c, protos: make(map[resolver.Protocol]*togglePill)}

	// The strip: what is selected and how long a run takes.
	sel, selValue := readout("SELECTED")
	est, estValue := readout("EST. RUN")
	r.selected, r.estimate = selValue, estValue
	figures := container.New(layout.NewCustomPaddedHBoxLayout(20))
	if len(c.system) == 0 {
		warn := container.New(layout.NewCustomPaddedHBoxLayout(6),
			container.NewCenter(newPill("Your DNS not detected", toneWarn, fyne.TextStyle{Bold: true})))
		if c.sysErr != nil {
			warn.Add(container.NewCenter(monoText(c.sysErr.Error(), colorTextMuted, theme.SizeNameCaptionText)))
		}
		figures.Add(warn)
	}
	figures.Add(sel)
	figures.Add(est)

	// The control bar: protocols on the left, the filter and bulk actions
	// on the right.
	protos := container.New(layout.NewCustomPaddedHBoxLayout(6))
	for _, p := range resolver.AllProtocols {
		pill := newTogglePill(p.Label(), c.protocols[p], func(on bool) {
			c.setProtocol(p, on)
			r.refresh()
		})
		r.protos[p] = pill
		protos.Add(container.NewCenter(pill))
	}
	search := widget.NewEntry()
	search.SetPlaceHolder("Filter resolvers")
	search.ActionItem = widget.NewIcon(theme.SearchIcon())
	search.OnChanged = func(s string) {
		r.query = strings.ToLower(strings.TrimSpace(s))
		r.refresh()
	}
	all := widget.NewButton("All", func() { r.setAll(true) })
	none := widget.NewButton("None", func() { r.setAll(false) })
	importBtn := widget.NewButtonWithIcon("Import…", theme.FolderOpenIcon(), r.importList)
	for _, b := range []*widget.Button{all, none, importBtn} {
		b.Importance = widget.LowImportance
	}
	actions := container.NewHBox(container.NewCenter(container.New(fixedWidth(200), search)), all, none, importBtn)
	r.controls = newBar(container.NewBorder(nil, nil, protos, actions))

	// The list, on the surface.
	r.list = widget.NewList(
		func() int { return len(r.entries) },
		func() fyne.CanvasObject { return newResolverItem(r) },
		func(id widget.ListItemID, o fyne.CanvasObject) { o.(*resolverItem).show(id) },
	)
	r.list.HideSeparators = true
	r.list.OnSelected = func(id widget.ListItemID) {
		// Selecting a row with the keyboard switches it, like a click.
		r.list.Unselect(id)
		if id < len(r.entries) {
			spec := r.entries[id].Spec()
			r.setEnabled(spec, r.c.disabled[spec])
		}
	}
	r.none = caption("")
	r.none.seg.Style.Alignment = fyne.TextAlignCenter
	body := onFill(colorSurface, container.NewStack(
		container.NewThemeOverride(r.list, tightTheme{}),
		container.NewCenter(container.New(fixedWidth(360), r.none))))

	// The add bar, docked at the foot.
	r.addSpec = widget.NewEntry()
	r.addSpec.SetPlaceHolder("Address or URL: 9.9.9.9, tls://dns.quad9.net, https://dns.google/dns-query, quic://…")
	r.addName = widget.NewEntry()
	r.addName.SetPlaceHolder("Name (optional)")
	r.addSpec.OnSubmitted = func(string) { r.add() }
	r.addName.OnSubmitted = func(string) { r.add() }
	add := widget.NewButtonWithIcon("Add", theme.ContentAddIcon(), r.add)
	r.notice = newSecondaryText("", theme.SizeNameCaptionText)
	r.notice.Wrapping = fyne.TextWrapWord
	r.notice.Hide()
	addRow := container.NewBorder(nil, nil, nil,
		container.NewHBox(container.New(fixedWidth(200), r.addName), add), r.addSpec)
	footer := container.New(layout.NewCustomPaddedVBoxLayout(4), addRow, r.notice,
		caption("Import lists in GRC DNS Benchmark's .INI format, or with one address or URL per line."))
	foot := flushVBox(newHairline(false),
		onFill(colorRail, container.New(layout.NewCustomPaddedLayout(10, 8, 14, 14), footer)))

	r.strip = newStrip("Resolvers", figures)
	r.root = newFlushBorder(flushVBox(r.strip, r.controls), foot, nil, nil, body)
	r.refresh()
	return r
}

// setStatuses shows each resolver's outcome in the current run.
func (r *resolversView) setStatuses(v *view) {
	r.status = make(map[string]*resolverRow)
	if v != nil {
		for _, row := range v.rows {
			r.status[row.key] = row
		}
	}
	r.list.Refresh()
}

// refresh lists the resolvers that match the protocols and the filter,
// and sums up the selection.
func (r *resolversView) refresh() {
	all := r.c.all()
	counts := make(map[resolver.Protocol]int)
	r.entries = r.entries[:0]
	sel := 0
	for _, res := range all {
		counts[res.Protocol]++
		if !r.c.protocols[res.Protocol] {
			continue
		}
		spec := res.Spec()
		if !r.c.disabled[spec] {
			sel++
		}
		if r.query == "" || strings.Contains(strings.ToLower(res.Name+" "+spec), r.query) {
			r.entries = append(r.entries, res)
		}
	}
	for p, pill := range r.protos {
		pill.set(r.c.protocols[p], strconv.Itoa(counts[p]))
	}
	r.list.Refresh()

	switch {
	case len(r.entries) > 0:
		r.none.Hide()
	case !slices.ContainsFunc(resolver.AllProtocols, func(p resolver.Protocol) bool { return r.c.protocols[p] }):
		r.none.SetText("Every protocol is switched off. Switch one on above to list its resolvers.")
		r.none.Show()
	default:
		r.none.SetText("No resolver matches the filter.")
		r.none.Show()
	}
	r.selected.SetText(fmt.Sprintf("%d/%d", sel, len(all)))
	r.estimate.SetText("~" + durationText(bench.Estimate(sel, r.u.settings.rounds(), r.u.settings.interval())))
	// The figures and counts may have changed width.
	r.strip.Refresh()
	r.controls.Refresh()
	r.u.setNavCount(pageResolvers, sel)
}

func (r *resolversView) setEnabled(spec string, on bool) {
	r.c.setEnabled(spec, on)
	r.refresh()
}

func (r *resolversView) setAll(on bool) {
	specs := make([]string, len(r.entries))
	for i, res := range r.entries {
		specs[i] = res.Spec()
	}
	r.c.setManyEnabled(specs, on)
	r.refresh()
}

// setNotice says how adding went, in tone t, or clears it when text is
// empty.
func (r *resolversView) setNotice(text string, t tone) {
	r.notice.seg.Style.ColorName = t.color()
	r.notice.SetText(text)
	setVisible(r.notice, text != "")
	r.root.Refresh()
}

func (r *resolversView) add() {
	spec := strings.TrimSpace(r.addSpec.Text)
	if spec == "" {
		return
	}
	res, err := resolver.ParseSpec(spec)
	if err != nil {
		r.setNotice(err.Error(), toneBad)
		return
	}
	res.Name = strings.Join(strings.Fields(r.addName.Text), " ")
	r.c.addCustom(res)
	r.addSpec.SetText("")
	r.addName.SetText("")
	if !r.c.protocols[res.Protocol] {
		r.setNotice(fmt.Sprintf("Added %s, but %s is switched off above, so it is hidden and will not be tested.", res.Spec(), protocolName(res.Protocol)), toneWarn)
	} else {
		r.setNotice("", toneNeutral)
	}
	r.refresh()
}

func (r *resolversView) importList() {
	dialog.ShowFileOpen(func(rc fyne.URIReadCloser, err error) {
		if err != nil {
			dialog.ShowError(err, r.u.win)
			return
		}
		if rc == nil {
			return // cancelled
		}
		defer rc.Close()
		list, warnings, err := resolver.ParseList(io.LimitReader(rc, 4<<20))
		if err != nil {
			dialog.ShowError(err, r.u.win)
			return
		}
		if len(list) == 0 {
			dialog.ShowInformation("Nothing to import", "That file lists no resolvers.", r.u.win)
			return
		}
		added := r.c.addCustom(list...)
		msg := fmt.Sprintf("Added %d new %s from %s.", added, plural(added, "resolver", "resolvers"), rc.URI().Name())
		if dup := len(list) - added; dup > 0 {
			msg += fmt.Sprintf(" %d %s already listed.", dup, plural(dup, "was", "were"))
		}
		if len(warnings) > 0 {
			msg += fmt.Sprintf(" %d %s skipped.", len(warnings), plural(len(warnings), "line was", "lines were"))
		}
		r.refresh()
		dialog.ShowInformation("Resolvers imported", msg, r.u.win)
	}, r.u.win)
}

// statusOf is a resolver's outcome in the current run, briefly, and its
// tone: its rank and time, or why it was not measured.
func (r *resolversView) statusOf(spec string) (string, tone) {
	row := r.status[spec]
	switch {
	case row == nil:
		return "", toneNeutral
	case row.rank > 0:
		return fmt.Sprintf("#%d · %s", row.rank, msText(row.res.Cached.Mean)), toneNeutral
	}
	return shortState(row), stateTone(row)
}

var detailPrefixes = []struct {
	prefix string
	short  string
}{
	{"blocked by a firewall", "Blocked by a firewall"},
	{"network unreachable", "No route"},
	{"host unreachable", "Host unreachable"},
	{"connection refused", "Connection refused"},
	{"connection reset", "Connection reset"},
	{"timed out", "Timed out"},
	{"TLS certificate", "Certificate problem"},
	{"cannot look up", "Name lookup failed"},
}

// shortState says in a word or two why a resolver was not measured. The
// inspector gives the full story.
func shortState(row *resolverRow) string {
	st := row.res.Status
	if st.Sidelined {
		return "Sidelined"
	}
	for _, d := range detailPrefixes {
		if strings.HasPrefix(st.Detail, d.prefix) {
			return d.short
		}
	}
	switch st.State {
	case bench.StatePending:
		return "Checking…"
	case bench.StateOK:
		return "Answering"
	case bench.StateDead:
		return "Not answering"
	case bench.StateRefused:
		return "Refuses queries"
	case bench.StateNoRecursion:
		return "No lookups offered"
	case bench.StateInvalid:
		return "Invalid replies"
	}
	return "Could not connect"
}

// resolverItem is one row of the resolver list: a check box, the name
// with its pills over the address, and the resolver's outcome in the
// current run. Clicking anywhere on the row switches it.
type resolverItem struct {
	widget.BaseWidget
	r       *resolversView
	res     resolver.Resolver
	check   *widget.Check
	remove  *widget.Button
	hovered bool
}

var (
	_ fyne.Tappable      = (*resolverItem)(nil)
	_ desktop.Hoverable  = (*resolverItem)(nil)
	_ desktop.Cursorable = (*resolverItem)(nil)
)

func newResolverItem(r *resolversView) *resolverItem {
	it := &resolverItem{r: r, check: widget.NewCheck("", nil), remove: widget.NewButtonWithIcon("", theme.DeleteIcon(), nil)}
	it.remove.Importance = widget.LowImportance
	it.ExtendBaseWidget(it)
	return it
}

// show makes the row show entry id.
func (it *resolverItem) show(id widget.ListItemID) {
	if id >= len(it.r.entries) {
		return
	}
	it.res = it.r.entries[id]
	spec := it.res.Spec()
	it.check.OnChanged = nil
	it.check.SetChecked(!it.r.c.disabled[spec])
	it.check.OnChanged = func(on bool) { it.r.setEnabled(spec, on) }
	it.remove.OnTapped = nil
	if it.r.c.isCustom(spec) {
		it.remove.OnTapped = func() {
			it.r.c.removeCustom(spec)
			it.r.refresh()
		}
	}
	it.Refresh()
}

func (it *resolverItem) Tapped(*fyne.PointEvent) { it.check.SetChecked(!it.check.Checked) }

func (it *resolverItem) MouseIn(*desktop.MouseEvent)    { it.setHovered(true) }
func (it *resolverItem) MouseMoved(*desktop.MouseEvent) {}
func (it *resolverItem) MouseOut()                      { it.setHovered(false) }
func (it *resolverItem) Cursor() desktop.Cursor         { return desktop.PointerCursor }

func (it *resolverItem) setHovered(on bool) {
	if it.hovered != on {
		it.hovered = on
		it.Refresh()
	}
}

func (it *resolverItem) CreateRenderer() fyne.WidgetRenderer {
	text := func(style fyne.TextStyle) *canvas.Text {
		t := canvas.NewText("", color.Transparent)
		t.TextStyle = style
		return t
	}
	r := &resolverItemRenderer{
		it:        it,
		bg:        canvas.NewRectangle(color.Transparent),
		rule:      canvas.NewRectangle(color.Transparent),
		title:     text(fyne.TextStyle{Bold: true}),
		spec:      text(fyne.TextStyle{Monospace: true}),
		status:    text(fyne.TextStyle{Monospace: true}),
		sysBg:     canvas.NewRectangle(color.Transparent),
		sysText:   text(fyne.TextStyle{Bold: true}),
		protoBg:   canvas.NewRectangle(color.Transparent),
		protoText: text(fyne.TextStyle{Bold: true}),
	}
	r.sysText.Text = "Your DNS"
	r.status.Alignment = fyne.TextAlignTrailing
	r.objects = []fyne.CanvasObject{r.bg, r.rule, it.check, r.title, r.sysBg, r.sysText,
		r.protoBg, r.protoText, r.spec, r.status, it.remove}
	return r
}

type resolverItemRenderer struct {
	it                  *resolverItem
	bg, rule            *canvas.Rectangle
	title, spec, status *canvas.Text
	sysBg, protoBg      *canvas.Rectangle
	sysText, protoText  *canvas.Text
	objects             []fyne.CanvasObject
	fitTitle, fitSpec   fitKey
	fitStatus           fitKey
}

func (r *resolverItemRenderer) MinSize() fyne.Size           { return fyne.NewSize(0, resolverRowH) }
func (r *resolverItemRenderer) Objects() []fyne.CanvasObject { return r.objects }
func (r *resolverItemRenderer) Destroy()                     {}
func (r *resolverItemRenderer) Refresh() {
	r.Layout(r.it.Size())
	canvas.Refresh(r.it)
}

func (r *resolverItemRenderer) Layout(size fyne.Size) {
	it := r.it
	th := it.Theme()
	res := it.res
	r.bg.FillColor = color.Transparent
	if it.hovered {
		r.bg.FillColor = themeColor(th, colorHover)
	}
	r.bg.Resize(size)
	r.rule.FillColor = themeColor(th, colorBorder)
	r.rule.Move(fyne.NewPos(0, size.Height-1))
	r.rule.Resize(fyne.NewSize(size.Width, 1))

	cy := size.Height / 2
	cs := it.check.MinSize()
	it.check.Move(fyne.NewPos(10, cy-cs.Height/2))
	it.check.Resize(cs)

	// The delete button and the status sit at the right; the name, its
	// pills and the address take the rest.
	it.remove.Hidden = it.remove.OnTapped == nil
	bs := it.remove.MinSize()
	it.remove.Move(fyne.NewPos(size.Width-10-rowRemoveW+(rowRemoveW-bs.Width)/2, cy-bs.Height/2))
	it.remove.Resize(bs)
	statusX1 := size.Width - 10 - rowRemoveW - 8
	text, t := it.r.statusOf(res.Spec())
	r.status.TextSize = th.Size(theme.SizeNameCaptionText)
	r.status.Color = themeColor(th, colorTextSecondary)
	if t != toneNeutral {
		r.status.Color = themeColor(th, t.color())
	}
	fit(r.status, &r.fitStatus, text, rowStatusW)
	sh := r.status.MinSize().Height
	r.status.Move(fyne.NewPos(statusX1-rowStatusW, cy-sh/2))
	r.status.Resize(fyne.NewSize(rowStatusW, sh))

	x := 10 + cs.Width + 6
	textW := statusX1 - rowStatusW - 16 - x
	spec := res.Spec()
	title, sub := res.Name, spec
	if title == "" {
		title, sub = spec, ""
	}
	r.title.TextSize = th.Size(theme.SizeNameText)
	r.title.Color = themeColor(th, theme.ColorNameForeground)
	r.spec.TextSize = th.Size(theme.SizeNameCaptionText)
	r.spec.Color = themeColor(th, colorTextMuted)
	titleH := r.title.MinSize().Height
	top := cy - titleH/2
	if sub != "" {
		top = cy - (titleH+r.spec.MinSize().Height)/2
	}

	r.protoText.Text = res.Protocol.Label()
	stylePill(th, r.protoBg, r.protoText, toneNeutral)
	pills := r.protoText.MinSize().Width + 2*pillPadX + 8
	r.sysBg.Hidden, r.sysText.Hidden = !res.System, !res.System
	if res.System {
		stylePill(th, r.sysBg, r.sysText, toneAccent)
		pills += r.sysText.MinSize().Width + 2*pillPadX + 4
	}
	fit(r.title, &r.fitTitle, title, max(textW-pills, 0))
	ts := r.title.MinSize()
	r.title.Move(fyne.NewPos(x, top))
	r.title.Resize(ts)
	px := x + ts.Width + 8
	if res.System {
		px += placePill(r.sysBg, r.sysText, px, top+titleH/2).Width + 4
	}
	placePill(r.protoBg, r.protoText, px, top+titleH/2)

	r.spec.Hidden = sub == ""
	fit(r.spec, &r.fitSpec, sub, max(textW, 0))
	r.spec.Move(fyne.NewPos(x, top+titleH))
	r.spec.Resize(r.spec.MinSize())
}

// togglePill switches something on or off, such as a protocol: a rounded
// label with a count, tinted when on. With focus, Space switches it.
type togglePill struct {
	widget.BaseWidget
	label, count string
	on           bool
	hovered      bool
	focused      bool
	onToggle     func(on bool)
}

var (
	_ fyne.Tappable      = (*togglePill)(nil)
	_ fyne.Focusable     = (*togglePill)(nil)
	_ desktop.Hoverable  = (*togglePill)(nil)
	_ desktop.Cursorable = (*togglePill)(nil)
)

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

func (p *togglePill) toggle() {
	p.on = !p.on
	p.Refresh()
	if p.onToggle != nil {
		p.onToggle(p.on)
	}
}

func (p *togglePill) Tapped(*fyne.PointEvent) { p.toggle() }

func (p *togglePill) FocusGained()   { p.focused = true; p.Refresh() }
func (p *togglePill) FocusLost()     { p.focused = false; p.Refresh() }
func (p *togglePill) TypedRune(rune) {}
func (p *togglePill) TypedKey(e *fyne.KeyEvent) {
	if e.Name == fyne.KeySpace || e.Name == fyne.KeyReturn || e.Name == fyne.KeyEnter {
		p.toggle()
	}
}

func (p *togglePill) MouseIn(*desktop.MouseEvent)    { p.hovered = true; p.Refresh() }
func (p *togglePill) MouseMoved(*desktop.MouseEvent) {}
func (p *togglePill) MouseOut()                      { p.hovered = false; p.Refresh() }
func (p *togglePill) Cursor() desktop.Cursor         { return desktop.PointerCursor }

func (p *togglePill) CreateRenderer() fyne.WidgetRenderer {
	r := &togglePillRenderer{
		p:     p,
		bg:    canvas.NewRectangle(color.Transparent),
		label: canvas.NewText(p.label, color.Transparent),
		count: canvas.NewText("", color.Transparent),
	}
	r.label.TextStyle.Bold = true
	r.count.TextStyle.Monospace = true
	return r
}

// Toggle pill metrics.
const (
	togglePadX = 10
	toggleGap  = 6
	toggleH    = 26
)

type togglePillRenderer struct {
	p            *togglePill
	bg           *canvas.Rectangle
	label, count *canvas.Text
}

func (r *togglePillRenderer) MinSize() fyne.Size {
	size := r.p.Theme().Size(theme.SizeNameCaptionText)
	w := fyne.MeasureText(r.p.label, size, r.label.TextStyle).Width +
		toggleGap + fyne.MeasureText(r.p.count, size, r.count.TextStyle).Width
	return fyne.NewSize(w+2*togglePadX, toggleH)
}

func (r *togglePillRenderer) Layout(size fyne.Size) {
	p := r.p
	th := p.Theme()
	textSize := th.Size(theme.SizeNameCaptionText)
	r.bg.CornerRadius = toggleH / 2
	r.bg.Resize(size)
	r.bg.StrokeWidth = 1
	primary := themeColor(th, theme.ColorNamePrimary)
	if p.on {
		r.bg.FillColor = withAlpha(primary, 0x24)
		r.bg.StrokeColor = withAlpha(primary, 0x80)
		r.label.Color = themeColor(th, theme.ColorNameHyperlink)
		r.count.Color = r.label.Color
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
		r.bg.StrokeColor, r.bg.StrokeWidth = themeColor(th, theme.ColorNameFocus), 1.5
	}
	r.label.TextSize, r.count.TextSize = textSize, textSize
	r.count.Text = p.count
	ls, cs := r.label.MinSize(), r.count.MinSize()
	r.label.Move(fyne.NewPos(togglePadX, (size.Height-ls.Height)/2))
	r.label.Resize(ls)
	r.count.Move(fyne.NewPos(togglePadX+ls.Width+toggleGap, (size.Height-cs.Height)/2))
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
