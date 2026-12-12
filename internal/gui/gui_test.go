package gui

import (
	"bytes"
	"fmt"
	"image/png"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/data"
	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/dnstest"
	"github.com/sinerova/querymark/internal/history"
	"github.com/sinerova/querymark/internal/report"
	"github.com/sinerova/querymark/internal/resolver"
	"github.com/sinerova/querymark/internal/stats"
)

// sampleDoc is a finished run: the system's router, three public
// resolvers and one that never answered.
func sampleDoc() *report.Document {
	rng := rand.New(rand.NewPCG(1, 2))
	measured := func(spec, name string, system bool, cached, uncached, dotcom float64) bench.ResolverResult {
		r, err := resolver.ParseSpec(spec)
		if err != nil {
			panic(err)
		}
		r.Name, r.System = name, system
		rr := bench.ResolverResult{Resolver: r, Status: bench.Status{State: bench.StateOK}}
		for k, mean := range []float64{cached, uncached, dotcom} {
			t := rr.Timing(bench.Kind(k))
			for range 50 {
				t.Samples = append(t.Samples, mean*(1+rng.NormFloat64()*0.15))
			}
			t.Sent, t.Answered = 50, 50
			t.Summary = stats.Summarize(t.Samples)
		}
		return rr
	}
	dead, _ := resolver.ParseSpec("192.0.2.1")
	started := time.Date(2026, 12, 7, 6, 28, 0, 0, time.UTC)
	res := &bench.Result{
		Started:  started,
		Finished: started.Add(112 * time.Second),
		Settings: bench.Settings{Rounds: 50, Interval: 20 * time.Millisecond, Timeout: 1500 * time.Millisecond},
		Results: []bench.ResolverResult{
			measured("192.168.1.1", "", true, 21, 60, 95),
			measured("1.1.1.1", "Cloudflare", false, 9, 35, 60),
			measured("8.8.8.8", "Google", false, 14, 48, 70),
			measured("https://dns.quad9.net/dns-query", "Quad9", false, 24, 70, 110),
			{Resolver: dead, Status: bench.Status{State: bench.StateDead}},
		},
	}
	return report.NewDocument("test", res)
}

func TestThemeForcedVariant(t *testing.T) {
	dark := newTheme(ModeDark)
	if got := dark.Color(theme.ColorNameBackground, theme.VariantLight); got != hex("#191919") {
		t.Errorf("dark theme background = %v", got)
	}
	light := newTheme(ModeLight)
	if got := light.Color(colorSeriesCached, theme.VariantDark); got != hex("#257de0") {
		t.Errorf("light theme cached series = %v", got)
	}
	sys := newTheme(ModeSystem)
	if got := sys.Color(colorSurface, theme.VariantDark); got != hex("#191919") {
		t.Errorf("system theme in dark variant: surface = %v", got)
	}
	if sys.Color(theme.ColorNameShadow, theme.VariantDark) == nil {
		t.Error("unknown names should fall back to the default theme")
	}
	for v, p := range palettes {
		for _, n := range []fyne.ThemeColorName{colorSurface, colorTextSecondary, colorGrid, colorSeriesCached, colorSeriesUncached, colorSeriesDotCom} {
			if p[n] == nil {
				t.Errorf("variant %v lacks %s", v, n)
			}
		}
	}
}

func TestNiceTicks(t *testing.T) {
	for _, c := range []struct {
		max   float64
		n     int
		top   float64
		count int
	}{
		{37.5, 5, 40, 5},
		{0, 5, 1, 6},
		{512, 6, 600, 7},
		{3.2, 4, 4, 5},
	} {
		ticks, top := niceTicks(c.max, c.n)
		if top != c.top || len(ticks) != c.count || ticks[0] != 0 || ticks[len(ticks)-1] != top {
			t.Errorf("niceTicks(%v, %d) = %v, %v; want top %v, %d ticks", c.max, c.n, ticks, top, c.top, c.count)
		}
	}
}

