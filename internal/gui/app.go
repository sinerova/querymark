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
	"strconv"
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

// Workspaces, in rail order.
const (
	pageBenchmark = iota
	pageResolvers
	pageHistory
)

// railW is the width of the navigation rail.
const railW = 180

// liveRefresh is how often a running benchmark's views are refreshed.
const liveRefresh = 250 * time.Millisecond

// ui is the main window and its state.
type ui struct {
	app      fyne.App
	win      fyne.Window
	version  string
	settings settings
	catalog  *catalog

	rail      *rail
	bench     *benchmarkView
	resolvers *resolversView
	history   *historyView
	pages     []fyne.CanvasObject
	page      int
	shortcuts map[string]func() // the window's shortcuts' actions, by shortcut name

	current        *view
	cancel         context.CancelFunc // set while a run is in progress
	stopping       bool
	closed         bool
	started        time.Time
	benchDirty     bool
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
	u.win.SetPadded(false) // the workspaces run edge to edge

	// The rail and the Benchmark workspace come first: building the other
	// workspaces updates their counts.
	u.rail = newRail(u)
	u.bench = newBenchmarkView(u.startRun)
	u.resolvers = newResolversView(u, u.catalog)
	u.history = newHistoryView(u)
	u.pages = []fyne.CanvasObject{u.bench.root, u.resolvers.root, u.history.root}
	rail := newFlushBorder(nil, nil, nil, newHairline(true), u.rail.root)
	u.win.SetContent(newFlushBorder(nil, nil, rail, nil, u.pages...))
	u.win.Resize(fyne.NewSize(1280, 820))

	u.addShortcut(fyne.KeyR, u.toggleRun)
	for i, k := range []fyne.KeyName{fyne.Key1, fyne.Key2, fyne.Key3} {
		u.addShortcut(k, func() { u.showPage(i) })
	}
	u.win.SetOnClosed(func() {
		u.closed = true
		u.bench.close()
		if u.cancel != nil {
			u.cancel()
		}
	})

	u.showPage(pageBenchmark)
	u.history.reload()
	if !u.history.showLatest() {
		u.rail.idle(nil)
	}
	return u
}

// addShortcut binds key k, with the platform's shortcut modifier (Ctrl, or
// Cmd on macOS), to f.
func (u *ui) addShortcut(k fyne.KeyName, f func()) {
	s := &desktop.CustomShortcut{KeyName: k, Modifier: fyne.KeyModifierShortcutDefault}
	if u.shortcuts == nil {
		u.shortcuts = make(map[string]func())
	}
	u.shortcuts[s.ShortcutName()] = f
	u.win.Canvas().AddShortcut(s, u.handleShortcut)
}

// handleShortcut runs the action bound to shortcut s, if any. Every
// shortcut added by addShortcut is handled here.
func (u *ui) handleShortcut(s fyne.Shortcut) {
	if f := u.shortcuts[s.ShortcutName()]; f != nil {
		f()
	}
}

func (u *ui) applyTheme() {
	u.app.Settings().SetTheme(newTheme(u.settings.themeMode()))
}

// showPage switches to workspace i, bringing it up to date with the run
// on show.
func (u *ui) showPage(i int) {
	u.page = i
	for j, p := range u.pages {
		setVisible(p, j == i)
		u.rail.nav[j].setActive(j == i)
	}
	switch {
	case i == pageBenchmark && u.benchDirty:
		u.benchDirty = false
		u.bench.set(u.current)
	case i == pageResolvers && u.resolversDirty:
		u.resolversDirty = false
		u.resolvers.setStatuses(u.current)
	}
}

// setNavCount shows a workspace's count on the rail. History shows no
// badge until there is a saved run; Resolvers always shows one, so that
// none selected is plain. The number of resolvers selected also goes to
// the Benchmark workspace's ready banner.
func (u *ui) setNavCount(page, n int) {
	count := strconv.Itoa(n)
	if page == pageHistory && n == 0 {
		count = ""
	}
	u.rail.nav[page].setCount(count)
	if page == pageResolvers {
		u.bench.setCount(n)
	}
}

