package gui

import (
	"cmp"
	"fmt"
	"image/color"
	"slices"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/bench"
)

// Results table metrics.
const (
	tableRowH = 30
	cellPadX  = 7
	// tableSticky is how many leading columns stay put when the table
	// scrolls sideways: the rank and the resolver's name.
	tableSticky = 2
)

// column is one column of the results table.
type column struct {
	title   string
	width   float32
	numeric bool                      // right-aligned, in the monospace face
	mono    bool                      // in the monospace face
	ink     fyne.ThemeColorName       // text color; the foreground when empty
	tone    func(*resolverRow) tone   // overrides ink when not neutral
	text    func(*resolverRow) string // the cell's text
	// value orders the column; ok is false for rows without a value,
	// which always sort last.
	value func(r *resolverRow) (v float64, ok bool)
	str   func(r *resolverRow) string // orders text columns
}

func timingCol(title string, k bench.Kind) column {
	return column{
		title: title, width: 104, numeric: true,
		text:  func(r *resolverRow) string { return meanText(r.res.Timing(k)) },
		value: func(r *resolverRow) (float64, bool) { t := r.res.Timing(k); return t.Mean, t.N > 0 },
	}
}

// statCol is a column of one statistic of n samples.
func statCol(title string, width float32, stat func(r *resolverRow) (v float64, n int)) column {
	return column{
		title: title, width: width, numeric: true,
		text:  func(r *resolverRow) string { return numText(stat(r)) },
		value: func(r *resolverRow) (float64, bool) { v, n := stat(r); return v, n > 0 },
	}
}

// columns are the results table's columns. The latency columns come
// first, so they stay in view beside the inspector.
var columns = []column{
	{title: "#", width: 44, numeric: true, ink: colorTextMuted,
		text: func(r *resolverRow) string {
			if r.rank == 0 {
				return "—"
			}
			return fmt.Sprint(r.rank)
		},
		value: func(r *resolverRow) (float64, bool) { return float64(r.rank), r.rank > 0 }},
	{title: "Resolver", width: 142,
		text: func(r *resolverRow) string { return r.title },
		str:  func(r *resolverRow) string { return strings.ToLower(r.title) }},
	{title: "Proto", width: 54, ink: colorTextSecondary,
		text: func(r *resolverRow) string { return r.res.Resolver.Protocol.Label() },
		str:  func(r *resolverRow) string { return r.res.Resolver.Protocol.Label() }},
	timingCol("Cached ms", bench.Cached),
	timingCol("Uncached ms", bench.Uncached),
	timingCol(".com ms", bench.DotCom),
	statCol("Median", 66, func(r *resolverRow) (float64, int) { return r.res.Cached.Median, r.res.Cached.N }),
	statCol("p95", 58, func(r *resolverRow) (float64, int) { return r.res.Cached.P95, r.res.Cached.N }),
	{title: "Answered", width: 78, numeric: true,
		text: func(r *resolverRow) string {
			if r.rank == 0 {
				return "—"
			}
			return percentText(r.res.Reliability())
		},
		value: func(r *resolverRow) (float64, bool) { return r.res.Reliability(), r.rank > 0 }},
	{title: "Checks", width: 236, ink: colorTextSecondary, tone: checksTone,
		text: checksText,
		str:  checksText},
	statCol("Handshake ms", 112, func(r *resolverRow) (float64, int) { h := r.res.Conn.Handshake; return h.Median, h.N }),
	{title: "Address", width: 260, mono: true, ink: colorTextSecondary,
		text: func(r *resolverRow) string { return r.key },
		str:  func(r *resolverRow) string { return r.key }},
}

// checksTone is how much a resolver's checks call for attention: one
// that redirects made-up names is a problem, as is one that failed.
func checksTone(r *resolverRow) tone {
	if r.res.Status.Redirects.Any() {
		return toneBad
	}
	return stateTone(r)
}

