// Package gui is Querymark's desktop interface, built with Fyne. It is a
// thin layer over the benchmark engine: it starts runs, shows their live
// progress and results, and keeps the history of past runs. Nothing here
// measures anything.
package gui

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/history"
	"github.com/sinerova/querymark/internal/report"
	"github.com/sinerova/querymark/internal/resolver"
)

// Tab indexes.
const (
	tabResults = iota
	tabTable
	tabConclusions
	tabResolvers
	tabHistory
)

// liveRefresh is how often a running benchmark's views are refreshed.
const liveRefresh = 250 * time.Millisecond

// ui is the main window and its state.
type ui struct {
	app      fyne.App
	win      fyne.Window
	version  string
	settings settings
	catalog  *catalog

	header      *header
	tabs        *container.AppTabs
	results     *resultsView
	table       *tableView
	conclusions *conclusionsView
	resolvers   *resolversView
	history     *historyView

	current        *view
	cancel         context.CancelFunc // set while a run is in progress
	stopping       bool
	closed         bool
	started        time.Time
	tableDirty     bool
	resolversDirty bool

	onFinish func() // called when a run ends; for tests
}

// Options adjust how the app starts.
type Options struct {
	// RunOnStart starts a benchmark as soon as the window opens.
	RunOnStart bool
}

// Run opens the main window and runs the app until it is closed.
func Run(a fyne.App, version string, opts Options) {
	sys, err := systemResolvers()
	u := newUI(a, version, sys, err)
	if opts.RunOnStart {
		a.Lifecycle().SetOnStarted(func() { fyne.Do(u.startRun) })
	}
	u.win.ShowAndRun()
}

func newUI(a fyne.App, version string, system []resolver.Resolver, sysErr error) *ui {
	u := &ui{app: a, version: version, settings: settings{a.Preferences()}}
	u.settings.migrate()
	u.applyTheme()
	u.catalog = newCatalog(u.settings, system, sysErr)
	u.win = a.NewWindow("Querymark")

	u.header = newHeader(u)
	u.results = newResultsView(u.startRun)
	u.table = newTableView()
	u.conclusions = newConclusionsView()
	u.resolvers = newResolversView(u, u.catalog)
	u.history = newHistoryView(u)
	page := func(o fyne.CanvasObject) fyne.CanvasObject {
		return container.New(layout.NewCustomPaddedLayout(12, 12, 14, 14), o)
	}
	u.tabs = container.NewAppTabs(
		container.NewTabItem("Results", page(u.results.root)),
		container.NewTabItem("Table", page(u.table.root)),
		container.NewTabItem("Conclusions", page(u.conclusions.root)),
		container.NewTabItem("Resolvers", page(u.resolvers.root)),
		container.NewTabItem("History", page(u.history.root)),
	)
	u.tabs.OnSelected = func(*container.TabItem) {
		if u.current == nil {
			return
		}
		switch u.tabs.SelectedIndex() {
		case tabTable:
			if u.tableDirty {
				u.tableDirty = false
				u.table.set(u.current)
			}
		case tabResolvers:
			if u.resolversDirty {
				u.resolversDirty = false
				u.resolvers.setStatuses(u.current)
			}
		}
	}
	u.win.SetContent(container.NewBorder(u.header.root, nil, nil, nil, u.tabs))
	u.win.Resize(fyne.NewSize(1240, 820))
	run := &desktop.CustomShortcut{KeyName: fyne.KeyR, Modifier: fyne.KeyModifierShortcutDefault}
	u.win.Canvas().AddShortcut(run, func(fyne.Shortcut) { u.toggleRun() })
	u.win.SetOnClosed(func() {
		u.closed = true
		if u.cancel != nil {
			u.cancel()
		}
	})

	u.history.reload()
	if doc := u.history.latest(); doc != nil {
		u.showDoc(doc, false)
	} else {
		u.header.idle(nil)
	}
	return u
}

func (u *ui) applyTheme() {
	u.app.Settings().SetTheme(newTheme(u.settings.themeMode()))
}

// showDoc shows a run in every tab. During a live run, hidden Table and
// Resolvers tabs are marked dirty and refreshed when selected.
func (u *ui) showDoc(doc *report.Document, live bool) {
	wasLive := u.current != nil && u.current.live
	v := newView(doc, live)
	u.current = v
	u.results.set(v)
	if !live || u.tabs.SelectedIndex() == tabTable {
		u.tableDirty = false
		u.table.set(v)
	} else {
		u.tableDirty = true
	}
	if !live || !wasLive {
		u.conclusions.set(v)
	}
	if !live || u.tabs.SelectedIndex() == tabResolvers {
		u.resolversDirty = false
		u.resolvers.setStatuses(v)
	} else {
		u.resolversDirty = true
	}
	if !live {
		u.header.idle(doc)
	}
}

