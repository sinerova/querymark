package gui

import (
	"cmp"
	"fmt"
	"image/color"
	"math"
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
	{title: "Protocol", width: 72, ink: colorTextSecondary,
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

// resultsTable is a virtualized zero-gap table with a sticky header row
// and sticky leading columns. It selects whole rows, forwards scroll
// events from its sticky panes, and avoids container.ThemeOverride (which
// would duplicate and leak Fyne's font caches).
type resultsTable struct {
	widget.BaseWidget
	tv *tableView

	colX        []float32 // left edge of each column; len == len(columns)+1
	stickyW     float32
	scrollColsW float32

	corner   *tableGrid
	top      *tableGrid
	topClip  *container.Scroll
	left     *tableGrid
	leftClip *container.Scroll
	body     *tableGrid
	scroll   *container.Scroll

	bound  tableWindow   // what the cells in view were last bound for
	offset fyne.Position // the scroll offset the sticky cells follow
}

// tableWindow is what a resultsTable's cells are bound for: its size, and
// the rows [firstRow, lastRow) and scrollable columns [firstCol, lastCol)
// in view.
type tableWindow struct {
	size              fyne.Size
	firstRow, lastRow int
	firstCol, lastCol int
}

var _ fyne.Focusable = (*resultsTable)(nil)

func newResultsTable(tv *tableView) *resultsTable {
	colX := make([]float32, len(columns)+1)
	for i, c := range columns {
		colX[i+1] = colX[i] + c.width
	}
	stickyW := colX[min(tableSticky, len(columns))]
	t := &resultsTable{
		tv:          tv,
		colX:        colX,
		stickyW:     stickyW,
		scrollColsW: colX[len(columns)] - stickyW,
		corner:      newTableGrid(),
		top:         newTableGrid(),
		left:        newTableGrid(),
		body:        newTableGrid(),
	}
	t.topClip = container.NewScroll(t.top)
	t.topClip.Direction = container.ScrollNone
	t.leftClip = container.NewScroll(t.left)
	t.leftClip.Direction = container.ScrollNone
	t.scroll = container.NewScroll(t.body)
	t.scroll.OnScrolled = func(fyne.Position) { t.sync(false) }
	t.ExtendBaseWidget(t)
	return t
}

func (t *resultsTable) FocusGained()              { t.tv.setFocused(true) }
func (t *resultsTable) FocusLost()                { t.tv.setFocused(false) }
func (t *resultsTable) TypedRune(rune)            {}
func (t *resultsTable) TypedKey(e *fyne.KeyEvent) { t.tv.typedKey(e) }

func (t *resultsTable) CreateRenderer() fyne.WidgetRenderer {
	return &resultsTableRenderer{t: t}
}

func (t *resultsTable) scrollToRow(row int) {
	view := t.scroll.Size().Height
	if view <= 0 || row < 0 {
		return
	}
	top := float32(row * tableRowH)
	bottom := top + tableRowH
	off := t.scroll.Offset.Y
	switch {
	case top < off:
		t.scroll.ScrollToOffset(fyne.NewPos(t.scroll.Offset.X, top))
	case bottom > off+view:
		t.scroll.ScrollToOffset(fyne.NewPos(t.scroll.Offset.X, bottom-view))
	default:
		return
	}
	t.sync(false)
}

func (t *resultsTable) refreshRow(row int) {
	for _, g := range []*tableGrid{t.left, t.body} {
		for _, o := range g.objects {
			if c := o.(*tableCell); c.row == row {
				c.show(row, c.col)
			}
		}
	}
}

// sync lays out and populates the cells currently in view across all four
// regions (corner, scrollable header, sticky left columns and body). It
// binds the cells to their rows and columns only when rebind is set, as
// for new data, or when the size or the rows or columns in view changed:
// scrolling within them moves the body as a whole, so then only the sticky
// cells that follow the scroll offset move.
func (t *resultsTable) sync(rebind bool) {
	nRows := len(t.tv.rows)
	nCols := len(columns)
	stick := min(tableSticky, nCols)
	size := t.Size()
	headerH := min(float32(tableRowH), max(size.Height, 0))
	sw := min(t.stickyW, max(size.Width, 0))
	bw := max(size.Width-sw, 0)
	bh := max(size.Height-headerH, 0)

	totalH := float32(nRows * tableRowH)
	t.body.min = fyne.NewSize(t.scrollColsW, totalH)
	t.top.min = fyne.NewSize(bw, headerH)
	t.left.min = fyne.NewSize(sw, bh)
	t.corner.min = fyne.NewSize(sw, headerH)

	maxOffX := max(t.scrollColsW-bw, 0)
	maxOffY := max(totalH-bh, 0)
	offX := clamp(t.scroll.Offset.X, 0, maxOffX)
	offY := clamp(t.scroll.Offset.Y, 0, maxOffY)
	if offX != t.scroll.Offset.X || offY != t.scroll.Offset.Y {
		t.scroll.Offset = fyne.NewPos(offX, offY)
	}

	// Visible scrollable columns (col >= stick).
	firstCol, lastCol := nCols, nCols
	if bw > 0 {
		viewLeft, viewRight := t.stickyW+offX, t.stickyW+offX+bw
		for col := stick; col < nCols; col++ {
			if t.colX[col+1] > viewLeft {
				firstCol = col
				break
			}
		}
		for col := firstCol; col < nCols; col++ {
			if t.colX[col] >= viewRight {
				lastCol = col
				break
			}
		}
	}
	visCols := max(lastCol-firstCol, 0)

	// Visible data rows.
	firstRow, lastRow := 0, 0
	if nRows > 0 && bh > 0 {
		firstRow = min(int(offY/tableRowH), nRows)
		lastRow = min(int(math.Ceil(float64((offY+bh)/tableRowH))), nRows)
	}
	visRows := max(lastRow-firstRow, 0)

	win := tableWindow{size, firstRow, lastRow, firstCol, lastCol}
	if !rebind && win == t.bound {
		t.follow(offX, offY)
		return
	}
	t.bound, t.offset = win, fyne.NewPos(offX, offY)

	mk := func() *tableCell { return newTableCell(t.tv) }

	// Corner headers: sticky columns in the header row.
	if headerH > 0 && sw > 0 {
		t.corner.setCount(stick, stick, mk)
		for col := range stick {
			c := t.corner.cells[col]
			c.Move(fyne.NewPos(t.colX[col], 0))
			c.Resize(fyne.NewSize(columns[col].width, headerH))
			c.show(-1, col)
		}
	} else {
		t.corner.setCount(0, stick, mk)
	}

	// Scrollable header row.
	if headerH > 0 && visCols > 0 {
		t.top.setCount(visCols, nCols, mk)
		for i := range visCols {
			col := firstCol + i
			c := t.top.cells[i]
			c.Move(fyne.NewPos(t.colX[col]-t.stickyW-offX, 0))
			c.Resize(fyne.NewSize(columns[col].width, headerH))
			c.show(-1, col)
		}
	} else {
		t.top.setCount(0, nCols, mk)
	}

	// Sticky leading columns.
	if sw > 0 && visRows > 0 && stick > 0 {
		t.left.setCount(visRows*stick, 64, mk)
		idx := 0
		for row := firstRow; row < lastRow; row++ {
			y := float32(row*tableRowH) - offY
			for col := range stick {
				c := t.left.cells[idx]
				c.Move(fyne.NewPos(t.colX[col], y))
				c.Resize(fyne.NewSize(columns[col].width, tableRowH))
				c.show(row, col)
				idx++
			}
		}
	} else {
		t.left.setCount(0, 64, mk)
	}

	// Scrollable body cells.
	if bw > 0 && visRows > 0 && visCols > 0 {
		t.body.setCount(visRows*visCols, 256, mk)
		idx := 0
		for row := firstRow; row < lastRow; row++ {
			y := float32(row * tableRowH)
			for col := firstCol; col < lastCol; col++ {
				c := t.body.cells[idx]
				c.Move(fyne.NewPos(t.colX[col]-t.stickyW, y))
				c.Resize(fyne.NewSize(columns[col].width, tableRowH))
				c.show(row, col)
				idx++
			}
		}
	} else {
		t.body.setCount(0, 256, mk)
	}

	for _, g := range []*tableGrid{t.corner, t.top, t.left, t.body} {
		canvas.Refresh(g)
	}
}

// follow moves the sticky cells to follow the scroll offset within the
// cells in view: the header row sideways, the leading columns up and down.
func (t *resultsTable) follow(offX, offY float32) {
	if offX != t.offset.X {
		for _, o := range t.top.objects {
			c := o.(*tableCell)
			c.Move(fyne.NewPos(t.colX[c.col]-t.stickyW-offX, 0))
		}
		canvas.Refresh(t.top)
	}
	if offY != t.offset.Y {
		for _, o := range t.left.objects {
			c := o.(*tableCell)
			c.Move(fyne.NewPos(t.colX[c.col], float32(c.row*tableRowH)-offY))
		}
		canvas.Refresh(t.left)
	}
	t.offset = fyne.NewPos(offX, offY)
}

type resultsTableRenderer struct {
	t *resultsTable
}

func (r *resultsTableRenderer) MinSize() fyne.Size {
	return fyne.NewSize(r.t.stickyW, 2*tableRowH)
}

func (r *resultsTableRenderer) Layout(size fyne.Size) {
	t := r.t
	headerH := min(float32(tableRowH), max(size.Height, 0))
	sw := min(t.stickyW, max(size.Width, 0))
	bw := max(size.Width-sw, 0)
	bh := max(size.Height-headerH, 0)

	t.corner.Move(fyne.NewPos(0, 0))
	t.corner.Resize(fyne.NewSize(sw, headerH))
	t.topClip.Move(fyne.NewPos(sw, 0))
	t.topClip.Resize(fyne.NewSize(bw, headerH))
	t.leftClip.Move(fyne.NewPos(0, headerH))
	t.leftClip.Resize(fyne.NewSize(sw, bh))
	t.scroll.Move(fyne.NewPos(sw, headerH))
	t.scroll.Resize(fyne.NewSize(bw, bh))
	t.sync(false)
	t.scroll.Refresh()
}

func (r *resultsTableRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.t.scroll, r.t.leftClip, r.t.topClip, r.t.corner}
}

func (r *resultsTableRenderer) Destroy() {}

func (r *resultsTableRenderer) Refresh() {
	r.t.sync(true)
	r.t.scroll.Refresh()
	r.t.topClip.Refresh()
	r.t.leftClip.Refresh()
	canvas.Refresh(r.t)
}

// tableGrid holds one region's pooled tableCells at explicit positions.
type tableGrid struct {
	widget.BaseWidget
	min     fyne.Size
	cells   []*tableCell
	objects []fyne.CanvasObject
}

func newTableGrid() *tableGrid {
	g := &tableGrid{}
	g.ExtendBaseWidget(g)
	return g
}

func (g *tableGrid) setCount(n, keep int, mk func() *tableCell) {
	g.cells = reuse(g.cells, n, keep, mk)
	clear(g.objects)
	g.objects = g.objects[:0]
	for _, c := range g.cells[:n] {
		g.objects = append(g.objects, c)
	}
}

func (g *tableGrid) CreateRenderer() fyne.WidgetRenderer { return &tableGridRenderer{g: g} }

type tableGridRenderer struct{ g *tableGrid }

func (r *tableGridRenderer) Layout(fyne.Size)             {}
func (r *tableGridRenderer) MinSize() fyne.Size           { return r.g.min }
func (r *tableGridRenderer) Objects() []fyne.CanvasObject { return r.g.objects }
func (r *tableGridRenderer) Destroy()                     {}
func (r *tableGridRenderer) Refresh()                     { canvas.Refresh(r.g) }

func newTableView() *tableView {
	tv := &tableView{hover: -1}
	t := newResultsTable(tv)
	tv.table = t
	tv.root = onFill(colorSurface, t)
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
		tv.table.scrollToRow(i)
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

// refreshRow restyles every visible cell of row i.
func (tv *tableView) refreshRow(i int) {
	if i < 0 || i >= len(tv.rows) {
		return
	}
	tv.table.refreshRow(i)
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
	_ fyne.Scrollable    = (*tableCell)(nil)
	_ desktop.Hoverable  = (*tableCell)(nil)
	_ desktop.Cursorable = (*tableCell)(nil)
)

func (c *tableCell) Scrolled(e *fyne.ScrollEvent) {
	c.tv.table.scroll.Scrolled(e)
}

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
		c:    c,
		bg:   canvas.NewRectangle(color.Transparent),
		top:  canvas.NewRectangle(color.Transparent),
		rule: canvas.NewRectangle(color.Transparent),
		text: canvas.NewText("", color.Transparent),
	}
	r.objects = []fyne.CanvasObject{r.bg, r.text, r.top, r.rule}
	return r
}