func TestView(t *testing.T) {
	v := newView(sampleDoc(), false)
	if v.measured != 4 || len(v.rows) != 5 || v.unusable() != 1 {
		t.Fatalf("measured %d of %d, unusable %d", v.measured, len(v.rows), v.unusable())
	}
	if v.rows[0].title != "Cloudflare" || v.rows[0].rank != 1 || v.rows[4].rank != 0 {
		t.Errorf("rows = %v, %v", v.rows[0], v.rows[4])
	}
	if b := v.baseline(); b == nil || b.title != "192.168.1.1" || b.subtitle != "IPv4" {
		t.Errorf("baseline = %+v", b)
	}
	if r := v.rows[3]; r.title != "Quad9" || !strings.Contains(r.subtitle, "DoH") {
		t.Errorf("Quad9 row = %+v", r)
	}
	up := v.ranked(bench.Uncached)
	for i := 1; i < len(up); i++ {
		if up[i-1].res.Uncached.Mean > up[i].res.Uncached.Mean {
			t.Errorf("uncached ranking out of order at %d", i)
		}
	}
	if got := badges(v.baseline()); len(got) == 0 || got[0] != "Your DNS" {
		t.Errorf("badges = %v", got)
	}
	if got := durationText(112 * time.Second); got != "1m 52s" {
		t.Errorf("durationText = %q", got)
	}
}

func newChartWindow(t *testing.T) (*barChart, fyne.Window, chartData) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	v := newView(sampleDoc(), false)
	c := newBarChart(true)
	d := buildChartData(v, bench.Cached, bench.Kinds, nil)
	c.SetData(d)
	w := test.NewTempWindow(t, c)
	w.Resize(fyne.NewSize(900, 400))
	return c, w, d
}

func TestChartGeometry(t *testing.T) {
	c, _, d := newChartWindow(t)
	g := c.body.rend.geom
	if g.max < d.max() || g.ticks[len(g.ticks)-1] != g.max {
		t.Fatalf("scale %v does not cover the data maximum %v", g.max, d.max())
	}
	for i, row := range d.rows {
		for _, k := range bench.Kinds {
			bar := c.body.rend.rows[i].bars[k]
			want := g.x(row.mean[k]) - g.plotX0
			if got := bar.Size().Width; got < want-0.5 || got > want+0.5 {
				t.Errorf("row %d %v: bar width %v, want %v", i, k, got, want)
			}
			if bar.Position().X != g.plotX0 {
				t.Errorf("row %d %v: bar starts at %v, not the baseline %v", i, k, bar.Position().X, g.plotX0)
			}
		}
	}
	// The baseline end of a bar is square, the data end rounded.
	bar := c.body.rend.rows[0].bars[bench.Cached]
	if bar.TopLeftCornerRadius != 0 || bar.TopRightCornerRadius == 0 {
		t.Errorf("bar corners: left %v, right %v", bar.TopLeftCornerRadius, bar.TopRightCornerRadius)
	}
	if got := c.body.rend.rows[0].value.Text; got != msText(d.rows[0].mean[bench.Cached]) {
		t.Errorf("value column = %q", got)
	}
}

// TestChartLongTail checks that a few slow resolvers do not squeeze the
// rest: the scale fits most rows and the slow bars are drawn broken.
func TestChartLongTail(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	d := chartData{kinds: bench.Kinds, valueKind: bench.Cached}
	for i := range 12 {
		mean := 10 + float64(i)*2
		if i >= 10 {
			mean = 300 // the long tail
		}
		d.rows = append(d.rows, chartRow{key: fmt.Sprint(i), rank: i + 1, title: fmt.Sprint(i),
			mean: [3]float64{mean, mean * 1.5, mean * 2}, n: [3]int{50, 50, 50}})
	}
	if !d.clips() || d.scale() > 100 {
		t.Fatalf("scale %v (data max %v) does not zoom to the bulk of the rows", d.scale(), d.max())
	}
	c := newBarChart(true)
	c.SetData(d)
	w := test.NewTempWindow(t, c)
	w.Resize(fyne.NewSize(900, 700))
	g := c.body.rend.geom
	slow, fast := c.body.rend.rows[11], c.body.rend.rows[0]
	if slow.stubs[bench.DotCom].Hidden || slow.bars[bench.DotCom].TopRightCornerRadius != 0 {
		t.Error("a bar past the scale is not drawn broken")
	}
	if end := slow.stubs[bench.DotCom].Position().X + slow.stubs[bench.DotCom].Size().Width; end != g.plotX1 {
		t.Errorf("broken bar ends at %v, not the end of the plot %v", end, g.plotX1)
	}
	if !fast.stubs[bench.Cached].Hidden {
		t.Error("a bar within the scale is drawn broken")
	}

	d.fullScale = true
	c.SetData(d)
	if d.clips() || !c.body.rend.rows[11].stubs[bench.DotCom].Hidden {
		t.Error("full scale still breaks bars")
	}
}

