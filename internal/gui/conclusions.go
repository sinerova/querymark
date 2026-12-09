package gui

import (
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/analysis"
)

// conclusionsView is the Conclusions tab: what the run means, in plain
// English, as GRC's benchmark has.
type conclusionsView struct {
	root    fyne.CanvasObject
	content *fyne.Container
}

func newConclusionsView() *conclusionsView {
	c := &conclusionsView{content: container.New(layout.NewCustomPaddedVBoxLayout(10))}
	c.root = container.NewVScroll(container.NewPadded(c.content))
	c.set(nil)
	return c
}

// severityStyle gives each severity an icon in its status color and a
// word, so the color never carries the meaning alone.
func severityStyle(s analysis.Severity) (fyne.Resource, string) {
	switch s {
	case analysis.Good:
		return theme.NewSuccessThemedResource(theme.ConfirmIcon()), "Good"
	case analysis.Warn:
		return theme.NewWarningThemedResource(theme.WarningIcon()), "Worth a look"
	case analysis.Bad:
		return theme.NewErrorThemedResource(theme.ErrorIcon()), "Problem"
	}
	return theme.NewThemedResource(theme.InfoIcon()), "Note"
}

func (c *conclusionsView) set(v *view) {
	c.content.RemoveAll()
	c.content.Add(heading("Conclusions"))
	switch {
	case v == nil:
		c.content.Add(caption("Run a benchmark, or open a saved run from the History tab, to see what it found."))
		return
	case v.live:
		c.content.Add(caption("The conclusions are drawn when the run finishes, from all of its measurements."))
		return
	}
	res := v.doc.Result
	sub := fmt.Sprintf("Run of %s · %d resolvers tested · %d %s each",
		runTitle(res.Started), len(res.Results), res.Settings.Rounds, plural(res.Settings.Rounds, "round", "rounds"))
	if res.Settings.DNSSEC {
		sub += " · DNSSEC tested"
	}
	c.content.Add(caption(sub))

	for _, f := range v.doc.Analysis.Findings {
		icon, word := severityStyle(f.Severity)
		label := widget.NewLabelWithStyle(word, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		label.SizeName = theme.SizeNameCaptionText
		text := widget.NewLabel(f.Text)
		text.Wrapping = fyne.TextWrapWord
		iconBox := container.NewVBox(container.NewGridWrap(fyne.NewSize(28, 28), widget.NewIcon(icon)))
		body := container.New(layout.NewCustomPaddedVBoxLayout(0), label, text)
		c.content.Add(panel(container.NewBorder(nil, nil, iconBox, nil, body), 8))
	}

	if faster := v.doc.Analysis.Faster; len(faster) > 0 {
		c.content.Add(widget.NewSeparator())
		c.content.Add(heading("Faster than your DNS"))
		c.content.Add(caption("Each of these answered cached lookups faster than your system's resolver, with 95% confidence (Welch's t-test)."))
		grid := container.New(layout.NewGridLayoutWithColumns(4))
		for i, h := range []string{"Resolver", "Cached mean", "Saving per lookup", "p-value"} {
			align := fyne.TextAlignLeading
			if i > 0 {
				align = fyne.TextAlignTrailing
			}
			grid.Add(widget.NewLabelWithStyle(h, align, fyne.TextStyle{Bold: true}))
		}
		for _, f := range faster {
			r := &res.Results[f.Index]
			row := newRow(res, f.Index, 0)
			name := widget.NewLabel(row.title + "  " + r.Resolver.Protocol.Label())
			name.Truncation = fyne.TextTruncateEllipsis
			grid.Add(name)
			grid.Add(widget.NewLabelWithStyle(msText(r.Cached.Mean), fyne.TextAlignTrailing, fyne.TextStyle{}))
			grid.Add(widget.NewLabelWithStyle(msText(f.Saving), fyne.TextAlignTrailing, fyne.TextStyle{}))
			grid.Add(widget.NewLabelWithStyle(pText(f.P), fyne.TextAlignTrailing, fyne.TextStyle{}))
		}
		c.content.Add(grid)
	}
	c.content.Add(caption("How to read this: cached lookups are what most browsing feels like. Differences of a few milliseconds are measurable but rarely noticeable; reliability, privacy and filtering may matter more when choosing a resolver."))
}

func pText(p float64) string {
	if p < 0.0001 {
		return "< 0.0001"
	}
	return fmt.Sprintf("%.4f", p)
}