// showDoc shows a run. During a live run, hidden workspaces are marked
// dirty and brought up to date when shown.
func (u *ui) showDoc(doc *report.Document, live bool) {
	v := newView(doc, live)
	u.current = v
	if !live || u.page == pageBenchmark {
		u.benchDirty = false
		u.bench.set(v)
	} else {
		u.benchDirty = true
	}
	if !live || u.page == pageResolvers {
		u.resolversDirty = false
		u.resolvers.setStatuses(v)
	} else {
		u.resolversDirty = true
	}
	if !live {
		u.rail.idle(doc)
	}
}

func (u *ui) setProgress(p progress) {
	u.bench.setProgress(p)
	u.rail.status.SetText(p.short())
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
		dialog.ShowInformation("Nothing to test", "Select at least one resolver, and at least one protocol, in Resolvers.", u.win)
		u.showPage(pageResolvers)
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
	u.rail.setRunning(true)
	u.bench.setRunning(true)
	u.history.setRunning(true)
	u.history.setLoaded("")
	u.setProgress(progress{step: 1, label: "Checking resolvers", detail: fmt.Sprintf("0/%d", len(list))})
	u.showPage(pageBenchmark)
	u.showDoc(report.NewDocument(u.version, run.Snapshot()), true)
	go u.pump(run, len(list))
}

func (u *ui) stopRun() {
	if u.cancel != nil && !u.stopping {
		u.stopping = true
		u.cancel()
		u.rail.run.Disable()
		u.setProgress(progress{label: "Stopping…", frac: -1})
	}
}

// pump relays a run's events to the window. It runs on its own goroutine
// until the run's events end; every change to the window goes through
// fyne.Do.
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
	status := func(p progress) {
		fyne.Do(func() {
			if u.cancel != nil && !u.stopping && !u.closed {
				u.setProgress(p)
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
				status(progress{step: 2, label: "Warming caches"})
			case bench.PhaseMeasure:
				status(progress{step: 3, label: "Measuring"})
			}
		case bench.StatusEvent:
			if phase != bench.PhaseCharacterize {
				continue
			}
			checked++
			status(progress{step: 1, label: "Checking resolvers",
				detail: fmt.Sprintf("%d/%d", checked, n), frac: float64(checked) / float64(n)})
			if time.Since(last) >= liveRefresh {
				refresh()
			}
		case bench.ProgressEvent:
			frac := float64(e.Done) / float64(max(e.Total, 1))
			detail := fmt.Sprintf("%.0f%%", frac*100)
			switch e.Phase {
			case bench.PhaseWarmUp:
				status(progress{step: 2, label: "Warming caches", detail: detail, frac: frac})
			case bench.PhaseMeasure:
				if e.Remaining > 0 {
					detail += " · ~" + durationText(e.Remaining) + " left"
				}
				status(progress{step: 3, label: "Measuring", detail: detail, frac: frac})
				if time.Since(last) >= liveRefresh {
					refresh()
				}
			}
		case bench.DoneEvent:
			doc := report.NewDocument(u.version, e.Result)
			var (
				path    string
				saveErr error
			)
			if e.Err == nil {
				dir, err := history.Dir()
				if err != nil {
					saveErr = err
				} else {
					path, saveErr = history.Save(dir, doc)
				}
			}
			fyne.Do(func() { u.finishRun(doc, path, e.Err, saveErr) })
		}
	}
}