func TestChartHoverAndKeyboard(t *testing.T) {
	c, w, d := newChartWindow(t)
	origin := fyne.CurrentApp().Driver().AbsolutePositionForObject(c.body)
	test.MoveMouse(w.Canvas(), origin.Add(fyne.NewPos(300, chartPadY+1.5*chartRowH)))
	if c.body.hover != 1 || !c.tip.box.Visible() {
		t.Fatalf("after hovering row 1: hover %d, tooltip visible %v", c.body.hover, c.tip.box.Visible())
	}
	if c.tip.title.Text != d.rows[1].title || !strings.Contains(c.tip.foot.Text, "Rank 2 of 4") {
		t.Errorf("tooltip = %q / %q", c.tip.title.Text, c.tip.foot.Text)
	}
	if got := c.tip.values[bench.Uncached].Text; got != msText(d.rows[1].mean[bench.Uncached]) {
		t.Errorf("tooltip uncached value = %q", got)
	}
	tip := c.tip.box.Position()
	if tip.X < 0 || tip.Y < 0 || tip.X+c.tip.box.Size().Width > c.Size().Width {
		t.Errorf("tooltip at %v size %v escapes the chart %v", tip, c.tip.box.Size(), c.Size())
	}

	w.Canvas().Focus(c.body)
	c.body.TypedKey(&fyne.KeyEvent{Name: fyne.KeyDown})
	if c.body.hover != 2 || c.tip.title.Text != d.rows[2].title {
		t.Errorf("after Down: hover %d, tooltip %q", c.body.hover, c.tip.title.Text)
	}
	c.body.TypedKey(&fyne.KeyEvent{Name: fyne.KeyEnd})
	if c.body.hover != len(d.rows)-1 {
		t.Errorf("after End: hover %d", c.body.hover)
	}
	// New data keeps the hovered resolver, wherever it moves.
	key := d.rows[c.body.hover].key
	d.rows = slices.Clone(d.rows)
	d.rows[0], d.rows[len(d.rows)-1] = d.rows[len(d.rows)-1], d.rows[0]
	c.SetData(d)
	if c.body.hover != 0 || c.data.rows[0].key != key {
		t.Errorf("hover did not follow its resolver: %d", c.body.hover)
	}
	w.Canvas().Unfocus()
	if c.tip.box.Visible() {
		t.Error("tooltip still visible after losing focus")
	}
}

func TestEllipsize(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	long := "A very long resolver name that cannot possibly fit"
	got := ellipsize(long, 14, fyne.TextStyle{}, 120)
	if !strings.HasSuffix(got, "…") || fyne.MeasureText(got, 14, fyne.TextStyle{}).Width > 120 {
		t.Errorf("ellipsize = %q", got)
	}
	if got := ellipsize("short", 14, fyne.TextStyle{}, 120); got != "short" {
		t.Errorf("short text changed: %q", got)
	}
}

func TestTableSort(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	tv := newTableView()
	tv.set(newView(sampleDoc(), false))
	if tv.rows[0].title != "Cloudflare" || tv.rows[4].rank != 0 {
		t.Fatalf("default order: %s first, %s last", tv.rows[0].title, tv.rows[4].title)
	}
	tv.sortBy(6) // .com ms
	for i := 1; i < 4; i++ {
		if tv.rows[i-1].res.DotCom.Mean > tv.rows[i].res.DotCom.Mean {
			t.Errorf(".com sort out of order at %d", i)
		}
	}
	if tv.rows[4].rank != 0 {
		t.Error("an unmeasured resolver sorted before measured ones")
	}
	tv.sortBy(6) // descending
	if tv.rows[0].title != "Quad9" || tv.rows[4].rank != 0 {
		t.Errorf("descending: %s first, %s last", tv.rows[0].title, tv.rows[4].title)
	}
	tv.sortBy(1) // name
	if tv.rows[0].title != "1.1.1.1" && tv.rows[0].title != "192.0.2.1" && tv.rows[0].title != "192.168.1.1" {
		t.Errorf("by name: %s first", tv.rows[0].title)
	}
}

