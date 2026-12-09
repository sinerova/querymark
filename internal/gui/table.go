package gui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/stats"
)

// column is one column of the results table.
type column struct {
	title   string
	width   float32
	numeric bool
	text    func(r *resolverRow) string
	// value orders the column; ok is false for rows without a value,
	// which always sort last.
	value func(r *resolverRow) (v float64, ok bool)
	str   func(r *resolverRow) string // orders text columns
}

func timingCol(title string, k bench.Kind, width float32) column {
	return column{
		title: title, width: width, numeric: true,
		text:  func(r *resolverRow) string { return meanText(r.res.Timing(k)) },
		value: func(r *resolverRow) (float64, bool) { t := r.res.Timing(k); return t.Mean, t.N > 0 },
	}
}

var columns = []column{
	{title: "#", width: 52, numeric: true,
		text: func(r *resolverRow) string {
			if r.rank == 0 {
				return "—"
			}
			return fmt.Sprint(r.rank)
		},
		value: func(r *resolverRow) (float64, bool) { return float64(r.rank), r.rank > 0 }},
	{title: "Resolver", width: 190,
		text: func(r *resolverRow) string { return r.title },
		str:  func(r *resolverRow) string { return strings.ToLower(r.title) }},
	{title: "Address", width: 250,
		text: func(r *resolverRow) string { return r.key },
		str:  func(r *resolverRow) string { return r.key }},
	{title: "Protocol", width: 92,
		text: func(r *resolverRow) string { return r.res.Resolver.Protocol.Label() },
		str:  func(r *resolverRow) string { return r.res.Resolver.Protocol.Label() }},
	timingCol("Cached ms", bench.Cached, 116),
	timingCol("Uncached ms", bench.Uncached, 128),
	timingCol(".com ms", bench.DotCom, 116),
	{title: "Median", width: 86, numeric: true,
		text:  func(r *resolverRow) string { return numText(r.res.Cached.Median, r.res.Cached.N) },
		value: func(r *resolverRow) (float64, bool) { return r.res.Cached.Median, r.res.Cached.N > 0 }},
	{title: "p95", width: 80, numeric: true,
		text:  func(r *resolverRow) string { return numText(r.res.Cached.P95, r.res.Cached.N) },
		value: func(r *resolverRow) (float64, bool) { return r.res.Cached.P95, r.res.Cached.N > 0 }},
	{title: "Answered", width: 100, numeric: true,
		text: func(r *resolverRow) string {
			if r.rank == 0 {
				return "—"
			}
			return percentText(r.res.Reliability())
		},
		value: func(r *resolverRow) (float64, bool) { return r.res.Reliability(), r.rank > 0 }},
	{title: "Handshake ms", width: 128, numeric: true,
		text: func(r *resolverRow) string {
			h := r.res.Conn.Handshake
			return numText(h.Median, h.N)
		},
		value: func(r *resolverRow) (float64, bool) { h := r.res.Conn.Handshake; return h.Median, h.N > 0 }},
	{title: "Checks", width: 300,
		text: checksText,
		str:  checksText},
}

// tableView is the Table tab: every resolver and every statistic, sortable
// by any column, with a details panel for the selected resolver.
type tableView struct {
	root         fyne.CanvasObject
	table        *widget.Table
	details      *fyne.Container
	v            *view
	rows         []*resolverRow
	sortCol      int
	desc         bool
	selected     string // key of the selected resolver
	selectedCol  int
	syncing      bool
	detailsEmpty bool
}

