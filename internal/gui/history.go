package gui

import (
	"fmt"
	"math"
	"os"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/analysis"
	"github.com/sinerova/querymark/internal/history"
	"github.com/sinerova/querymark/internal/report"
)

// historyView is the History tab: saved runs, and how two of them compare.
type historyView struct {
	root     fyne.CanvasObject
	u        *ui
	dir      string
	entries  []history.Entry
	list     *widget.List
	selected int
	open     *widget.Button
	remove   *widget.Button
	empty    *secondaryText

	selA, selB *widget.Select
	summary    *secondaryText
	table      *widget.Table
	deltas     []analysis.Delta
}

var compareColumns = []struct {
	title   string
	width   float32
	numeric bool
}{
	{"Resolver", 220, false},
	{"Protocol", 90, false},
	{"Run A ms", 100, true},
	{"Run B ms", 100, true},
	{"Change", 100, true},
	{"Verdict", 150, false},
}

func newHistoryView(u *ui) *historyView {
	h := &historyView{u: u, selected: -1, summary: newSecondaryText("", theme.SizeNameText)}
	h.dir, _ = history.Dir()
	h.summary.Wrapping = fyne.TextWrapWord
	h.empty = caption("No saved runs yet. Every finished run is saved here automatically.")

	h.list = widget.NewList(
		func() int { return len(h.entries) },
		func() fyne.CanvasObject {
			title := widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
			sub := newSecondaryText("", theme.SizeNameCaptionText)
			sub.Truncation = fyne.TextTruncateEllipsis
			return container.New(layout.NewCustomPaddedVBoxLayout(0), title, sub)
		},
		func(id widget.ListItemID, o fyne.CanvasObject) {
			e := h.entries[id]
			box := o.(*fyne.Container)
			box.Objects[0].(*widget.Label).SetText(runTitle(e.Started))
			sub := fmt.Sprintf("%d of %d measured", e.Measured, e.Tested)
			if e.Best != "" {
				sub += " · fastest " + e.Best
			}
			box.Objects[1].(*secondaryText).SetText(sub)
		},
	)
	h.list.OnSelected = func(id widget.ListItemID) {
		h.selected = id
		h.open.Enable()
		h.remove.Enable()
	}
	h.open = widget.NewButtonWithIcon("Open", theme.FolderOpenIcon(), h.openSelected)
	h.remove = widget.NewButtonWithIcon("Delete", theme.DeleteIcon(), h.deleteSelected)
	h.open.Disable()
	h.remove.Disable()
	left := container.NewBorder(
		container.New(layout.NewCustomPaddedVBoxLayout(4), heading("Saved runs"), h.empty),
		container.NewHBox(h.open, h.remove),
		nil, nil, h.list)

	h.selA = widget.NewSelect(nil, func(string) { h.compare() })
	h.selB = widget.NewSelect(nil, func(string) { h.compare() })
	h.selA.PlaceHolder, h.selB.PlaceHolder = "Earlier run", "Later run"
	pickers := container.NewGridWithColumns(2,
		container.NewBorder(nil, nil, widget.NewLabel("A"), nil, h.selA),
		container.NewBorder(nil, nil, widget.NewLabel("B"), nil, h.selB))
	h.table = widget.NewTableWithHeaders(
		func() (int, int) { return len(h.deltas), len(compareColumns) },
		func() fyne.CanvasObject {
			l := widget.NewLabel("")
			l.Truncation = fyne.TextTruncateEllipsis
			return l
		},
		func(id widget.TableCellID, o fyne.CanvasObject) {
			l := o.(*widget.Label)
			l.Alignment = fyne.TextAlignLeading
			if compareColumns[id.Col].numeric {
				l.Alignment = fyne.TextAlignTrailing
			}
			l.SetText(deltaCell(h.deltas[id.Row], id.Col))
		},
	)
	h.table.ShowHeaderColumn = false
	h.table.CreateHeader = func() fyne.CanvasObject {
		return widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	}
	h.table.UpdateHeader = func(id widget.TableCellID, o fyne.CanvasObject) {
		if id.Col >= 0 {
			l := o.(*widget.Label)
			l.SetText(compareColumns[id.Col].title)
			if compareColumns[id.Col].numeric {
				l.Alignment = fyne.TextAlignTrailing
			}
		}
	}
	for i, c := range compareColumns {
		h.table.SetColumnWidth(i, c.width)
	}
	right := container.NewBorder(
		container.New(layout.NewCustomPaddedVBoxLayout(6), heading("Compare two runs"),
			caption("Mean cached lookup times, matched by resolver. A change is called only when it holds with 95% confidence."),
			pickers, h.summary),
		nil, nil, nil, h.table)

	split := container.NewHSplit(card(container.NewPadded(left)), card(container.NewPadded(right)))
	split.Offset = 0.36
	h.root = split
	return h
}

