package gui

import (
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
)

// scrollTo scrolls s to (x, y) as a scroll event does: it moves the offset
// and tells OnScrolled. Unlike Scrolled, it starts no timer to fade the
// scroll bars, which would race with the test.
func scrollTo(s *container.Scroll, x, y float32) {
	s.Offset = fyne.NewPos(x, y)
	s.OnScrolled(s.Offset)
}

// countBinds counts, until tb ends, the results table's data cells drawn,
// by the texts they ask their columns for.
func countBinds(tb testing.TB) *int {
	n := new(int)
	saved := slices.Clone(columns)
	tb.Cleanup(func() { copy(columns, saved) })
	for i, c := range saved {
		columns[i].text = func(r *resolverRow) string { *n++; return c.text(r) }
	}
	return n
}

// manyRows is a view of n resolvers, ranked in order and titled by rank,
// for a table taller than its window.
func manyRows(n int) *view {
	base := newView(sampleDoc(), false).rows[0]
	v := &view{}
	for i := range n {
		r := *base
		r.index, r.rank = i, i+1
		r.key = fmt.Sprintf("10.0.%d.%d", i/250, i%250+1)
		r.title = fmt.Sprintf("Resolver %d", i+1)
		v.rows = append(v.rows, &r)
	}
	return v
}

// TestRowListScroll checks that scrolling a rowList rebinds its rows only
// when other rows come into view, and that data changes and resizes still
// rebind them.
func TestRowListScroll(t *testing.T) {
	test.NewTempApp(t)
	const rowH = 20
	data := make([]string, 50)
	for i := range data {
		data[i] = fmt.Sprint("row ", i)
	}
	updates := 0
	l := newRowList(rowH, func() int { return len(data) },
		func() fyne.CanvasObject { return canvas.NewText("", color.Black) },
		func(id int, o fyne.CanvasObject) {
			updates++
			o.(*canvas.Text).Text = data[id]
		})
	w := test.NewTempWindow(t, l)
	w.SetPadded(false)
	w.Resize(fyne.NewSize(200, 5.5*rowH))

	// check verifies the list draws rows [first, last), each at its place
	// and as wide as the list.
	check := func(step string, first, last int) {
		t.Helper()
		var got []string
		for i, o := range test.WidgetRenderer(l.body).Objects() {
			got = append(got, o.(*canvas.Text).Text)
			if pos, size := o.Position(), o.Size(); pos.Y != float32((first+i)*rowH) || size.Width != l.Size().Width {
				t.Errorf("%s: row %d at %v, %v wide; want at y %d, %v wide", step, first+i, pos, size.Width, (first+i)*rowH, l.Size().Width)
			}
		}
		if want := data[first:last]; !slices.Equal(got, want) {
			t.Errorf("%s: drawn %q, want %q", step, got, want)
		}
	}
	scroll := func(y float32) int {
		updates = 0
		scrollTo(l.scroll, 0, y)
		return updates
	}

	check("at first", 0, 6)
	if n := scroll(10); n != 0 {
		t.Errorf("scrolling within a row rebound %d rows, want none", n)
	}
	check("scrolled within a row", 0, 6)
	if n := scroll(25); n != 6 {
		t.Errorf("scrolling to the next row bound %d rows, want 6", n)
	}
	check("scrolled to the next row", 1, 7)
	if n := scroll(5); n != 6 {
		t.Errorf("scrolling back bound %d rows, want 6", n)
	}
	check("scrolled back", 0, 6)

	// A data change shows though no other rows came into view.
	data[3] = "renamed"
	l.Refresh()
	check("after a data change", 0, 6)

	// Resizing shows more rows, or wider ones.
	w.Resize(fyne.NewSize(200, 7.5*rowH))
	check("taller", 0, 8)
	w.Resize(fyne.NewSize(300, 7.5*rowH))
	check("wider", 0, 8)
}