func (u *ui) toggleRun() {
	if u.cancel != nil {
		u.stopRun()
	} else {
		u.startRun()
	}
}

func (u *ui) startRun() {
	if u.cancel != nil {
		return
	}
	list := u.catalog.selected()
	if len(list) == 0 {
		dialog.ShowInformation("Nothing to test", "Select at least one resolver, and at least one protocol, on the Resolvers tab.", u.win)
		u.tabs.SelectIndex(tabResolvers)
		return
	}
	s := u.settings
	cfg := bench.Config{
		Resolvers: list,
		Rounds:    s.rounds(),
		Interval:  s.interval(),
		Timeout:   s.timeout(),
		DNSSEC:    s.dnssec(),
	}
	ctx, cancel := context.WithCancel(context.Background())
	run, err := bench.Start(ctx, cfg)
	if err != nil {
		cancel()
		dialog.ShowError(err, u.win)
		return
	}
	u.cancel, u.stopping, u.started = cancel, false, time.Now()
	u.header.setRunning(true)
	u.history.setRunning(true)
	u.header.setStatus(fmt.Sprintf("Step 1 of 3 · Checking %d resolvers", len(list)), 0)
	u.showDoc(report.NewDocument(u.version, run.Snapshot()), true)
	u.tabs.SelectIndex(tabResults)
	go u.pump(run, len(list))
}

func (u *ui) stopRun() {
	if u.cancel != nil && !u.stopping {
		u.stopping = true
		u.cancel()
		u.header.run.Disable()
		u.header.setStatus("Stopping…", -1)
	}
}

// pump relays a run's events to the window. It runs on its own goroutine;
// every change to the window goes through fyne.Do.
func (u *ui) pump(run *bench.Run, n int) {
	var (
		phase   bench.Phase
		checked int
		last    time.Time
	)
	refresh := func() {
		last = time.Now()
		doc := report.NewDocument(u.version, run.Snapshot())
		fyne.Do(func() {
			if u.cancel != nil && !u.stopping && !u.closed {
				u.showDoc(doc, true)
			}
		})
	}
	status := func(text string, frac float64) {
		fyne.Do(func() {
			if u.cancel != nil && !u.stopping && !u.closed {
				u.header.setStatus(text, frac)
			}
		})
	}
	for ev := range run.Events() {
		switch e := ev.(type) {
		case bench.PhaseEvent:
			phase = e.Phase
			switch phase {
			case bench.PhaseWarmUp:
				refresh()
				status("Step 2 of 3 · Warming up resolver caches", 0)
			case bench.PhaseMeasure:
				status("Step 3 of 3 · Measuring", 0)
			}
		case bench.StatusEvent:
			if phase != bench.PhaseCharacterize {
				continue
			}
			checked++
			status(fmt.Sprintf("Step 1 of 3 · Checking resolvers · %d of %d", checked, n), float64(checked)/float64(n))
			if time.Since(last) >= liveRefresh {
				refresh()
			}
		case bench.ProgressEvent:
			frac := float64(e.Done) / float64(max(e.Total, 1))
			switch e.Phase {
			case bench.PhaseWarmUp:
				status(fmt.Sprintf("Step 2 of 3 · Warming up resolver caches · %.0f%%", frac*100), frac)
			case bench.PhaseMeasure:
				text := fmt.Sprintf("Step 3 of 3 · Measuring · %.0f%%", frac*100)
				if e.Remaining > 0 {
					text += " · about " + durationText(e.Remaining) + " left"
				}
				status(text, frac)
				if time.Since(last) >= liveRefresh {
					refresh()
				}
			}
		case bench.DoneEvent:
			doc := report.NewDocument(u.version, e.Result)
			var saveErr error
			if e.Err == nil {
				dir, err := history.Dir()
				if err != nil {
					saveErr = err
				} else {
					_, saveErr = history.Save(dir, doc)
				}
			}
			fyne.Do(func() { u.finishRun(doc, e.Err, saveErr) })
		}
	}
}

