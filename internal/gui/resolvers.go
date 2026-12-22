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
	detect    func() ([]resolver.Resolver, error) // finds the system's resolvers
	system    []resolver.Resolver
	sysErr    error
	builtin   []resolver.Resolver
	custom    []resolver.Resolver
	customSet map[string]bool // by spec
	disabled  map[string]bool // by spec
	protocols map[resolver.Protocol]bool
}

func newCatalog(s settings, detect func() ([]resolver.Resolver, error)) *catalog {
	c := &catalog{
		s:         s,
		detect:    detect,
		builtin:   resolver.Builtin(),
		customSet: make(map[string]bool),
		disabled:  make(map[string]bool),
		protocols: s.protocols(),
	}
	c.detectSystem()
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

// detectSystem finds the system's resolvers again. They change with the
// network, as when a laptop moves or a VPN connects.
func (c *catalog) detectSystem() { c.system, c.sysErr = c.detect() }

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
	resolverRowH = 42
	rowStatusW   = 176 // the run status column
	rowPadX      = 16
	sysErrMaxW   = 220 // the most the strip gives why Your DNS was not found
)

// resolversView is the Resolvers workspace: what to test. A strip sums up
// the selection, a bar filters the list by protocol and text, and a bar
// docked at the foot adds resolvers.
type resolversView struct {
	root     fyne.CanvasObject
	u        *ui
	c        *catalog
	strip    *fyne.Container
	noSystem *fyne.Container // in the strip, warns that Your DNS was not found
	controls *fyne.Container
	list     *rowList
	entries  []resolver.Resolver
	query    string
	status   map[string]*resolverRow
	live     bool // status is of a run in progress
	protos   map[resolver.Protocol]*togglePill
	selected *kpi
	estimate *kpi
	search   *uiInput
	none     *secondaryText // says why the list is empty
	addSpec  *uiInput
	addName  *uiInput
	notice   *secondaryText // the outcome of adding, when worth saying
}

func newResolversView(u *ui, c *catalog) *resolversView {
	r := &resolversView{
		u:        u,
		c:        c,
		noSystem: container.NewStack(),
		protos:   make(map[resolver.Protocol]*togglePill),
		selected: newKPI("Selected", 64),
		estimate: newKPI("Est. run", 64),
	}

	// The strip: what is selected and how long a run takes.
	figures := hbox(0, r.noSystem, kpiRow(r.selected, r.estimate))

	// The control bar: protocols on the left, the filter and bulk actions
	// on the right.
	protos := hbox(6)
	for _, p := range resolver.AllProtocols {
		pill := newTogglePill(p.Label(), c.protocols[p], func(on bool) {
			c.setProtocol(p, on)
			r.refresh()
		})
		r.protos[p] = pill
		protos.Add(pill)
	}
	r.search = newInput("Filter resolvers", iconSearch)
	r.search.OnChanged = func(s string) {
		r.query = strings.ToLower(strings.TrimSpace(s))
		r.refresh()
	}
	all := newButton("All", nil, btnGhost, func() { r.setAll(true) })
	none := newButton("None", nil, btnGhost, func() { r.setAll(false) })
	importBtn := newButton("Import…", iconFolder, btnSecondary, r.importList)
	actions := hbox(4, container.New(fixedWidth(200), r.search), padded(0, 0, 4, 0, all), none, padded(0, 0, 4, 0, importBtn))
	r.controls = newBar(protos, actions)

	// The list, on the surface.
	r.list = newRowList(
		resolverRowH,
		func() int { return len(r.entries) },
		func() fyne.CanvasObject { return newResolverItem(r) },
		func(id int, o fyne.CanvasObject) { o.(*resolverItem).show(id) },
	)
	r.none = caption("")
	r.none.seg.Style.Alignment = fyne.TextAlignCenter
	body := onFill(colorSurface, container.NewStack(
		r.list,
		container.NewCenter(container.New(fixedWidth(360), r.none))))

	// The add bar, docked at the foot.
	r.addSpec = newInput("Address or URL: 9.9.9.9, tls://dns.quad9.net, https://dns.google/dns-query, quic://…", nil)
	r.addName = newInput("Name (optional)", nil)
	r.addSpec.OnSubmitted = func(string) { r.add() }
	r.addName.OnSubmitted = func(string) { r.add() }
	add := newButton("Add", iconAdd, btnSecondary, r.add)
	r.notice = newSecondaryText("", theme.SizeNameCaptionText)
	r.notice.Wrapping = fyne.TextWrapWord
	r.notice.Hide()
	addRow := container.NewBorder(nil, nil, nil,
		hbox(8, container.New(fixedWidth(200), r.addName), add), padded(0, 0, 0, 4, r.addSpec))
	footer := container.New(layout.NewCustomPaddedVBoxLayout(6), addRow, r.notice,
		newThemedText("Import lists in GRC DNS Benchmark's .INI format, or with one address or URL per line.",
			colorTextMuted, theme.SizeNameCaptionText, fyne.TextStyle{}).truncating())
	foot := flushVBox(newHairline(false), onFill(colorRail, padded(10, 10, 16, 16, footer)))

	r.strip = newSummaryStrip("Resolvers", "Switch protocols on or off, then choose the resolvers the next run tests.", figures)
	r.root = newFlushBorder(flushVBox(r.strip, r.controls), foot, nil, nil, body)
	r.showSystem()
	return r
}

