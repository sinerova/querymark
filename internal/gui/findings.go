package gui

import (
	"fmt"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/analysis"
)

// Findings layout metrics.
const (
	findingsMaxW  = 860 // the widest the report runs, for readable lines
	findingsPadX  = 24
	findingsPadY  = 18
	findingsPillW = 104 // the severity column, wide enough for any pill
)

// fasterWidths are the widths of the faster-resolvers table's columns
// after the first, which takes the rest: protocol, cached mean, saving,
// p-value and the Copy button.
var fasterWidths = []float32{72, 88, 88, 92, 92}

// findingsView is the Benchmark workspace's Findings: what a finished run
// means, in plain words, as a short report.
type findingsView struct {
	root    fyne.CanvasObject
	content *fyne.Container
	copied  *uiButton   // the Copy button saying "Copied", if any
	timer   *time.Timer // ends the Copied feedback
	copyGen uint64      // counts each start and end of the Copied feedback
	closed  bool        // the window has closed; no feedback may outlive it
}

func newFindingsView() *findingsView {
	f := &findingsView{content: container.New(layout.NewCustomPaddedVBoxLayout(0))}
	report := container.New(readableLayout{}, f.content)
	f.root = onFill(colorSurface, container.NewVScroll(report))
	f.set(nil)
	return f
}

// set shows the findings of v, or what to do to get some. The report is
// rebuilt: it changes only when a finished run is shown.
func (f *findingsView) set(v *view) {
	f.resetCopy()
	f.content.RemoveAll()
	heading := title("Findings")
	switch {
	case v == nil:
		f.content.Add(heading)
		f.content.Add(caption("Run a benchmark, or open a saved run from History, to see what it found."))
		return
	case v.live:
		f.content.Add(heading)
		f.content.Add(caption("The findings are drawn when the run finishes, from all of its measurements."))
		return
	}

	res := v.doc.Result
	dnssec := "off"
	if res.Settings.DNSSEC {
		dnssec = "on"
	}
	n, rounds := len(res.Results), res.Settings.Rounds
	meta := newSecondaryText(fmt.Sprintf("Run of %s · %d %s · %d %s · DNSSEC %s",
		runTitle(res.Started), n, plural(n, "resolver", "resolvers"), rounds, plural(rounds, "round", "rounds"), dnssec),
		theme.SizeNameCaptionText)
	meta.seg.Style.Alignment = fyne.TextAlignTrailing
	meta.Truncation = fyne.TextTruncateEllipsis
	f.content.Add(container.NewBorder(nil, nil, heading, nil, meta))
	f.content.Add(spacer(12))
	f.content.Add(newHairline(false))
	for _, fd := range v.doc.Analysis.Findings {
		f.content.Add(findingItem(fd))
		f.content.Add(newHairline(false))
	}

	if faster := v.doc.Analysis.Faster; len(faster) > 0 {
		f.content.Add(spacer(28))
		f.content.Add(container.NewBorder(nil, nil,
			sectionLabel("Faster than your DNS"),
			newThemedText("Welch's t-test, Benjamini–Hochberg · 95% confidence", colorTextMuted, theme.SizeNameCaptionText, fyne.TextStyle{})))
		f.content.Add(spacer(8))
		f.content.Add(f.fasterTable(v, faster))
	}

	f.content.Add(spacer(24))
	f.content.Add(caption("Cached lookups are what most browsing feels like. Differences of a few milliseconds are measurable but rarely noticeable; reliability, privacy and filtering may matter more when choosing a resolver."))
}

// findingItem is one finding: a pill naming its severity, beside the
// finding in words.
func findingItem(fd analysis.Finding) fyne.CanvasObject {
	pill := newPill(severityLabel(fd.Severity), severityTone(fd.Severity))
	text := widget.NewRichText(&widget.TextSegment{Text: fd.Text, Style: widget.RichTextStyleInline})
	text.Wrapping = fyne.TextWrapWord
	// The pill sits on the text's first line, inside the text's padding.
	lead := container.New(fixedWidth(findingsPillW), padded(8, 0, 0, 0, container.NewVBox(pill)))
	return padded(8, 8, 0, 0, container.NewBorder(nil, nil, lead, nil, text))
}

// severityLabel names a finding's severity, for its pill.
func severityLabel(s analysis.Severity) string {
	switch s {
	case analysis.Good:
		return "Optimal"
	case analysis.Warn:
		return "Worth a look"
	case analysis.Bad:
		return "Problem"
	}
	return "Note"
}

