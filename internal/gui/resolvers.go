package gui

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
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

// resolversView is the Resolvers tab: what to test.
type resolversView struct {
	root     fyne.CanvasObject
	u        *ui
	c        *catalog
	list     *widget.List
	entries  []resolver.Resolver
	query    string
	summary  *secondaryText
	status   map[string]*resolverRow
	addSpec  *widget.Entry
	addName  *widget.Entry
	addError *widget.Label
}

func newResolversView(u *ui, c *catalog) *resolversView {
	r := &resolversView{u: u, c: c, summary: newSecondaryText("", theme.SizeNameText)}
	r.summary.Wrapping = fyne.TextWrapWord

	protos := container.NewHBox()
	for _, p := range resolver.AllProtocols {
		check := widget.NewCheck(protocolName(p), nil)
		check.SetChecked(c.protocols[p])
		check.OnChanged = func(on bool) {
			c.setProtocol(p, on)
			r.refresh()
		}
		protos.Add(check)
	}

	search := widget.NewEntry()
	search.SetPlaceHolder("Filter by name or address")
	search.OnChanged = func(s string) {
		r.query = strings.ToLower(strings.TrimSpace(s))
		r.refresh()
	}
	all := widget.NewButton("Select all", func() { r.setAll(true) })
	none := widget.NewButton("Select none", func() { r.setAll(false) })
	filterRow := container.NewBorder(nil, nil, nil, container.NewHBox(all, none), search)

	r.list = widget.NewList(
		func() int { return len(r.entries) },
		func() fyne.CanvasObject { return newResolverItem() },
		func(id widget.ListItemID, o fyne.CanvasObject) { r.updateItem(id, o.(*resolverItem)) },
	)
	r.list.HideSeparators = true

	r.addSpec = widget.NewEntry()
	r.addSpec.SetPlaceHolder("9.9.9.9, tls://dns.quad9.net, https://dns.google/dns-query or quic://dns.adguard-dns.com")
	r.addName = widget.NewEntry()
	r.addName.SetPlaceHolder("Name (optional)")
	r.addError = widget.NewLabel("")
	r.addError.Importance = widget.DangerImportance
	r.addError.Wrapping = fyne.TextWrapWord
	r.addError.Hide()
	add := widget.NewButtonWithIcon("Add", theme.ContentAddIcon(), r.add)
	r.addSpec.OnSubmitted = func(string) { r.add() }
	r.addName.OnSubmitted = func(string) { r.add() }
	importBtn := widget.NewButtonWithIcon("Import list…", theme.FolderOpenIcon(), r.importList)
	nameBox := container.NewGridWrap(fyne.NewSize(200, r.addName.MinSize().Height), r.addName)
	addRow := container.NewBorder(nil, nil, nil, container.NewHBox(nameBox, add, importBtn), r.addSpec)

	top := container.New(layout.NewCustomPaddedVBoxLayout(8),
		heading("Resolvers to test"), r.summary, protos, filterRow)
	bottom := container.New(layout.NewCustomPaddedVBoxLayout(6),
		widget.NewLabelWithStyle("Add a resolver", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		addRow, r.addError,
		caption("Lists in GRC DNS Benchmark's .INI format, or one address or URL per line, can be imported."))
	r.root = container.NewBorder(top, bottom, nil, nil, card(r.list))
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

func (r *resolversView) refresh() {
	all := r.c.all()
	r.entries = r.entries[:0]
	sel := 0
	for _, res := range all {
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
	r.list.Refresh()
	total := len(all)
	text := fmt.Sprintf("%d of %d resolvers selected. A full run takes up to about %s.",
		sel, total, durationText(bench.Estimate(sel, r.u.settings.rounds(), r.u.settings.interval())))
	if len(r.c.system) == 0 {
		text += " This computer's own resolvers could not be found"
		if r.c.sysErr != nil {
			text += fmt.Sprintf(" (%v)", r.c.sysErr)
		}
		text += "."
	}
	r.summary.SetText(text)
}

func (r *resolversView) setAll(on bool) {
	specs := make([]string, len(r.entries))
	for i, res := range r.entries {
		specs[i] = res.Spec()
	}
	r.c.setManyEnabled(specs, on)
	r.refresh()
}

func (r *resolversView) add() {
	spec := strings.TrimSpace(r.addSpec.Text)
	if spec == "" {
		return
	}
	res, err := resolver.ParseSpec(spec)
	if err != nil {
		r.addError.SetText(err.Error())
		r.addError.Show()
		return
	}
	res.Name = strings.Join(strings.Fields(r.addName.Text), " ")
	r.c.addCustom(res)
	r.addSpec.SetText("")
	r.addName.SetText("")
	if !r.c.protocols[res.Protocol] {
		r.addError.SetText(fmt.Sprintf("Added %s, but %s is switched off above, so it is hidden and will not be tested.", res.Spec(), protocolName(res.Protocol)))
		r.addError.Show()
	} else {
		r.addError.Hide()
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

func (r *resolversView) updateItem(id widget.ListItemID, it *resolverItem) {
	if id >= len(r.entries) {
		return
	}
	res := r.entries[id]
	spec := res.Spec()
	it.check.OnChanged = nil
	it.check.SetChecked(!r.c.disabled[spec])
	it.check.OnChanged = func(on bool) {
		r.c.setEnabled(spec, on)
		r.refresh()
	}
	title := res.Name
	sub := spec + " · " + protocolName(res.Protocol)
	if title == "" {
		title, sub = spec, protocolName(res.Protocol)
	}
	if res.System {
		title += "  (your DNS)"
	}
	it.title.Text, it.sub.Text = title, sub
	it.text.Refresh()
	it.status.SetText(r.statusText(spec))
	if r.c.isCustom(spec) {
		it.remove.OnTapped = func() {
			r.c.removeCustom(spec)
			r.refresh()
		}
		it.remove.Show()
	} else {
		it.remove.Hide()
	}
}

func (r *resolversView) statusText(spec string) string {
	row := r.status[spec]
	if row == nil {
		return ""
	}
	if row.rank > 0 {
		return fmt.Sprintf("#%d · %s", row.rank, msText(row.res.Cached.Mean))
	}
	return shortState(row)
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
// Table tab's details give the full story.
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

// resolverItem is one row of the resolver list: a name over its address,
// in one text block so the row stays compact.
type resolverItem struct {
	widget.BaseWidget
	check      *widget.Check
	text       *widget.RichText
	title, sub *widget.TextSegment
	status     *secondaryText
	remove     *widget.Button
}

func newResolverItem() *resolverItem {
	it := &resolverItem{
		check: widget.NewCheck("", nil),
		title: &widget.TextSegment{Style: widget.RichTextStyle{
			ColorName: theme.ColorNameForeground, SizeName: theme.SizeNameText}},
		sub: &widget.TextSegment{Style: widget.RichTextStyle{
			ColorName: colorTextSecondary, SizeName: theme.SizeNameCaptionText, Inline: true}},
		status: newSecondaryText("", theme.SizeNameCaptionText),
		remove: widget.NewButtonWithIcon("", theme.DeleteIcon(), nil),
	}
	it.text = widget.NewRichText(it.title, it.sub)
	it.text.Truncation = fyne.TextTruncateEllipsis
	it.status.Truncation = fyne.TextTruncateEllipsis
	it.status.seg.Style.Alignment = fyne.TextAlignTrailing
	it.remove.Importance = widget.LowImportance
	it.ExtendBaseWidget(it)
	return it
}

func (it *resolverItem) CreateRenderer() fyne.WidgetRenderer {
	status := container.NewGridWrap(fyne.NewSize(200, 36), container.NewVBox(layout.NewSpacer(), it.status, layout.NewSpacer()))
	right := container.NewHBox(status, it.remove)
	return widget.NewSimpleRenderer(container.NewBorder(nil, nil, it.check, right, it.text))
}