// showSystem lists the system's resolvers, or warns that they were not
// found.
func (r *resolversView) showSystem() {
	r.noSystem.Objects = nil
	if len(r.c.system) == 0 {
		warn := hbox(8, container.NewCenter(newPill("Your DNS not detected", toneWarn)))
		if r.c.sysErr != nil {
			// The error is the OS's and may run long: it shortens itself
			// rather than push the figures off the strip.
			why := newThemedText(r.c.sysErr.Error(), colorTextMuted, theme.SizeNameCaptionText, fyne.TextStyle{}).truncating()
			warn.Add(container.NewCenter(container.New(fixedWidth(min(why.naturalWidth(), sysErrMaxW)), why)))
		}
		r.noSystem.Objects = []fyne.CanvasObject{padded(0, 0, 0, 10, warn)}
	}
	r.refresh()
}

// setStatuses shows each resolver's outcome in the current run.
func (r *resolversView) setStatuses(v *view) {
	r.status = make(map[string]*resolverRow)
	r.live = v != nil && v.live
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
	r.selected.set(fmt.Sprintf("%d/%d", sel, len(all)), "", theme.ColorNameForeground)
	r.estimate.set("~"+durationText(bench.Estimate(sel, r.u.settings.rounds(), r.u.settings.interval())), "", theme.ColorNameForeground)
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
	r.notice.seg.Style.ColorName = t.ink()
	r.notice.SetText(text)
	setVisible(r.notice, text != "")
	r.root.Refresh()
}