// reload re-reads the saved runs.
func (h *historyView) reload() {
	entries, _ := history.List(h.dir)
	h.entries = entries
	h.selected = -1
	h.list.UnselectAll()
	h.list.Refresh()
	h.open.Disable()
	h.remove.Disable()
	if len(entries) == 0 {
		h.empty.Show()
	} else {
		h.empty.Hide()
	}

	labels := make([]string, len(entries))
	for i := range entries {
		labels[i] = h.label(i)
	}
	a, b := h.selA.Selected, h.selB.Selected
	h.selA.Options, h.selB.Options = labels, labels
	h.selA.ClearSelected()
	h.selB.ClearSelected()
	switch {
	case len(entries) >= 2 && (a == "" || b == ""):
		a, b = labels[1], labels[0]
	case len(entries) < 2:
		a, b = "", ""
	}
	h.selA.Selected, h.selB.Selected = a, b
	h.selA.Refresh()
	h.selB.Refresh()
	h.compare()
}

func (h *historyView) label(i int) string {
	e := h.entries[i]
	return fmt.Sprintf("%s (%d measured)", runTitle(e.Started), e.Measured)
}

func (h *historyView) indexOf(label string) int {
	for i := range h.entries {
		if h.label(i) == label {
			return i
		}
	}
	return -1
}

func (h *historyView) compare() {
	ia, ib := h.indexOf(h.selA.Selected), h.indexOf(h.selB.Selected)
	h.deltas = nil
	switch {
	case len(h.entries) < 2:
		h.summary.SetText("Compare runs taken at different times, or on different networks, once there are two saved runs.")
	case ia < 0 || ib < 0:
		h.summary.SetText("Choose two runs.")
	case ia == ib:
		h.summary.SetText("Choose two different runs.")
	default:
		a, errA := history.Load(h.entries[ia].Path)
		b, errB := history.Load(h.entries[ib].Path)
		if errA != nil || errB != nil {
			h.summary.SetText("One of these runs could not be read.")
			break
		}
		h.deltas = analysis.Compare(a.Result, b.Result)
		both, faster, slower := 0, 0, 0
		for _, d := range h.deltas {
			if d.InA && d.InB {
				both++
				if d.Significant {
					if d.Change < 0 {
						faster++
					} else {
						slower++
					}
				}
			}
		}
		h.summary.SetText(fmt.Sprintf("%d %s measured in both runs: %d clearly faster in run B, %d clearly slower, the rest about the same.",
			both, plural(both, "resolver", "resolvers"), faster, slower))
	}
	h.table.Refresh()
}

func deltaCell(d analysis.Delta, col int) string {
	switch col {
	case 0:
		if d.Name != "" {
			return d.Name + "  " + d.Spec
		}
		return d.Spec
	case 1:
		return d.Protocol.Label()
	case 2:
		if !d.InA {
			return "—"
		}
		return fmt.Sprintf("%.1f", d.A)
	case 3:
		if !d.InB {
			return "—"
		}
		return fmt.Sprintf("%.1f", d.B)
	case 4:
		if !d.InA || !d.InB {
			return "—"
		}
		sign := "+"
		if d.Change < 0 {
			sign = "−"
		}
		return fmt.Sprintf("%s%.1f", sign, math.Abs(d.Change))
	}
	switch {
	case !d.InA:
		return "Only in run B"
	case !d.InB:
		return "Only in run A"
	case d.Significant && d.Change < 0:
		return "Faster"
	case d.Significant:
		return "Slower"
	}
	return "About the same"
}

func (h *historyView) openSelected() {
	if h.selected < 0 || h.selected >= len(h.entries) {
		return
	}
	doc, err := history.Load(h.entries[h.selected].Path)
	if err != nil {
		dialog.ShowError(err, h.u.win)
		return
	}
	h.u.showDoc(doc, false)
	h.u.tabs.SelectIndex(0)
}

func (h *historyView) deleteSelected() {
	if h.selected < 0 || h.selected >= len(h.entries) {
		return
	}
	e := h.entries[h.selected]
	dialog.ShowConfirm("Delete saved run?",
		fmt.Sprintf("The run of %s will be deleted from this computer.", runTitle(e.Started)),
		func(ok bool) {
			if !ok {
				return
			}
			if err := os.Remove(e.Path); err != nil {
				dialog.ShowError(err, h.u.win)
			}
			h.reload()
		}, h.u.win)
}

// latest loads the newest saved run, if any.
func (h *historyView) latest() *report.Document {
	if len(h.entries) == 0 {
		return nil
	}
	doc, err := history.Load(h.entries[0].Path)
	if err != nil {
		return nil
	}
	return doc
}