func newTableView() *tableView {
	t := &tableView{details: container.NewVBox()}
	t.table = widget.NewTableWithHeaders(
		func() (int, int) { return len(t.rows), len(columns) },
		func() fyne.CanvasObject {
			l := widget.NewLabel("")
			l.Truncation = fyne.TextTruncateEllipsis
			return l
		},
		func(id widget.TableCellID, o fyne.CanvasObject) {
			if id.Row < 0 || id.Row >= len(t.rows) || id.Col < 0 || id.Col >= len(columns) {
				return
			}
			l := o.(*widget.Label)
			col := columns[id.Col]
			l.Alignment = fyne.TextAlignLeading
			if col.numeric {
				l.Alignment = fyne.TextAlignTrailing
			}
			l.SetText(col.text(t.rows[id.Row]))
		},
	)
	t.table.ShowHeaderColumn = false
	t.table.CreateHeader = func() fyne.CanvasObject {
		b := widget.NewButton("", nil)
		b.Importance = widget.LowImportance
		return b
	}
	t.table.UpdateHeader = func(id widget.TableCellID, o fyne.CanvasObject) {
		b := o.(*widget.Button)
		col := id.Col
		if col < 0 {
			return
		}
		text := columns[col].title
		b.Icon = nil
		if col == t.sortCol {
			b.Icon = theme.MenuDropDownIcon()
			if t.desc {
				b.Icon = theme.MenuDropUpIcon()
			}
		}
		b.IconPlacement = widget.ButtonIconTrailingText
		b.Alignment = widget.ButtonAlignLeading
		if columns[col].numeric {
			b.Alignment = widget.ButtonAlignTrailing
		}
		b.SetText(text)
		b.OnTapped = func() { t.sortBy(col) }
	}
	for i, c := range columns {
		t.table.SetColumnWidth(i, c.width)
	}
	t.table.OnSelected = func(id widget.TableCellID) {
		if t.syncing {
			return
		}
		if id.Row >= 0 && id.Row < len(t.rows) {
			t.selected = t.rows[id.Row].key
			t.selectedCol = id.Col
			t.showDetails(t.rows[id.Row])
		}
	}
	t.showDetails(nil)
	split := container.NewHSplit(card(t.table), card(container.NewVScroll(container.NewPadded(t.details))))
	split.Offset = 0.7
	t.root = split
	return t
}

func (t *tableView) set(v *view) {
	t.v = v
	t.rows = nil
	if v != nil {
		t.rows = slices.Clone(v.rows)
	}
	t.sort()
	t.table.Refresh()
	t.showDetails(t.syncSelection())
}

func (t *tableView) sortBy(col int) {
	if col == t.sortCol {
		t.desc = !t.desc
	} else {
		t.sortCol, t.desc = col, false
	}
	t.sort()
	t.table.Refresh()
	t.syncSelection()
}

// syncSelection keeps the table's highlighted row aligned with t.selected
// after sorting or live updates, returning the selected row if still present.
func (t *tableView) syncSelection() *resolverRow {
	if t.selected == "" {
		return nil
	}
	for i, r := range t.rows {
		if r.key == t.selected {
			t.syncing = true
			t.table.Select(widget.TableCellID{Row: i, Col: t.selectedCol})
			t.syncing = false
			return r
		}
	}
	t.syncing = true
	t.table.UnselectAll()
	t.syncing = false
	return nil
}

func (t *tableView) sort() {
	col := columns[t.sortCol]
	dir := 1
	if t.desc {
		dir = -1
	}
	slices.SortStableFunc(t.rows, func(a, b *resolverRow) int {
		if col.value != nil {
			va, oka := col.value(a)
			vb, okb := col.value(b)
			switch {
			case oka && okb:
				return dir * cmp.Compare(va, vb)
			case oka:
				return -1
			case okb:
				return 1
			}
			return cmp.Compare(a.index, b.index)
		}
		return dir * cmp.Compare(col.str(a), col.str(b))
	})
}