func TestRenderChartPNG(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeDark))
	b, err := renderChartPNG(newView(sampleDoc(), false))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if w := img.Bounds().Dx(); w != 2*pngWidth {
		t.Errorf("width %d, want %d", w, 2*pngWidth)
	}
	if h := img.Bounds().Dy(); h < 2*(chartAxisH+4*chartRowH) {
		t.Errorf("height %d is too short for 4 rows", h)
	}
}

// isolate points the history at a temporary directory.
func isolate(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
}

// TestRunEndToEnd runs a benchmark of fake resolvers through the window,
// as a user would, and checks every tab shows it and History saved it.
func TestRunEndToEnd(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	// The fakes know the popular domains the cached test looks up.
	known := make(map[string]netip.Addr)
	for _, d := range data.Domains() {
		known[d] = netip.MustParseAddr("192.0.2.1")
	}
	fast := &dnstest.Resolver{Latency: 2 * time.Millisecond, Known: known}
	slow := &dnstest.Resolver{Latency: 15 * time.Millisecond, Known: known}
	fastAddr, slowAddr := dnstest.UDP(t, fast.Handle).String(), dnstest.UDP(t, slow.Handle).String()

	p := a.Preferences()
	p.SetString(prefCustom, slowAddr+" Slow\n"+fastAddr+" Fast\n")
	var builtin []string
	for _, r := range resolver.Builtin() {
		builtin = append(builtin, r.Spec())
	}
	p.SetString(prefDisabled, strings.Join(builtin, "\n"))
	p.SetBool(prefSystem, false)
	p.SetBool(prefDNSSEC, false)
	p.SetInt(prefRounds, 5)
	p.SetInt(prefInterval, 3)
	p.SetInt(prefTimeout, 300)

	u := newUI(a, "test", nil, nil)
	if got := len(u.catalog.selected()); got != 2 {
		t.Fatalf("%d resolvers selected, want 2", got)
	}
	done := make(chan struct{})
	u.onFinish = func() { close(done) }
	// The test driver runs fyne.Do on the calling goroutine, so from here
	// the run owns the window until it signals done.
	u.startRun()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("run did not finish")
	}

	v := u.current
	if v.live || v.measured != 2 || v.rows[0].title != "Fast" {
		t.Fatalf("after the run: live %v, measured %d, first %q", v.live, v.measured, v.rows[0].title)
	}
	if got := u.results.chart.data.rows; len(got) != 2 || got[0].title != "Fast" {
		t.Errorf("chart rows = %+v", got)
	}
	if got := u.results.tiles[1].value.text.Text; got != msText(v.rows[0].res.Cached.Mean) {
		t.Errorf("fastest tile = %q", got)
	}
	if len(u.table.rows) != 2 {
		t.Errorf("table has %d rows", len(u.table.rows))
	}
	if len(u.history.entries) != 1 {
		t.Errorf("history has %d runs, want 1", len(u.history.entries))
	}
	if !strings.HasPrefix(u.header.status.seg.Text, "Finished in") {
		t.Errorf("status = %q", u.header.status.seg.Text)
	}
	if u.header.run.Text != "Run benchmark" {
		t.Errorf("run button = %q", u.header.run.Text)
	}
}

func TestSettingsMigration(t *testing.T) {
	for _, tt := range []struct {
		name   string
		stored int // ms; 0 for none
		want   time.Duration
	}{
		{"fresh", 0, bench.DefaultInterval},
		{"old default", 20, bench.DefaultInterval},
		{"chosen", 3, 3 * time.Millisecond},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := settings{test.NewTempApp(t).Preferences()}
			if tt.stored != 0 {
				s.p.SetInt(prefInterval, tt.stored)
			}
			s.migrate()
			if got := s.interval(); got != tt.want {
				t.Errorf("interval = %v, want %v", got, tt.want)
			}
			// Choosing 20 ms after the upgrade sticks.
			s.p.SetInt(prefInterval, 20)
			s.migrate()
			if got := s.interval(); got != 20*time.Millisecond {
				t.Errorf("after choosing 20 ms: interval = %v", got)
			}
		})
	}
}