// TestTableScroll checks that scrolling the results table rebinds its
// cells only when other rows or columns come into view, moving the sticky
// ones that follow the scroll otherwise, and that data, hover, selection
// and size changes still show.
func TestTableScroll(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	p := palettes[theme.VariantLight]
	binds := countBinds(t)
	tv := newTableView()
	tb := tv.table
	w := test.NewTempWindow(t, tv.root)
	w.SetPadded(false)
	w.Resize(fyne.NewSize(700, tableRowH+5.5*tableRowH))
	v := manyRows(40)
	tv.set(v, "")

	// inView are the rows and scrollable columns the scroll shows.
	inView := func() (rows, cols []int) {
		off, size := tb.scroll.Offset, tb.scroll.Size()
		for row := range tv.rows {
			if y := float32(row * tableRowH); y+tableRowH > off.Y && y < off.Y+size.Height {
				rows = append(rows, row)
			}
		}
		for col := tableSticky; col < len(columns); col++ {
			if x := tb.colX[col] - tb.stickyW; x+columns[col].width > off.X && x < off.X+size.Width {
				cols = append(cols, col)
			}
		}
		return rows, cols
	}
	// checkGrid verifies g draws a cell for each of rows × cols, at pos
	// and with its text.
	checkGrid := func(step, name string, g *tableGrid, rows, cols []int, pos func(row, col int) fyne.Position) {
		t.Helper()
		var got, want [][2]int
		for _, row := range rows {
			for _, col := range cols {
				want = append(want, [2]int{row, col})
			}
		}
		for _, c := range g.cells[:len(g.objects)] {
			got = append(got, [2]int{c.row, c.col})
			if at := pos(c.row, c.col); c.Position() != at {
				t.Errorf("%s: %s cell (%d, %d) at %v, want %v", step, name, c.row, c.col, c.Position(), at)
			}
			text := columns[c.col].title
			if c.row >= 0 {
				text = columns[c.col].text(tv.rows[c.row])
			}
			if r := test.WidgetRenderer(c).(*tableCellRenderer); !strings.Contains(r.fitted.text, text) {
				t.Errorf("%s: %s cell (%d, %d) shows %q, want %q", step, name, c.row, c.col, r.fitted.text, text)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %s draws cells %v, want %v", step, name, got, want)
		}
	}
	check := func(step string) {
		t.Helper()
		rows, cols := inView()
		off := tb.scroll.Offset
		sticky, header := []int{0, 1}, []int{-1}
		checkGrid(step, "corner", tb.corner, header, sticky, func(_, col int) fyne.Position {
			return fyne.NewPos(tb.colX[col], 0)
		})
		checkGrid(step, "header", tb.top, header, cols, func(_, col int) fyne.Position {
			return fyne.NewPos(tb.colX[col]-tb.stickyW-off.X, 0)
		})
		checkGrid(step, "leading columns", tb.left, rows, sticky, func(row, col int) fyne.Position {
			return fyne.NewPos(tb.colX[col], float32(row*tableRowH)-off.Y)
		})
		checkGrid(step, "body", tb.body, rows, cols, func(row, col int) fyne.Position {
			return fyne.NewPos(tb.colX[col]-tb.stickyW, float32(row*tableRowH))
		})
	}
	scroll := func(x, y float32) int {
		*binds = 0
		scrollTo(tb.scroll, x, y)
		return *binds
	}
	// bg is the fill of row's cells in view, which must all match.
	bg := func(row int) color.Color {
		t.Helper()
		var fill color.Color
		for _, g := range []*tableGrid{tb.left, tb.body} {
			for _, c := range g.cells[:len(g.objects)] {
				if c.row != row {
					continue
				}
				f := test.WidgetRenderer(c).(*tableCellRenderer).bg.FillColor
				if fill != nil && f != fill {
					t.Errorf("row %d: cells filled %v and %v", row, fill, f)
				}
				fill = f
			}
		}
		return fill
	}

	check("at first")
	if n := scroll(0, 10); n != 0 {
		t.Errorf("scrolling within a row redrew %d cells, want none", n)
	}
	check("scrolled within a row")
	if n := scroll(10, 10); n != 0 {
		t.Errorf("scrolling within a column redrew %d cells, want none", n)
	}
	check("scrolled within a column")
	if n := scroll(10, 45); n == 0 {
		t.Error("scrolling to the next row redrew no cells")
	}
	check("scrolled to the next row")
	if n := scroll(90, 45); n == 0 {
		t.Error("scrolling to the next column redrew no cells")
	}
	check("scrolled to the next column")

	// Hover and selection restyle rows whose cells were not rebound.
	tv.setHover(3)
	if n := scroll(90, 40); n != 0 {
		t.Errorf("scrolling within a row redrew %d cells, want none", n)
	}
	if f := bg(3); f != p[colorHover] {
		t.Errorf("hovered row: bg %v", f)
	}
	tv.setHover(-1)
	tv.selectKey(tv.rows[4].key)
	scroll(90, 35)
	if f := bg(4); f != p[theme.ColorNameSelection] {
		t.Errorf("selected row: bg %v", f)
	}
	if f := bg(3); f != color.Transparent {
		t.Errorf("row no longer hovered: bg %v", f)
	}
	check("hovered and selected")

	// Live data shows though no other cells came into view.
	*binds = 0
	v.rows[2].title = "Renamed"
	tv.set(v, "")
	if *binds == 0 {
		t.Error("new data redrew no cells")
	}
	check("after a data change")

	// Resizing shows more rows and columns.
	w.Resize(fyne.NewSize(900, tableRowH+8.5*tableRowH))
	check("larger")
}

// benchScroll scrolls s a pixel at a time, as smooth scrolling does, by
// (dx, dy) to the end of its content and back.
func benchScroll(b *testing.B, s *container.Scroll, dx, dy float32) {
	end := s.Content.Size().Subtract(s.Size())
	steps := int(max(end.Width*dx, end.Height*dy))
	if steps <= 0 {
		b.Fatalf("nothing to scroll: content %v in %v", s.Content.Size(), s.Size())
	}
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i = (i + 1) % (2 * steps)
		k := float32(min(i, 2*steps-i))
		scrollTo(s, k*dx, k*dy)
	}
}

