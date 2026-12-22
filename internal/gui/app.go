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
	"runtime/debug"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"

	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/history"
	"github.com/sinerova/querymark/internal/report"
	"github.com/sinerova/querymark/internal/resolver"
	"github.com/sinerova/querymark/internal/sysdns"
)

// Pages, in tab order. Chart, Table and Findings are three views of the
// run on show, in the Benchmark workspace; Resolvers and History are
// workspaces of their own.
const (
	pageChart = iota
	pageTable
	pageFindings
	pageResolvers
	pageHistory
)

// pageNames are the header's tabs, by page.
var pageNames = []string{"Chart", "Table", "Findings", "Resolvers", "History"}

// Workspaces, the panes the pages are shown in.
const (
	wsBenchmark = iota
	wsResolvers
	wsHistory
)

// workspaceOf is the workspace that shows page.
func workspaceOf(page int) int {
	switch page {
	case pageResolvers:
		return wsResolvers
	case pageHistory:
		return wsHistory
	}
	return wsBenchmark
}

// liveRefresh is how often a running benchmark's views are refreshed.
const liveRefresh = 250 * time.Millisecond

// statusRefresh is the least time between updates to the count of
// resolvers checked: checks finish in bursts, and each would otherwise post
// an update to the UI goroutine. The final count is always shown.
const statusRefresh = 100 * time.Millisecond

// ui is the main window and its state.
type ui struct {
	app      fyne.App
	win      fyne.Window
	version  string
	settings settings
	catalog  *catalog

	header     *headerBar
	bench      *benchmarkView
	resolvers  *resolversView
	history    *historyView
	workspaces []fyne.CanvasObject
	page       int
	shortcuts  map[string]func() // the window's shortcuts' actions, by shortcut name

	current        *view
	cancel         context.CancelFunc // set while a run is in progress
	stopping       bool
	closed         bool
	benchDirty     bool
	resolversDirty bool
	writing        sync.WaitGroup // exports being written

	onFinish func() // called when a run ends; for tests
}

// Options adjust how the app starts.
type Options struct {
	// RunOnStart starts a benchmark as soon as the window opens.
	RunOnStart bool
}

// Run opens the main window and runs the app until it is closed.
func Run(a fyne.App, version string, opts Options) {
	u := newUI(a, version, sysdns.Resolvers)
	a.Lifecycle().SetOnStarted(func() {
		if opts.RunOnStart {
			fyne.Do(u.startRun)
			return
		}
		// Once startup font discovery and the first frame have settled,
		// return their temporary buffers to the OS.
		time.AfterFunc(2*time.Second, releaseMemory)
	})
	stopped := takeStopHook(a)
	u.win.ShowAndRun()
	stopped()
	u.writing.Wait()
}

// stopHook is how Fyne's lifecycle holds its own hook for when an app
// stops, which saves the preferences.
type stopHook interface {
	OnStopped() func()
	SetOnStoppedHookExecuted(func())
}

// takeStopHook takes Fyne's stop hook out of its hands, for the caller to
// run once the app has stopped. Fyne, as of 2.8.5, sends the hook through a
// queue it is about to close. If the queue closes first, Fyne waits for the
// hook forever, and the app stays behind without a window.
func takeStopHook(a fyne.App) (run func()) {
	if l, ok := a.Lifecycle().(stopHook); ok {
		if hook := l.OnStopped(); hook != nil {
			l.SetOnStoppedHookExecuted(nil)
			return hook
		}
	}
	return func() {}
}

var (
	releasingMemory atomic.Bool
	releaseMemory   = func() { go freeOSMemory() }
)

// freeOSMemory runs a collection and returns unused heap pages to the OS
// so transient startup or benchmark spikes do not stay resident while idle.
func freeOSMemory() {
	if !releasingMemory.CompareAndSwap(false, true) {
		return
	}
	defer releasingMemory.Store(false)
	runtime.GC()
	debug.FreeOSMemory()
}