func TestCatalog(t *testing.T) {
	a := test.NewTempApp(t)
	sys := []resolver.Resolver{{Protocol: resolver.UDP4, IP: netip.MustParseAddr("1.1.1.1"), Port: 53, System: true}}
	c := newCatalog(settings{a.Preferences()}, sys, nil)
	all := c.all()
	if !all[0].System || all[0].Name == "" {
		t.Errorf("system resolver should come first and take the built-in name: %+v", all[0])
	}
	n := len(c.selected())
	c.setProtocol(resolver.DoQ, false)
	if len(c.selected()) >= n {
		t.Error("switching off DoQ did not remove resolvers")
	}
	quic, _ := resolver.ParseSpec("quic://dns.example")
	if added := c.addCustom(quic); added != 1 {
		t.Errorf("added %d", added)
	}
	c.setEnabled("1.1.1.1", false)

	// Everything persists.
	c2 := newCatalog(settings{a.Preferences()}, sys, nil)
	if !c2.isCustom("quic://dns.example") || !c2.disabled["1.1.1.1"] || c2.protocols[resolver.DoQ] {
		t.Errorf("catalog did not persist: custom %v, disabled %v, protocols %v", c2.custom, c2.disabled, c2.protocols)
	}

	// Re-adding a built-in resolver re-enables it without duplicating it into custom.
	cf, _ := resolver.ParseSpec("1.1.1.1")
	if added := c2.addCustom(cf); added != 0 {
		t.Errorf("adding built-in returned added=%d, want 0", added)
	}
	if c2.isCustom("1.1.1.1") {
		t.Error("built-in resolver should not be marked custom")
	}
	if c2.disabled["1.1.1.1"] {
		t.Error("re-adding disabled resolver should re-enable it")
	}
	// Removing a disabled custom resolver also cleans up its disabled entry.
	c2.setEnabled("quic://dns.example", false)
	c2.removeCustom("quic://dns.example")
	if c2.isCustom("quic://dns.example") || c2.disabled["quic://dns.example"] {
		t.Errorf("removeCustom left stale state: custom=%v disabled=%v", c2.isCustom("quic://dns.example"), c2.disabled["quic://dns.example"])
	}
}

func TestChartEdgeCases(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	// Layout called directly on a freshly created renderer before Refresh must not panic.
	c := newBarChart(false)
	c.data = buildChartData(newView(sampleDoc(), false), bench.Cached, bench.Kinds, nil)
	rend := c.body.CreateRenderer()
	rend.Layout(fyne.NewSize(900, 400))
	if len(c.body.rend.rows) != len(c.data.rows) {
		t.Fatalf("renderer rows = %d, want %d", len(c.body.rend.rows), len(c.data.rows))
	}

	// Scale with >=75% zero-mean rows must fall back to max instead of returning 0.
	d := chartData{kinds: []bench.Kind{bench.Cached}, valueKind: bench.Cached}
	for i := range 10 {
		mean := 0.0
		if i == 9 {
			mean = 25.0
		}
		d.rows = append(d.rows, chartRow{key: fmt.Sprint(i), rank: i + 1, title: fmt.Sprint(i),
			mean: [3]float64{mean}, n: [3]int{10}})
	}
	if sc := d.scale(); sc != 25.0 {
		t.Errorf("scale with zero-majority rows = %v, want 25.0", sc)
	}

	// Single-sample meanText omits ±0.0.
	single := &bench.Timing{Summary: stats.Summary{N: 1, Mean: 12.3, CI95: 0}}
	if got := meanText(single); got != "12.3" {
		t.Errorf("meanText(N=1) = %q, want %q", got, "12.3")
	}
}