// BenchmarkTableScroll scrolls a results table of 200 resolvers in a
// large window.
func BenchmarkTableScroll(b *testing.B) {
	for _, bm := range []struct {
		name   string
		dx, dy float32
	}{{"vertical", 0, 1}, {"horizontal", 1, 0}} {
		b.Run(bm.name, func(b *testing.B) {
			test.NewTempApp(b).Settings().SetTheme(newTheme(ModeLight))
			binds := countBinds(b)
			tv := newTableView()
			w := test.NewTempWindow(b, tv.root)
			w.Resize(fyne.NewSize(1000, 700))
			tv.set(manyRows(200), "")
			*binds = 0
			benchScroll(b, tv.table.scroll, bm.dx, bm.dy)
			b.ReportMetric(float64(*binds)/float64(b.N), "binds/op")
		})
	}
}

// BenchmarkRowListScroll scrolls the Resolvers page's list of the built-in
// catalog.
func BenchmarkRowListScroll(b *testing.B) {
	isolate(b)
	a := test.NewTempApp(b)
	a.Settings().SetTheme(newTheme(ModeLight))
	u := newUI(a, "test", systemDNS())
	b.Cleanup(u.win.Close)
	u.showPage(pageResolvers)
	l := u.resolvers.list
	binds := 0
	update := l.update
	l.update = func(id int, o fyne.CanvasObject) { binds++; update(id, o) }
	benchScroll(b, l.scroll, 0, 1)
	b.ReportMetric(float64(binds)/float64(b.N), "binds/op")
}
