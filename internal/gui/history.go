package gui

import (
	"fmt"
	"math"
	"os"
	"slices"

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
	labels   []string // unique dropdown labels aligned with entries
	list     *widget.List
	selected int
	running  bool
	open     *widget.Button
	remove   *widget.Button
	empty    *secondaryText

	selA, selB *widget.Select
	lastA      string
	lastB      string
	summary    *secondaryText
	table      *widget.Table
	deltas     []analysis.Delta
	docCache   map[string]*report.Document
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
	h := &historyView{
		u:        u,
		selected: -1,
		summary:  newSecondaryText("", theme.SizeNameText),
		docCache: make(map[string]*report.Document),
	}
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
			if id < 0 || id >= len(h.entries) {
				return
			}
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
		if !h.running {
			h.open.Enable()
		}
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

	h.selA = widget.NewSelect(nil, h.onSelectA)
	h.selB = widget.NewSelect(nil, h.onSelectB)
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
			if id.Row < 0 || id.Row >= len(h.deltas) || id.Col < 0 || id.Col >= len(compareColumns) {
				return
			}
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
		if id.Col >= 0 && id.Col < len(compareColumns) {
			l := o.(*widget.Label)
			l.Alignment = fyne.TextAlignLeading
			if compareColumns[id.Col].numeric {
				l.Alignment = fyne.TextAlignTrailing
			}
			l.SetText(compareColumns[id.Col].title)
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

func (h *historyView) setRunning(running bool) {
	h.running = running
	if running || h.selected < 0 {
		h.open.Disable()
	} else {
		h.open.Enable()
	}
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

	labels := buildHistoryLabels(entries)
	h.labels = labels
	a, b := h.selA.Selected, h.selB.Selected
	h.selA.ClearSelected()
	h.selB.ClearSelected()
	if len(entries) < 2 {
		a, b = "", ""
		h.selA.Disable()
		h.selB.Disable()
	} else {
		h.selA.Enable()
		h.selB.Enable()
		if !slices.Contains(labels, a) || !slices.Contains(labels, b) || a == b {
			a, b = labels[1], labels[0]
		}
	}
	h.lastA, h.lastB = a, b
	h.selA.Selected, h.selB.Selected = a, b
	h.syncCompareOptions()
	h.compare()
}

func (h *historyView) onSelectA(selected string) {
	if selected != "" && selected == h.selB.Selected {
		h.selA.Selected = h.lastA
		h.selA.Refresh()
		return
	}
	h.lastA = selected
	h.syncCompareOptions()
	h.compare()
}

func (h *historyView) onSelectB(selected string) {
	if selected != "" && selected == h.selA.Selected {
		h.selB.Selected = h.lastB
		h.selB.Refresh()
		return
	}
	h.lastB = selected
	h.syncCompareOptions()
	h.compare()
}

// syncCompareOptions keeps each picker's options mutually exclusive with the
// other's selection so the same run cannot be chosen for both A and B.
func (h *historyView) syncCompareOptions() {
	if len(h.labels) < 2 {
		h.selA.SetOptions(nil)
		h.selB.SetOptions(nil)
		return
	}
	h.selA.SetOptions(excludeLabel(h.labels, h.selB.Selected))
	h.selB.SetOptions(excludeLabel(h.labels, h.selA.Selected))
}

func excludeLabel(labels []string, skip string) []string {
	out := make([]string, 0, len(labels))
	for _, l := range labels {
		if l != skip {
			out = append(out, l)
		}
	}
	return out
}

// buildHistoryLabels generates unique dropdown labels for entries, adding
// seconds (and the file ID if needed) whenever two runs share the same label.
func buildHistoryLabels(entries []history.Entry) []string {
	labels := make([]string, len(entries))
	counts := make(map[string]int, len(entries))
	for i, e := range entries {
		labels[i] = fmt.Sprintf("%s (%d measured)", runTitle(e.Started), e.Measured)
		counts[labels[i]]++
	}
	secCounts := make(map[string]int)
	for i, e := range entries {
		if counts[labels[i]] > 1 {
			labels[i] = fmt.Sprintf("%s (%d measured)", e.Started.Local().Format("Mon Jan 2 2006, 15:04:05"), e.Measured)
			secCounts[labels[i]]++
		}
	}
	for i, e := range entries {
		if secCounts[labels[i]] > 1 {
			labels[i] = fmt.Sprintf("%s [%s]", labels[i], e.ID)
		}
	}
	return labels
}

func (h *historyView) indexOf(label string) int {
	if label == "" {
		return -1
	}
	return slices.Index(h.labels, label)
}

func (h *historyView) loadDoc(path string) (*report.Document, error) {
	if doc, ok := h.docCache[path]; ok {
		return doc, nil
	}
	doc, err := history.Load(path)
	if err != nil {
		return nil, err
	}
	// Keep the cache bounded so memory does not grow unboundedly.
	if len(h.docCache) >= 8 {
		clear(h.docCache)
	}
	h.docCache[path] = doc
	return doc, nil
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
		a, errA := h.loadDoc(h.entries[ia].Path)
		b, errB := h.loadDoc(h.entries[ib].Path)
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
	if h.running || h.u.cancel != nil || h.selected < 0 || h.selected >= len(h.entries) {
		return
	}
	doc, err := h.loadDoc(h.entries[h.selected].Path)
	if err != nil {
		dialog.ShowError(err, h.u.win)
		return
	}
	h.u.showDoc(doc, false)
	h.u.tabs.SelectIndex(tabResults)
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
			delete(h.docCache, e.Path)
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
	doc, err := h.loadDoc(h.entries[0].Path)
	if err != nil {
		return nil
	}
	return doc
}