func (u *ui) finishRun(doc *report.Document, err, saveErr error) {
	u.cancel = nil
	u.stopping = false
	if u.closed {
		if u.onFinish != nil {
			u.onFinish()
		}
		return
	}
	u.header.setRunning(false)
	u.history.setRunning(false)
	u.showDoc(doc, false)
	u.history.reload()
	switch {
	case err == nil && saveErr == nil:
		u.header.setStatus(fmt.Sprintf("Finished in %s and saved to History · %d of %d resolvers measured",
			durationText(time.Since(u.started)), len(doc.Analysis.Ranking), len(doc.Result.Results)), -1)
	case err == nil:
		u.header.setStatus(fmt.Sprintf("Finished in %s (not saved to History) · %d of %d resolvers measured",
			durationText(time.Since(u.started)), len(doc.Analysis.Ranking), len(doc.Result.Results)), -1)
	case errors.Is(err, context.Canceled):
		u.header.setStatus("Stopped early: these results are partial and were not saved", -1)
	case errors.Is(err, bench.ErrNoConnectivity):
		dialog.ShowInformation("No resolver answered",
			"None of the resolvers answered. Check the Internet connection, and whether a firewall or VPN blocks DNS traffic, then try again.", u.win)
	case errors.Is(err, bench.ErrConnectivityLost):
		dialog.ShowInformation("Connection lost",
			"Every resolver stopped answering partway through, so the Internet connection probably dropped. The results so far are shown but were not saved.", u.win)
	default:
		dialog.ShowError(err, u.win)
	}
	if saveErr != nil {
		dialog.ShowError(fmt.Errorf("the run could not be saved to History: %w", saveErr), u.win)
	}
	if u.onFinish != nil {
		u.onFinish()
	}
}

// header is the bar across the top of the window.
type header struct {
	root     fyne.CanvasObject
	run      *widget.Button
	status   *secondaryText
	progress *thinProgress
	export   *widget.Button
}

func newHeader(u *ui) *header {
	h := &header{
		status:   newSecondaryText("", theme.SizeNameText),
		progress: newThinProgress(),
	}
	h.status.Truncation = fyne.TextTruncateEllipsis
	title := newThemedText("Querymark", theme.ColorNameForeground, theme.SizeNameSubHeadingText, 1, true)
	left := container.NewHBox()
	if icon := u.app.Icon(); icon != nil {
		left.Add(container.NewCenter(container.NewGridWrap(fyne.NewSize(28, 28), widget.NewIcon(icon))))
	}
	left.Add(container.NewCenter(title))
	h.run = widget.NewButtonWithIcon("", nil, u.toggleRun)
	h.run.Importance = widget.HighImportance
	left.Add(container.New(layout.NewCustomPaddedLayout(0, 0, 16, 8), h.run))
	h.export = widget.NewButtonWithIcon("Export", theme.DownloadIcon(), nil)
	h.export.OnTapped = func() { u.showExportMenu(h.export) }
	settingsBtn := widget.NewButtonWithIcon("Settings", theme.SettingsIcon(), u.showSettings)
	right := container.NewHBox(h.export, settingsBtn)
	middle := container.NewVBox(layout.NewSpacer(), h.status, h.progress, layout.NewSpacer())
	bar := container.NewBorder(nil, nil, left, right, middle)
	h.root = container.NewVBox(container.New(layout.NewCustomPaddedLayout(10, 10, 14, 14), bar), widget.NewSeparator())
	h.setRunning(false)
	return h
}

func (h *header) setRunning(running bool) {
	h.run.Enable()
	if running {
		h.run.SetText("Stop")
		h.run.SetIcon(theme.MediaStopIcon())
		h.run.Importance = widget.DangerImportance
		h.export.Disable()
	} else {
		h.run.SetText("Run benchmark")
		h.run.SetIcon(theme.MediaPlayIcon())
		h.run.Importance = widget.HighImportance
		h.export.Enable()
		h.progress.set(-1)
	}
	h.run.Refresh()
}

// setStatus shows text, and progress from 0 to 1 (negative hides it).
func (h *header) setStatus(text string, frac float64) {
	h.status.SetText(text)
	h.progress.set(frac)
}

// idle describes the run on show, or the app's state before any run.
func (h *header) idle(doc *report.Document) {
	if doc == nil {
		shortcut := "Ctrl+R"
		if runtime.GOOS == "darwin" {
			shortcut = "Cmd+R"
		}
		h.setStatus("Ready. Press Run benchmark to start, or "+shortcut+".", -1)
		return
	}
	res := doc.Result
	text := fmt.Sprintf("Showing the run of %s · %d of %d resolvers measured", runTitle(res.Started), len(doc.Analysis.Ranking), len(res.Results))
	if !res.Finished.IsZero() {
		text += " · took " + durationText(res.Finished.Sub(res.Started))
	}
	if res.Interrupted {
		text += " · partial"
	}
	h.setStatus(text, -1)
}