type tableCellRenderer struct {
	c             *tableCell
	bg, top, rule *canvas.Rectangle // top and rule outline a focused row
	text          *canvas.Text
	objects       []fyne.CanvasObject
	fitted        fitKey  // what text.Text was last fitted for
	textH         float32 // text's height, measured when fitted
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
	if fit(r.text, &r.fitted, text, w) {
		r.textH = r.text.MinSize().Height
	}
	r.text.Move(fyne.NewPos(cellPadX, (size.Height-r.textH)/2))
	r.text.Resize(fyne.NewSize(w, r.textH))
}

// styleHeader styles the cell as col's heading, and returns its text: the
// title, with an arrow on the sorted column.
func (r *tableCellRenderer) styleHeader(th fyne.Theme, col *column) string {
	tv := r.c.tv
	r.bg.FillColor = themeColor(th, colorSurface)
	r.top.Hidden = true
	r.text.TextSize = th.Size(theme.SizeNameCaptionText)
	r.text.TextStyle = fyne.TextStyle{Bold: true}
	r.text.Color = themeColor(th, colorTextMuted)
	text := col.title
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

// styleRow styles the cell for its row's state: selected (outlined when
// the table has focus), hovered, the user's own resolver, or plain. It
// returns the cell's text.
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
			ink = t.ink()
		}
	}
	r.text.Color = themeColor(th, ink)
	return col.text(row)
}
