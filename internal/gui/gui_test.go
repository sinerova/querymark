package gui

import (
	"bytes"
	"fmt"
	"image/color"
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
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/sinerova/querymark/data"
	"github.com/sinerova/querymark/internal/analysis"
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

// richDoc is a realistic finished run for screenshots: ten resolvers over
// every protocol, the user's router redirecting made-up names, encrypted
// connections, a slow outlier and one resolver that never answered. The
// earlier variant is the same network a day before, with a few changes,
// for History to compare.
func richDoc(earlier bool) *report.Document {
	rng := rand.New(rand.NewPCG(7, 11))
	if earlier {
		rng = rand.New(rand.NewPCG(3, 5))
	}
	rebind := func(blocked bool) bench.Rebinding {
		rb := bench.Rebinding{Tested: true}
		for _, ip := range []string{"10.0.0.1", "127.0.0.1", "172.16.0.1", "192.168.0.1"} {
			rb.Results = append(rb.Results, bench.RebindResult{Target: netip.MustParseAddr(ip), Blocked: blocked})
		}
		return rb
	}
	type spec struct {
		spec, name             string
		system                 bool
		cached, uncached, dot  float64
		protected, dnssec, ad  bool
		alpn                   string
		handshake              float64
		lost                   int
		skipEarlier, skipLater bool
	}
	specs := []spec{
		{spec: "192.168.1.1", system: true, cached: 21, uncached: 61, dot: 96, lost: 1},
		{spec: "1.1.1.1", name: "Cloudflare", cached: 8.9, uncached: 35, dot: 58, dnssec: true, ad: true},
		{spec: "2606:4700:4700::1111", name: "Cloudflare", cached: 10.4, uncached: 37, dot: 62, dnssec: true, ad: true},
		{spec: "8.8.8.8", name: "Google", cached: 14.2, uncached: 47, dot: 69, dnssec: true, ad: true},
		{spec: "tls://one.one.one.one", name: "Cloudflare", cached: 12.1, uncached: 40, dot: 66, dnssec: true, ad: true, handshake: 22},
		{spec: "https://dns.quad9.net/dns-query", name: "Quad9", cached: 23.8, uncached: 71, dot: 108, protected: true, dnssec: true, alpn: "h2", handshake: 38},
		{spec: "quic://dns.adguard-dns.com", name: "AdGuard", cached: 18.6, uncached: 56, dot: 87, protected: true, dnssec: true, ad: true, alpn: "doq", handshake: 31, skipEarlier: true},
		{spec: "9.9.9.9", name: "Quad9", cached: 19.5, uncached: 66, dot: 101, protected: true, dnssec: true, skipLater: true},
		{spec: "https://dns.nextdns.io", name: "NextDNS", cached: 16.7, uncached: 52, dot: 81, dnssec: true, ad: true, alpn: "h2", handshake: 34},
		{spec: "77.88.8.8", name: "Yandex", cached: 182, uncached: 415, dot: 508, lost: 3},
	}
	var results []bench.ResolverResult
	for i, s := range specs {
		if earlier && s.skipEarlier || !earlier && s.skipLater {
			continue
		}
		r, err := resolver.ParseSpec(s.spec)
		if err != nil {
			panic(err)
		}
		r.Name, r.System = s.name, s.system
		st := bench.Status{
			State:     bench.StateOK,
			Redirects: bench.Redirects{Tested: true},
			Rebinding: rebind(s.protected),
			DNSSEC:    &bench.DNSSEC{RejectsBogus: s.dnssec, SetsAD: s.ad},
		}
		if s.system {
			st.Redirects = bench.Redirects{Tested: true, BadDomains: true, WWW: true, To: netip.MustParseAddr("198.51.100.7")}
		}
		rr := bench.ResolverResult{Resolver: r, Status: st}
		drift := 1.0
		if earlier {
			drift = []float64{1.3, 1, 1.02, 1.25, 0.98, 1.01, 1, 1, 0.97, 1.1}[i]
		}
		for k, mean := range []float64{s.cached, s.uncached, s.dot} {
			t := rr.Timing(bench.Kind(k))
			for j := range 50 - s.lost {
				v := mean * drift * (1 + rng.NormFloat64()*0.12)
				if j%17 == 9 {
					v *= 1.6 // the odd slow answer, as real networks have
				}
				t.Samples = append(t.Samples, max(v, 0.4))
			}
			t.Sent, t.Answered, t.Lost = 50, 50-s.lost, s.lost
			t.Summary = stats.Summarize(t.Samples)
		}
		if s.handshake > 0 {
			hs := make([]float64, 3)
			for j := range hs {
				hs[j] = s.handshake * (1 + rng.NormFloat64()*0.1)
			}
			rr.Conn = bench.Conn{Connects: len(hs), Handshake: stats.Summarize(hs), TLSVersion: "TLS 1.3", ALPN: s.alpn}
		}
		results = append(results, rr)
	}
	dead, _ := resolver.ParseSpec("192.0.2.53")
	dead.Name = "Legacy DNS"
	results = append(results, bench.ResolverResult{Resolver: dead, Status: bench.Status{State: bench.StateDead}})

	started := time.Date(2026, 12, 7, 9, 41, 0, 0, time.Local)
	if earlier {
		started = started.Add(-26 * time.Hour)
	}
	return report.NewDocument("dev", &bench.Result{
		Started:  started,
		Finished: started.Add(41 * time.Second),
		Settings: bench.Settings{Rounds: 50, Interval: 2 * time.Millisecond, Timeout: 1500 * time.Millisecond, DNSSEC: true},
		Results:  results,
	})
}

func TestThemeForcedVariant(t *testing.T) {
	dark := newTheme(ModeDark)
	if got := dark.Color(theme.ColorNameBackground, theme.VariantLight); got != hex("#0C0F14") {
		t.Errorf("dark theme background = %v", got)
	}
	light := newTheme(ModeLight)
	if got := light.Color(colorSeriesCached, theme.VariantDark); got != hex("#0D9488") {
		t.Errorf("light theme cached series = %v", got)
	}
	sys := newTheme(ModeSystem)
	if got := sys.Color(colorSurface, theme.VariantDark); got != hex("#131820") {
		t.Errorf("system theme in dark variant: surface = %v", got)
	}
	if got := sys.Color(colorSurface, 2); got != hex("#FFFFFF") {
		t.Errorf("system theme in an unknown variant should draw light: surface = %v", got)
	}
	if sys.Color(theme.ColorNameInputBorder, theme.VariantDark) == nil {
		t.Error("unknown names should fall back to the default theme")
	}
	lightP, darkP := palettes[theme.VariantLight], palettes[theme.VariantDark]
	if len(lightP) != len(darkP) {
		t.Errorf("palettes differ in size: light %d, dark %d", len(lightP), len(darkP))
	}
	for n := range lightP {
		if darkP[n] == nil {
			t.Errorf("dark palette lacks %s", n)
		}
	}
	for _, n := range []fyne.ThemeColorName{colorSurface, colorRail, colorPanel, colorThumb, colorHover, colorBorder,
		colorTextSecondary, colorTextMuted, colorGrid, colorAxis, colorHighlight,
		colorSeriesCached, colorSeriesUncached, colorSeriesDotCom} {
		if lightP[n] == nil {
			t.Errorf("palettes lack %s", n)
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
	if r := v.rows[3]; r.title != "Quad9" || !strings.Contains(r.subtitle, "DoH") || r.address() != r.key {
		t.Errorf("Quad9 row = %+v", r)
	}
	if b := v.baseline(); b.address() != "" {
		t.Errorf("an unnamed resolver repeats its address: %q", b.address())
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
			want := g.x(row.t[k].Mean) - g.plotX0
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
	if got := c.body.rend.rows[0].value.Text; got != msText(d.rows[0].t[bench.Cached].Mean) {
		t.Errorf("value column = %q", got)
	}
	// Rows other than the user's own resolver show how they compare with
	// it; the significantly faster ones in the success color.
	for i, row := range d.rows {
		delta := c.body.rend.rows[i].delta.Text
		if row.system != (delta == "") {
			t.Errorf("row %d (%s): delta %q", i, row.title, delta)
		}
	}
	if d.rows[0].title != "Cloudflare" || d.rows[0].deltaTone != toneGood || !strings.HasPrefix(d.rows[0].delta, "−") {
		t.Errorf("fastest row: %q %v", d.rows[0].delta, d.rows[0].deltaTone)
	}
}

// TestChartSingleKind checks the distribution drawn for one lookup kind:
// a track from the fastest lookup to p95, the mean bar and a median tick.
func TestChartSingleKind(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	v := newView(sampleDoc(), false)
	c := newBarChart(true)
	d := buildChartData(v, bench.Uncached, []bench.Kind{bench.Uncached}, nil)
	c.SetData(d)
	w := test.NewTempWindow(t, c)
	w.Resize(fyne.NewSize(900, 400))
	g := c.body.rend.geom
	if g.max < d.rows[len(d.rows)-1].t[bench.Uncached].P95 {
		t.Errorf("scale %v does not reach the slowest p95", g.max)
	}
	for i, row := range d.rows {
		o := c.body.rend.rows[i]
		u := row.t[bench.Uncached]
		if o.track.Hidden || o.median.Hidden || o.bars[bench.Uncached].Hidden || !o.bars[bench.Cached].Hidden {
			t.Fatalf("row %d: track %v, median %v, bar %v", i, !o.track.Hidden, !o.median.Hidden, !o.bars[bench.Uncached].Hidden)
		}
		if x := o.track.Position().X; x != g.x(u.Min) {
			t.Errorf("row %d: track starts at %v, want min %v", i, x, g.x(u.Min))
		}
		if x := o.median.Position1.X; x != g.x(u.Median) {
			t.Errorf("row %d: median tick at %v, want %v", i, x, g.x(u.Median))
		}
		if got := o.value.Text; got != msText(u.Mean) {
			t.Errorf("row %d: value %q", i, got)
		}
		if i > 0 && d.rows[i-1].t[bench.Uncached].Mean > u.Mean {
			t.Errorf("rows not ranked by uncached time at %d", i)
		}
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
			t: [3]stats.Summary{{N: 50, Mean: mean}, {N: 50, Mean: mean * 1.5}, {N: 50, Mean: mean * 2}}})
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

	d.fullScale, d.scaled = true, false
	c.SetData(d)
	if d.clips() || !c.body.rend.rows[11].stubs[bench.DotCom].Hidden {
		t.Error("full scale still breaks bars")
	}
}

func TestChartSelection(t *testing.T) {
	c, w, d := newChartWindow(t)
	var picked []string
	c.onSelect = func(key string) { picked = append(picked, key) }
	origin := fyne.CurrentApp().Driver().AbsolutePositionForObject(c.body)
	row := func(i float32) fyne.Position { return origin.Add(fyne.NewPos(300, chartPadY+i*chartRowH)) }

	test.MoveMouse(w.Canvas(), row(1.5))
	if c.body.hover != 1 || c.body.sel != -1 || len(picked) != 0 {
		t.Fatalf("hovering row 1: hover %d, selected %d, picked %v", c.body.hover, c.body.sel, picked)
	}
	light := palettes[theme.VariantLight]
	if got := c.body.rend.rows[1].bg.FillColor; got != light[colorHover] {
		t.Errorf("hovered row background = %v", got)
	}
	test.TapCanvas(w.Canvas(), row(2.5))
	if c.body.sel != 2 || len(picked) != 1 || picked[0] != d.rows[2].key {
		t.Fatalf("after clicking row 2: selected %d, picked %v", c.body.sel, picked)
	}
	if o := c.body.rend.rows[2]; o.accent.Hidden || o.bg.FillColor != light[theme.ColorNameSelection] || o.accent.Size().Width != accentW {
		t.Errorf("selected row: accent shown %v, background %v", !o.accent.Hidden, o.bg.FillColor)
	}

	c.body.TypedKey(&fyne.KeyEvent{Name: fyne.KeyDown})
	if c.body.sel != 3 || picked[len(picked)-1] != d.rows[3].key {
		t.Errorf("after Down: selected %d, picked %v", c.body.sel, picked)
	}
	c.body.TypedKey(&fyne.KeyEvent{Name: fyne.KeyHome})
	if c.body.sel != 0 || !c.body.rend.rows[3].accent.Hidden {
		t.Errorf("after Home: selected %d", c.body.sel)
	}
	c.body.TypedKey(&fyne.KeyEvent{Name: fyne.KeyEnd})
	if c.body.sel != len(d.rows)-1 {
		t.Errorf("after End: selected %d", c.body.sel)
	}

	// New data keeps the selected resolver, wherever it moves, without
	// reporting a new selection.
	n := len(picked)
	key := d.rows[c.body.sel].key
	d.rows = slices.Clone(d.rows)
	d.rows[0], d.rows[len(d.rows)-1] = d.rows[len(d.rows)-1], d.rows[0]
	c.SetData(d)
	if c.body.sel != 0 || c.data.rows[0].key != key || len(picked) != n {
		t.Errorf("selection did not follow its resolver: %d", c.body.sel)
	}
	// Selecting from outside does not report back.
	c.SetSelected(d.rows[2].key)
	if c.body.sel != 2 || len(picked) != n {
		t.Errorf("SetSelected: selected %d, picked %v", c.body.sel, picked)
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
	tv.set(newView(sampleDoc(), false), "")
	if tv.rows[0].title != "Cloudflare" || tv.rows[4].rank != 0 {
		t.Fatalf("default order: %s first, %s last", tv.rows[0].title, tv.rows[4].title)
	}
	tv.sortBy(colIndex(t, ".com ms"))
	for i := 1; i < 4; i++ {
		if tv.rows[i-1].res.DotCom.Mean > tv.rows[i].res.DotCom.Mean {
			t.Errorf(".com sort out of order at %d", i)
		}
	}
	if tv.rows[4].rank != 0 {
		t.Error("an unmeasured resolver sorted before measured ones")
	}
	tv.sortBy(colIndex(t, ".com ms")) // descending
	if tv.rows[0].title != "Quad9" || tv.rows[4].rank != 0 {
		t.Errorf("descending: %s first, %s last", tv.rows[0].title, tv.rows[4].title)
	}
	tv.sortBy(colIndex(t, "Resolver"))
	if tv.rows[0].title != "1.1.1.1" && tv.rows[0].title != "192.0.2.1" && tv.rows[0].title != "192.168.1.1" {
		t.Errorf("by name: %s first", tv.rows[0].title)
	}
}

// colIndex finds the results table's column titled title.
func colIndex(t *testing.T, title string) int {
	t.Helper()
	i := slices.IndexFunc(columns, func(c column) bool { return c.title == title })
	if i < 0 {
		t.Fatalf("no column %q", title)
	}
	return i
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
	b := u.bench
	if got := b.chart.data.rows; len(got) != 2 || got[0].title != "Fast" {
		t.Errorf("chart rows = %+v", got)
	}
	if got := b.fastest.text.Text; got != msText(v.rows[0].res.Cached.Mean) {
		t.Errorf("fastest readout = %q", got)
	}
	if got := b.measured.text.Text; got != "2/2" {
		t.Errorf("measured readout = %q", got)
	}
	if b.inspector.row == nil || b.inspector.row.key != v.rows[0].key {
		t.Errorf("the inspector should show the fastest resolver when there is no baseline")
	}
	b.modes.Select(subTable)
	if len(b.table.rows) != 2 {
		t.Errorf("table has %d rows", len(b.table.rows))
	}
	if len(u.history.entries) != 1 || u.rail.nav[pageHistory].count != "1" {
		t.Errorf("history has %d runs (badge %q), want 1", len(u.history.entries), u.rail.nav[pageHistory].count)
	}
	if got := u.rail.status.text.Text; !strings.HasPrefix(got, "2/2 measured · ") {
		t.Errorf("rail status = %q", got)
	}
	if u.rail.run.Text != "Run benchmark" || u.rail.export.Disabled() {
		t.Errorf("run button = %q, export disabled %v", u.rail.run.Text, u.rail.export.Disabled())
	}
	if b.progress.frac >= 0 {
		t.Errorf("progress line still showing at %v", b.progress.frac)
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
			t: [3]stats.Summary{{N: 10, Mean: mean}}})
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

// TestHistoryFastestLazy checks the saved runs are read for their fastest
// resolvers only as their rows are drawn, once each, and forgotten once
// they are no longer saved.
func TestHistoryFastestLazy(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	dir, err := history.Dir()
	if err != nil {
		t.Fatal(err)
	}
	const n = 30 // more runs than the list shows at once
	base := time.Date(2026, 12, 7, 10, 15, 0, 0, time.UTC)
	for i := range n {
		d := sampleDoc()
		d.Result.Started = base.Add(time.Duration(i) * time.Hour)
		if _, err := history.Save(dir, d); err != nil {
			t.Fatal(err)
		}
	}
	u := newUI(a, "test", nil, nil)
	h := u.history
	u.showPage(pageHistory)
	if len(h.entries) != n {
		t.Fatalf("%d saved runs listed, want %d", len(h.entries), n)
	}

	// Only the runs drawn have been read.
	drawn := make(map[string]bool)
	for _, it := range objectsOf[*runItem](h.root) {
		if it.Visible() && it.id >= 0 && it.id < len(h.entries) {
			drawn[h.entries[it.id].Path] = true
		}
	}
	if len(drawn) == 0 || len(drawn) == n {
		t.Fatalf("%d of %d runs drawn; the test needs some, but not all", len(drawn), n)
	}
	for _, e := range h.entries {
		if _, read := h.best[e.Path]; read != drawn[e.Path] {
			t.Errorf("%s: read %v, drawn %v", filepath.Base(e.Path), read, drawn[e.Path])
		}
	}

	// Asking for a run's label reads it once; the answer is kept even after
	// the file is gone. A run that cannot be read is tried only once too.
	oldest, older := h.entries[n-1].Path, h.entries[n-2].Path
	if drawn[oldest] || drawn[older] {
		t.Fatal("the oldest runs should be out of view")
	}
	got := h.fastestLabel(oldest)
	if !strings.HasSuffix(got, " ms · Cloudflare") || h.best[oldest] != got {
		t.Errorf("fastest in the oldest run = %q", got)
	}
	if err := os.Remove(oldest); err != nil {
		t.Fatal(err)
	}
	if again := h.fastestLabel(oldest); again != got {
		t.Errorf("the run was read again: %q, want %q", again, got)
	}
	missing := filepath.Join(dir, "missing.json")
	if got := h.fastestLabel(missing); got != "" {
		t.Errorf("an unreadable run's label = %q", got)
	}
	if _, ok := h.best[missing]; !ok {
		t.Error("an unreadable run should be remembered")
	}
	h.fastestLabel(older)

	// Reloading forgets the runs no longer saved, and keeps the rest
	// without drawing them.
	h.reload()
	if _, ok := h.best[oldest]; ok {
		t.Error("a deleted run is still remembered")
	}
	if _, ok := h.best[missing]; ok {
		t.Error("an unreadable run outside the history is still remembered")
	}
	if _, ok := h.best[older]; !ok {
		t.Error("a run still saved was forgotten on reload")
	}
}

func TestEmptyActivityStopsOnResults(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	b := newBenchmarkView(func() {})
	emptyLive := report.NewDocument("test", &bench.Result{Started: time.Now()})
	b.set(newView(emptyLive, true))
	if !b.empty.spinning || !b.empty.root.Visible() || b.chartPane.Visible() {
		t.Fatal("expected the spinning empty state for a live run without timings")
	}
	b.set(newView(sampleDoc(), true))
	if b.empty.spinning || b.empty.root.Visible() || !b.chartPane.Visible() {
		t.Error("the empty state must stop and give way to the chart once rows are measured")
	}
}

// TestScreenshots renders every workspace and sub-view, in light and
// dark, to PNG files for a person to look at. It runs only when
// QUERYMARK_SCREENSHOTS names a directory. The run shown is richDoc, with
// an earlier run beside it in History; QUERYMARK_SCREENSHOT_RUN may name a
// saved run to show instead, with the runs saved next to it.
func TestScreenshots(t *testing.T) {
	dir := os.Getenv("QUERYMARK_SCREENSHOTS")
	if dir == "" {
		t.Skip("set QUERYMARK_SCREENSHOTS to a directory to render screenshots")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	isolate(t)
	modes := []ThemeMode{ModeLight, ModeDark}
	icon, _ := os.ReadFile(filepath.Join("..", "..", "cmd", "querymark", "Icon.png"))
	open := func(mode ThemeMode, sys []resolver.Resolver) *ui {
		a := test.NewTempApp(t)
		if icon != nil {
			a.SetIcon(fyne.NewStaticResource("Icon.png", icon))
		}
		a.Preferences().SetString(prefTheme, string(mode))
		u := newUI(a, "1.0.0", sys, nil)
		u.win.Resize(fyne.NewSize(1280, 820))
		return u
	}
	shot := func(u *ui, name string, mode ThemeMode) {
		save(t, filepath.Join(dir, name+"-"+string(mode)+".png"), u.win.Canvas())
	}

	// Before the first run, History is empty.
	doc := richDoc(false)
	var sys []resolver.Resolver
	for _, r := range doc.Result.Results {
		if r.Resolver.System {
			sys = append(sys, r.Resolver)
		}
	}
	for _, mode := range modes {
		shot(open(mode, sys), "ready", mode)
	}

	runs, err := history.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if path := os.Getenv("QUERYMARK_SCREENSHOT_RUN"); path != "" {
		if doc, err = history.Load(path); err != nil {
			t.Fatal(err)
		}
		copyRuns(t, filepath.Dir(path), runs)
	} else {
		for _, d := range []*report.Document{richDoc(true), doc} {
			if _, err := history.Save(runs, d); err != nil {
				t.Fatal(err)
			}
		}
	}

	for _, mode := range modes {
		u := open(mode, sys)
		b := u.bench

		// A run in progress: first before any timings, then while measuring.
		u.rail.setRunning(true)
		b.setRunning(true)
		u.setProgress(progress{step: 1, label: "Checking resolvers", detail: "4/11", frac: 0.36})
		pending := make([]bench.ResolverResult, len(doc.Result.Results))
		for i, r := range doc.Result.Results {
			pending[i] = bench.ResolverResult{Resolver: r.Resolver, Status: bench.Status{State: bench.StatePending}}
		}
		u.showDoc(report.NewDocument("dev", &bench.Result{Started: doc.Result.Started, Results: pending}), true)
		shot(u, "running-checking", mode)
		u.setProgress(progress{step: 3, label: "Measuring", detail: "64% · ~14s left", frac: 0.64})
		u.showDoc(doc, true)
		shot(u, "running-measuring", mode)
		u.rail.setRunning(false)
		b.setRunning(false)
		u.showDoc(doc, false)

		// An encrypted resolver fills the inspector the most: a callout and
		// four checks.
		if row := u.current.row("quic://dns.adguard-dns.com"); row != nil {
			b.selectResolver(row.key)
		}
		shot(u, "benchmark-chart", mode)
		b.kinds.Select(2)
		shot(u, "benchmark-uncached", mode)
		b.kinds.Select(0)
		b.selectResolver(u.current.rows[0].key)
		b.modes.Select(subTable)
		shot(u, "benchmark-table", mode)
		b.modes.Select(subFindings)
		shot(u, "benchmark-findings", mode)
		b.modes.Select(subChart)
		u.showPage(pageResolvers)
		shot(u, "resolvers", mode)
		u.showPage(pageHistory)
		shot(u, "history", mode)
		u.showPage(pageBenchmark)
		u.showSettings()
		shot(u, "settings", mode)
		u.win.Canvas().Overlays().Remove(u.win.Canvas().Overlays().Top())

		img, err := renderChartPNG(u.current)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "export-"+string(mode)+".png"), img, 0o644); err != nil {
			t.Fatal(err)
		}
		if mode == ModeLight {
			// Switching appearance restyles the window in place.
			u.app.Settings().SetTheme(newTheme(ModeDark))
			save(t, filepath.Join(dir, "switched-light-to-dark.png"), u.win.Canvas())
		}
	}
}

// copyRuns copies the saved runs in src to dst.
func copyRuns(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(src, "*.json"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, filepath.Base(f)), b, 0o644); err != nil {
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

// TestThemeSwitchInPlace checks that the custom widgets restyle when the
// appearance changes, rather than keeping the colors they were built with.
func TestThemeSwitchInPlace(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	a.Preferences().SetString(prefTheme, string(ModeLight))
	u := newUI(a, "test", nil, nil)
	u.win.Resize(fyne.NewSize(1280, 820))
	u.showDoc(sampleDoc(), false)
	b := u.bench
	b.selectResolver("1.1.1.1")
	sys := slices.IndexFunc(b.chart.data.rows, func(r chartRow) bool { return r.system })

	check := func(v fyne.ThemeVariant) {
		t.Helper()
		p := palettes[v]
		for name, got := range map[string]color.Color{
			"system row":         b.chart.body.rend.rows[sys].bg.FillColor,
			"active nav item":    test.WidgetRenderer(u.rail.nav[pageBenchmark]).(*navItemRenderer).bg.FillColor,
			"segmented track":    test.WidgetRenderer(b.modes).(*segmentedRenderer).track.FillColor,
			"sparkline frame":    test.WidgetRenderer(b.inspector.spark).(*sparklineRenderer).frame.FillColor,
			"verdict accent":     b.accent.rect.FillColor,
			"readout text":       b.fastest.text.Color,
			"axis heading":       test.WidgetRenderer(b.chart.axis).(*chartAxisRenderer).heading.Color,
			"stat cell":          b.inspector.cells[0][0].text.Color,
			"inspector pill":     test.WidgetRenderer(b.inspector.proto).(*pillRenderer).bg.FillColor,
			"hidden empty state": b.empty.root.Objects[0].(*themedRect).rect.FillColor,
		} {
			want := map[string]fyne.ThemeColorName{
				"system row":         colorHighlight,
				"active nav item":    colorPanel,
				"segmented track":    colorPanel,
				"sparkline frame":    colorSurface,
				"verdict accent":     theme.ColorNameWarning,
				"readout text":       theme.ColorNameForeground,
				"axis heading":       colorTextMuted,
				"stat cell":          theme.ColorNameForeground,
				"inspector pill":     colorPanel,
				"hidden empty state": colorSurface,
			}[name]
			if got != p[want] {
				t.Errorf("%s = %v, want %s %v", name, got, want, p[want])
			}
		}
	}
	check(theme.VariantLight)
	a.Settings().SetTheme(newTheme(ModeDark))
	check(theme.VariantDark)
	a.Settings().SetTheme(newTheme(ModeLight))
	check(theme.VariantLight)
}

func TestInspector(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	v := newView(sampleDoc(), false)
	in := newResolverInspector()
	w := test.NewTempWindow(t, in.root)
	w.Resize(fyne.NewSize(inspectorW, 1000))

	in.show(v, "1.1.1.1")
	cf := v.row("1.1.1.1").res
	if in.title.Text != "Cloudflare" || in.rank.label != "#1 of 4" || !in.rank.Visible() || in.system.Visible() {
		t.Errorf("header: %q, %q (shown %v), Your DNS shown %v", in.title.Text, in.rank.label, in.rank.Visible(), in.system.Visible())
	}
	if !in.callout.Visible() || !strings.HasPrefix(in.calloutHead.text.Text, "−") ||
		!strings.HasPrefix(in.calloutBody.text.Text, "Faster") || !strings.HasSuffix(in.calloutBody.text.Text, "p < 0.0001") {
		t.Errorf("callout: %q / %q", in.calloutHead.text.Text, in.calloutBody.text.Text)
	}
	if got := in.cells[0][bench.Cached].text.Text; got != numText(cf.Cached.Mean, cf.Cached.N) {
		t.Errorf("cached mean cell = %q", got)
	}
	if got := in.cells[8][bench.DotCom].text.Text; got != "50/50" {
		t.Errorf("answered cell = %q", got)
	}
	spark := test.WidgetRenderer(in.spark).(*sparklineRenderer)
	if len(spark.trace) < 49 || !strings.HasSuffix(in.sparkNote.text.Text, "50 samples") {
		t.Errorf("sparkline: %d segments, note %q", len(spark.trace), in.sparkNote.text.Text)
	}
	in.kinds.Select(int(bench.Uncached))
	if want := fmt.Sprintf("median %.1f", cf.Uncached.Median); !strings.HasPrefix(in.sparkNote.text.Text, want) {
		t.Errorf("after choosing uncached: note %q, want %q…", in.sparkNote.text.Text, want)
	}
	if in.nx.pill.label != "Not tested" || in.sec.pill.label != "Off" || in.conn.root.Visible() {
		t.Errorf("checks: %q, %q, connection shown %v", in.nx.pill.label, in.sec.pill.label, in.conn.root.Visible())
	}

	// Copying the address gives brief feedback, ended by the next resolver.
	test.Tap(in.copyBtn)
	if got := fyne.CurrentApp().Clipboard().Content(); got != "1.1.1.1" || in.copyBtn.Text != "Copied" {
		t.Errorf("after Copy: clipboard %q, button %q", got, in.copyBtn.Text)
	}
	in.show(v, "192.168.1.1")
	if in.copyBtn.Text != "Copy" || in.copyTimer != nil {
		t.Errorf("Copy feedback outlived its resolver: %q", in.copyBtn.Text)
	}
	if in.callout.Visible() || !in.system.Visible() {
		t.Errorf("baseline: callout shown %v, Your DNS shown %v", in.callout.Visible(), in.system.Visible())
	}

	in.show(v, "192.0.2.1")
	if in.rank.Visible() || in.cells[0][0].text.Text != "—" || in.sparkNote.text.Text != "no samples yet" {
		t.Errorf("unmeasured: rank shown %v, mean %q, note %q", in.rank.Visible(), in.cells[0][0].text.Text, in.sparkNote.text.Text)
	}
	in.show(nil, "")
	if in.content.Visible() || !in.empty.Visible() {
		t.Error("with nothing to inspect, the placeholder should show")
	}
}

func TestBaselineDeltaAndVerdict(t *testing.T) {
	v := newView(sampleDoc(), false)
	d, ok := v.deltaVsBaseline(v.row("1.1.1.1"))
	if !ok || !d.faster || d.slower || d.ms >= 0 || d.p >= 0.05 {
		t.Errorf("Cloudflare vs baseline = %+v, %v", d, ok)
	}
	d, ok = v.deltaVsBaseline(v.row("https://dns.quad9.net/dns-query"))
	if !ok || d.faster || !d.slower || d.ms <= 0 {
		t.Errorf("Quad9 vs baseline = %+v, %v", d, ok)
	}
	for _, key := range []string{"192.168.1.1", "192.0.2.1"} {
		if _, ok := v.deltaVsBaseline(v.row(key)); ok {
			t.Errorf("%s has a delta", key)
		}
	}
	text, sev := v.verdictSummary()
	if !strings.HasPrefix(text, "Cloudflare is ") || sev != analysis.Warn {
		t.Errorf("verdict = %q, %v", text, sev)
	}

	doc := sampleDoc()
	doc.Result.Results[0].Resolver.System = false
	doc = report.NewDocument("test", doc.Result)
	if text, sev := newView(doc, false).verdictSummary(); !strings.HasPrefix(text, "Fastest: Cloudflare") || sev != analysis.Info {
		t.Errorf("verdict without a baseline = %q, %v", text, sev)
	}
	doc.Result.Interrupted = true
	if text, _ := newView(doc, false).verdictSummary(); !strings.HasPrefix(text, "Partial run · ") {
		t.Errorf("verdict of a partial run = %q", text)
	}

	for in, want := range map[float64]string{-1.234: "−1.2 ms", 2.06: "+2.1 ms", 0.01: "±0.0 ms"} {
		if got := deltaText(in); got != want {
			t.Errorf("deltaText(%v) = %q, want %q", in, got, want)
		}
	}
	if got := pRelation(0.00001); got != "< 0.0001" {
		t.Errorf("pRelation(0.00001) = %q", got)
	}
	if got := pRelation(0.5); got != "= 0.5000" {
		t.Errorf("pRelation(0.5) = %q", got)
	}
}

func TestBenchmarkView(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	b := newBenchmarkView(func() {})
	w := test.NewTempWindow(t, b.root)
	w.Resize(fyne.NewSize(1100, 700))
	if b.toolbar.Visible() || b.side.Visible() || !b.empty.root.Visible() {
		t.Error("before any run, only the empty state should show")
	}
	v := newView(sampleDoc(), false)
	b.set(v)
	if b.selected != "192.168.1.1" || b.inspector.row.key != b.selected || b.chart.selKey != b.selected {
		t.Errorf("the user's own resolver should be inspected first, not %q", b.selected)
	}

	// The filter narrows the chart and the table without renumbering.
	b.search.SetText("QUAD")
	if rows := b.chart.data.rows; len(rows) != 1 || rows[0].title != "Quad9" || rows[0].rank != 4 {
		t.Errorf("filtered chart = %+v", rows)
	}
	b.modes.Select(subTable)
	if len(b.table.rows) != 1 {
		t.Errorf("filtered table has %d rows", len(b.table.rows))
	}
	b.search.SetText("")
	if len(b.table.rows) != 5 {
		t.Errorf("unfiltered table has %d rows", len(b.table.rows))
	}

	// Selecting in the table inspects that resolver and selects it in the
	// chart.
	b.table.selectRow(1)
	key := b.table.rows[1].key
	if b.selected != key || b.inspector.row.key != key {
		t.Errorf("after selecting %s in the table: selected %q", key, b.selected)
	}
	b.modes.Select(subChart)
	if b.chart.body.sel < 0 || b.chart.data.rows[b.chart.body.sel].key != key {
		t.Errorf("chart selection %d does not follow the table", b.chart.body.sel)
	}

	b.inspectBtn.OnTapped()
	if b.side.Visible() {
		t.Error("the inspector should hide")
	}
	b.inspectBtn.OnTapped()
	b.modes.Select(subFindings)
	if b.side.Visible() || !b.findingsPane.Visible() || b.chartPane.Visible() {
		t.Error("findings should fill the workspace")
	}
}

func TestNavigation(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	u := newUI(a, "test", nil, nil)
	if u.page != pageBenchmark || !u.rail.nav[pageBenchmark].active || u.rail.status.text.Text == "" {
		t.Fatalf("start: page %d", u.page)
	}
	if got := u.rail.nav[pageResolvers].count; got != fmt.Sprint(len(u.catalog.selected())) {
		t.Errorf("resolvers badge = %q, want %d", got, len(u.catalog.selected()))
	}
	if !strings.HasPrefix(u.bench.headline.Text, "Ready to benchmark · ") {
		t.Errorf("headline = %q", u.bench.headline.Text)
	}
	test.Tap(u.rail.nav[pageHistory])
	if u.page != pageHistory || !u.pages[pageHistory].Visible() || u.pages[pageBenchmark].Visible() ||
		!u.rail.nav[pageHistory].active || u.rail.nav[pageBenchmark].active {
		t.Errorf("after tapping History: page %d", u.page)
	}
}

// objectsOf lists the objects of type T drawn under o, through the
// widgets' own renderers.
func objectsOf[T fyne.CanvasObject](o fyne.CanvasObject) []T {
	var out []T
	var walk func(fyne.CanvasObject)
	walk = func(o fyne.CanvasObject) {
		if v, ok := o.(T); ok {
			out = append(out, v)
		}
		switch x := o.(type) {
		case *fyne.Container:
			for _, c := range x.Objects {
				walk(c)
			}
		case fyne.Widget:
			for _, c := range test.WidgetRenderer(x).Objects() {
				walk(c)
			}
		}
	}
	walk(o)
	return out
}

func TestShortcuts(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	u := newUI(a, "test", nil, nil)
	if len(u.shortcuts) != 4 {
		t.Fatalf("%d shortcuts bound, want 4", len(u.shortcuts))
	}
	// The test canvas does not pass shortcuts on to the canvas that holds
	// them, so press them on the handler every shortcut is bound to, as the
	// desktop driver does.
	press := func(k fyne.KeyName) {
		u.handleShortcut(&desktop.CustomShortcut{KeyName: k, Modifier: fyne.KeyModifierShortcutDefault})
	}
	for _, s := range []struct {
		key  fyne.KeyName
		page int
	}{{fyne.Key2, pageResolvers}, {fyne.Key3, pageHistory}, {fyne.Key1, pageBenchmark}} {
		press(s.key)
		if u.page != s.page || !u.pages[s.page].Visible() || !u.rail.nav[s.page].active {
			t.Errorf("after %s: page %d, want %d", s.key, u.page, s.page)
		}
	}

	// With nothing selected, the run shortcut says so and shows where to
	// choose resolvers, rather than starting a run.
	u.resolvers.setAll(false)
	press(fyne.KeyR)
	if u.cancel != nil || u.page != pageResolvers || u.win.Canvas().Overlays().Top() == nil {
		t.Errorf("run with nothing selected: running %v, page %d, dialog shown %v",
			u.cancel != nil, u.page, u.win.Canvas().Overlays().Top() != nil)
	}
}

func TestSegmentedKeyboard(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	p := palettes[theme.VariantLight]
	var got []int
	s := newSegmented([]string{"Chart", "Table", "Findings"}, func(i int) { got = append(got, i) })
	w := test.NewTempWindow(t, s)
	track := test.WidgetRenderer(s).(*segmentedRenderer).track

	w.Canvas().Focus(s)
	if !s.focused || track.StrokeColor != p[theme.ColorNameFocus] {
		t.Errorf("focused: %v, stroke %v", s.focused, track.StrokeColor)
	}
	for _, k := range []fyne.KeyName{fyne.KeyRight, fyne.KeyRight, fyne.KeyRight, fyne.KeyLeft, fyne.KeyEnd, fyne.KeyHome, fyne.KeyLeft, fyne.KeyTab} {
		w.Canvas().Focused().TypedKey(&fyne.KeyEvent{Name: k})
	}
	if want := []int{1, 2, 1, 2, 0}; !slices.Equal(got, want) {
		t.Errorf("choices = %v, want %v", got, want)
	}
	w.Canvas().Unfocus()
	if s.focused || track.StrokeColor != p[colorBorder] {
		t.Errorf("unfocused: %v, stroke %v", s.focused, track.StrokeColor)
	}
}

func TestTableSelection(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	p := palettes[theme.VariantLight]
	tv := newTableView()
	var picked []string
	tv.onSelect = func(key string) { picked = append(picked, key) }
	w := test.NewTempWindow(t, tv.root)
	w.Resize(fyne.NewSize(1500, 400))
	v := newView(sampleDoc(), false)
	tv.set(v, "")

	// cells finds the drawn cells of row i (-1 for the header), by column.
	cells := func(i int) map[int]*tableCell {
		out := make(map[int]*tableCell)
		for _, c := range objectsOf[*tableCell](tv.root) {
			if c.row == i && c.Visible() {
				out[c.col] = c
			}
		}
		return out
	}
	render := func(c *tableCell) *tableCellRenderer { return test.WidgetRenderer(c).(*tableCellRenderer) }
	sys := tv.indexOf("192.168.1.1")
	pick := 1
	if pick == sys {
		pick = 2
	}
	if n := len(cells(pick)); n != len(columns) {
		t.Fatalf("row %d draws %d cells, want %d", pick, n, len(columns))
	}

	// Clicking any cell selects, and highlights, the whole row.
	test.Tap(cells(pick)[colIndex(t, "Median")])
	if tv.selected != tv.rows[pick].key || !slices.Equal(picked, []string{tv.rows[pick].key}) || !tv.focused {
		t.Fatalf("after clicking row %d: selected %q, picked %v, focused %v", pick, tv.selected, picked, tv.focused)
	}
	for col, c := range cells(pick) {
		r := render(c)
		if r.bg.FillColor != p[theme.ColorNameSelection] || r.accent.Visible() != (col == 0) || !r.top.Visible() {
			t.Errorf("selected row, column %d: bg %v, accent %v, focus frame %v", col, r.bg.FillColor, r.accent.Visible(), r.top.Visible())
		}
	}
	for col, c := range cells(sys) {
		if r := render(c); r.bg.FillColor != p[colorHighlight] {
			t.Errorf("Your DNS, column %d: bg %v", col, r.bg.FillColor)
		}
	}
	tv.setHover(0)
	if r := render(cells(0)[3]); r.bg.FillColor != p[colorHover] {
		t.Errorf("hovered row: bg %v", r.bg.FillColor)
	}
	tv.setHover(-1)

	// The arrow keys move the selection, telling the inspector.
	key := func(k fyne.KeyName) { w.Canvas().Focused().TypedKey(&fyne.KeyEvent{Name: k}) }
	key(fyne.KeyDown)
	if tv.selected != tv.rows[pick+1].key || picked[len(picked)-1] != tv.rows[pick+1].key {
		t.Errorf("after Down: selected %q", tv.selected)
	}
	key(fyne.KeyEnd)
	if tv.selected != tv.rows[len(tv.rows)-1].key {
		t.Errorf("after End: selected %q", tv.selected)
	}
	key(fyne.KeyHome)
	n := len(picked)
	key(fyne.KeyUp)
	if tv.selected != tv.rows[0].key || len(picked) != n {
		t.Errorf("Up from the top: selected %q, %d more picks", tv.selected, len(picked)-n)
	}
	w.Canvas().Unfocus()
	if r := render(cells(0)[0]); tv.focused || r.top.Visible() || !r.accent.Visible() {
		t.Errorf("unfocused: focus frame %v, accent %v", r.top.Visible(), r.accent.Visible())
	}

	// Clicking a heading sorts by it, unmeasured rows last either way.
	dot := colIndex(t, ".com ms")
	test.Tap(cells(-1)[dot])
	head := render(cells(-1)[dot]).text.Text
	if tv.sortCol != dot || tv.desc || !strings.HasPrefix(head, "↑ ") || tv.rows[len(tv.rows)-1].rank != 0 {
		t.Errorf("after clicking .com ms: column %d, desc %v, heading %q", tv.sortCol, tv.desc, head)
	}
	test.Tap(cells(-1)[dot])
	if !tv.desc || tv.rows[0].title != "Quad9" || tv.rows[len(tv.rows)-1].rank != 0 {
		t.Errorf("descending: %s first, %s last", tv.rows[0].title, tv.rows[len(tv.rows)-1].title)
	}

	// The filter keeps the selection's highlight on its row.
	tv.set(v, "cloudflare")
	if len(tv.rows) != 1 || tv.rows[0].title != "Cloudflare" {
		t.Fatalf("filtered rows = %d", len(tv.rows))
	}
	if r := render(cells(0)[1]); r.bg.FillColor != p[theme.ColorNameSelection] || r.text.Text != "Cloudflare" {
		t.Errorf("filtered: %q with bg %v", r.text.Text, r.bg.FillColor)
	}
}

func TestFindingsView(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	f := newFindingsView()
	w := test.NewTempWindow(t, f.root)
	w.Resize(fyne.NewSize(1000, 1200))

	captions := func() string {
		var s []string
		for _, c := range objectsOf[*secondaryText](f.content) {
			s = append(s, c.String())
		}
		return strings.Join(s, "\n")
	}
	f.set(nil)
	if !strings.Contains(captions(), "Run a benchmark") {
		t.Errorf("before a run: %q", captions())
	}
	doc := richDoc(false)
	f.set(newView(doc, true))
	if !strings.Contains(captions(), "when the run finishes") {
		t.Errorf("live: %q", captions())
	}

	v := newView(doc, false)
	f.set(v)
	var pills []string
	for _, p := range objectsOf[*pillBadge](f.content) {
		pills = append(pills, p.label)
	}
	var want []string
	for _, fd := range doc.Analysis.Findings {
		want = append(want, severityLabel(fd.Severity))
	}
	if len(want) == 0 || !slices.Equal(pills, want) {
		t.Errorf("finding pills = %v, want %v", pills, want)
	}
	if !strings.Contains(captions(), "Run of ") || !strings.Contains(captions(), "DNSSEC on") {
		t.Errorf("metadata missing: %q", captions())
	}

	// Each resolver faster than the user's own has a Copy button for its
	// address; copying says so until another is copied or the run changes.
	var copies []*widget.Button
	for _, b := range objectsOf[*widget.Button](f.content) {
		if b.Text == "Copy" {
			copies = append(copies, b)
		}
	}
	faster := doc.Analysis.Faster
	if len(faster) < 2 || len(copies) != len(faster) {
		t.Fatalf("%d Copy buttons for %d faster resolvers", len(copies), len(faster))
	}
	clip := fyne.CurrentApp().Clipboard()
	test.Tap(copies[0])
	if got := clip.Content(); got != v.rowAt(faster[0].Index).key || copies[0].Text != "Copied" {
		t.Errorf("first Copy: clipboard %q, button %q", got, copies[0].Text)
	}
	test.Tap(copies[1])
	if got := clip.Content(); got != v.rowAt(faster[1].Index).key || copies[0].Text != "Copy" || copies[1].Text != "Copied" {
		t.Errorf("second Copy: clipboard %q, buttons %q, %q", got, copies[0].Text, copies[1].Text)
	}
	f.set(v)
	if f.copied != nil || f.timer != nil || copies[1].Text != "Copy" {
		t.Errorf("the Copied feedback outlived the report: %q", copies[1].Text)
	}
}

// TestCloseStopsCopyFeedback checks closing the window ends the Copied
// feedback in the inspector and the findings, stopping their timers well
// before they are due, and stops the empty state's spinner, so nothing
// fires on a closed window.
func TestCloseStopsCopyFeedback(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	dir, err := history.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := history.Save(dir, richDoc(false)); err != nil {
		t.Fatal(err)
	}
	u := newUI(a, "test", nil, nil)
	b := u.bench
	if b.v == nil || b.v.live {
		t.Fatal("the saved run should be on show")
	}

	test.Tap(b.inspector.copyBtn)
	b.setMode(subFindings)
	var copyBtn *widget.Button
	for _, btn := range objectsOf[*widget.Button](b.findings.content) {
		if btn.Text == "Copy" {
			copyBtn = btn
			break
		}
	}
	if copyBtn == nil {
		t.Fatal("no Copy button in the findings")
	}
	test.Tap(copyBtn)
	b.empty.set(newView(report.NewDocument("test", &bench.Result{Started: time.Now()}), true))
	inTimer, findingsTimer := b.inspector.copyTimer, b.findings.timer
	if inTimer == nil || findingsTimer == nil || b.inspector.copyBtn.Text != "Copied" || copyBtn.Text != "Copied" || !b.empty.spinning {
		t.Fatalf("before closing: inspector %q, findings %q, spinning %v",
			b.inspector.copyBtn.Text, copyBtn.Text, b.empty.spinning)
	}

	u.win.Close()
	if !b.inspector.closed || b.inspector.copyTimer != nil || b.inspector.copyBtn.Text != "Copy" {
		t.Errorf("inspector after closing: closed %v, timer %v, button %q",
			b.inspector.closed, b.inspector.copyTimer != nil, b.inspector.copyBtn.Text)
	}
	if !b.findings.closed || b.findings.timer != nil || b.findings.copied != nil || copyBtn.Text != "Copy" {
		t.Errorf("findings after closing: closed %v, timer %v, button %q",
			b.findings.closed, b.findings.timer != nil, copyBtn.Text)
	}
	if b.empty.spinning {
		t.Error("the empty state still spins after the window closed")
	}
	// Stop reports whether it stopped a pending timer: these were stopped
	// on closing, long before they were due.
	if inTimer.Stop() || findingsTimer.Stop() {
		t.Error("a Copy timer was still pending after the window closed")
	}
}

func TestResolversView(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	a.Settings().SetTheme(newTheme(ModeLight))
	u := newUI(a, "test", nil, nil)
	u.showPage(pageResolvers)
	r, c := u.resolvers, u.catalog

	counts := make(map[resolver.Protocol]int)
	for _, res := range c.all() {
		counts[res.Protocol]++
	}
	var on resolver.Protocol
	for _, p := range resolver.AllProtocols {
		pill := r.protos[p]
		if pill.count != fmt.Sprint(counts[p]) || pill.on != c.protocols[p] {
			t.Errorf("%s pill: %q on %v, want %d on %v", p.Label(), pill.count, pill.on, counts[p], c.protocols[p])
		}
		if pill.on && counts[p] > 0 && on == "" {
			on = p
		}
	}
	if on == "" {
		t.Fatal("no protocol is on")
	}
	badge := func() string { return u.rail.nav[pageResolvers].count }
	sel := len(c.selected())
	if badge() != fmt.Sprint(sel) || r.selected.text.Text != fmt.Sprintf("%d/%d", sel, len(c.all())) {
		t.Errorf("selected %q, badge %q, want %d", r.selected.text.Text, badge(), sel)
	}

	// Switching a protocol off hides its resolvers and drops them from the
	// run; its count stays, so it can be switched back on knowingly.
	pill := r.protos[on]
	entries := len(r.entries)
	test.Tap(pill)
	if c.protocols[on] || pill.on || len(r.entries) != entries-counts[on] || pill.count != fmt.Sprint(counts[on]) {
		t.Errorf("after switching %s off: on %v, %d entries", on.Label(), c.protocols[on], len(r.entries))
	}
	if got := len(c.selected()); got >= sel || badge() != fmt.Sprint(got) {
		t.Errorf("after switching %s off: %d selected, badge %q", on.Label(), got, badge())
	}
	w := u.win
	w.Canvas().Focus(pill)
	w.Canvas().Focused().TypedKey(&fyne.KeyEvent{Name: fyne.KeySpace})
	if !c.protocols[on] || len(r.entries) != entries || len(c.selected()) != sel {
		t.Errorf("Space did not switch %s back on", on.Label())
	}

	// Clicking a row switches the resolver.
	var first *resolverItem
	for _, it := range objectsOf[*resolverItem](r.root) {
		if it.Visible() && it.res.Spec() == r.entries[0].Spec() {
			first = it
		}
	}
	if first == nil {
		t.Fatal("the first resolver is not drawn")
	}
	test.Tap(first)
	if spec := r.entries[0].Spec(); !c.disabled[spec] || len(c.selected()) != sel-1 || first.check.Checked {
		t.Errorf("clicking %s did not deselect it", spec)
	}
	test.Tap(first)

	// With every protocol off, the list says why it is empty.
	for _, p := range resolver.AllProtocols {
		if c.protocols[p] {
			test.Tap(r.protos[p])
		}
	}
	if len(r.entries) != 0 || !r.none.Visible() || !strings.HasPrefix(r.none.String(), "Every protocol") || badge() != "0" {
		t.Errorf("all off: %d entries, note %q, badge %q", len(r.entries), r.none.String(), badge())
	}
}

func TestHistoryLoadedAndDeltas(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	a.Settings().SetTheme(newTheme(ModeLight))
	p := palettes[theme.VariantLight]
	dir, err := history.Dir()
	if err != nil {
		t.Fatal(err)
	}
	early, err := history.Save(dir, richDoc(true))
	if err != nil {
		t.Fatal(err)
	}
	late, err := history.Save(dir, richDoc(false))
	if err != nil {
		t.Fatal(err)
	}
	u := newUI(a, "test", nil, nil)
	h := u.history
	if h.loaded != late || u.current == nil || u.current.doc.Result.Started != h.entries[0].Started {
		t.Fatalf("at start: loaded %q, want the newest run", h.loaded)
	}
	if got := u.rail.nav[pageHistory].count; got != "2" {
		t.Errorf("history badge = %q", got)
	}
	u.showPage(pageHistory)

	// runs finds the drawn saved runs, by path.
	runs := func() map[string]*runItemRenderer {
		out := make(map[string]*runItemRenderer)
		for _, it := range objectsOf[*runItem](h.root) {
			if it.Visible() && it.id >= 0 && it.id < len(h.entries) {
				out[h.entries[it.id].Path] = test.WidgetRenderer(it).(*runItemRenderer)
			}
		}
		return out
	}
	check := func(loaded string) {
		t.Helper()
		rs := runs()
		if len(rs) != 2 {
			t.Fatalf("%d runs drawn, want 2", len(rs))
		}
		for path, r := range rs {
			on := path == loaded
			if r.accent.Visible() != on || r.pillText.Visible() != on || r.title.TextStyle.Bold != on {
				t.Errorf("%s: marked %v, want %v", filepath.Base(path), r.accent.Visible(), on)
			}
			if r.measured.Text != "9/10 measured" {
				t.Errorf("%s: %q", filepath.Base(path), r.measured.Text)
			}
		}
		if got := rs[late].best.Text; !strings.HasSuffix(got, " ms · Cloudflare") {
			t.Errorf("fastest in the newest run = %q", got)
		}
	}
	check(late)

	// Loading the earlier run moves the mark and shows it in Benchmark.
	h.selectRun(slices.IndexFunc(h.entries, func(e history.Entry) bool { return e.Path == early }))
	if r := runs()[early]; r.bg.FillColor != p[theme.ColorNameSelection] {
		t.Errorf("selected run: bg %v", r.bg.FillColor)
	}
	test.Tap(h.open)
	if h.loaded != early || u.page != pageBenchmark || !u.current.doc.Result.Started.Equal(richDoc(true).Result.Started) {
		t.Errorf("after Load run: loaded %q, page %d", h.loaded, u.page)
	}
	u.showPage(pageHistory)
	check(early)
	h.setLoaded("") // as a new run starts
	check("")

	// The newer run is B by default; each resolver's verdict is toned.
	if h.selB.Selected != h.labels[0] || h.selA.Selected != h.labels[1] {
		t.Fatalf("pickers: A %q, B %q", h.selA.Selected, h.selB.Selected)
	}
	verdicts := make(map[string]string)
	for _, d := range h.deltas {
		v, _ := deltaVerdict(d)
		verdicts[d.Spec] = v
	}
	for spec, want := range map[string]string{
		"192.168.1.1":                "Faster", // 30% slower in the earlier run
		"quic://dns.adguard-dns.com": "Only in run B",
		"9.9.9.9":                    "Only in run A",
	} {
		if verdicts[spec] != want {
			t.Errorf("%s: %q, want %q", spec, verdicts[spec], want)
		}
	}
	if h.matched.text.Text == "—" || !strings.Contains(h.changed.text.Text, " faster · ") || !strings.HasPrefix(h.summary.String(), "Mean cached lookups") {
		t.Errorf("comparison figures: %q, %q, %q", h.matched.text.Text, h.changed.text.Text, h.summary.String())
	}
	drawn := 0
	for _, it := range objectsOf[*deltaItem](h.root) {
		if !it.Visible() || it.id < 0 || it.id >= len(h.deltas) {
			continue
		}
		drawn++
		d := h.deltas[it.id]
		r := test.WidgetRenderer(it).(*deltaItemRenderer)
		verdict, tn := deltaVerdict(d)
		want := p[colorTextMuted]
		if tn != toneNeutral {
			want = p[tn.color()]
		}
		if r.cells[5].Text != verdict || r.cells[5].Color != want || r.cells[4].Color != want {
			t.Errorf("%s: verdict %q in %v, want %q in %v", d.Spec, r.cells[5].Text, r.cells[5].Color, verdict, want)
		}
		if d.Spec == "192.168.1.1" && !strings.HasPrefix(r.cells[4].Text, "−") {
			t.Errorf("%s: change %q", d.Spec, r.cells[4].Text)
		}
	}
	if drawn < len(h.deltas)/2 {
		t.Errorf("%d of %d comparison rows drawn", drawn, len(h.deltas))
	}

	a1, b1, change := deltaNumbers(analysis.Delta{InA: true, InB: true, A: 12.34, B: 10.01, Change: -2.33})
	if a1 != "12.3" || b1 != "10.0" || change != "−2.3" {
		t.Errorf("deltaNumbers = %q, %q, %q", a1, b1, change)
	}
	if _, _, change := deltaNumbers(analysis.Delta{InA: true}); change != "—" {
		t.Errorf("change of a resolver in one run = %q", change)
	}
}

func TestSettingsAppearance(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	a.Preferences().SetString(prefTheme, string(ModeLight))
	u := newUI(a, "test", nil, nil)
	u.applyTheme()
	mode := func() ThemeMode { return a.Settings().Theme().(*appTheme).mode }

	open := func() (*segmented, map[string]*widget.Button) {
		u.showSettings()
		top := u.win.Canvas().Overlays().Top()
		segs := objectsOf[*segmented](top)
		buttons := make(map[string]*widget.Button)
		for _, b := range objectsOf[*widget.Button](top) {
			buttons[b.Text] = b
		}
		if len(segs) != 1 || buttons["Save"] == nil || buttons["Cancel"] == nil {
			t.Fatalf("settings: %d appearance controls, buttons %v", len(segs), buttons)
		}
		return segs[0], buttons
	}

	// Choosing an appearance previews it; Cancel puts the saved one back.
	seg, buttons := open()
	if seg.selected != slices.Index(appearances, ModeLight) {
		t.Errorf("appearance shows %d, want Light", seg.selected)
	}
	seg.Select(slices.Index(appearances, ModeDark))
	if mode() != ModeDark {
		t.Errorf("preview: theme %q", mode())
	}
	test.Tap(buttons["Cancel"])
	if mode() != ModeLight || a.Preferences().String(prefTheme) != string(ModeLight) {
		t.Errorf("after Cancel: theme %q, saved %q", mode(), a.Preferences().String(prefTheme))
	}

	// Save keeps it.
	seg, buttons = open()
	seg.Select(slices.Index(appearances, ModeDark))
	test.Tap(buttons["Save"])
	if mode() != ModeDark || a.Preferences().String(prefTheme) != string(ModeDark) {
		t.Errorf("after Save: theme %q, saved %q", mode(), a.Preferences().String(prefTheme))
	}
}

// TestThemeSwitchWorkspaces checks that what each workspace draws restyles
// in place when the appearance changes.
func TestThemeSwitchWorkspaces(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	a.Preferences().SetString(prefTheme, string(ModeLight))
	dir, err := history.Dir()
	if err != nil {
		t.Fatal(err)
	}
	for _, earlier := range []bool{true, false} {
		if _, err := history.Save(dir, richDoc(earlier)); err != nil {
			t.Fatal(err)
		}
	}
	u := newUI(a, "test", nil, nil)
	u.applyTheme()
	b := u.bench

	type probe struct {
		got  func() color.Color
		want func(p map[fyne.ThemeColorName]color.Color) color.Color
	}
	named := func(n fyne.ThemeColorName) func(map[fyne.ThemeColorName]color.Color) color.Color {
		return func(p map[fyne.ThemeColorName]color.Color) color.Color { return p[n] }
	}
	cellAt := func(row, col int) *tableCellRenderer {
		for _, c := range objectsOf[*tableCell](b.table.root) {
			if c.Visible() && c.row == row && c.col == col {
				return test.WidgetRenderer(c).(*tableCellRenderer)
			}
		}
		t.Fatalf("no table cell %d,%d", row, col)
		return nil
	}
	views := []struct {
		name   string
		show   func()
		probes map[string]probe
	}{
		{"table", func() {
			u.showPage(pageBenchmark)
			b.modes.Select(subTable)
			b.table.selectRow(0)
		}, map[string]probe{
			"selected cell": {func() color.Color { return cellAt(0, 1).bg.FillColor }, named(theme.ColorNameSelection)},
			"cell text":     {func() color.Color { return cellAt(0, 1).text.Color }, named(theme.ColorNameForeground)},
			"heading":       {func() color.Color { return cellAt(-1, 1).text.Color }, named(colorTextMuted)},
		}},
		{"findings", func() { b.modes.Select(subFindings) }, map[string]probe{
			"accent bar": {func() color.Color {
				for _, r := range objectsOf[*themedRect](b.findings.content) {
					if r.min.Width == accentW {
						return r.rect.FillColor
					}
				}
				return nil
			}, func(p map[fyne.ThemeColorName]color.Color) color.Color {
				return p[severityTone(u.current.doc.Analysis.Findings[0].Severity).color()]
			}},
		}},
		{"resolvers", func() { u.showPage(pageResolvers) }, map[string]probe{
			"row title": {func() color.Color {
				return test.WidgetRenderer(objectsOf[*resolverItem](u.resolvers.root)[0]).(*resolverItemRenderer).title.Color
			}, named(theme.ColorNameForeground)},
			"protocol pill": {func() color.Color {
				for _, p := range u.resolvers.protos {
					if p.on {
						return test.WidgetRenderer(p).(*togglePillRenderer).bg.FillColor
					}
				}
				return nil
			}, func(p map[fyne.ThemeColorName]color.Color) color.Color {
				return withAlpha(p[theme.ColorNamePrimary], 0x24)
			}},
		}},
		{"history", func() { u.showPage(pageHistory) }, map[string]probe{
			"loaded run accent": {func() color.Color {
				for _, it := range objectsOf[*runItem](u.history.root) {
					if r := test.WidgetRenderer(it).(*runItemRenderer); it.Visible() && r.accent.Visible() {
						return r.accent.FillColor
					}
				}
				return nil
			}, named(theme.ColorNamePrimary)},
			"comparison row": {func() color.Color {
				for _, it := range objectsOf[*deltaItem](u.history.root) {
					if it.Visible() && it.id == 0 {
						return test.WidgetRenderer(it).(*deltaItemRenderer).cells[0].Color
					}
				}
				return nil
			}, named(theme.ColorNameForeground)},
		}},
	}
	for _, v := range views {
		v.show()
		for _, variant := range []fyne.ThemeVariant{theme.VariantLight, theme.VariantDark, theme.VariantLight} {
			mode := ModeLight
			if variant == theme.VariantDark {
				mode = ModeDark
			}
			a.Settings().SetTheme(newTheme(mode))
			p := palettes[variant]
			for name, pr := range v.probes {
				if got, want := pr.got(), pr.want(p); got != want {
					t.Errorf("%s %s in %s = %v, want %v", v.name, name, mode, got, want)
				}
			}
		}
	}
}