func (r *resolversView) add() {
	spec := strings.TrimSpace(r.addSpec.Text())
	if spec == "" {
		return
	}
	res, err := resolver.ParseSpec(spec)
	if err != nil {
		r.setNotice(err.Error(), toneBad)
		return
	}
	res.Name = strings.Join(strings.Fields(r.addName.Text()), " ")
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
// tone: its rank and time, which are figures, or why it was not measured.
func (r *resolversView) statusOf(spec string) (text string, t tone, figures bool) {
	row := r.status[spec]
	switch {
	case row == nil:
		return "", toneNeutral, false
	case row.res.Status.State == bench.StatePending && !r.live:
		return "Not tested", toneNeutral, false // the run was stopped first
	case row.rank > 0 && !row.res.Status.Sidelined:
		return fmt.Sprintf("#%d · %s", row.rank, msText(row.res.Cached.Mean)), toneNeutral, true
	}
	return shortState(row), stateTone(row), false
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
	{"HTTP error", "HTTP error"},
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
// over its protocol and address, and the resolver's outcome in the
// current run. Clicking anywhere on the row switches it; a resolver the
// user added has a button that removes it.
type resolverItem struct {
	widget.BaseWidget
	r       *resolversView
	res     resolver.Resolver
	check   *uiCheck
	remove  *uiButton
	hovered bool
}

var (
	_ fyne.Tappable      = (*resolverItem)(nil)
	_ desktop.Hoverable  = (*resolverItem)(nil)
	_ desktop.Cursorable = (*resolverItem)(nil)
)

func newResolverItem(r *resolversView) *resolverItem {
	it := &resolverItem{r: r, check: newCheck("", nil), remove: newIconButton(iconDelete, nil)}
	it.ExtendBaseWidget(it)
	return it
}

// show makes the row show entry id.
func (it *resolverItem) show(id int) {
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
		it:      it,
		bg:      canvas.NewRectangle(color.Transparent),
		rule:    canvas.NewRectangle(color.Transparent),
		title:   text(fyne.TextStyle{}),
		proto:   text(fyne.TextStyle{}),
		spec:    text(fyne.TextStyle{Monospace: true}),
		status:  text(fyne.TextStyle{}),
		sysBg:   canvas.NewRectangle(color.Transparent),
		sysText: text(fyne.TextStyle{Bold: true}),
	}
	r.sysText.Text = "Your DNS"
	r.status.Alignment = fyne.TextAlignTrailing
	r.objects = []fyne.CanvasObject{r.bg, r.rule, it.check, r.title, r.sysBg, r.sysText,
		r.proto, r.spec, r.status, it.remove}
	return r
}

type resolverItemRenderer struct {
	it                         *resolverItem
	bg, rule, sysBg            *canvas.Rectangle
	title, proto, spec, status *canvas.Text
	sysText                    *canvas.Text
	objects                    []fyne.CanvasObject
	fitTitle, fitSpec          fitKey
	fitStatus                  fitKey
}

func (r *resolverItemRenderer) MinSize() fyne.Size           { return fyne.NewSize(0, resolverRowH) }
func (r *resolverItemRenderer) Objects() []fyne.CanvasObject { return r.objects }
func (r *resolverItemRenderer) Destroy()                     {}
func (r *resolverItemRenderer) Refresh() {
	// The theme may have changed while the row was out of view, where Fyne
	// does not restyle the controls in it.
	r.it.check.Refresh()
	r.it.remove.Refresh()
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
	it.check.Move(fyne.NewPos(rowPadX-checkInset, cy-cs.Height/2))
	it.check.Resize(cs)

	// The delete button and the status sit at the right; the name and the
	// line under it take the rest.
	// Hidden through Hide, it forgets the pointer: a recycled row does not
	// show it hovered.
	setVisible(it.remove, it.remove.OnTapped != nil)
	it.remove.Move(fyne.NewPos(size.Width-8-controlH, cy-controlH/2))
	it.remove.Resize(fyne.NewSquareSize(controlH))
	statusX1 := size.Width - 8 - controlH - 8
	text, t, figures := it.r.statusOf(res.Spec())
	r.status.TextSize = th.Size(theme.SizeNameCaptionText)
	r.status.TextStyle.Monospace = figures
	r.status.Color = themeColor(th, colorTextSecondary)
	if t != toneNeutral {
		r.status.Color = themeColor(th, t.ink())
	}
	fit(r.status, &r.fitStatus, text, rowStatusW)
	sh := r.status.MinSize().Height
	r.status.Move(fyne.NewPos(statusX1-rowStatusW, cy-sh/2))
	r.status.Resize(fyne.NewSize(rowStatusW, sh))

	x := float32(rowPadX + checkBox + 12)
	textW := max(statusX1-rowStatusW-16-x, 0)
	spec := res.Spec()
	title, addr := res.Name, displayAddress(spec)
	if title == "" {
		title, addr = spec, ""
	}
	r.title.TextSize = th.Size(theme.SizeNameText)
	r.title.Color = themeColor(th, theme.ColorNameForeground)
	small := th.Size(theme.SizeNameCaptionText)
	r.proto.TextSize, r.spec.TextSize = small, small
	r.proto.Color, r.spec.Color = themeColor(th, colorTextMuted), themeColor(th, colorTextMuted)
	titleH := r.title.MinSize().Height
	subH := fyne.MeasureText("Ag", small, r.spec.TextStyle).Height
	top := cy - (titleH+subH)/2

	pill := float32(0)
	r.sysBg.Hidden, r.sysText.Hidden = !res.System, !res.System
	if res.System {
		stylePill(th, r.sysBg, r.sysText, toneAccent)
		pill = pillSize(r.sysText).Width + 8
	}
	fit(r.title, &r.fitTitle, title, max(textW-pill, 0))
	ts := r.title.MinSize()
	r.title.Move(fyne.NewPos(x, top))
	r.title.Resize(ts)
	if res.System {
		placePill(r.sysBg, r.sysText, x+ts.Width+8, top+titleH/2)
	}

	sub := top + titleH
	r.proto.Text = res.Protocol.Label()
	if addr != "" {
		r.proto.Text += " · "
	}
	ps := r.proto.MinSize()
	r.proto.Move(fyne.NewPos(x, sub+(subH-ps.Height)/2))
	r.proto.Resize(ps)
	r.spec.Hidden = addr == ""
	fit(r.spec, &r.fitSpec, addr, max(textW-ps.Width, 0))
	r.spec.Move(fyne.NewPos(x+ps.Width, sub))
	r.spec.Resize(r.spec.MinSize())
}