// fasterTable lists the resolvers faster than the user's own, each with a
// button that copies its address.
func (f *findingsView) fasterTable(v *view, faster []analysis.Comparison) fyne.CanvasObject {
	cols := columnsLayout(fasterWidths)
	trailing := fyne.TextAlignTrailing
	table := container.New(layout.NewCustomPaddedVBoxLayout(0),
		container.New(cols, columnHead("Resolver", fyne.TextAlignLeading), columnHead("Protocol", fyne.TextAlignLeading),
			columnHead("Cached", trailing), columnHead("Saving", trailing), columnHead("p-value", trailing), layout.NewSpacer()),
		spacer(6), newHairline(false))
	for _, c := range faster {
		row := v.rowAt(c.Index)
		if row == nil {
			continue
		}
		num := func(s string, ink fyne.ThemeColorName) *themedText {
			t := monoText(s, ink, theme.SizeNameText)
			t.SetAlignment(trailing)
			return t
		}
		var copyBtn *uiButton
		copyBtn = newCopyButton(func() { f.copySpec(copyBtn, row.key) })
		table.Add(padded(3, 3, 0, 0, container.New(cols,
			newThemedText(row.title, theme.ColorNameForeground, theme.SizeNameText, fyne.TextStyle{}).truncating(),
			newThemedText(row.res.Resolver.Protocol.Label(), colorTextSecondary, theme.SizeNameText, fyne.TextStyle{}),
			num(msText(row.res.Cached.Mean), theme.ColorNameForeground),
			num(msText(c.Saving), toneGood.ink()),
			num(pText(c.P), colorTextSecondary),
			hbox(0, layout.NewSpacer(), copyBtn))))
		table.Add(newHairline(false))
	}
	return table
}

// copySpec copies a resolver's address, and says so on its button for a
// moment.
func (f *findingsView) copySpec(b *uiButton, spec string) {
	fyne.CurrentApp().Clipboard().SetContent(spec)
	f.resetCopy()
	b.SetText("Copied")
	b.SetIcon(iconCheck)
	f.copied = b
	f.copyGen++
	gen := f.copyGen
	// The timer's own goroutine only hands over to the UI goroutine, which
	// owns every field read there.
	f.timer = time.AfterFunc(copiedFor, func() { fyne.Do(func() { f.endCopy(gen) }) })
}

// endCopy ends the Copied feedback that started as generation gen. A
// timer can fire just as a newer Copy stops it, too late: its callback is
// then stale, and must not end the newer feedback.
func (f *findingsView) endCopy(gen uint64) {
	if !f.closed && f.copyGen == gen {
		f.resetCopy()
	}
}

// close ends any Copied feedback for good, as the window closes.
func (f *findingsView) close() {
	f.closed = true
	f.resetCopy()
}

// resetCopy ends any Copied feedback.
func (f *findingsView) resetCopy() {
	f.copyGen++
	if f.timer != nil {
		f.timer.Stop()
		f.timer = nil
	}
	if f.copied != nil {
		f.copied.SetText("Copy")
		f.copied.SetIcon(iconCopy)
		f.copied = nil
	}
}

// readableLayout insets its content from the edges of the workspace and
// keeps it to a readable width.
type readableLayout struct{}

func (readableLayout) MinSize(objs []fyne.CanvasObject) fyne.Size {
	s := objs[0].MinSize()
	return fyne.NewSize(min(s.Width, findingsMaxW)+2*findingsPadX, s.Height+2*findingsPadY)
}

func (readableLayout) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	w := max(min(size.Width-2*findingsPadX, findingsMaxW), 0)
	objs[0].Move(fyne.NewPos(findingsPadX, findingsPadY))
	objs[0].Resize(fyne.NewSize(w, max(size.Height-2*findingsPadY, 0)))
}

// columnsLayout lays out a table row: the first object takes the width
// the others leave, and each object is centered vertically at its own
// height, so cells of mixed heights share a baseline.
type columnsLayout []float32

func (c columnsLayout) MinSize(objs []fyne.CanvasObject) fyne.Size {
	w, h := float32(0), float32(0)
	for i, o := range objs {
		m := o.MinSize()
		h = max(h, m.Height)
		if i == 0 {
			w += m.Width
		} else {
			w += c[i-1]
		}
	}
	return fyne.NewSize(w, h)
}

func (c columnsLayout) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	fixed := float32(0)
	for _, w := range c {
		fixed += w
	}
	x := float32(0)
	for i, o := range objs {
		w := max(size.Width-fixed, 0)
		if i > 0 {
			w = c[i-1]
		}
		h := min(o.MinSize().Height, size.Height)
		o.Move(fyne.NewPos(x, (size.Height-h)/2))
		o.Resize(fyne.NewSize(w, h))
		x += w
	}
}