// finishRun shows a finished run, saved to path unless that is empty.
func (u *ui) finishRun(doc *report.Document, path string, err, saveErr error) {
	u.cancel = nil
	u.stopping = false
	if u.closed {
		if u.onFinish != nil {
			u.onFinish()
		}
		return
	}
	u.rail.setRunning(false)
	u.bench.setRunning(false)
	u.history.setRunning(false)
	u.showDoc(doc, false)
	u.history.reload()
	u.history.setLoaded(path)
	switch {
	case err == nil, errors.Is(err, context.Canceled):
		// The verdict strip says how it went, partial or not.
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

// rail is the navigation rail down the left of the window: the brand, the
// run button, the workspaces, and the run's status at the foot.
type rail struct {
	root   fyne.CanvasObject
	run    *widget.Button
	nav    []*navItem
	status *themedText
	export *widget.Button
}

func newRail(u *ui) *rail {
	r := &rail{status: monoText("", colorTextSecondary, theme.SizeNameCaptionText)}
	name := newThemedText("Querymark", theme.ColorNameForeground, theme.SizeNameSubHeadingText, fyne.TextStyle{Bold: true})
	version := monoText(u.version, colorTextMuted, theme.SizeNameCaptionText)
	brand := container.New(layout.NewCustomPaddedHBoxLayout(8))
	if icon := u.app.Icon(); icon != nil {
		brand.Add(container.NewCenter(container.NewGridWrap(fyne.NewSize(22, 22), widget.NewIcon(icon))))
	}
	brand.Add(container.New(layout.NewCustomPaddedVBoxLayout(0), name, version))

	r.run = widget.NewButtonWithIcon("", nil, u.toggleRun)
	for i, label := range []string{"Benchmark", "Resolvers", "History"} {
		r.nav = append(r.nav, newNavItem(label, func() { u.showPage(i) }))
	}
	r.export = widget.NewButtonWithIcon("Export", theme.DownloadIcon(), nil)
	r.export.OnTapped = func() { u.showExportMenu(r.export) }
	settingsBtn := widget.NewButtonWithIcon("Settings", theme.SettingsIcon(), u.showSettings)
	for _, b := range []*widget.Button{r.export, settingsBtn} {
		b.Importance = widget.LowImportance
		b.Alignment = widget.ButtonAlignLeading
	}

	top := container.New(layout.NewCustomPaddedVBoxLayout(2),
		container.New(layout.NewCustomPaddedLayout(2, 14, 4, 0), brand),
		container.New(layout.NewCustomPaddedLayout(0, 14, 0, 0), r.run))
	for _, n := range r.nav {
		top.Add(n)
	}
	foot := container.New(layout.NewCustomPaddedVBoxLayout(6),
		container.New(layout.NewCustomPaddedLayout(0, 0, 4, 0), r.status),
		newHairline(false),
		container.New(layout.NewCustomPaddedVBoxLayout(0), r.export, settingsBtn))
	r.root = container.New(fixedWidth(railW), onFill(colorRail,
		container.New(layout.NewCustomPaddedLayout(12, 10, 10, 10), container.NewBorder(top, foot, nil, nil))))
	r.setRunning(false)
	return r
}

func (r *rail) setRunning(running bool) {
	r.run.Enable()
	if running {
		r.run.SetText("Stop")
		r.run.SetIcon(theme.MediaStopIcon())
		r.run.Importance = widget.DangerImportance
		r.export.Disable()
	} else {
		r.run.SetText("Run benchmark")
		r.run.SetIcon(theme.MediaPlayIcon())
		r.run.Importance = widget.HighImportance
		r.export.Enable()
	}
	r.run.Refresh()
}

// idle sums up the run on show, or says how to start one.
func (r *rail) idle(doc *report.Document) {
	if doc == nil {
		shortcut := "Ctrl+R"
		if runtime.GOOS == "darwin" {
			shortcut = "Cmd+R"
		}
		r.status.SetText("Ready · " + shortcut)
		return
	}
	res := doc.Result
	text := fmt.Sprintf("%d/%d measured", len(doc.Analysis.Ranking), len(res.Results))
	if !res.Finished.IsZero() {
		text += " · " + durationText(res.Finished.Sub(res.Started))
	}
	if res.Interrupted {
		text += " · partial"
	}
	r.status.SetText(text)
}