// showDetails fills the details panel for row, or explains it when nil.
func (t *tableView) showDetails(row *resolverRow) {
	d := t.details
	if row == nil {
		if t.detailsEmpty {
			return
		}
		d.RemoveAll()
		d.Add(heading("Details"))
		d.Add(caption("Select a resolver to see all of its statistics and checks. Click a column heading to sort by it."))
		t.detailsEmpty = true
		return
	}
	t.detailsEmpty = false
	d.RemoveAll()
	r := row.res
	title := heading(row.title)
	title.Wrapping = fyne.TextWrapWord
	d.Add(title)
	d.Add(caption(row.subtitle))
	d.Add(widget.NewLabel(stateText(row)))

	// Lookup statistics, one column per kind.
	grid := container.New(layout.NewGridLayoutWithColumns(4))
	cell := func(s string, bold, right bool) {
		l := widget.NewLabel(s)
		l.TextStyle.Bold = bold
		if right {
			l.Alignment = fyne.TextAlignTrailing
		}
		grid.Add(l)
	}
	cell("", false, false)
	for _, k := range bench.Kinds {
		cell(kindLabel(k), true, true)
	}
	type stat struct {
		name string
		f    func(t *bench.Timing) string
	}
	num := func(get func(s stats.Summary) float64) func(t *bench.Timing) string {
		return func(t *bench.Timing) string { return numText(get(t.Summary), t.N) }
	}
	for _, s := range []stat{
		{"Mean ms", num(func(s stats.Summary) float64 { return s.Mean })},
		{"±95% CI", num(func(s stats.Summary) float64 { return s.CI95 })},
		{"Median", num(func(s stats.Summary) float64 { return s.Median })},
		{"Min", num(func(s stats.Summary) float64 { return s.Min })},
		{"p95", num(func(s stats.Summary) float64 { return s.P95 })},
		{"p99", num(func(s stats.Summary) float64 { return s.P99 })},
		{"Max", num(func(s stats.Summary) float64 { return s.Max })},
		{"Std dev", num(func(s stats.Summary) float64 { return s.StdDev })},
		{"Answered", func(t *bench.Timing) string {
			if t.Sent == 0 {
				return "—"
			}
			return fmt.Sprintf("%d/%d", t.Answered, t.Sent)
		}},
		{"Lost", func(t *bench.Timing) string { return fmt.Sprint(t.Lost) }},
		{"Failed", func(t *bench.Timing) string { return fmt.Sprint(t.Failed) }},
	} {
		cell(s.name, false, false)
		for _, k := range bench.Kinds {
			cell(s.f(r.Timing(k)), false, true)
		}
	}
	d.Add(grid)

	// Connection and checks.
	form := container.New(layout.NewFormLayout())
	field := func(name, value string) {
		k := widget.NewLabelWithStyle(name, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		v := widget.NewLabel(value)
		v.Wrapping = fyne.TextWrapWord
		form.Add(k)
		form.Add(v)
	}
	if r.Resolver.Protocol.Encrypted() && r.Conn.Connects > 0 {
		h := r.Conn.Handshake
		conn := fmt.Sprintf("%d, handshake %s median", r.Conn.Connects, msText(h.Median))
		if r.Conn.TLSVersion != "" {
			conn += ", " + r.Conn.TLSVersion
		}
		if r.Conn.ALPN != "" {
			conn += " (" + r.Conn.ALPN + ")"
		}
		field("Connections", conn)
	}
	st := r.Status
	if st.State == bench.StateOK {
		field("Nonexistent names", redirectText(st.Redirects))
		field("DNS rebinding", rebindText(st.Rebinding))
		field("DNSSEC", dnssecText(st.DNSSEC))
	}
	if r.Resolver.System {
		field("Your DNS", "This computer is set up to use this resolver.")
	}
	d.Add(widget.NewSeparator())
	d.Add(form)
}

func redirectText(r bench.Redirects) string {
	switch {
	case !r.Tested:
		return "Not tested"
	case r.Any():
		var what []string
		if r.BadDomains {
			what = append(what, "made-up domains")
		}
		if r.DotCom {
			what = append(what, ".com names")
		}
		if r.WWW {
			what = append(what, "www. names")
		}
		text := "Redirects nonexistent " + strings.Join(what, ", ")
		if r.To.IsValid() {
			text += " to " + r.To.String()
		}
		return text
	case r.NeverAnswers:
		return "Never answers for them (no NXDOMAIN)"
	}
	return "Reports them correctly (NXDOMAIN)"
}

func rebindText(r bench.Rebinding) string {
	switch {
	case !r.Tested:
		return "Not tested"
	case r.Unknown || len(r.Results) == 0:
		return "Could not be tested"
	case r.Protected():
		return fmt.Sprintf("Protected: blocks all %d private addresses", len(r.Results))
	}
	return fmt.Sprintf("Not protected: blocks %d of %d private addresses", r.Blocked(), len(r.Results))
}

func dnssecText(d *bench.DNSSEC) string {
	switch {
	case d == nil:
		return "Not tested (turn it on in Settings)"
	case d.Unknown:
		return "Could not tell: no reply about a forged name"
	case d.Validates() && d.SetsAD:
		return "Validates: rejects forged answers and marks signed ones"
	case d.Validates():
		return "Validates: rejects forged answers"
	}
	return "Does not validate: accepts forged answers"
}
