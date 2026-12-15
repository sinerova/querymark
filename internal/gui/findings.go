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
	findingsPillW = 112 // the severity column, wide enough for any pill
)

// fasterWidths are the widths of the faster-resolvers table's columns
// after the first, which takes the rest: protocol, cached mean, saving,
// p-value and the Copy button.
var fasterWidths = []float32{64, 88, 88, 92, 96}

// findingsView is the Benchmark workspace's Findings: what a finished run
// means, in plain words, as a short report.
type findingsView struct {
	root    fyne.CanvasObject
	content *fyne.Container
	copied  *widget.Button // the Copy button saying "Copied", if any
	timer   *time.Timer    // ends the Copied feedback
	closed  bool           // the window has closed; no feedback may outlive it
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
	title := newThemedText("Findings", theme.ColorNameForeground, theme.SizeNameSubHeadingText, fyne.TextStyle{Bold: true})
	switch {
	case v == nil:
		f.content.Add(title)
		f.content.Add(caption("Run a benchmark, or open a saved run from History, to see what it found."))
		return
	case v.live:
		f.content.Add(title)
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
	meta.seg.Style.TextStyle.Monospace = true
	meta.seg.Style.Alignment = fyne.TextAlignTrailing
	meta.Truncation = fyne.TextTruncateEllipsis
	f.content.Add(container.NewBorder(nil, nil, title, nil, meta))
	f.content.Add(spacer(10))
	f.content.Add(newHairline(false))
	for _, fd := range v.doc.Analysis.Findings {
		f.content.Add(findingItem(fd))
		f.content.Add(newHairline(false))
	}

	if faster := v.doc.Analysis.Faster; len(faster) > 0 {
		f.content.Add(spacer(28))
		f.content.Add(container.NewBorder(nil, nil,
			sectionLabel("Faster than your DNS"), monoText("Welch's t-test · 95% confidence", colorTextMuted, theme.SizeNameCaptionText)))
		f.content.Add(spacer(8))
		f.content.Add(f.fasterTable(v, faster))
	}

	f.content.Add(spacer(24))
	f.content.Add(caption("Cached lookups are what most browsing feels like. Differences of a few milliseconds are measurable but rarely noticeable; reliability, privacy and filtering may matter more when choosing a resolver."))
}

// findingItem is one finding: an accent bar and a pill in its severity's
// tone, beside the finding in words.
func findingItem(fd analysis.Finding) fyne.CanvasObject {
	t := severityTone(fd.Severity)
	bar := newThemedRect(t.color(), "", 0)
	bar.min = fyne.NewSize(accentW, 0)
	pill := newPill(severityLabel(fd.Severity), t, fyne.TextStyle{Bold: true})
	text := widget.NewRichText(&widget.TextSegment{Text: fd.Text, Style: widget.RichTextStyleInline})
	text.Wrapping = fyne.TextWrapWord
	// The pill sits on the text's first line, inside the text's padding.
	pillBox := container.New(layout.NewCustomPaddedLayout(7, 0, 12, 0), container.NewVBox(pill))
	lead := container.NewHBox(bar, container.New(fixedWidth(findingsPillW), pillBox))
	return container.New(layout.NewCustomPaddedLayout(6, 6, 0, 0), container.NewBorder(nil, nil, lead, nil, text))
}

// severityLabel names a finding's severity, in capitals for its pill.
func severityLabel(s analysis.Severity) string {
	switch s {
	case analysis.Good:
		return "OPTIMAL"
	case analysis.Warn:
		return "WORTH A LOOK"
	case analysis.Bad:
		return "PROBLEM"
	}
	return "NOTE"
}

// fasterTable lists the resolvers faster than the user's own, each with a
// button that copies its address.
func (f *findingsView) fasterTable(v *view, faster []analysis.Comparison) fyne.CanvasObject {
	cols := columnsLayout(fasterWidths)
	head := func(s string, align fyne.TextAlign) *themedText {
		t := newThemedText(s, colorTextMuted, theme.SizeNameCaptionText, fyne.TextStyle{Bold: true})
		t.SetAlignment(align)
		return t
	}
	trailing := fyne.TextAlignTrailing
	table := container.New(layout.NewCustomPaddedVBoxLayout(0),
		container.New(cols, head("RESOLVER", fyne.TextAlignLeading), head("PROTO", fyne.TextAlignLeading),
			head("CACHED", trailing), head("SAVING", trailing), head("P-VALUE", trailing), layout.NewSpacer()),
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
		var copyBtn *widget.Button
		copyBtn = widget.NewButtonWithIcon("Copy", theme.ContentCopyIcon(), func() { f.copySpec(copyBtn, row.key) })
		copyBtn.Importance = widget.LowImportance
		table.Add(container.New(cols,
			newThemedText(row.title, theme.ColorNameForeground, theme.SizeNameText, fyne.TextStyle{}),
			monoText(row.res.Resolver.Protocol.Label(), colorTextSecondary, theme.SizeNameText),
			num(msText(row.res.Cached.Mean), theme.ColorNameForeground),
			num(msText(c.Saving), toneGood.color()),
			num(pText(c.P), colorTextSecondary),
			container.NewHBox(layout.NewSpacer(), copyBtn)))
		table.Add(newHairline(false))
	}
	return table
}

// copySpec copies a resolver's address, and says so on its button for a
// moment.
func (f *findingsView) copySpec(b *widget.Button, spec string) {
	fyne.CurrentApp().Clipboard().SetContent(spec)
	f.resetCopy()
	b.SetText("Copied")
	b.SetIcon(theme.ConfirmIcon())
	f.copied = b
	// The timer's own goroutine only hands over to the UI goroutine, which
	// owns every field read here.
	f.timer = time.AfterFunc(copiedFor, func() {
		fyne.Do(func() {
			if !f.closed {
				f.resetCopy()
			}
		})
	})
}

// close ends any Copied feedback for good, as the window closes.
func (f *findingsView) close() {
	f.closed = true
	f.resetCopy()
}

// resetCopy ends any Copied feedback.
func (f *findingsView) resetCopy() {
	if f.timer != nil {
		f.timer.Stop()
		f.timer = nil
	}
	if f.copied != nil {
		f.copied.SetText("Copy")
		f.copied.SetIcon(theme.ContentCopyIcon())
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
	w := min(size.Width-2*findingsPadX, findingsMaxW)
	objs[0].Move(fyne.NewPos(findingsPadX, findingsPadY))
	objs[0].Resize(fyne.NewSize(w, size.Height-2*findingsPadY))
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