// tableView lists every resolver and its key statistics, sortable by any
// column. Rows, not cells, are selected: by click, or with the arrow keys,
// Page Up, Page Down, Home and End once the table has focus.
type tableView struct {
	root     fyne.CanvasObject
	table    *resultsTable
	rows     []*resolverRow
	sortCol  int
	desc     bool
	selected string // key of the selected resolver
	hover    int    // row under the pointer, or -1
	focused  bool
	onSelect func(key string)
}

// resultsTable is a widget.Table that selects whole rows. Its cells take
// the pointer, so the table's own per-cell selection and hover never show,
// and it takes the keys.
type resultsTable struct {
	widget.Table
	tv *tableView
}

func (t *resultsTable) FocusGained()              { t.tv.setFocused(true) }
func (t *resultsTable) FocusLost()                { t.tv.setFocused(false) }
func (t *resultsTable) TypedKey(e *fyne.KeyEvent) { t.tv.typedKey(e) }

func newTableView() *tableView {
	tv := &tableView{hover: -1}
	t := &resultsTable{tv: tv}
	t.Length = func() (int, int) { return len(tv.rows), len(columns) }
	t.CreateCell = func() fyne.CanvasObject { return newTableCell(tv) }
	t.UpdateCell = func(id widget.TableCellID, o fyne.CanvasObject) { o.(*tableCell).show(id.Row, id.Col) }
	t.ShowHeaderRow = true
	t.CreateHeader = func() fyne.CanvasObject { return newTableCell(tv) }
	t.UpdateHeader = func(id widget.TableCellID, o fyne.CanvasObject) { o.(*tableCell).show(-1, id.Col) }
	t.StickyColumnCount = tableSticky
	t.HideSeparators = true
	t.ExtendBaseWidget(t)
	for i, c := range columns {
		t.SetColumnWidth(i, c.width)
	}
	tv.table = t
	tv.root = onFill(colorSurface, container.NewThemeOverride(t, tightTheme{}))
	return tv
}

// set shows the rows of v whose name or address contains query, which
// must be lower case.
func (tv *tableView) set(v *view, query string) {
	tv.rows = tv.rows[:0]
	if v != nil {
		for _, r := range v.rows {
			if r.matches(query) {
				tv.rows = append(tv.rows, r)
			}
		}
	}
	if tv.hover >= len(tv.rows) {
		tv.hover = -1
	}
	tv.sort()
	tv.table.Refresh()
}

// selectKey selects the resolver with key, without notifying onSelect.
func (tv *tableView) selectKey(key string) {
	if key == tv.selected {
		return
	}
	old := tv.indexOf(tv.selected)
	tv.selected = key
	tv.refreshRow(old)
	if i := tv.indexOf(key); i >= 0 {
		tv.refreshRow(i)
		// The sticky first column keeps this from scrolling sideways.
		tv.table.ScrollTo(widget.TableCellID{Row: i})
	}
}

// selectRow selects row i on the user's behalf and notifies onSelect.
func (tv *tableView) selectRow(i int) {
	if i < 0 || i >= len(tv.rows) {
		return
	}
	key := tv.rows[i].key
	if key == tv.selected {
		return
	}
	tv.selectKey(key)
	if tv.onSelect != nil {
		tv.onSelect(key)
	}
}

func (tv *tableView) indexOf(key string) int {
	if key == "" {
		return -1
	}
	return slices.IndexFunc(tv.rows, func(r *resolverRow) bool { return r.key == key })
}

func (tv *tableView) typedKey(e *fyne.KeyEvent) {
	n := len(tv.rows)
	if n == 0 {
		return
	}
	i := tv.indexOf(tv.selected)
	switch e.Name {
	case fyne.KeyDown:
		i++
	case fyne.KeyUp:
		i--
	case fyne.KeyPageDown:
		i += 10
	case fyne.KeyPageUp:
		i -= 10
	case fyne.KeyHome:
		i = 0
	case fyne.KeyEnd:
		i = n - 1
	default:
		return
	}
	tv.selectRow(clampInt(i, 0, n-1))
}

func (tv *tableView) setFocused(on bool) {
	tv.focused = on
	if i := tv.indexOf(tv.selected); i >= 0 {
		tv.refreshRow(i)
	} else if on {
		tv.selectRow(0)
	}
}