func TestHistoryLabelsAndDelete(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	dir, err := history.Dir()
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 7, 10, 15, 0, 0, time.UTC)
	saveDoc := func(ts time.Time) string {
		d := sampleDoc()
		d.Result.Started = ts
		p, err := history.Save(dir, d)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p1 := saveDoc(base)
	p2 := saveDoc(base.Add(20 * time.Second)) // same minute
	_ = saveDoc(base.Add(20 * time.Second))   // same second

	u := newUI(a, "test", nil, nil)
	if len(u.history.labels) != 3 {
		t.Fatalf("got %d history labels, want 3", len(u.history.labels))
	}
	seen := make(map[string]bool)
	for _, l := range u.history.labels {
		if seen[l] {
			t.Errorf("duplicate history label %q in %v", l, u.history.labels)
		}
		seen[l] = true
	}
	if u.history.selA.Selected == "" || u.history.selB.Selected == "" || u.history.selA.Selected == u.history.selB.Selected {
		t.Errorf("selected = %q vs %q", u.history.selA.Selected, u.history.selB.Selected)
	}
	// Each picker must exclude the other picker's selected run.
	if slices.Contains(u.history.selA.Options, u.history.selB.Selected) {
		t.Errorf("selA.Options contains selB.Selected (%q): %v", u.history.selB.Selected, u.history.selA.Options)
	}
	if slices.Contains(u.history.selB.Options, u.history.selA.Selected) {
		t.Errorf("selB.Options contains selA.Selected (%q): %v", u.history.selA.Selected, u.history.selB.Options)
	}
	// Attempting to select B's run in A must be rejected.
	prevA := u.history.selA.Selected
	u.history.selA.SetSelected(u.history.selB.Selected)
	if u.history.selA.Selected != prevA {
		t.Errorf("selA allowed selecting same run as selB: got %q, want %q", u.history.selA.Selected, prevA)
	}

	// Changing A updates B's options to exclude the new A and include the old A.
	u.history.selA.SetSelected(u.history.labels[2]) // p1
	if slices.Contains(u.history.selB.Options, u.history.labels[2]) || !slices.Contains(u.history.selB.Options, prevA) {
		t.Errorf("selB.Options did not update after selA changed: %v", u.history.selB.Options)
	}

	// Deleting runs drops below 2: dropdowns clear and disable.
	_ = os.Remove(p1)
	_ = os.Remove(p2)
	u.history.reload()
	if len(u.history.entries) != 1 || u.history.selA.Selected != "" || u.history.selB.Selected != "" || !u.history.selA.Disabled() || !u.history.selB.Disabled() {
		t.Errorf("after delete: entries=%d selA=%q (disabled=%v) selB=%q (disabled=%v)",
			len(u.history.entries), u.history.selA.Selected, u.history.selA.Disabled(), u.history.selB.Selected, u.history.selB.Disabled())
	}
}

func TestEmptyActivityStopsOnResults(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	rv := newResultsView(func() {})
	emptyLive := report.NewDocument("test", &bench.Result{Started: time.Now()})
	rv.set(newView(emptyLive, true))
	if !rv.empty.spinning {
		t.Fatal("expected activity spinner to start for live empty run")
	}
	rv.set(newView(sampleDoc(), true))
	if rv.empty.spinning {
		t.Error("activity spinner must stop once measured rows replace empty state")
	}
}

// TestScreenshots renders every tab, in light and dark, to PNG files for a
// person to look at. It runs only when QUERYMARK_SCREENSHOTS names a
// directory; QUERYMARK_SCREENSHOT_RUN may name a saved run to show.
func TestScreenshots(t *testing.T) {
	dir := os.Getenv("QUERYMARK_SCREENSHOTS")
	if dir == "" {
		t.Skip("set QUERYMARK_SCREENSHOTS to a directory to render screenshots")
	}
	doc := sampleDoc()
	if path := os.Getenv("QUERYMARK_SCREENSHOT_RUN"); path != "" {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		doc, err = report.ReadJSON(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	isolate(t)
	if path := os.Getenv("QUERYMARK_SCREENSHOT_RUN"); path != "" {
		// Show the saved runs next to it in History.
		runs, _ := history.Dir()
		if err := os.MkdirAll(runs, 0o755); err != nil {
			t.Fatal(err)
		}
		files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*.json"))
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(runs, filepath.Base(f)), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, mode := range []ThemeMode{ModeLight, ModeDark} {
		a := test.NewTempApp(t)
		a.Preferences().SetString(prefTheme, string(mode))
		sys, _ := systemResolvers()
		u := newUI(a, "dev", sys, nil)
		u.showDoc(doc, false)
		u.win.Resize(fyne.NewSize(1240, 820))
		for i, name := range []string{"results", "table", "conclusions", "resolvers", "history"} {
			u.tabs.SelectIndex(i)
			if i == tabResults {
				origin := a.Driver().AbsolutePositionForObject(u.results.chart.body)
				test.MoveMouse(u.win.Canvas(), origin.Add(fyne.NewPos(420, chartPadY+2.5*chartRowH)))
			}
			if i == tabTable && len(u.table.rows) > 0 {
				u.table.table.Select(widget.TableCellID{Row: 0, Col: 1})
			}
			save(t, filepath.Join(dir, name+"-"+string(mode)+".png"), u.win.Canvas())
		}
		b, err := renderChartPNG(u.current)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "export-"+string(mode)+".png"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func save(t *testing.T, path string, c fyne.Canvas) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, c.Capture()); err != nil {
		t.Fatal(err)
	}
}
