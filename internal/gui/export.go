package gui

import (
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/software"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/report"
)

// pngWidth is the width of an exported chart, in device-independent
// pixels; it is rendered at twice that for sharpness.
const pngWidth = 1100

func (u *ui) showExportMenu(anchor fyne.CanvasObject) {
	if u.current == nil || u.current.live {
		dialog.ShowInformation("Nothing to export", "Run a benchmark, or open a saved run from History, first.", u.win)
		return
	}
	menu := fyne.NewMenu("",
		fyne.NewMenuItem("Report as CSV…", func() { u.exportReport(report.FormatCSV, ".csv") }),
		fyne.NewMenuItem("Report as JSON…", func() { u.exportReport(report.FormatJSON, ".json") }),
		fyne.NewMenuItem("Report as text…", func() { u.exportReport(report.FormatTable, ".txt") }),
		fyne.NewMenuItemSeparator(),
		fyne.NewMenuItem("Chart as PNG image…", u.exportPNG),
	)
	widget.ShowPopUpMenuAtRelativePosition(menu, u.win.Canvas(), fyne.NewPos(0, anchor.Size().Height+4), anchor)
}

// exportName suggests a file name for an export of the run on show.
func (u *ui) exportName(ext string) string {
	return "querymark-" + u.current.doc.Result.Started.Local().Format("2006-01-02-1504") + ext
}

func (u *ui) exportReport(f report.Format, ext string) {
	doc := u.current.doc
	u.chooseFile(u.exportName(ext), ext, func(wc fyne.URIWriteCloser) {
		u.writeFile(wc, func(w io.Writer) error { return report.Write(w, f, doc) })
	})
}

func (u *ui) exportPNG() {
	v := u.current
	if v.measured == 0 {
		dialog.ShowError(errors.New("there are no measurements to chart"), u.win)
		return
	}
	u.chooseFile(u.exportName(".png"), ".png", func(wc fyne.URIWriteCloser) {
		img := drawChart(v)
		u.writeFile(wc, func(w io.Writer) error { return png.Encode(w, img) })
	})
}

// chooseFile asks where to save a file, and passes it to save once chosen.
func (u *ui) chooseFile(name, ext string, save func(fyne.URIWriteCloser)) {
	d := dialog.NewFileSave(func(wc fyne.URIWriteCloser, err error) {
		if err != nil {
			dialog.ShowError(err, u.win)
			return
		}
		if wc == nil {
			return // cancelled
		}
		save(wc)
	}, u.win)
	d.SetFileName(name)
	d.SetFilter(storage.NewExtensionFileFilter([]string{ext}))
	d.Show()
}

// writeFile writes wc with write and closes it. It does so on another
// goroutine, as compressing a large chart takes a while; Run waits for it
// before the app exits.
func (u *ui) writeFile(wc fyne.URIWriteCloser, write func(io.Writer) error) {
	u.writing.Go(func() {
		err := write(wc)
		if cerr := wc.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			return
		}
		fyne.Do(func() {
			if !u.closed {
				dialog.ShowError(fmt.Errorf("could not write %s: %w", wc.URI().Name(), err), u.win)
			}
		})
	})
}

// drawChart draws the whole chart for v, every row, with a title and
// legend, offscreen. It draws widgets, so only the UI goroutine may call it.
func drawChart(v *view) image.Image {
	chart := newBarChart(false)
	data := buildChartData(v, bench.Cached, bench.Kinds, nil)
	data.fullScale = true // an image has no pointer to show a broken mark's value
	chart.SetData(data)
	res := v.doc.Result
	meta := newThemedText(fmt.Sprintf("Querymark %s · %s · %d/%d measured · mean of %d rounds, ranked by cached lookups",
		v.doc.Version, runTitle(res.Started), v.measured, len(v.rows), res.Settings.Rounds), colorTextSecondary, theme.SizeNameCaptionText, fyne.TextStyle{})
	keys := legend(bench.Kinds)
	if data.hasBaseline() {
		keys.Add(legendItem(newBaselineKey(), "Your DNS"))
	}
	note := newThemedText(noteDots, colorTextMuted, theme.SizeNameCaptionText, fyne.TextStyle{})
	top := container.New(layout.NewCustomPaddedVBoxLayout(6), title("DNS lookup times"), meta, spacer(2),
		container.NewBorder(nil, nil, keys, container.NewCenter(note)), spacer(6))
	content := onFill(colorSurface, container.New(layout.NewCustomPaddedLayout(22, 18, 24, 24),
		newFlushBorder(top, nil, nil, nil, chart)))

	c := software.NewCanvas()
	c.SetPadded(false)
	c.SetScale(2)
	c.SetContent(content)
	c.Resize(fyne.NewSize(pngWidth, content.MinSize().Height))
	return c.Capture()
}