func (tv *tableView) setHover(i int) {
	if i != tv.hover {
		old := tv.hover
		tv.hover = i
		tv.refreshRow(old)
		tv.refreshRow(i)
	}
}

// refreshRow restyles every cell of row i.
func (tv *tableView) refreshRow(i int) {
	if i < 0 || i >= len(tv.rows) {
		return
	}
	for col := range columns {
		tv.table.RefreshItem(widget.TableCellID{Row: i, Col: col})
	}
}

func (tv *tableView) sortBy(col int) {
	if col == tv.sortCol {
		tv.desc = !tv.desc
	} else {
		tv.sortCol, tv.desc = col, false
	}
	tv.sort()
	tv.table.Refresh()
}

func (tv *tableView) sort() {
	col := columns[tv.sortCol]
	dir := 1
	if tv.desc {
		dir = -1
	}
	slices.SortStableFunc(tv.rows, func(a, b *resolverRow) int {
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

// tableCell is one cell of the results table, or of its header row. A
// data cell paints its share of the row's highlight, so a selected row is
// highlighted from edge to edge; a header cell sorts by its column.
type tableCell struct {
	widget.BaseWidget
	tv       *tableView
	row, col int // row -1 is the header
}

var (
	_ fyne.Tappable      = (*tableCell)(nil)
	_ desktop.Hoverable  = (*tableCell)(nil)
	_ desktop.Cursorable = (*tableCell)(nil)
)

func newTableCell(tv *tableView) *tableCell {
	c := &tableCell{tv: tv}
	c.ExtendBaseWidget(c)
	return c
}

// show makes the cell show row and col, row -1 being the header.
func (c *tableCell) show(row, col int) {
	c.row, c.col = row, col
	c.Refresh()
}

func (c *tableCell) Tapped(*fyne.PointEvent) {
	if c.row < 0 {
		c.tv.sortBy(c.col)
		return
	}
	c.tv.selectRow(c.row)
	if cv := fyne.CurrentApp().Driver().CanvasForObject(c.tv.table); cv != nil {
		cv.Focus(c.tv.table)
	}
}

func (c *tableCell) MouseIn(*desktop.MouseEvent)    { c.tv.setHover(c.row) }
func (c *tableCell) MouseMoved(*desktop.MouseEvent) {}
func (c *tableCell) MouseOut() {
	if c.tv.hover == c.row {
		c.tv.setHover(-1)
	}
}

func (c *tableCell) Cursor() desktop.Cursor {
	if c.row < 0 {
		return desktop.PointerCursor
	}
	return desktop.DefaultCursor
}

func (c *tableCell) CreateRenderer() fyne.WidgetRenderer {
	r := &tableCellRenderer{
		c:      c,
		bg:     canvas.NewRectangle(color.Transparent),
		accent: canvas.NewRectangle(color.Transparent),
		top:    canvas.NewRectangle(color.Transparent),
		rule:   canvas.NewRectangle(color.Transparent),
		text:   canvas.NewText("", color.Transparent),
	}
	r.objects = []fyne.CanvasObject{r.bg, r.accent, r.text, r.top, r.rule}
	return r
}

type tableCellRenderer struct {
	c                     *tableCell
	bg, accent, top, rule *canvas.Rectangle // top and rule frame a focused row
	text                  *canvas.Text
	objects               []fyne.CanvasObject
	fitted                fitKey // what text.Text was last fitted for
}

func (r *tableCellRenderer) MinSize() fyne.Size {
	return fyne.NewSize(0, tableRowH)
}

func (r *tableCellRenderer) Objects() []fyne.CanvasObject { return r.objects }
func (r *tableCellRenderer) Destroy()                     {}
func (r *tableCellRenderer) Refresh() {
	r.Layout(r.c.Size())
	canvas.Refresh(r.c)
}

func (r *tableCellRenderer) Layout(size fyne.Size) {
	c, tv := r.c, r.c.tv
	th := c.Theme()
	if c.col < 0 || c.col >= len(columns) || c.row >= len(tv.rows) {
		return
	}
	col := &columns[c.col]
	r.bg.Resize(size)
	r.top.Resize(fyne.NewSize(size.Width, 1))
	r.rule.Move(fyne.NewPos(0, size.Height-1))
	r.rule.Resize(fyne.NewSize(size.Width, 1))
	r.rule.FillColor = themeColor(th, colorBorder)
	r.accent.Resize(fyne.NewSize(accentW, size.Height))
	r.accent.FillColor = themeColor(th, theme.ColorNamePrimary)

	var text string
	if c.row < 0 {
		text = r.styleHeader(th, col)
	} else {
		text = r.styleRow(th, col, tv.rows[c.row])
	}

	r.text.Alignment = fyne.TextAlignLeading
	if col.numeric {
		r.text.Alignment = fyne.TextAlignTrailing
	}
	w := size.Width - 2*cellPadX
	fit(r.text, &r.fitted, text, w)
	h := r.text.MinSize().Height
	r.text.Move(fyne.NewPos(cellPadX, (size.Height-h)/2))
	r.text.Resize(fyne.NewSize(w, h))
}

// styleHeader styles the cell as col's heading, and returns its text: the
// title in capitals, with an arrow on the sorted column.
func (r *tableCellRenderer) styleHeader(th fyne.Theme, col *column) string {
	tv := r.c.tv
	r.bg.FillColor = themeColor(th, colorSurface)
	r.accent.Hidden, r.top.Hidden = true, true
	r.text.TextSize = th.Size(theme.SizeNameCaptionText)
	r.text.TextStyle = fyne.TextStyle{Bold: true}
	r.text.Color = themeColor(th, colorTextMuted)
	text := strings.ToUpper(col.title)
	if r.c.col == tv.sortCol {
		r.text.Color = themeColor(th, theme.ColorNameForeground)
		arrow := "↑"
		if tv.desc {
			arrow = "↓"
		}
		if col.numeric {
			return arrow + " " + text
		}
		return text + " " + arrow
	}
	return text
}

// styleRow styles the cell for its row's state: selected, hovered, the
// user's own resolver, or plain. It returns the cell's text.
func (r *tableCellRenderer) styleRow(th fyne.Theme, col *column, row *resolverRow) string {
	tv := r.c.tv
	selected := row.key == tv.selected
	switch {
	case selected:
		r.bg.FillColor = themeColor(th, theme.ColorNameSelection)
	case r.c.row == tv.hover:
		r.bg.FillColor = themeColor(th, colorHover)
	case row.res.Resolver.System:
		r.bg.FillColor = themeColor(th, colorHighlight)
	default:
		r.bg.FillColor = color.Transparent
	}
	r.accent.Hidden = !selected || r.c.col != 0
	framed := selected && tv.focused
	r.top.Hidden = !framed
	if framed {
		r.top.FillColor = themeColor(th, theme.ColorNameFocus)
		r.rule.FillColor = r.top.FillColor
	}

	r.text.TextSize = th.Size(theme.SizeNameText)
	r.text.TextStyle = fyne.TextStyle{Monospace: col.numeric || col.mono}
	ink := col.ink
	if ink == "" {
		ink = theme.ColorNameForeground
	}
	if col.tone != nil {
		if t := col.tone(row); t != toneNeutral {
			ink = t.color()
		}
	}
	r.text.Color = themeColor(th, ink)
	return col.text(row)
}

// tightTheme is the app's theme without padding, so that table cells abut
// and a row's highlight runs unbroken across them. It defers to the app's
// theme on every call, so it follows changes of appearance.
type tightTheme struct{}

func (tightTheme) app() fyne.Theme { return fyne.CurrentApp().Settings().Theme() }

func (t tightTheme) Color(n fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	return t.app().Color(n, v)
}
func (t tightTheme) Font(s fyne.TextStyle) fyne.Resource     { return t.app().Font(s) }
func (t tightTheme) Icon(n fyne.ThemeIconName) fyne.Resource { return t.app().Icon(n) }
func (t tightTheme) Size(n fyne.ThemeSizeName) float32 {
	if n == theme.SizeNamePadding {
		return 0
	}
	return t.app().Size(n)
}