// newUI makes the main window. detect finds the system's resolvers.
func newUI(a fyne.App, version string, detect func() ([]resolver.Resolver, error)) *ui {
	u := &ui{app: a, version: version, settings: settings{a.Preferences()}}
	u.settings.migrate()
	u.applyTheme()
	u.catalog = newCatalog(u.settings, detect)
	u.win = a.NewWindow("Querymark")
	u.win.SetPadded(false) // the workspaces run edge to edge

	// The header and the Benchmark workspace come first: building the
	// other workspaces updates their counts.
	u.header = newHeaderBar(u)
	u.bench = newBenchmarkView(u.startRun)
	u.resolvers = newResolversView(u, u.catalog)
	u.history = newHistoryView(u)
	u.workspaces = []fyne.CanvasObject{u.bench.root, u.resolvers.root, u.history.root}
	u.win.SetContent(newFlushBorder(u.header.root, nil, nil, nil, u.workspaces...))
	u.win.Resize(fyne.NewSize(1280, 820))

	u.addShortcut(fyne.KeyR, u.toggleRun)
	for i, k := range []fyne.KeyName{fyne.Key1, fyne.Key2, fyne.Key3, fyne.Key4, fyne.Key5} {
		u.addShortcut(k, func() { u.showPage(i) })
	}
	// A text field gets them in the window's place while it has the focus.
	for _, in := range []*uiInput{u.bench.search, u.resolvers.search, u.resolvers.addSpec, u.resolvers.addName} {
		in.OnShortcut = u.handleShortcut
	}
	u.win.SetOnClosed(func() {
		u.closed = true
		u.bench.close()
		if u.cancel != nil {
			u.cancel()
		}
	})

	u.showPage(pageChart)
	u.history.reload()
	if !u.history.showLatest() {
		u.header.idle(nil)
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

// handleShortcut runs the action bound to shortcut s, if any, unless a
// dialog or menu is open over what it acts on. Every shortcut added by
// addShortcut is handled here.
func (u *ui) handleShortcut(s fyne.Shortcut) {
	if f := u.shortcuts[s.ShortcutName()]; f != nil && u.win.Canvas().Overlays().Top() == nil {
		f()
	}
}

func (u *ui) applyTheme() {
	mode := u.settings.themeMode()
	if cur, ok := u.app.Settings().Theme().(*appTheme); ok && cur.mode == mode {
		return
	}
	u.app.Settings().SetTheme(newTheme(mode))
}

// showPage switches to page i, bringing it up to date with the run on
// show. Chart, Table and Findings share the Benchmark workspace, which
// keeps its selection, filter and inspector across them.
func (u *ui) showPage(i int) {
	u.page = i
	ws := workspaceOf(i)
	for j, w := range u.workspaces {
		setVisible(w, j == ws)
	}
	for j, t := range u.header.tabs {
		t.setActive(j == i)
	}
	switch ws {
	case wsBenchmark:
		u.bench.setMode(i)
		if u.benchDirty {
			u.benchDirty = false
			u.bench.set(u.current)
		}
	case wsResolvers:
		u.detectSystem()
		if u.resolversDirty {
			u.resolversDirty = false
			u.resolvers.setStatuses(u.current)
		}
	case wsHistory:
		u.history.ensureCompared()
	}
	u.syncStatus()
	u.keepFocusInView()
}

// keepFocusInView takes the focus from a control that went out of sight
// with its page, where it would still get the keys. The chart or table of
// the page on show takes it over.
func (u *ui) keepFocusInView() {
	c := u.win.Canvas()
	f := c.Focused()
	if f == nil {
		return
	}
	c.Unfocus()
	c.Focus(f) // does nothing if f is hidden
	if c.Focused() != nil {
		return
	}
	switch u.page {
	case pageChart:
		c.Focus(u.bench.chart.body)
	case pageTable:
		c.Focus(u.bench.table.table)
	}
}

// syncStatus shows the header's status except where it would repeat the
// verdict and figures just below it: on the Benchmark pages, with a
// finished run on show. Before the first run it says how to start one,
// during a run how far it has got, and on Resolvers and History it sums up
// the run on show.
func (u *ui) syncStatus() {
	finished := u.current != nil && !u.current.live && !u.header.running
	u.header.showStatus(!finished || workspaceOf(u.page) != wsBenchmark)
}

// setNavCount shows a page's count on its tab. History shows none until
// there is a saved run; Resolvers always shows one, so that none selected
// is plain. The number of resolvers selected also goes to the Benchmark
// workspace's ready headline.
func (u *ui) setNavCount(page, n int) {
	count := strconv.Itoa(n)
	if page == pageHistory && n == 0 {
		count = ""
	}
	u.header.tabs[page].setCount(count)
	u.header.root.Refresh() // the tab may have changed width
	if page == pageResolvers {
		u.bench.setCount(n)
	}
}

// showDoc shows a run. During a live run, hidden workspaces are marked
// dirty and brought up to date when shown.
func (u *ui) showDoc(doc *report.Document, live bool) {
	v := newView(doc, live)
	u.current = v
	if !live || workspaceOf(u.page) == wsBenchmark {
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
		u.header.idle(doc)
	}
	u.syncStatus()
}

func (u *ui) setProgress(p progress) {
	u.bench.setProgress(p)
	u.header.setStatus(p.short())
}

func (u *ui) toggleRun() {
	if u.cancel != nil {
		u.stopRun()
	} else {
		u.startRun()
	}
}

// detectSystem brings the system's resolvers up to date.
func (u *ui) detectSystem() {
	u.catalog.detectSystem()
	u.resolvers.showSystem()
}

func (u *ui) startRun() {
	if u.cancel != nil {
		return
	}
	u.detectSystem()
	list := u.catalog.selected()
	if len(list) == 0 {
		u.showPage(pageResolvers)
		dialog.ShowInformation("Nothing to test", "Select at least one resolver, and at least one protocol, in Resolvers.", u.win)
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
	u.cancel, u.stopping = cancel, false
	u.header.setRunning(true)
	u.bench.setRunning(true)
	u.history.setRunning(true)
	u.history.setLoaded("")
	u.setProgress(progress{step: 1, label: "Checking resolvers", detail: fmt.Sprintf("0/%d", len(list))})
	if u.page != pageChart && u.page != pageTable {
		u.showPage(pageChart) // the findings come when the run ends
	}
	u.showDoc(report.NewDocument(u.version, run.Snapshot()), true)
	go u.pump(run, len(list))
}

func (u *ui) stopRun() {
	if u.cancel != nil && !u.stopping {
		u.stopping = true
		u.header.run.Disable()
		u.setProgress(progress{label: "Stopping…", frac: -1})
		u.cancel()
	}
}

// pump relays a run's events to the window. It runs on its own goroutine
// until the run's events end; every change to the window goes through
// fyne.Do.
func (u *ui) pump(run *bench.Run, n int) {
	var (
		phase   bench.Phase
		checked int
		last    time.Time // when the views were last refreshed
		counted time.Time // when the count of resolvers checked was last shown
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
			if checked == n || time.Since(counted) >= statusRefresh {
				counted = time.Now()
				status(progress{step: 1, label: "Checking resolvers",
					detail: fmt.Sprintf("%d/%d", checked, n), frac: float64(checked) / float64(n)})
			}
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
				path, saveErr = history.Add(doc)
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
	u.header.setRunning(false)
	u.bench.setRunning(false)
	u.history.setRunning(false)
	u.showDoc(doc, false)
	if path != "" {
		u.history.cacheDoc(path, doc) // just saved: no need to read it back
	}
	u.history.reload()
	u.history.setLoaded(path)
	switch {
	case err == nil, errors.Is(err, context.Canceled):
		// The verdict strip says how it went, partial or not.
	case errors.Is(err, bench.ErrNoConnectivity):
		dialog.ShowInformation("No resolver could be used",
			"None of the resolvers gave a usable answer. Check the Internet connection, and whether a firewall or VPN blocks DNS traffic, then try again. The Table says what went wrong with each.", u.win)
	case errors.Is(err, bench.ErrConnectivityLost):
		dialog.ShowInformation("Connection lost",
			"Every resolver stopped answering partway through, so the Internet connection probably dropped. The results so far are shown but were not saved.", u.win)
	default:
		dialog.ShowError(err, u.win)
	}
	if saveErr != nil {
		dialog.ShowError(fmt.Errorf("the run could not be saved to History: %w", saveErr), u.win)
	}
	releaseMemory()
	if u.onFinish != nil {
		u.onFinish()
	}
}

// headerBar runs along the top of the window: the brand and the page
// tabs on the left; the run's status, Export, Settings and the run button
// on the right.
type headerBar struct {
	root                  *fyne.Container
	tabs                  []*navTab
	status                *themedText
	export, settings, run *uiButton

	running    bool // a run is in progress
	statusWant bool // the status says something the page does not
}

func newHeaderBar(u *ui) *headerBar {
	h := &headerBar{status: newThemedText("", colorTextMuted, theme.SizeNameCaptionText, fyne.TextStyle{}), statusWant: true}

	brand := hbox(8)
	if res := u.app.Icon(); res != nil {
		img := canvas.NewImageFromResource(res)
		img.FillMode = canvas.ImageFillContain
		brand.Add(container.NewCenter(container.NewGridWrap(fyne.NewSquareSize(20), img)))
	}
	brand.Add(container.NewCenter(newThemedText("Querymark", theme.ColorNameForeground, sizeNameHeadline, fyne.TextStyle{Bold: true})))
	tabs := hbox(0)
	for i, name := range pageNames {
		t := newNavTab(name, func() { u.showPage(i) })
		h.tabs = append(h.tabs, t)
		tabs.Add(t)
	}
	left := hbox(0, padded(0, 0, 0, 16, brand), padded(15, 15, 0, 6, newHairline(true)), tabs)

	h.export = newButton("Export", iconExport, btnGhost, nil)
	h.export.OnTapped = func() { u.showExportMenu(h.export) }
	h.settings = newButton("Settings", iconSettings, btnGhost, func() { u.showSettings() })
	h.run = newButton("Run benchmark", iconPlay, btnPrimary, u.toggleRun)
	// Stop is shorter: keep the width, so the header does not shift.
	h.run.minWidth = h.run.MinSize().Width
	actions := hbox(4, h.export, h.settings, padded(0, 0, 6, 0, h.run))

	bg := newThemedRect(colorRail, "", 0)
	bg.min = fyne.NewSize(0, headerH-1)
	bar := container.NewStack(bg, padded(0, 0, 16, 12, container.New(headerLayout{h}, left, h.status, actions)))
	h.root = flushVBox(bar, newHairline(false))
	h.setRunning(false)
	return h
}

// Header metrics.
const (
	headerGap = 16 // the least space between the tabs and what follows them
	statusGap = 12 // between the status and the actions
)

// headerLayout lays out the header: the brand and the tabs on the left,
// the actions on the right, and the run's status just before the actions
// when it is wanted and there is room for it. The status asks for no
// width, so a narrow window drops it rather than crowding the tabs or
// holding the window wide.
type headerLayout struct{ h *headerBar }

func (l headerLayout) MinSize(objs []fyne.CanvasObject) fyne.Size {
	left, status, actions := objs[0].MinSize(), objs[1].MinSize(), objs[2].MinSize()
	return fyne.NewSize(left.Width+headerGap+actions.Width, max(left.Height, status.Height, actions.Height))
}

func (l headerLayout) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	left, status, actions := objs[0], objs[1], objs[2]
	lw, as := left.MinSize().Width, actions.MinSize()
	left.Move(fyne.NewPos(0, 0))
	left.Resize(fyne.NewSize(lw, size.Height))
	ax := max(size.Width-as.Width, lw+headerGap)
	actions.Move(fyne.NewPos(ax, (size.Height-as.Height)/2))
	actions.Resize(as)

	ss := status.MinSize()
	sx := ax - statusGap - ss.Width
	setVisible(status, l.h.statusWant && sx >= lw+headerGap)
	status.Move(fyne.NewPos(sx, (size.Height-ss.Height)/2))
	status.Resize(ss)
}

// setStatus shows the run's status, briefly. The header is laid out
// again only when the status changes width, as runs update it often.
func (h *headerBar) setStatus(s string) {
	w := h.status.MinSize().Width
	h.status.SetText(s)
	if h.status.MinSize().Width != w {
		h.root.Refresh()
	}
}

// showStatus shows or hides the status, as the page needs it. It shows
// only if there is room for it, too.
func (h *headerBar) showStatus(on bool) {
	if h.statusWant != on {
		h.statusWant = on
		h.root.Refresh()
	}
}

func (h *headerBar) setRunning(running bool) {
	h.running = running
	h.run.Enable()
	if running {
		h.run.SetText("Stop")
		h.run.SetIcon(iconStop)
		h.run.SetVariant(btnDanger)
		h.export.Disable()
	} else {
		h.run.SetText("Run benchmark")
		h.run.SetIcon(iconPlay)
		h.run.SetVariant(btnPrimary)
		h.export.Enable()
	}
}

// idle sums up the run on show, or says how to start one.
func (h *headerBar) idle(doc *report.Document) {
	if doc == nil {
		h.setStatus("Ready · " + shortcutText("R"))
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
	h.setStatus(text)
}

// shortcutText names the platform's shortcut for key: "Ctrl+R", or
// "Cmd+R" on macOS.
func shortcutText(key string) string {
	if runtime.GOOS == "darwin" {
		return "Cmd+" + key
	}
	return "Ctrl+" + key
}
