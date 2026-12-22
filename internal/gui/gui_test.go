package gui

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/storage"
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

// pressKey presses key k on canvas c as Fyne's desktop driver does: the
// focused object gets it, or with nothing focused, the canvas's key
// handler.
func pressKey(c fyne.Canvas, k fyne.KeyName) {
	e := &fyne.KeyEvent{Name: k}
	if f := c.Focused(); f != nil {
		f.TypedKey(e)
	} else if h := c.OnTypedKey(); h != nil {
		h(e)
	}
}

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
	if got := dark.Color(theme.ColorNameBackground, theme.VariantLight); got != hex("#0B0C0E") {
		t.Errorf("dark theme background = %v", got)
	}
	light := newTheme(ModeLight)
	if got := light.Color(colorSeriesCached, theme.VariantDark); got != hex("#0D9488") {
		t.Errorf("light theme cached series = %v", got)
	}
	sys := newTheme(ModeSystem)
	if got := sys.Color(colorSurface, theme.VariantDark); got != hex("#0B0C0E") {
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
	for _, n := range []fyne.ThemeColorName{colorSurface, colorRail, colorPanel, colorInput, colorTrack, colorThumb,
		colorHover, colorBorder, colorBorderStrong, colorTextSecondary, colorTextMuted, colorGrid, colorAxis,
		colorHighlight, colorCTABg, colorCTAFg, colorCTAHover, colorPrimaryHover, colorDangerHover,
		colorGoodInk, colorWarnInk, colorBadInk, colorSeriesCached, colorSeriesUncached, colorSeriesDotCom} {
		if lightP[n] == nil {
			t.Errorf("palettes lack %s", n)
		}
	}
	// Ondra-inspired mint-teal primary accent, monochrome ink CTA, and
	// three distinct color-coded series for Cached, Uncached and .com.
	for v, want := range map[fyne.ThemeVariant][4]string{
		theme.VariantDark:  {"#2DD4BF", "#EDF0F5", "#A78BFA", "#F5A623"},
		theme.VariantLight: {"#0D9488", "#111318", "#7C3AED", "#D97706"},
	} {
		p := palettes[v]
		if p[theme.ColorNamePrimary] != hex(want[0]) || p[colorSeriesCached] != p[theme.ColorNamePrimary] ||
			p[colorCTABg] != hex(want[1]) || p[colorSeriesUncached] != hex(want[2]) || p[colorSeriesDotCom] != hex(want[3]) {
			t.Errorf("variant %d: accent %v, CTA %v, series %v/%v/%v", v,
				p[theme.ColorNamePrimary], p[colorCTABg], p[colorSeriesCached], p[colorSeriesUncached], p[colorSeriesDotCom])
		}
	}
}

func TestNiceTicks(t *testing.T) {
	for _, c := range []struct {
		max  float64
		n    int
		want string
	}{
		{37.5, 5, "0 10 20 30 40"},
		{512, 6, "0 100 200 300 400 500 600"},
		{3.2, 4, "0 1 2 3 4"},
		{0.9, 4, "0 0.25 0.5 0.75 1"},
		{0.3, 4, "0 0.1 0.2 0.3"},
		{0, 5, "0 0.2 0.4 0.6 0.8 1"},
	} {
		ticks, top := niceTicks(c.max, c.n)
		labels := make([]string, len(ticks))
		for i, v := range ticks {
			labels[i] = tickLabel(v)
		}
		if got := strings.Join(labels, " "); got != c.want || top != ticks[len(ticks)-1] {
			t.Errorf("niceTicks(%v, %d) = %s, up to %v; want %s", c.max, c.n, got, top, c.want)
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
	for spec, want := range map[string]string{
		"https://dns.quad9.net/dns-query": "dns.quad9.net/dns-query",
		"tls://one.one.one.one":           "one.one.one.one",
		"2606:4700:4700::1111":            "2606:4700:4700::1111",
		"192.0.2.1:5353":                  "192.0.2.1:5353",
	} {
		if got := displayAddress(spec); got != want {
			t.Errorf("displayAddress(%q) = %q, want %q", spec, got, want)
		}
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

// TestChartGeometry checks the chart of every kind: each row's means as a
// dot, a ring and a square on a span from the fastest to the slowest, the
// cached dot on top, and a dashed line down the rows at the user's own
// resolver, from a notch on the axis.
func TestChartGeometry(t *testing.T) {
	c, w, d := newChartWindow(t)
	light := palettes[theme.VariantLight]
	g := c.body.rend.geom
	if g.max < d.max() || g.ticks[len(g.ticks)-1] != g.max {
		t.Fatalf("scale %v does not cover the data maximum %v", g.max, d.max())
	}
	objs := c.body.rend.Objects()
	index := func(o fyne.CanvasObject) int { return slices.Index(objs, o) }
	for i, row := range d.rows {
		o := c.body.rend.rows[i]
		cy := float32(chartPadY+i*chartRowH) + chartRowH/2
		if !o.capsule.Hidden || !o.dot.Hidden || !o.median.Hidden || !o.ci.Hidden || !o.stub.Hidden {
			t.Errorf("row %d draws a distribution in the chart of every kind", i)
		}
		lo, hi := math.Inf(1), math.Inf(-1)
		for _, k := range bench.Kinds {
			m, tm := o.marks[k], row.t[k]
			if tm.N == 0 {
				if !m.Hidden {
					t.Errorf("row %d %v: unmeasured, but marked", i, k)
				}
				continue
			}
			lo, hi = math.Min(lo, tm.Mean), math.Max(hi, tm.Mean)
			center := m.Position().AddXY(m.Size().Width/2, m.Size().Height/2)
			if m.Hidden || math.Abs(float64(center.X-g.x(tm.Mean))) > 0.01 || center.Y != cy {
				t.Errorf("row %d %v: mark at %v, want %v, %v", i, k, center, g.x(tm.Mean), cy)
			}
			if index(m) < 0 || index(m) < index(o.spans[0]) || index(m) < index(o.wash) {
				t.Errorf("row %d %v: mark not drawn over wash and spans", i, k)
			}
		}
		if math.IsInf(lo, 1) {
			if o.spans[0].Visible() || o.wash.Visible() {
				t.Errorf("row %d: unmeasured, but spanned", i)
			}
			continue
		}
		if !o.wash.Visible() || o.wash.Position().X != g.plotX0 ||
			math.Abs(float64(o.wash.Size().Width-(g.x(row.t[bench.Cached].Mean)-g.plotX0))) > 0.01 ||
			o.wash.Image != gradient(withAlpha(light[colorSeriesCached], 0x04), withAlpha(light[colorSeriesCached], 0x1E)) {
			t.Errorf("row %d: wash %v %v", i, o.wash.Position(), o.wash.Size())
		}
		if !o.spans[0].Visible() || !o.spans[1].Visible() ||
			o.spans[0].Position().X != g.x(lo) ||
			math.Abs(float64(o.spans[1].Position().X+o.spans[1].Size().Width-g.x(hi))) > 0.01 ||
			o.spans[0].Size().Height != spanH || o.spans[0].Position().Y != cy-spanH/2 {
			t.Errorf("row %d: spans %v/%v, want %v to %v", i, o.spans[0].Position(), o.spans[1].Position(), g.x(lo), g.x(hi))
		}
		// The cached dot is drawn last, over the other marks.
		if index(o.marks[bench.Cached]) < index(o.marks[bench.Uncached]) || index(o.marks[bench.Uncached]) < index(o.marks[bench.DotCom]) {
			t.Errorf("row %d: marks drawn out of order", i)
		}
	}

	// Each kind has its own shape, so that the marks tell apart in
	// grayscale: a solid dot, a hollow ring and a small rounded square.
	o := c.body.rend.rows[0]
	sys := slices.IndexFunc(d.rows, func(r chartRow) bool { return r.system })
	for _, m := range []struct {
		k            bench.Kind
		size, radius float32
		stroke       float32
	}{
		{bench.Cached, markDot, markDot / 2, 0},
		{bench.Uncached, markRing, markRing / 2, ringStroke},
		{bench.DotCom, markSquare, 2, 0},
	} {
		r := o.marks[m.k]
		if r.Size() != fyne.NewSquareSize(m.size) || r.CornerRadius != m.radius || r.StrokeWidth != m.stroke {
			t.Errorf("%v mark: size %v, radius %v, stroke %v", m.k, r.Size(), r.CornerRadius, r.StrokeWidth)
		}
		series := light[seriesColor(m.k)]
		if (m.stroke == 0 && r.FillColor != series) || (m.stroke > 0 && r.StrokeColor != series) {
			t.Errorf("%v mark: fill %v, stroke %v, want %v", m.k, r.FillColor, r.StrokeColor, series)
		}
	}
	// The ring's hollow is the row's own background, so the span does not
	// run through it: plain, or the user's own resolver's highlight.
	if got := o.marks[bench.Uncached].FillColor; got != over(light[colorSurface], color.Transparent) {
		t.Errorf("ring hollow %v, want the surface", got)
	}
	if got, want := c.body.rend.rows[sys].marks[bench.Uncached].FillColor, over(light[colorSurface], light[colorHighlight]); got != want {
		t.Errorf("ring hollow on the highlighted row %v, want %v", got, want)
	}
	span := func(a uint8) image.Image {
		return gradient(withAlpha(light[colorSeriesCached], a), withAlpha(light[colorSeriesUncached], a))
	}
	if o.spans[0].Image != span(0x70) {
		t.Error("span 0 is not blended from the cached to the uncached color")
	}
	// The pointer strengthens a row's color-blended spans, and tints its ring's hollow.
	origin := fyne.CurrentApp().Driver().AbsolutePositionForObject(c.body)
	test.MoveMouse(w.Canvas(), origin.Add(fyne.NewPos(300, chartPadY+chartRowH/2)))
	if o.spans[0].Image != span(0xB8) || o.marks[bench.Uncached].FillColor != over(light[colorSurface], light[colorHover]) {
		t.Errorf("hovered: span strengthened %v, ring hollow %v", o.spans[0].Image == span(0xB8), o.marks[bench.Uncached].FillColor)
	}
	test.MoveMouse(w.Canvas(), fyne.NewPos(0, 0))
	if o.spans[0].Image != span(0x70) {
		t.Error("span 0 stays strengthened once the pointer leaves")
	}

	// Rows are divided by quiet rules.
	for i := range d.rows {
		r := c.body.rend.rows[i].rule
		if r.FillColor != light[colorGrid] || r.Size().Height != 1 || r.Position().Y != float32(chartPadY+(i+1)*chartRowH-1) {
			t.Errorf("row %d: rule %v at %v", i, r.FillColor, r.Position())
		}
	}

	// The user's own resolver's cached mean is marked down the chart by a
	// dashed line, over the rows' backgrounds and under their marks, and on
	// the axis by a notch.
	base := d.rows[sys].t[bench.Cached].Mean
	if d.baselineVal != base || !d.hasBaseline() {
		t.Fatalf("baseline %v, want %v", d.baselineVal, base)
	}
	x, ok := d.baselineX(&g)
	if !ok || math.Abs(float64(x+0.5-g.x(base))) > 0.5 || x != float32(math.Trunc(float64(x))) {
		t.Fatalf("baseline at %v, want a whole pixel by %v", x, g.x(base))
	}
	h := c.body.Size().Height
	dash := drawnDash(c)
	if dash == nil {
		t.Fatal("no dashed line")
	}
	if dash.Position() != fyne.NewPos(x, 0) || dash.Size() != fyne.NewSize(1, h) || dash.Image.Bounds().Dy() != int(math.Ceil(float64(h))) {
		t.Errorf("dashed line at %v, size %v, %d pixels, want down %v from %v", dash.Position(), dash.Size(), dash.Image.Bounds().Dy(), h, x)
	}
	ink := withAlpha(light[theme.ColorNamePrimary], 0x68)
	for y := range dash.Image.Bounds().Dy() {
		want := color.NRGBA{}
		if y%(dashLen+dashGap) < dashLen {
			want = ink
		}
		if got := dash.Image.At(0, y); got != want {
			t.Fatalf("dashed line at %d: %v, want %v", y, got, want)
		}
	}
	if i := index(dash); i < index(c.body.rend.rows[len(d.rows)-1].rule) || i > index(c.body.rend.rows[0].marks[bench.DotCom]) {
		t.Error("the dashed line is not between the rows' backgrounds and their marks")
	}
	ar := test.WidgetRenderer(c.axis).(*chartAxisRenderer)
	if !slices.Contains(ar.Objects(), fyne.CanvasObject(ar.notch)) || ar.notch.Position().X != x-1 || ar.notch.Size() != fyne.NewSize(notchW, notchH) ||
		ar.notch.Position().Y+notchH != chartAxisH-1 || ar.notch.FillColor != light[theme.ColorNamePrimary] {
		t.Errorf("axis notch at %v, size %v", ar.notch.Position(), ar.notch.Size())
	}
	for _, tick := range ar.ticks {
		if tick.Position().Y+tick.Size().Height > ar.notch.Position().Y+1 {
			t.Errorf("tick label %q runs into the notch", tick.Text)
		}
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

	// Every row reads as two lines across: the rank and the value on the
	// title's baseline, the delta on the protocol's line, and the Your DNS
	// pill centered on the title.
	drv := fyne.CurrentApp().Driver()
	_, titleBase := drv.RenderedTextSize("Ag", 13, fyne.TextStyle{}, nil)
	_, smallBase := drv.RenderedTextSize("Ag", 11, fyne.TextStyle{Monospace: true}, nil)
	for i := range d.rows {
		o := c.body.rend.rows[i]
		top := o.title.Position().Y
		if rb := o.rank.Position().Y + (o.rank.Size().Height-o.rank.MinSize().Height)/2 + smallBase; math.Abs(float64(rb-top-titleBase)) > 0.01 {
			t.Errorf("row %d: rank baseline %v, title baseline %v", i, rb, top+titleBase)
		}
		if o.value.Position().Y != top || o.delta.Position().Y != top+o.title.MinSize().Height || o.address.Position().Y != o.delta.Position().Y {
			t.Errorf("row %d: value at %v, delta at %v, title at %v, address at %v", i, o.value.Position().Y, o.delta.Position().Y, top, o.address.Position().Y)
		}
		if top != float32(math.Trunc(float64(top))) {
			t.Errorf("row %d: title at %v, not on a whole pixel", i, top)
		}
	}
	so := c.body.rend.rows[sys]
	if pc, tc := so.sysBg.Position().Y+so.sysBg.Size().Height/2, so.title.Position().Y+so.title.Size().Height/2; math.Abs(float64(pc-tc)) > 0.01 {
		t.Errorf("Your DNS pill centered at %v, title at %v", pc, tc)
	}

	// The delta is text, so it is drawn in its tone's text color, as the
	// table, findings and inspector draw savings: in the dark palette,
	// lighter than the tone's fill.
	fyne.CurrentApp().Settings().SetTheme(newTheme(ModeDark))
	c.body.Refresh()
	if got, want := c.body.rend.rows[0].delta.Color, palettes[theme.VariantDark][colorGoodInk]; got != want {
		t.Errorf("dark: delta color %v, want %v", got, want)
	}
	fyne.CurrentApp().Settings().SetTheme(newTheme(ModeLight))
	c.body.Refresh()
	// Under each title, the protocol and address in quiet text; the Your
	// DNS pill marks only the user's own resolver, whose title is its
	// address.
	for i, row := range d.rows {
		o := c.body.rend.rows[i]
		line := o.proto.Text + o.address.Text
		switch {
		case row.system:
			if line != "IPv4" || o.sysBg.Hidden {
				t.Errorf("system row: %q, pill shown %v", line, !o.sysBg.Hidden)
			}
		case row.title == "Quad9":
			if line != "DoH · dns.quad9.net/dns-query" || !o.sysBg.Hidden {
				t.Errorf("Quad9 row: %q", line)
			}
		case !o.sysBg.Hidden:
			t.Errorf("row %s shows the Your DNS pill", row.title)
		}
		if o.address.TextStyle != (fyne.TextStyle{Monospace: true}) || o.proto.TextStyle.Monospace {
			t.Errorf("row %d: only the address should be monospace", i)
		}
	}

	// Without a resolver of the user's own, there is no line.
	doc := sampleDoc()
	doc.Result.Results[0].Resolver.System = false
	nd := buildChartData(newView(report.NewDocument("test", doc.Result), false), bench.Cached, bench.Kinds, nil)
	c.SetData(nd)
	if nd.hasBaseline() || drawnDash(c) != nil || slices.Contains(ar.Objects(), fyne.CanvasObject(ar.notch)) {
		t.Errorf("no baseline: dashed line drawn %v, notch drawn %v", drawnDash(c) != nil, slices.Contains(ar.Objects(), fyne.CanvasObject(ar.notch)))
	}
}

// drawnDash is the dashed line at the user's own resolver, if the chart
// draws it.
func drawnDash(c *barChart) *canvas.Image {
	if d := c.body.rend.dash; slices.Contains(c.body.rend.Objects(), fyne.CanvasObject(d)) {
		return d
	}
	return nil
}

// TestChartSingleKind checks the distribution drawn for one lookup kind:
// a capsule from the fastest lookup to p95, the confidence interval's core
// bar, the mean's dot and a median tick, with no whiskers.
func TestChartSingleKind(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	light := palettes[theme.VariantLight]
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
	series := light[colorSeriesUncached]
	near := func(a, b float32) bool { return math.Abs(float64(a-b)) < 0.01 }
	for i, row := range d.rows {
		o := c.body.rend.rows[i]
		u := row.t[bench.Uncached]
		cy := float32(chartPadY+i*chartRowH) + chartRowH/2
		if u.N == 0 {
			if !o.capsule.Hidden || !o.dot.Hidden {
				t.Errorf("row %d: unmeasured, but drawn", i)
			}
			continue
		}
		if o.capsule.Hidden || o.dot.Hidden || o.median.Hidden || o.ci.Hidden || o.spans[0].Visible() || !o.stub.Hidden || !o.wash.Visible() {
			t.Fatalf("row %d: capsule %v, dot %v, median %v, ci %v, span %v, wash %v", i, !o.capsule.Hidden, !o.dot.Hidden, !o.median.Hidden, !o.ci.Hidden, o.spans[0].Visible(), o.wash.Visible())
		}
		for _, m := range o.marks {
			if !m.Hidden {
				t.Errorf("row %d: a mark of the chart of every kind", i)
			}
		}
		if cp, cs := o.capsule.Position(), o.capsule.Size(); cp.X != g.x(u.Min) || !near(cp.X+cs.Width, g.x(u.P95)) ||
			cs.Height != capsuleH || cp.Y != cy-capsuleH/2 || o.capsule.TopRightCornerRadius != capsuleH/2 ||
			o.capsule.FillColor != withAlpha(series, 0x22) {
			t.Errorf("row %d: capsule %v %v, want %v to %v", i, cp, cs, g.x(u.Min), g.x(u.P95))
		}
		if ci, lo := o.ci, g.x(u.Mean-u.CI95); !near(ci.Position().X, lo) || !near(ci.Position().X+ci.Size().Width, g.x(u.Mean+u.CI95)) ||
			ci.Size().Height != ciH || ci.FillColor != withAlpha(series, 0x99) {
			t.Errorf("row %d: CI bar %v %v", i, ci.Position(), ci.Size())
		}
		if c := o.dot.Position().AddXY(markDot/2, markDot/2); !near(c.X, g.x(u.Mean)) || c.Y != cy || o.dot.FillColor != series ||
			o.dot.Size() != fyne.NewSquareSize(markDot) {
			t.Errorf("row %d: mean dot at %v, want %v", i, c, g.x(u.Mean))
		}
		if m := o.median; !near(m.Position().X+medianW/2, g.x(u.Median)) || m.Size() != fyne.NewSize(medianW, medianH) ||
			m.FillColor != withAlpha(light[theme.ColorNameForeground], 0xCC) {
			t.Errorf("row %d: median tick at %v, want %v", i, m.Position().X+medianW/2, g.x(u.Median))
		}
		if got := o.value.Text; got != msText(u.Mean) {
			t.Errorf("row %d: value %q", i, got)
		}
		if i > 0 && d.rows[i-1].t[bench.Uncached].Mean > u.Mean {
			t.Errorf("rows not ranked by uncached time at %d", i)
		}
	}
	// The line at the user's own resolver follows the kind shown.
	if base := v.baseline().res.Uncached.Mean; d.baselineVal != base || drawnDash(c) == nil {
		t.Errorf("baseline %v, want the uncached mean %v", d.baselineVal, base)
	}
	// In the dark, the capsule's tint is stronger and the mean dot gets a soft halo.
	fyne.CurrentApp().Settings().SetTheme(newTheme(ModeDark))
	c.body.Refresh()
	if got := c.body.rend.rows[0].capsule.FillColor; got != withAlpha(palettes[theme.VariantDark][colorSeriesUncached], 0x26) {
		t.Errorf("dark capsule %v", got)
	}
	if c.body.rend.rows[0].dotHalo.Hidden {
		t.Error("dark mode should draw the glow halo behind the mean dot")
	}
}

// TestChartLongTail checks that a few slow resolvers do not squeeze the
// rest: the scale fits most rows, and the slow marks past it are cut off,
// a gap short of a stub at the end of the plot.
func TestChartLongTail(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	light := palettes[theme.VariantLight]
	d := chartData{kinds: bench.Kinds, valueKind: bench.Cached}
	for i := range 12 {
		mean := 10 + float64(i)*2
		t3 := [3]stats.Summary{{N: 50, Mean: mean}, {N: 50, Mean: mean * 1.5}, {N: 50, Mean: mean * 2}}
		switch i {
		case 10: // only .com past the scale
			t3[bench.DotCom].Mean = 300
		case 11: // all of it
			t3 = [3]stats.Summary{{N: 50, Mean: 300}, {N: 50, Mean: 450}, {N: 50, Mean: 600}}
		}
		d.rows = append(d.rows, chartRow{key: fmt.Sprint(i), rank: i + 1, title: fmt.Sprint(i), t: t3})
	}
	if !d.clips() || d.scale() > 100 {
		t.Fatalf("scale %v (data max %v) does not zoom to the bulk of the rows", d.scale(), d.max())
	}
	c := newBarChart(true)
	c.SetData(d)
	w := test.NewTempWindow(t, c)
	w.Resize(fyne.NewSize(900, 700))
	g := c.body.rend.geom
	stubAt := func(o *rowObjects) bool {
		return !o.stub.Hidden && o.stub.Position().X+o.stub.Size().Width == g.plotX1 && o.stub.Position().X == g.plotX1-stubW
	}
	fast, some, slow := c.body.rend.rows[0], c.body.rend.rows[10], c.body.rend.rows[11]
	if !fast.stub.Hidden || math.Abs(float64(fast.spans[1].Position().X+fast.spans[1].Size().Width-g.x(d.rows[0].t[bench.DotCom].Mean))) > 0.01 {
		t.Error("a row within the scale is drawn broken")
	}
	// Part of a row past the scale: its marks on the scale are drawn, and
	// its span runs on to the cut, a gap short of a stub in the color of
	// the fastest mark past it.
	if some.marks[bench.Cached].Hidden || some.marks[bench.Uncached].Hidden || !some.marks[bench.DotCom].Hidden ||
		!stubAt(some) || some.stub.FillColor != light[colorSeriesDotCom] {
		t.Errorf("partly past the scale: marks %v %v %v, stub %v", !some.marks[0].Hidden, !some.marks[1].Hidden, !some.marks[2].Hidden, !some.stub.Hidden)
	}
	if end := some.spans[1].Position().X + some.spans[1].Size().Width; end != g.cut() || g.plotX1-end != stubW+stubGap ||
		some.spans[0].Position().X != g.x(d.rows[10].t[bench.Cached].Mean) {
		t.Errorf("spans from %v to %v, want to the cut %v", some.spans[0].Position().X, end, g.cut())
	}
	// All of a row past the scale: no marks, a short lead-in to the cut,
	// and a stub in the cached color.
	for k, m := range slow.marks {
		if !m.Hidden {
			t.Errorf("%v mark past the scale is drawn", bench.Kind(k))
		}
	}
	if !stubAt(slow) || slow.stub.FillColor != light[colorSeriesCached] || !slow.spans[0].Visible() ||
		slow.spans[0].Position().X != g.cut()-stubLead || slow.spans[0].Size().Width != stubLead || slow.wash.Visible() {
		t.Errorf("wholly past the scale: stub %v %v, span %v %v", slow.stub.Position(), slow.stub.FillColor, slow.spans[0].Position(), slow.spans[0].Size())
	}

	// Full scale draws every mark, none broken.
	d.fullScale, d.scaled = true, false
	c.SetData(d)
	for i := range d.rows {
		o := c.body.rend.rows[i]
		if !o.stub.Hidden || o.marks[bench.DotCom].Hidden {
			t.Errorf("full scale: row %d still broken", i)
		}
	}

	// A single kind past the scale: the capsule cut square at the cut, and
	// the stub solid when the mean is past it too.
	one := chartData{kinds: []bench.Kind{bench.Cached}, valueKind: bench.Cached}
	for i := range 12 {
		m := 10 + float64(i)
		sum := stats.Summary{N: 50, Mean: m, Min: m - 2, Median: m, P95: m + 3, CI95: 0.5}
		switch i {
		case 10:
			sum.P95 = 400
		case 11:
			sum = stats.Summary{N: 50, Mean: 300, Min: 280, Median: 300, P95: 330, CI95: 2}
		}
		one.rows = append(one.rows, chartRow{key: fmt.Sprint(i), rank: i + 1, title: fmt.Sprint(i), t: [3]stats.Summary{sum}})
	}
	c.SetData(one)
	g = c.body.rend.geom
	tail, gone := c.body.rend.rows[10], c.body.rend.rows[11]
	tint := withAlpha(light[colorSeriesCached], 0x22)
	if !stubAt(tail) || tail.stub.FillColor != tint || tail.capsule.TopRightCornerRadius != 0 || tail.capsule.TopLeftCornerRadius != capsuleH/2 ||
		tail.capsule.Position().X+tail.capsule.Size().Width != g.cut() || tail.dot.Hidden {
		t.Errorf("tail past the scale: capsule %v %v, stub %v", tail.capsule.Position(), tail.capsule.Size(), tail.stub.FillColor)
	}
	if !stubAt(gone) || gone.stub.FillColor != light[colorSeriesCached] || !gone.dot.Hidden || !gone.ci.Hidden || !gone.median.Hidden ||
		gone.capsule.Position().X != g.cut()-stubLead {
		t.Errorf("mean past the scale: dot %v, stub %v, capsule %v", !gone.dot.Hidden, gone.stub.FillColor, gone.capsule.Position())
	}

	// A Min just inside the scale edge while P95 runs past it must not push
	// the cut capsule into the break gap or stub.
	edge := one
	edge.rows = slices.Clone(one.rows)
	edge.rows[10].t[0] = stats.Summary{N: 50, Min: g.max - 0.1, Mean: g.max + 5, Median: g.max + 5, P95: 400}
	edge.scaled = false
	c.SetData(edge)
	g = c.body.rend.geom
	nearEdge := c.body.rend.rows[10]
	if end := nearEdge.capsule.Position().X + nearEdge.capsule.Size().Width; end > g.cut()+0.01 {
		t.Errorf("edge-clamped capsule overflows cut: ends at %v, cut %v", end, g.cut())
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
	if o := c.body.rend.rows[2]; o.bg.FillColor != light[theme.ColorNameSelection] || o.bg.StrokeWidth != 1 ||
		o.bg.StrokeColor != light[theme.ColorNameFocus] {
		t.Errorf("selected, focused row: background %v, outline %v %v", o.bg.FillColor, o.bg.StrokeWidth, o.bg.StrokeColor)
	}

	c.body.TypedKey(&fyne.KeyEvent{Name: fyne.KeyDown})
	if c.body.sel != 3 || picked[len(picked)-1] != d.rows[3].key {
		t.Errorf("after Down: selected %d, picked %v", c.body.sel, picked)
	}
	c.body.TypedKey(&fyne.KeyEvent{Name: fyne.KeyHome})
	if o := c.body.rend.rows[3]; c.body.sel != 0 || o.bg.StrokeWidth != 0 || o.bg.FillColor == light[theme.ColorNameSelection] {
		t.Errorf("after Home: selected %d; row 3 still styled as selected", c.body.sel)
	}
	w.Canvas().Unfocus()
	if o := c.body.rend.rows[0]; o.bg.FillColor != light[theme.ColorNameSelection] || o.bg.StrokeWidth != 0 {
		t.Errorf("unfocused selection: background %v, outline %v", o.bg.FillColor, o.bg.StrokeWidth)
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

func TestDrawChart(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeDark))
	img := drawChart(newView(sampleDoc(), false))
	if w := img.Bounds().Dx(); w != 2*pngWidth {
		t.Errorf("width %d, want %d", w, 2*pngWidth)
	}
	if h := img.Bounds().Dy(); h < 2*(chartAxisH+4*chartRowH) {
		t.Errorf("height %d is too short for 4 rows", h)
	}
	// It draws the chart of every kind, its cached dots in the accent.
	accent := color.NRGBAModel.Convert(palettes[theme.VariantDark][theme.ColorNamePrimary]).(color.NRGBA)
	accented := 0
	for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
		for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
			if color.NRGBAModel.Convert(img.At(x, y)) == accent {
				accented++
			}
		}
	}
	if dots := 4 * (2 * markDot) * (2 * markDot) / 2; accented < dots {
		t.Errorf("%d pixels in the accent, want at least %d for the cached dots", accented, dots)
	}
}

// TestWriteFile checks an export is written, and that failing to is reported.
func TestWriteFile(t *testing.T) {
	isolate(t)
	u := newUI(test.NewTempApp(t), "test", systemDNS())
	path := filepath.Join(t.TempDir(), "report.txt")
	write := func(f func(io.Writer) error) (reported string) {
		t.Helper()
		wc, err := storage.Writer(storage.NewFileURI(path))
		if err != nil {
			t.Fatal(err)
		}
		u.writeFile(wc, f)
		u.writing.Wait()
		if o := u.win.Canvas().Overlays().Top(); o != nil {
			for _, l := range objectsOf[*widget.Label](o) {
				reported += l.Text
			}
		}
		return reported
	}
	reported := write(func(w io.Writer) error { _, err := io.WriteString(w, "a report"); return err })
	if b, err := os.ReadFile(path); reported != "" || string(b) != "a report" {
		t.Errorf("wrote %q (%v), reported %q", b, err, reported)
	}
	reported = write(func(io.Writer) error { return errors.New("the disk is full") })
	if !strings.Contains(reported, "report.txt: the disk is full") {
		t.Errorf("a failed export reported %q", reported)
	}
}

// systemDNS stands in for the OS's resolvers: it finds rs.
func systemDNS(rs ...resolver.Resolver) func() ([]resolver.Resolver, error) {
	return func() ([]resolver.Resolver, error) { return rs, nil }
}

// isolate points the history at a temporary directory. Functions handed
// to the UI goroutine and never run are dropped at the end of the test.
func isolate(t testing.TB) {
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

	u := newUI(a, "test", systemDNS())
	if got := len(u.catalog.selected()); got != 2 {
		t.Fatalf("%d resolvers selected, want 2", got)
	}
	done := make(chan struct{})
	u.onFinish = func() { close(done) }
	// A run started from the Table stays there, updating it live.
	u.showPage(pageTable)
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
	if u.page != pageTable || len(b.table.rows) != 2 || b.table.rows[0].title != "Fast" {
		t.Errorf("after a run from the Table: page %d, %d table rows", u.page, len(b.table.rows))
	}
	if b.yours.value != "—" || b.saving.value != "—" {
		t.Errorf("without the system's resolvers there is no baseline: %q, %q", b.yours.value, b.saving.value)
	}
	u.showPage(pageChart)
	if got := b.chart.data.rows; len(got) != 2 || got[0].title != "Fast" {
		t.Errorf("chart rows = %+v", got)
	}
	if got := b.fastest.value + " " + b.fastest.unit; got != msText(v.rows[0].res.Cached.Mean) {
		t.Errorf("fastest figure = %q", got)
	}
	if got := b.measured.value; got != "2/2" {
		t.Errorf("measured figure = %q", got)
	}
	if got := b.eyebrow.Text(); !strings.HasPrefix(got, "Completed · 5 rounds · ") {
		t.Errorf("status line = %q", got)
	}
	if b.inspector.row == nil || b.inspector.row.key != v.rows[0].key {
		t.Errorf("the inspector should show the fastest resolver when there is no baseline")
	}
	u.showPage(pageTable)
	if len(b.table.rows) != 2 {
		t.Errorf("table has %d rows", len(b.table.rows))
	}
	if len(u.history.entries) != 1 || u.header.tabs[pageHistory].count != "1" {
		t.Errorf("history has %d runs (count %q), want 1", len(u.history.entries), u.header.tabs[pageHistory].count)
	}
	if got := u.header.status.Text(); !strings.HasPrefix(got, "2/2 measured · ") {
		t.Errorf("header status = %q", got)
	}
	// The verdict strip already says so on the Table, so the header does
	// not; on History it does.
	if u.header.status.Visible() {
		t.Error("the header repeats the verdict strip on the Table")
	}
	u.showPage(pageHistory)
	if !u.header.status.Visible() {
		t.Error("the header's status is hidden on History")
	}
	u.showPage(pageTable)
	if h := u.header; h.run.Text() != "Run benchmark" || h.run.variant != btnPrimary || h.export.Disabled() {
		t.Errorf("run button = %q (variant %d), export disabled %v", h.run.Text(), h.run.variant, h.export.Disabled())
	}
	if b.progress.frac >= 0 {
		t.Errorf("progress line still showing at %v", b.progress.frac)
	}
}

// TestSystemFollowsNetwork checks Your DNS follows the network, as when a
// laptop moves or a VPN connects: the app finds it again when Resolvers is
// opened and when a run starts.
func TestSystemFollowsNetwork(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	p := a.Preferences()
	var builtin []string
	for _, r := range resolver.Builtin() {
		builtin = append(builtin, r.Spec())
	}
	p.SetString(prefDisabled, strings.Join(builtin, "\n"))
	p.SetBool(prefDNSSEC, false)
	p.SetInt(prefRounds, 1)
	p.SetInt(prefInterval, 1)
	p.SetInt(prefTimeout, 100)

	var sys []resolver.Resolver
	err := errors.New("no network")
	u := newUI(a, "test", func() ([]resolver.Resolver, error) { return sys, err })
	warned := func() bool {
		return slices.ContainsFunc(objectsOf[*themedText](u.resolvers.strip), func(o *themedText) bool {
			return o.Text() == "no network"
		})
	}
	u.showPage(pageResolvers)
	if !warned() || len(u.catalog.selected()) != 0 {
		t.Fatalf("offline: warned %v, %d selected", warned(), len(u.catalog.selected()))
	}

	home := resolver.Plain(netip.MustParseAddr("192.0.2.53"))
	home.System = true
	sys, err = []resolver.Resolver{home}, nil
	u.showPage(pageChart)
	u.showPage(pageResolvers)
	if got := u.resolvers.entries[0]; warned() || got != home {
		t.Errorf("online: warned %v, first in the list %+v", warned(), got)
	}

	addr := dnstest.UDP(t, new(dnstest.Resolver).Handle)
	away := resolver.Resolver{Protocol: resolver.UDP4, IP: addr.Addr(), Port: addr.Port(), System: true}
	sys = []resolver.Resolver{away}
	done := make(chan struct{})
	u.onFinish = func() { close(done) }
	u.startRun()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("run did not finish")
	}
	if rows := u.current.rows; len(rows) != 1 || rows[0].res.Resolver != away {
		t.Errorf("on another network, the run tested %+v", rows[0].res.Resolver)
	}
	if got := u.resolvers.entries[0]; got != away {
		t.Errorf("on another network, first in the list %+v", got)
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
	c := newCatalog(settings{a.Preferences()}, systemDNS(sys...))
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
	c2 := newCatalog(settings{a.Preferences()}, systemDNS(sys...))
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

	// Drawn for many rows, then few, as when a long imported list is
	// removed, it lets the spare rows go and keeps nothing past the
	// objects it draws.
	few := c.data.rows
	c.data.rows = slices.Repeat(few, 300/len(few)+1)
	rend.Layout(fyne.NewSize(900, 400))
	if got := len(c.body.rend.rows); got != len(c.data.rows) {
		t.Fatalf("renderer rows = %d, want %d", got, len(c.data.rows))
	}
	c.data.rows = few
	rend.Layout(fyne.NewSize(900, 400))
	if got := c.body.rend.rows; len(got) != len(few) || cap(got) > chartKeepRows {
		t.Errorf("after shrinking: %d rows, room for %d", len(got), cap(got))
	}
	objs := rend.Objects()
	for i, o := range objs[len(objs):cap(objs)] {
		if o != nil {
			t.Fatalf("object %d past the drawn ones is kept", len(objs)+i)
		}
	}

	// So too the dashed line at the user's own resolver, drawn down a long
	// chart and then a short one.
	c.data.rows = slices.Repeat(few, 300/len(few)+1)
	long := len(c.data.rows) * chartRowH
	rend.Layout(fyne.NewSize(900, float32(long)))
	longPx := c.body.rend.dash.Image.Bounds().Dy()
	c.data.rows = few
	rend.Layout(fyne.NewSize(900, 400))
	if got := c.body.rend.dash.Image.Bounds().Dy(); longPx != long || got != 400 {
		t.Errorf("dashed line: %d pixels down the long chart of %d, then %d down 400", longPx, long, got)
	}

	// Laid out at no size, as before the window is, it sizes nothing
	// negatively; with no rows, it draws nothing.
	for _, size := range []fyne.Size{{}, {Width: 1, Height: 1}} {
		rend.Layout(size)
		for _, o := range rend.Objects() {
			if s := o.Size(); s.Width < 0 || s.Height < 0 {
				t.Errorf("at %v: %T sized %v", size, o, s)
			}
		}
	}
	c.data.rows = nil
	rend.Layout(fyne.NewSize(900, 400))
	if n := len(rend.Objects()); n != 0 {
		t.Errorf("with no rows: %d objects drawn", n)
	}
	c.data.rows = few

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

	u := newUI(a, "test", systemDNS())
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

// TestHistoryFastest checks each saved run is drawn with its fastest
// resolver and cached time as listed, without the run being read again.
func TestHistoryFastest(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	dir, err := history.Dir()
	if err != nil {
		t.Fatal(err)
	}
	d := sampleDoc()
	best := d.Result.Results[d.Analysis.Ranking[0]]
	want := msText(best.Cached.Mean) + " · " + best.Resolver.Name
	base := time.Date(2026, 12, 7, 10, 15, 0, 0, time.UTC)
	var paths []string
	for i := range 3 {
		d.Result.Started = base.Add(time.Duration(i) * time.Hour)
		p, err := history.Save(dir, d)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	u := newUI(a, "test", systemDNS())
	h := u.history

	// Delete the runs once listed, so the rows can be drawn only from the
	// listing.
	for _, p := range paths {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	u.showPage(pageHistory)
	h.list.Refresh()
	drawn := 0
	for _, it := range objectsOf[*runItem](h.root) {
		if it.Visible() && it.id >= 0 && it.id < len(h.entries) {
			drawn++
			if got := test.WidgetRenderer(it).(*runItemRenderer).best.Text; got != want {
				t.Errorf("run %d drawn with %q, want %q", it.id, got, want)
			}
		}
	}
	if drawn != len(paths) {
		t.Errorf("%d runs drawn, want %d", drawn, len(paths))
	}
	if got := fastestLabel(history.Entry{}); got != "" {
		t.Errorf("a run with no fastest resolver is labelled %q", got)
	}
}

// TestHistoryChangedTint checks the Changed figure is tinted by how the
// runs compare: good news if every resolver that changed got faster, a
// warning if every one got slower, muted if none changed, and plain if
// some did each.
func TestHistoryChangedTint(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	u := newUI(a, "test", systemDNS())
	h := u.history
	r := test.WidgetRenderer(h.changed).(*kpiRenderer)
	for _, mode := range []ThemeMode{ModeLight, ModeDark} {
		a.Settings().SetTheme(newTheme(mode))
		p := palettes[newTheme(mode).variant(theme.VariantLight)]
		for _, c := range []struct {
			faster, slower int
			ink            fyne.ThemeColorName
		}{
			{3, 0, colorGoodInk},
			{0, 2, colorWarnInk},
			{0, 0, colorTextMuted},
			{2, 1, theme.ColorNameForeground},
		} {
			h.setChanged(c.faster, c.slower)
			value, unit := strconv.Itoa(c.faster+c.slower), fmt.Sprintf("%d faster · %d slower", c.faster, c.slower)
			if h.changed.ink != c.ink || r.value.Color != p[c.ink] || r.value.Text != value || r.unit.Text != unit {
				t.Errorf("%d faster, %d slower in %s: %q %q in %v (%s), want %q %q in %v (%s)", c.faster, c.slower, mode,
					r.value.Text, r.unit.Text, r.value.Color, h.changed.ink, value, unit, p[c.ink], c.ink)
			}
		}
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
		var a fyne.App = test.NewTempApp(t)
		if icon != nil {
			a = iconApp{a, fyne.NewStaticResource("Icon.png", icon)}
		}
		a.Preferences().SetString(prefTheme, string(mode))
		u := newUI(a, "1.2.0", systemDNS(sys...))
		if raw := os.Getenv("QUERYMARK_SCREENSHOT_SCALE"); raw != "" {
			if sc, err := strconv.ParseFloat(raw, 32); err == nil && sc > 0 {
				if wc, ok := u.win.Canvas().(interface{ SetScale(float32) }); ok {
					wc.SetScale(float32(sc))
				}
			}
		}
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
		u.header.setRunning(true)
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
		u.header.setRunning(false)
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
		u.showPage(pageTable)
		shot(u, "benchmark-table", mode)
		u.showPage(pageFindings)
		shot(u, "benchmark-findings", mode)
		u.showPage(pageResolvers)
		shot(u, "resolvers", mode)
		u.showPage(pageHistory)
		shot(u, "history", mode)
		u.showPage(pageChart)
		u.showSettings()
		shot(u, "settings", mode)
		u.win.Canvas().Overlays().Remove(u.win.Canvas().Overlays().Top())

		savePNG(t, filepath.Join(dir, "export-"+string(mode)+".png"), drawChart(u.current))
		if mode == ModeLight {
			// Switching appearance restyles the window in place.
			u.app.Settings().SetTheme(newTheme(ModeDark))
			save(t, filepath.Join(dir, "switched-light-to-dark.png"), u.win.Canvas())
		}
	}
}

// iconApp is an app with an icon. Fyne's test app has none, whatever it
// is given, so the header's brand would draw without it.
type iconApp struct {
	fyne.App
	icon fyne.Resource
}

func (a iconApp) Icon() fyne.Resource { return a.icon }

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
	savePNG(t, path, c.Capture())
}

func savePNG(t *testing.T, path string, img image.Image) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// TestThemeSwitchInPlace checks that the custom widgets restyle when the
// appearance changes, rather than keeping the colors they were built with.
func TestThemeSwitchInPlace(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	a.Preferences().SetString(prefTheme, string(ModeLight))
	u := newUI(a, "test", systemDNS())
	u.win.Resize(fyne.NewSize(1280, 820))
	u.showDoc(sampleDoc(), false)
	b := u.bench
	b.selectResolver("1.1.1.1")
	sys := slices.IndexFunc(b.chart.data.rows, func(r chartRow) bool { return r.system })

	check := func(v fyne.ThemeVariant) {
		t.Helper()
		p := palettes[v]
		h := u.header
		sr := test.WidgetRenderer(b.inspector.spark).(*sparklineRenderer)
		for name, probe := range map[string]struct {
			got  color.Color
			want fyne.ThemeColorName
		}{
			"system row":         {b.chart.body.rend.rows[sys].bg.FillColor, colorHighlight},
			"active tab":         {test.WidgetRenderer(h.tabs[pageChart]).(*navTabRenderer).indicator.FillColor, theme.ColorNamePrimary},
			"inactive tab":       {test.WidgetRenderer(h.tabs[pageHistory]).(*navTabRenderer).text.Color, colorTextSecondary},
			"run button":         {test.WidgetRenderer(h.run).(*uiButtonRenderer).bg.FillColor, colorCTABg},
			"ghost button ink":   {test.WidgetRenderer(h.settings).(*uiButtonRenderer).text.Color, colorTextSecondary},
			"segmented track":    {test.WidgetRenderer(b.kinds).(*segmentedRenderer).track.FillColor, colorTrack},
			"input well":         {test.WidgetRenderer(b.search).(*uiInputRenderer).bg.FillColor, colorInput},
			"check box":          {test.WidgetRenderer(b.full).(*uiCheckRenderer).box.FillColor, colorPanel},
			"sparkline baseline": {sr.base.FillColor, colorAxis},
			"sparkline guide":    {sr.guide.FillColor, colorGrid},
			"chart cached dot":   {b.chart.body.rend.rows[0].marks[bench.Cached].FillColor, colorSeriesCached},
			"chart row rule":     {b.chart.body.rend.rows[0].rule.FillColor, colorGrid},
			"verdict dot":        {b.dot.rect.FillColor, theme.ColorNameWarning},
			"KPI figure":         {test.WidgetRenderer(b.fastest).(*kpiRenderer).value.Color, theme.ColorNameForeground},
			"KPI saving":         {test.WidgetRenderer(b.saving).(*kpiRenderer).value.Color, colorGoodInk},
			"axis heading":       {test.WidgetRenderer(b.chart.axis).(*chartAxisRenderer).heading.Color, colorTextMuted},
			"stat cell":          {b.inspector.cells[0][0].text.Color, theme.ColorNameForeground},
			"check pill":         {test.WidgetRenderer(b.inspector.nx.pill).(*pillRenderer).bg.FillColor, colorPanel},
			"hidden empty state": {b.empty.root.Objects[0].(*themedRect).rect.FillColor, colorSurface},
		} {
			if probe.got != p[probe.want] {
				t.Errorf("%s = %v, want %s %v", name, probe.got, probe.want, p[probe.want])
			}
		}
		if sr.buf == nil || sr.key.dark != (v == theme.VariantDark) {
			t.Errorf("sparkline raster did not re-render for variant %v (dark=%v)", v, sr.key.dark)
		}
		// Icons are tinted for the variant: the run button's in its ink,
		// the ghost buttons' in the secondary ink.
		if got, want := test.WidgetRenderer(h.settings).(*uiButtonRenderer).img.Resource, iconSettings.tinted(p[colorTextSecondary]); got != want {
			t.Errorf("settings icon = %v, want %v", got.Name(), want.Name())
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
	if got := in.content.MinSize().Width; got > inspectorW-32 {
		t.Errorf("the inspector's content needs %v, more than its pane's %v", got, inspectorW-32)
	}
	if in.title.Text() != "Cloudflare" || in.spec.Text() != "1.1.1.1" || in.system.Visible() || in.state.Visible() {
		t.Errorf("header: %q, %q, Your DNS shown %v, state shown %v", in.title.Text(), in.spec.Text(), in.system.Visible(), in.state.Visible())
	}
	if got := in.meta.Text(); got != "#1 of 4 · IPv4 · 100% answered" {
		t.Errorf("metadata = %q", got)
	}
	if !in.callout.Visible() || !strings.HasPrefix(in.calloutHead.Text(), "−") ||
		!strings.HasPrefix(in.calloutBody.Text(), "Faster") || !strings.HasSuffix(in.calloutBody.Text(), "p < 0.0001") {
		t.Errorf("callout: %q / %q", in.calloutHead.Text(), in.calloutBody.Text())
	}
	if in.calloutDot.fill != theme.ColorNameSuccess {
		t.Errorf("callout dot = %s", in.calloutDot.fill)
	}
	if got := in.cells[0][bench.Cached].Text(); got != numText(cf.Cached.Mean, cf.Cached.N) {
		t.Errorf("cached mean cell = %q", got)
	}
	if got := in.cells[8][bench.DotCom].Text(); got != "50/50" {
		t.Errorf("answered cell = %q", got)
	}
	spark := test.WidgetRenderer(in.spark).(*sparklineRenderer)
	if len(in.spark.series) != 3 || spark.buf == nil || !strings.HasPrefix(in.sparkNote.Text(), "median ") {
		t.Errorf("default All sparkline: %d series, buf %v, note %q", len(in.spark.series), spark.buf != nil, in.sparkNote.Text())
	}
	in.kinds.Select(int(bench.Uncached) + 1)
	if want := fmt.Sprintf("median %.1f", cf.Uncached.Median); !strings.HasPrefix(in.sparkNote.Text(), want) || !strings.HasSuffix(in.sparkNote.Text(), "50 samples") {
		t.Errorf("after choosing uncached: note %q, want %q…", in.sparkNote.Text(), want)
	}
	if in.nx.pill.label != "Not tested" || in.sec.pill.label != "Off" || in.conn.root.Visible() {
		t.Errorf("checks: %q, %q, connection shown %v", in.nx.pill.label, in.sec.pill.label, in.conn.root.Visible())
	}

	// Copying the address gives brief feedback, ended by the next resolver.
	test.Tap(in.copyBtn)
	if got := fyne.CurrentApp().Clipboard().Content(); got != "1.1.1.1" || in.copyBtn.Text() != "Copied" || in.copyBtn.icon != iconCheck {
		t.Errorf("after Copy: clipboard %q, button %q", got, in.copyBtn.Text())
	}
	in.show(v, "192.168.1.1")
	if in.copyBtn.Text() != "Copy" || in.copyBtn.icon != iconCopy || in.copyTimer != nil {
		t.Errorf("Copy feedback outlived its resolver: %q", in.copyBtn.Text())
	}
	if in.callout.Visible() || !in.system.Visible() {
		t.Errorf("baseline: callout shown %v, Your DNS shown %v", in.callout.Visible(), in.system.Visible())
	}

	in.show(v, "192.0.2.1")
	if got := in.meta.Text(); got != "Not measured · IPv4" || !in.state.Visible() || in.cells[0][0].Text() != "—" || in.sparkNote.Text() != "no samples yet" {
		t.Errorf("unmeasured: metadata %q, state shown %v, mean %q, note %q", got, in.state.Visible(), in.cells[0][0].Text(), in.sparkNote.Text())
	}
	in.show(nil, "")
	if in.content.Visible() || !in.empty.Visible() {
		t.Error("with nothing to inspect, the placeholder should show")
	}

	// A title longer than the one before it is not cut to its width.
	in.show(v, "8.8.8.8")
	in.show(v, "1.1.1.1")
	if got := in.title.text.Text; got != "Cloudflare" {
		t.Errorf("after a shorter title, Cloudflare is drawn as %q", got)
	}
}

// TestWrappedText checks that wrapped text is drawn in full, and nothing
// else is, as the text and the room for it change.
func TestWrappedText(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	const long = "The server's certificate could not be verified: it expired a year ago, and is for another name."
	l := caption("")
	for _, c := range []struct {
		text  string
		width float32
	}{{"No answer.", 300}, {long, 300}, {long, 120}, {long, 900}, {long, 300}, {"No answer.", 300}} {
		l.SetText(c.text)
		l.Resize(fyne.NewSize(c.width, 200))
		var lines []string
		for _, line := range objectsOf[*canvas.Text](l) {
			lines = append(lines, line.Text)
		}
		if got := strings.Join(lines, " "); got != c.text {
			t.Errorf("%v wide, %q is drawn as %q", c.width, c.text, lines)
		}
	}
}

// TestInspectorLayout checks the inspector in a 1280×820 window: open on
// its pane with no boxes or edges, its lines aligned, and everything for
// an encrypted resolver, its four checks included, in view unscrolled.
func TestInspectorLayout(t *testing.T) {
	isolate(t)
	for _, mode := range []ThemeMode{ModeLight, ModeDark} {
		a := test.NewTempApp(t)
		a.Preferences().SetString(prefTheme, string(mode))
		u := newUI(a, "test", systemDNS())
		u.win.Resize(fyne.NewSize(1280, 820))
		u.showDoc(richDoc(false), false)
		u.bench.selectResolver("quic://dns.adguard-dns.com")
		in := u.bench.inspector
		p := palettes[newTheme(mode).variant(theme.VariantLight)]
		d := fyne.CurrentApp().Driver()
		pos := func(o fyne.CanvasObject) fyne.Position { return d.AbsolutePositionForObject(o) }
		middle := func(o fyne.CanvasObject) float32 { return pos(o).Y + o.Size().Height/2 }
		near := func(a, b float32) bool { return math.Abs(float64(a-b)) < 0.01 }

		// No box in a box: not one edge, nor a card in the surface color.
		// (The switcher's thumb is white in the light, as the surface is.)
		thumb := test.WidgetRenderer(in.kinds).(*segmentedRenderer).thumb
		for _, r := range objectsOf[*canvas.Rectangle](in.root) {
			if r.Visible() && (r.StrokeWidth > 0 || r != thumb && r.FillColor == p[colorSurface]) {
				t.Errorf("%s: the inspector draws a box: fill %v, edge %v %v, %v at %v", mode, r.FillColor, r.StrokeWidth, r.StrokeColor, r.Size(), pos(r))
			}
		}

		// The comparison: the dot centered on its first line, and both
		// lines from one edge.
		if !in.callout.Visible() || !near(middle(in.calloutDot.rect), middle(in.calloutHead)) || pos(in.calloutHead).X != pos(in.calloutBody).X ||
			pos(in.calloutDot.rect).X+in.calloutDot.rect.Size().Width >= pos(in.calloutHead).X {
			t.Errorf("%s: callout dot at %v, head at %v, body at %v", mode, pos(in.calloutDot.rect), pos(in.calloutHead), pos(in.calloutBody))
		}
		// The address level with its Copy button.
		if !near(middle(in.spec.text), middle(in.copyBtn)) {
			t.Errorf("%s: address centered at %v, Copy at %v", mode, middle(in.spec.text), middle(in.copyBtn))
		}
		// The compact switcher level with its heading.
		if in.kinds.MinSize().Height != segCompactH {
			t.Errorf("%s: switcher %v tall", mode, in.kinds.MinSize().Height)
		}
		for _, l := range objectsOf[*themedText](in.content) {
			if l.Text() == "RTT samples" && !near(middle(l.text), middle(in.kinds)) {
				t.Errorf("%s: RTT samples centered at %v, switcher at %v", mode, middle(l.text), middle(in.kinds))
			}
		}
		// Each statistic's name on its figures' baseline.
		baseline := func(tx *canvas.Text) float32 {
			_, b := d.RenderedTextSize(tx.Text, tx.TextSize, tx.TextStyle, nil)
			return pos(tx).Y + (tx.Size().Height-tx.MinSize().Height)/2 + b
		}
		names := 0
		for _, l := range objectsOf[*themedText](in.content) {
			for i, st := range inspectorStats {
				if l.Text() != st.name {
					continue
				}
				names++
				for k, cell := range in.cells[i] {
					if !near(baseline(l.text), baseline(cell.text)) {
						t.Errorf("%s: %s on %v, its %v figure on %v", mode, st.name, baseline(l.text), bench.Kind(k), baseline(cell.text))
					}
				}
			}
		}
		if names != len(inspectorStats) {
			t.Errorf("%s: %d statistics named", mode, names)
		}

		// Everything in view, unscrolled, down to the fourth check.
		bottom := pos(in.root).Y + in.root.Size().Height
		for _, c := range []*checkRow{in.nx, in.rebind, in.sec, in.conn} {
			if !c.root.Visible() || pos(c.root).Y+c.root.Size().Height > bottom {
				t.Errorf("%s: check %q at %v, out of view below %v", mode, c.pill.label, pos(c.root).Y+c.root.Size().Height, bottom)
			}
		}
		u.win.Close()
	}
}

// TestSparkline checks the inspector's smooth anti-aliased spline curves:
// open on the pane with no frame, color-coded across Cached/Uncached/.com
// in multi-series mode, single-kind wave with outlier dots, single-sample
// dot, theme switching, and buffer release when empty or zero-sized.
func TestSparkline(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeDark))
	p := palettes[theme.VariantDark]
	s := newSparkline()
	w := test.NewTempWindow(t, s)
	w.SetPadded(false)
	w.Resize(fyne.NewSize(288, sparkH))
	r := test.WidgetRenderer(s).(*sparklineRenderer)
	for _, o := range r.Objects() {
		if o != r.none {
			t.Errorf("with no samples, it draws %T", o)
		}
	}
	if r.buf != nil {
		t.Error("empty sparkline should not retain an image buffer")
	}

	rng := rand.New(rand.NewPCG(1, 2))
	mkSamples := func(base, spread float64) []float64 {
		out := make([]float64, 50)
		for i := range out {
			out[i] = base + rng.Float64()*spread
		}
		out[7], out[30] = base+spread*2.6, base+spread*2.1
		return out
	}
	cached := mkSamples(15, 5)
	uncached := mkSamples(48, 12)
	dotcom := mkSamples(82, 16)

	hasNearColor := func(img *image.NRGBA, want color.Color) bool {
		wc := color.NRGBAModel.Convert(want).(color.NRGBA)
		diff := func(a, b uint8) int {
			if a > b {
				return int(a - b)
			}
			return int(b - a)
		}
		for i := 0; i+3 < len(img.Pix); i += 4 {
			if img.Pix[i+3] >= 200 && diff(img.Pix[i], wc.R) <= 12 && diff(img.Pix[i+1], wc.G) <= 12 && diff(img.Pix[i+2], wc.B) <= 12 {
				return true
			}
		}
		return false
	}

	// Multi-series mode draws all three color-coded spline waves on open guides.
	s.set([]sparkSeries{
		{samples: dotcom, median: 90, p95: 108, color: colorSeriesDotCom},
		{samples: uncached, median: 54, p95: 72, color: colorSeriesUncached},
		{samples: cached, median: 17.5, p95: 22, color: colorSeriesCached},
	})
	y0, y1 := r.guide.Position().Y, r.base.Position().Y
	if r.guide.FillColor != p[colorGrid] || r.mid.FillColor != p[colorGrid] || r.base.FillColor != p[colorAxis] ||
		r.guide.Size().Height != 1 || r.base.Size().Height != 1 ||
		y0 != float32(math.Trunc(float64(y0))) || y1 != float32(math.Trunc(float64(y1))) {
		t.Errorf("guides %v/%v at %v, baseline %v at %v", r.guide.FillColor, r.mid.FillColor, y0, r.base.FillColor, y1)
	}
	if r.buf == nil || !slices.Contains(r.Objects(), fyne.CanvasObject(r.plot)) {
		t.Fatal("multi-series sparkline did not render plot image")
	}
	for _, k := range bench.Kinds {
		if !hasNearColor(r.buf, p[seriesColor(k)]) {
			t.Errorf("multi-series plot missing %v wave color %v", k, p[seriesColor(k)])
		}
	}
	for _, l := range []struct {
		t    *canvas.Text
		text string
		y    float32
	}{{r.hi, fmt.Sprintf("%.1f", slices.Max(dotcom)), y0 + 0.5}, {r.lo, fmt.Sprintf("%.1f", slices.Min(cached)), y1 + 0.5}} {
		if l.t.Text != l.text || math.Abs(float64(l.t.Position().Y+l.t.Size().Height/2-l.y)) > 0.01 ||
			l.t.Position().X+l.t.Size().Width != sparkGutter-sparkLabelGap || !l.t.TextStyle.Monospace || l.t.Position().Y < 0 {
			t.Errorf("label %q at %v, %v; want %q centered on %v", l.t.Text, l.t.Position(), l.t.Size(), l.text, l.y)
		}
	}

	// Single-kind mode draws only that kind's color-coded curve and reuses the buffer.
	prevBuf := r.buf
	s.set([]sparkSeries{{samples: uncached, median: 54, p95: 72, color: colorSeriesUncached}})
	if r.buf != prevBuf {
		t.Error("single-kind update at the same size should reuse the pixel buffer")
	}
	if !hasNearColor(r.buf, p[colorSeriesUncached]) || hasNearColor(r.buf, p[colorSeriesCached]) {
		t.Error("single-kind Uncached plot has wrong series color")
	}

	// Single sample draws a crisp dot without panicking.
	s.set([]sparkSeries{{samples: []float64{20}, median: 20, p95: 20, color: colorSeriesCached}})
	if r.buf == nil || !hasNearColor(r.buf, p[colorSeriesCached]) {
		t.Error("single-sample plot did not draw dot")
	}

	// Empty again: releases buffer and keeps nothing past drawn objects.
	s.set(nil)
	if r.buf != nil || r.plot.Image != nil {
		t.Error("clearing sparkline did not release its pixel buffer")
	}
	objs := r.Objects()
	if len(objs) != 1 || objs[0] != r.none {
		t.Errorf("no samples again: %d objects", len(objs))
	}
	for i, o := range objs[len(objs):cap(objs)] {
		if o != nil {
			t.Fatalf("object %d past the drawn ones is kept", len(objs)+i)
		}
	}
}

// sparkFixture is the three lookup kinds' samples as the inspector plots
// them in All mode, with a few tail spikes.
func sparkFixture() []sparkSeries {
	rng := rand.New(rand.NewPCG(1, 2))
	series := func(base, spread, median, p95 float64, c fyne.ThemeColorName) sparkSeries {
		samples := make([]float64, 50)
		for i := range samples {
			samples[i] = base + rng.Float64()*spread
		}
		samples[7], samples[30] = base+spread*2.6, base+spread*2.1
		return sparkSeries{samples: samples, median: median, p95: p95, color: c}
	}
	return []sparkSeries{
		series(82, 16, 90, 108, colorSeriesDotCom),
		series(48, 12, 54, 72, colorSeriesUncached),
		series(15, 5, 17.5, 22, colorSeriesCached),
	}
}

// BenchmarkRenderSparkImage times one raster of the inspector's sparkline
// at its usual size, which live runs redraw up to four times a second.
func BenchmarkRenderSparkImage(b *testing.B) {
	test.NewTempApp(b).Settings().SetTheme(newTheme(ModeDark))
	th := fyne.CurrentApp().Settings().Theme()
	all := sparkFixture()
	for _, c := range []struct {
		name   string
		series []sparkSeries
	}{{"all", all}, {"one", all[1:2]}} {
		b.Run(c.name, func(b *testing.B) {
			lo, hi := math.Inf(1), math.Inf(-1)
			for _, s := range c.series {
				lo, hi = min(lo, slices.Min(s.samples)), max(hi, slices.Max(s.samples))
			}
			buf := image.NewNRGBA(image.Rect(0, 0, 496, 144)) // 248×72 at 2x
			for b.Loop() {
				clear(buf.Pix)
				renderSparkImage(buf, c.series, lo, hi, th, true)
			}
		})
	}
}

// TestSparklineUnchanged checks that the samples on show, set again as
// every live update does, are not drawn again, and that any change is.
func TestSparklineUnchanged(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeDark))
	s := newSparkline()
	w := test.NewTempWindow(t, s)
	w.Resize(fyne.NewSize(288, sparkH))
	r := test.WidgetRenderer(s).(*sparklineRenderer)

	s.set(nil)
	if s.rev != 0 {
		t.Errorf("no samples again: revision %d", s.rev)
	}
	shown := sparkFixture()
	s.set(shown)
	rev, key := s.rev, r.key
	if key.rev != rev {
		t.Fatalf("raster at revision %d, want %d", key.rev, rev)
	}
	// Each snapshot brings the same figures in slices of its own.
	same := slices.Clone(shown)
	for i := range same {
		same[i].samples = slices.Clone(same[i].samples)
	}
	s.set(same)
	if s.rev != rev || r.key != key {
		t.Errorf("the same samples again drew revision %d", s.rev)
	}

	for name, change := range map[string]func(*sparkSeries){
		"a new sample":   func(ser *sparkSeries) { ser.samples = append(slices.Clone(ser.samples), 19) },
		"a sample":       func(ser *sparkSeries) { ser.samples = slices.Clone(ser.samples); ser.samples[3]++ },
		"the median":     func(ser *sparkSeries) { ser.median++ },
		"the p95":        func(ser *sparkSeries) { ser.p95++ },
		"the kind shown": func(ser *sparkSeries) { ser.color = colorSeriesDotCom },
	} {
		next := slices.Clone(shown)
		change(&next[2])
		s.set(next)
		if s.rev == rev || r.key.rev != s.rev {
			t.Errorf("a change to %s was not drawn", name)
		}
		s.set(shown)
		rev = s.rev
	}
	s.set(shown[:2])
	if s.rev == rev {
		t.Error("dropping a kind was not drawn")
	}
}

// TestWashFalloff checks the wash's table against the curve it stands for.
func TestWashFalloff(t *testing.T) {
	for i := range 1000 {
		x := float64(i) / 1000
		if got, want := washFalloff(x), math.Pow(1-x, 1.65); math.Abs(got-want) > 0.0033 {
			t.Errorf("washFalloff(%v) = %v, want %v", x, got, want)
		}
	}
	if washFalloff(0) != 1 {
		t.Errorf("washFalloff(0) = %v", washFalloff(0))
	}
}

// TestBlendPixel checks that blendPixel is Porter-Duff SrcOver of
// unpremultiplied colors, rounded to the nearest level.
func TestBlendPixel(t *testing.T) {
	buf := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	for _, dst := range []color.NRGBA{{}, {200, 40, 10, 1}, {12, 34, 56, 37}, {90, 200, 250, 128}, {255, 255, 255, 254}, {3, 2, 1, 255}} {
		for _, src := range []color.NRGBA{{0, 0, 0, 0}, {255, 128, 0, 1}, {40, 180, 220, 128}, {250, 5, 99, 255}} {
			for _, alpha := range []float64{-0.5, 0, 0.001, 0.08, 0.2, 0.5, 0.92, 1, 1.5} {
				buf.SetNRGBA(0, 0, dst)
				blendPixel(buf, 0, 0, src, alpha)
				got := buf.NRGBAAt(0, 0)

				want := [4]float64{float64(dst.R), float64(dst.G), float64(dst.B), float64(dst.A)}
				sa := min(max(alpha, 0), 1) * float64(src.A) / 255
				if sa > 0 {
					da := float64(dst.A) / 255
					oa := sa + da*(1-sa)
					for i, c := range []uint8{src.R, src.G, src.B} {
						want[i] = (float64(c)*sa + want[i]*da*(1-sa)) / oa
					}
					want[3] = oa * 255
				}
				for i, g := range []uint8{got.R, got.G, got.B, got.A} {
					if math.Abs(float64(g)-want[i]) > 0.5+1e-9 {
						t.Errorf("%v over %v at %v = %v, want %.2f", src, dst, alpha, got, want)
						break
					}
				}
			}
		}
	}

	// Outside the buffer, nothing is drawn, and nothing panics.
	before := slices.Clone(buf.Pix)
	for _, p := range []image.Point{{-1, 0}, {2, 0}, {0, -1}, {0, 1}} {
		blendPixel(buf, p.X, p.Y, color.NRGBA{255, 255, 255, 255}, 1)
	}
	if !bytes.Equal(buf.Pix, before) {
		t.Errorf("drawing outside the buffer changed it: %v, was %v", buf.Pix, before)
	}
}

// TestSidelinedRows checks how a resolver that stopped answering appears:
// last for every lookup kind, not compared with the user's own, and as
// sidelined in Resolvers rather than by its rank and time.
func TestSidelinedRows(t *testing.T) {
	doc := sampleDoc()
	doc.Result.Results[1].Status.Sidelined = true // Cloudflare, the fastest
	v := newView(report.NewDocument("test", doc.Result), false)
	const key = "1.1.1.1"
	for _, k := range bench.Kinds {
		if rows := v.ranked(k); len(rows) != 4 || rows[3].key != key {
			t.Errorf("%s: %s is not last of 4", k, key)
		}
		if d := buildChartData(v, k, bench.Kinds, nil); d.rows[3].delta != "Sidelined" || d.rows[0].delta == "Sidelined" {
			t.Errorf("%s: the chart labels the rows %q and %q", k, d.rows[0].delta, d.rows[3].delta)
		}
	}
	if d, ok := v.deltaVsBaseline(v.row(key)); ok {
		t.Errorf("compared with the baseline: %+v", d)
	}
	if text, _ := v.verdictSummary(); !strings.HasPrefix(text, "Google is ") {
		t.Errorf("verdict = %q", text)
	}
	r := &resolversView{status: map[string]*resolverRow{key: v.row(key)}}
	if text, _, _ := r.statusOf(key); text != "Sidelined" {
		t.Errorf("status = %q", text)
	}

	doc.Result.Results[0].Status.Sidelined = true // the user's own too
	v = newView(report.NewDocument("test", doc.Result), false)
	if text, sev := v.verdictSummary(); !strings.HasPrefix(text, "Fastest: Google") || !strings.HasSuffix(text, "your DNS stopped answering") || sev != analysis.Bad {
		t.Errorf("verdict without the user's own = %q, %v", text, sev)
	}
}

// TestUntestedStatus checks that a resolver not reached yet counts as being
// checked only while the run is on.
func TestUntestedStatus(t *testing.T) {
	const key = "1.1.1.1"
	row := &resolverRow{res: &bench.ResolverResult{Status: bench.Status{State: bench.StatePending}}}
	for live, want := range map[bool]string{true: "Checking…", false: "Not tested"} {
		r := &resolversView{live: live, status: map[string]*resolverRow{key: row}}
		if text, _, _ := r.statusOf(key); text != want {
			t.Errorf("live %v: status = %q, want %q", live, text, want)
		}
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

	// The run was stopped after the user's resolver had answered just once.
	doc = sampleDoc()
	doc.Result.Results[0].Cached.Summary = stats.Summarize([]float64{21})
	doc = report.NewDocument("test", doc.Result)
	if text, sev := newView(doc, false).verdictSummary(); !strings.HasPrefix(text, "Cloudflare may be ") || sev != analysis.Info {
		t.Errorf("verdict from one answer = %q, %v", text, sev)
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
	b.setMode(subTable)
	if len(b.table.rows) != 1 || !b.tableHint.Visible() || b.chartTools.Visible() {
		t.Errorf("filtered table has %d rows; hint shown %v, chart tools shown %v", len(b.table.rows), b.tableHint.Visible(), b.chartTools.Visible())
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
	b.setMode(subChart)
	if b.chart.body.sel < 0 || b.chart.data.rows[b.chart.body.sel].key != key {
		t.Errorf("chart selection %d does not follow the table", b.chart.body.sel)
	}

	test.Tap(b.inspectBtn)
	if b.side.Visible() || b.inspectBtn.toggled {
		t.Error("the inspector should hide, and its button show it off")
	}
	test.Tap(b.inspectBtn)
	if !b.side.Visible() || !b.inspectBtn.toggled {
		t.Error("the inspector should show again")
	}
	b.setMode(subFindings)
	if b.side.Visible() || b.toolbar.Visible() || !b.findingsPane.Visible() || b.chartPane.Visible() || !b.strip.Visible() {
		t.Error("findings should fill the workspace under the verdict strip, without toolbar or inspector")
	}
}

func TestNavigation(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	u := newUI(a, "test", systemDNS())
	h := u.header
	if u.page != pageChart || !h.tabs[pageChart].active || !strings.HasPrefix(h.status.Text(), "Ready · ") {
		t.Fatalf("start: page %d, status %q", u.page, h.status.Text())
	}
	if len(h.tabs) != 5 {
		t.Fatalf("%d tabs, want 5", len(h.tabs))
	}
	if got := h.tabs[pageResolvers].count; got != fmt.Sprint(len(u.catalog.selected())) {
		t.Errorf("resolvers count = %q, want %d", got, len(u.catalog.selected()))
	}
	if got := h.tabs[pageHistory].count; got != "" {
		t.Errorf("history count with nothing saved = %q, want none", got)
	}
	if !strings.HasPrefix(u.bench.headline.Text(), "Ready to benchmark · ") || u.bench.kpis.Visible() {
		t.Errorf("headline = %q, figures shown %v", u.bench.headline.Text(), u.bench.kpis.Visible())
	}
	test.Tap(h.tabs[pageHistory])
	if u.page != pageHistory || !u.workspaces[wsHistory].Visible() || u.workspaces[wsBenchmark].Visible() ||
		!h.tabs[pageHistory].active || h.tabs[pageChart].active {
		t.Errorf("after tapping History: page %d", u.page)
	}
	test.Tap(h.tabs[pageFindings])
	if u.page != pageFindings || u.bench.mode != subFindings || !u.workspaces[wsBenchmark].Visible() || u.workspaces[wsHistory].Visible() {
		t.Errorf("after tapping Findings: page %d, mode %d", u.page, u.bench.mode)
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
	u := newUI(a, "test", systemDNS())
	if len(u.shortcuts) != 6 {
		t.Fatalf("%d shortcuts bound, want 6", len(u.shortcuts))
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
	}{{fyne.Key4, pageResolvers}, {fyne.Key5, pageHistory}, {fyne.Key2, pageTable}, {fyne.Key3, pageFindings}, {fyne.Key1, pageChart}} {
		press(s.key)
		ws := workspaceOf(s.page)
		if u.page != s.page || !u.workspaces[ws].Visible() || !u.header.tabs[s.page].active {
			t.Errorf("after %s: page %d, want %d", s.key, u.page, s.page)
		}
		if ws == wsBenchmark && u.bench.mode != s.page {
			t.Errorf("after %s: benchmark shows sub-view %d, want %d", s.key, u.bench.mode, s.page)
		}
		for i, tab := range u.header.tabs {
			if tab.active != (i == s.page) {
				t.Errorf("after %s: tab %d active %v", s.key, i, tab.active)
			}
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
	if s.focused || track.StrokeWidth != 0 {
		t.Errorf("unfocused: %v, stroke %v", s.focused, track.StrokeWidth)
	}
}

// TestSegmented checks a segmented control is drawn in fills alone, with
// no edge on its track or its thumb, in either appearance and either
// size, its labels centered in it.
func TestSegmented(t *testing.T) {
	a := test.NewTempApp(t)
	labels := []string{"Cached", "Uncached", ".com"}
	for _, mode := range []ThemeMode{ModeLight, ModeDark} {
		a.Settings().SetTheme(newTheme(mode))
		p := palettes[newTheme(mode).variant(theme.VariantLight)]
		full, compact := newSegmented(labels, nil), newCompactSegmented(labels, nil)
		w := test.NewTempWindow(t, container.NewVBox(container.NewHBox(full), container.NewHBox(compact)))
		for _, c := range []struct {
			s            *segmented
			height, text float32
		}{{full, controlH, 13}, {compact, segCompactH, 11}} {
			c.s.Select(1)
			r := test.WidgetRenderer(c.s).(*segmentedRenderer)
			if c.s.MinSize().Height != c.height || r.track.Size().Height != c.height {
				t.Errorf("%s, compact %v: height %v, track %v, want %v", mode, c.s.compact, c.s.MinSize().Height, r.track.Size().Height, c.height)
			}
			if r.track.FillColor != p[colorTrack] || r.track.StrokeWidth != 0 || r.thumb.FillColor != p[colorThumb] || r.thumb.StrokeWidth != 0 {
				t.Errorf("%s, compact %v: track %v edge %v, thumb %v edge %v", mode, c.s.compact,
					r.track.FillColor, r.track.StrokeWidth, r.thumb.FillColor, r.thumb.StrokeWidth)
			}
			mid := r.track.Position().Y + r.track.Size().Height/2
			for i, tx := range r.texts {
				if tx.TextSize != c.text || math.Abs(float64(tx.Position().Y+tx.Size().Height/2-mid)) > 0.01 {
					t.Errorf("%s, compact %v: label %d in %v, centered at %v, want %v", mode, c.s.compact, i, tx.TextSize, tx.Position().Y+tx.Size().Height/2, mid)
				}
			}
			if sel := r.texts[1]; r.thumb.Position().X > sel.Position().X || r.thumb.Position().X+r.thumb.Size().Width < sel.Position().X+sel.Size().Width ||
				r.thumb.Size().Height != c.height-2*segInset {
				t.Errorf("%s, compact %v: thumb %v %v not under the chosen label", mode, c.s.compact, r.thumb.Position(), r.thumb.Size())
			}
			w.Canvas().Focus(c.s)
			if r.track.StrokeWidth != focusRing || r.thumb.StrokeWidth != 0 {
				t.Errorf("%s, compact %v: focused track edge %v, thumb edge %v", mode, c.s.compact, r.track.StrokeWidth, r.thumb.StrokeWidth)
			}
			w.Canvas().Unfocus()
		}
		if compact.MinSize().Width >= full.MinSize().Width {
			t.Errorf("%s: the compact control is %v wide, the full one %v", mode, compact.MinSize().Width, full.MinSize().Width)
		}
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
		if r.bg.FillColor != p[theme.ColorNameSelection] || !r.top.Visible() || r.top.FillColor != p[theme.ColorNameFocus] {
			t.Errorf("selected row, column %d: bg %v, focus outline %v", col, r.bg.FillColor, r.top.Visible())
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
	if r := render(cells(0)[0]); tv.focused || r.top.Visible() || r.bg.FillColor != p[theme.ColorNameSelection] {
		t.Errorf("unfocused: focus outline %v, bg %v", r.top.Visible(), r.bg.FillColor)
	}

	// Clicking a heading sorts by it, unmeasured rows last either way.
	dot := colIndex(t, ".com ms")
	test.Tap(cells(-1)[dot])
	head := render(cells(-1)[dot]).text.Text
	if tv.sortCol != dot || tv.desc || head != "↑ .com ms" || tv.rows[len(tv.rows)-1].rank != 0 {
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
	for _, r := range objectsOf[*themedRect](f.content) {
		if r.min.Width > 0 && r.min.Width <= 3 && r.min.Height == 0 {
			t.Errorf("a finding still has an accent bar %v wide", r.min.Width)
		}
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
	var copies []*uiButton
	for _, b := range objectsOf[*uiButton](f.content) {
		if b.Text() == "Copy" {
			copies = append(copies, b)
		}
	}
	faster := doc.Analysis.Faster
	if len(faster) < 2 || len(copies) != len(faster) {
		t.Fatalf("%d Copy buttons for %d faster resolvers", len(copies), len(faster))
	}
	clip := fyne.CurrentApp().Clipboard()
	test.Tap(copies[0])
	if got := clip.Content(); got != v.rowAt(faster[0].Index).key || copies[0].Text() != "Copied" {
		t.Errorf("first Copy: clipboard %q, button %q", got, copies[0].Text())
	}
	test.Tap(copies[1])
	if got := clip.Content(); got != v.rowAt(faster[1].Index).key || copies[0].Text() != "Copy" || copies[1].Text() != "Copied" {
		t.Errorf("second Copy: clipboard %q, buttons %q, %q", got, copies[0].Text(), copies[1].Text())
	}
	f.set(v)
	if f.copied != nil || f.timer != nil || copies[1].Text() != "Copy" {
		t.Errorf("the Copied feedback outlived the report: %q", copies[1].Text())
	}
}

// TestStaleCopyFeedback checks a Copy timer that fires just as a newer
// Copy stops it, too late, cannot end the newer Copied feedback: its
// callback, already handed to the UI goroutine, is stale.
func TestStaleCopyFeedback(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	dir, err := history.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := history.Save(dir, richDoc(false)); err != nil {
		t.Fatal(err)
	}
	u := newUI(a, "test", systemDNS())
	defer u.win.Close()
	b := u.bench

	in := b.inspector
	width := in.copyBtn.MinSize().Width
	test.Tap(in.copyBtn)
	stale := in.copyGen
	test.Tap(in.copyBtn)
	in.endCopy(stale) // the first timer's callback, run after the second Copy
	if in.copyBtn.Text() != "Copied" || in.copyTimer == nil || in.copyBtn.MinSize().Width != width {
		t.Errorf("inspector after a stale callback: %q, timer %v, width %v, want %v",
			in.copyBtn.Text(), in.copyTimer != nil, in.copyBtn.MinSize().Width, width)
	}
	in.endCopy(in.copyGen)
	if in.copyBtn.Text() != "Copy" || in.copyTimer != nil {
		t.Errorf("inspector after its own callback: %q, timer %v", in.copyBtn.Text(), in.copyTimer != nil)
	}

	u.showPage(pageFindings)
	f := b.findings
	var copyBtn *uiButton
	for _, btn := range objectsOf[*uiButton](f.content) {
		if btn.Text() == "Copy" {
			copyBtn = btn
			break
		}
	}
	if copyBtn == nil {
		t.Fatal("no Copy button in the findings")
	}
	width = copyBtn.MinSize().Width
	test.Tap(copyBtn)
	stale = f.copyGen
	test.Tap(copyBtn)
	f.endCopy(stale)
	if copyBtn.Text() != "Copied" || f.timer == nil || f.copied != copyBtn || copyBtn.MinSize().Width != width {
		t.Errorf("findings after a stale callback: %q, timer %v, width %v, want %v",
			copyBtn.Text(), f.timer != nil, copyBtn.MinSize().Width, width)
	}
	f.endCopy(f.copyGen)
	if copyBtn.Text() != "Copy" || f.timer != nil || f.copied != nil {
		t.Errorf("findings after its own callback: %q, timer %v", copyBtn.Text(), f.timer != nil)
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
	u := newUI(a, "test", systemDNS())
	b := u.bench
	if b.v == nil || b.v.live {
		t.Fatal("the saved run should be on show")
	}

	test.Tap(b.inspector.copyBtn)
	u.showPage(pageFindings)
	var copyBtn *uiButton
	for _, btn := range objectsOf[*uiButton](b.findings.content) {
		if btn.Text() == "Copy" {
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
	if inTimer == nil || findingsTimer == nil || b.inspector.copyBtn.Text() != "Copied" || copyBtn.Text() != "Copied" || !b.empty.spinning {
		t.Fatalf("before closing: inspector %q, findings %q, spinning %v",
			b.inspector.copyBtn.Text(), copyBtn.Text(), b.empty.spinning)
	}

	u.win.Close()
	if !b.inspector.closed || b.inspector.copyTimer != nil || b.inspector.copyBtn.Text() != "Copy" {
		t.Errorf("inspector after closing: closed %v, timer %v, button %q",
			b.inspector.closed, b.inspector.copyTimer != nil, b.inspector.copyBtn.Text())
	}
	if !b.findings.closed || b.findings.timer != nil || b.findings.copied != nil || copyBtn.Text() != "Copy" {
		t.Errorf("findings after closing: closed %v, timer %v, button %q",
			b.findings.closed, b.findings.timer != nil, copyBtn.Text())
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
	u := newUI(a, "test", systemDNS())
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
	badge := func() string { return u.header.tabs[pageResolvers].count }
	sel := len(c.selected())
	if badge() != fmt.Sprint(sel) || r.selected.value != fmt.Sprintf("%d/%d", sel, len(c.all())) || !strings.HasPrefix(r.estimate.value, "~") {
		t.Errorf("selected %q, count %q, estimate %q, want %d", r.selected.value, badge(), r.estimate.value, sel)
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

	// A row's remove button, hidden under the pointer as the row is
	// recycled for a built-in resolver, is not hovered when it comes back.
	first.remove.OnTapped = func() {}
	first.Refresh()
	first.remove.MouseIn(&desktop.MouseEvent{})
	first.remove.OnTapped = nil
	first.Refresh()
	if first.remove.Visible() || first.remove.hovered {
		t.Errorf("recycled for a built-in resolver: remove shown %v, hovered %v", first.remove.Visible(), first.remove.hovered)
	}
	first.remove.OnTapped = func() {}
	first.Refresh()
	if !first.remove.Visible() || first.remove.hovered {
		t.Errorf("recycled for an added resolver: remove shown %v, hovered %v", first.remove.Visible(), first.remove.hovered)
	}
	first.show(0)

	// Rows filtered out as the appearance changes come back in the new one,
	// check boxes and all.
	r.search.SetText("no such resolver")
	a.Settings().SetTheme(newTheme(ModeDark))
	r.search.SetText("")
	for _, it := range objectsOf[*resolverItem](r.root) {
		if got, want := test.WidgetRenderer(it.check).(*uiCheckRenderer).box.FillColor, palettes[theme.VariantDark][theme.ColorNamePrimary]; got != want {
			t.Fatalf("a row shown again after a change to dark has its check box in %v, want %v", got, want)
		}
	}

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

// TestResolversSystemError checks why Your DNS was not found, in the OS's
// words, shortens itself rather than push the strip's figures out of the
// window, and takes no more room than it needs when short.
func TestResolversSystemError(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	a.Settings().SetTheme(newTheme(ModeLight))
	for _, why := range []string{
		"open /etc/resolv.conf: " + strings.Repeat("a long and winding operating system error ", 20),
		"no resolv.conf",
	} {
		u := newUI(a, "test", func() ([]resolver.Resolver, error) { return nil, errors.New(why) })
		u.showPage(pageResolvers)
		r := u.resolvers
		var text *themedText
		for _, o := range objectsOf[*themedText](r.strip) {
			if o.Text() == why {
				text = o
			}
		}
		if text == nil {
			t.Fatalf("the strip does not say %q", why)
		}
		want := min(text.naturalWidth(), sysErrMaxW)
		if w := text.Size().Width; w != want {
			t.Errorf("%.20q…: %v wide, want %v", why, w, want)
		}
		if w := r.strip.MinSize().Width; w > 1280 {
			t.Errorf("%.20q…: strip needs %v, wider than the window", why, w)
		}
		if long := text.naturalWidth() > sysErrMaxW; long != strings.HasSuffix(text.text.Text, "…") {
			t.Errorf("%.20q…: drawn as %q", why, text.text.Text)
		}
		u.win.Close()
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
	u := newUI(a, "test", systemDNS())
	h := u.history
	if h.loaded != late || u.current == nil || u.current.doc.Result.Started != h.entries[0].Started {
		t.Fatalf("at start: loaded %q, want the newest run", h.loaded)
	}
	if got := u.header.tabs[pageHistory].count; got != "2" {
		t.Errorf("history count = %q", got)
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
			if r.pillBg.Visible() != on || r.pillText.Visible() != on || r.title.TextStyle.Bold != on {
				t.Errorf("%s: marked %v, want %v", filepath.Base(path), r.pillText.Visible(), on)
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
	if h.open.Disabled() || h.remove.Disabled() {
		t.Error("Load run and Delete should be enabled with a run selected")
	}
	test.Tap(h.open)
	if h.loaded != early || u.page != pageChart || !u.current.doc.Result.Started.Equal(richDoc(true).Result.Started) {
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
	if h.matched.value == "—" || !strings.Contains(h.changed.unit, " faster · ") || !strings.HasPrefix(h.summary.String(), "Mean cached lookups") {
		t.Errorf("comparison figures: %q, %q %q, %q", h.matched.value, h.changed.value, h.changed.unit, h.summary.String())
	}
	// Every resolver that changed got faster: good news.
	if !strings.HasSuffix(h.changed.unit, " faster · 0 slower") || h.changed.value == "0" || h.changed.ink != colorGoodInk ||
		test.WidgetRenderer(h.changed).(*kpiRenderer).value.Color != p[colorGoodInk] {
		t.Errorf("Changed: %q %q in %s", h.changed.value, h.changed.unit, h.changed.ink)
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
			want = p[tn.ink()]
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

// TestHistoryCompareDeferred checks the comparison, which reads both runs
// in full, waits until History is shown; that a finished run is compared
// as it was saved, without reading it back; and that a reload on History
// compares at once.
func TestHistoryCompareDeferred(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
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
	compared := func(pathA, pathB string) []analysis.Delta {
		t.Helper()
		docA, errA := history.Load(pathA)
		docB, errB := history.Load(pathB)
		if errA != nil || errB != nil {
			t.Fatal(errA, errB)
		}
		return analysis.Compare(docA.Result, docB.Result)
	}

	// At start, only the run on show is read: the earlier run waits for
	// History.
	u := newUI(a, "test", systemDNS())
	h := u.history
	if _, read := h.docCache[early]; read || h.deltas != nil || !h.compareDirty {
		t.Fatalf("at start: earlier run read %v, %d deltas, dirty %v", read, len(h.deltas), h.compareDirty)
	}
	u.showPage(pageHistory)
	if want := compared(early, late); h.compareDirty || !slices.Equal(h.deltas, want) || len(want) == 0 {
		t.Fatalf("on History: dirty %v, deltas %+v, want %+v", h.compareDirty, h.deltas, want)
	}

	// A run finishing with History hidden is not compared yet, and is kept
	// as it was saved: it compares even once its file is gone.
	u.showPage(pageChart)
	doc := richDoc(false)
	doc.Result.Started = doc.Result.Started.Add(time.Hour)
	path, err := history.Save(dir, doc)
	if err != nil {
		t.Fatal(err)
	}
	want := compared(late, path)
	u.finishRun(doc, path, nil, nil)
	if !h.compareDirty || h.docCache[path] != doc || h.loaded != path || len(h.entries) != 3 {
		t.Fatalf("after the run: dirty %v, cached %v, loaded %q, %d runs", h.compareDirty, h.docCache[path] == doc, h.loaded, len(h.entries))
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	u.showPage(pageHistory)
	if !slices.Equal(h.deltas, want) || !strings.HasPrefix(h.summary.String(), "Mean cached lookups") {
		t.Errorf("the finished run against the last: %q, deltas %+v, want %+v", h.summary.String(), h.deltas, want)
	}

	// On History, a reload compares at once.
	h.reload()
	if want := compared(early, late); h.compareDirty || !slices.Equal(h.deltas, want) {
		t.Errorf("reloaded on History: dirty %v, deltas %+v, want %+v", h.compareDirty, h.deltas, want)
	}
	if err := os.Remove(early); err != nil {
		t.Fatal(err)
	}
	h.reload()
	if h.compareDirty || h.deltas != nil || h.selA.Selected != "" || !strings.HasPrefix(h.summary.String(), "Compare runs") {
		t.Errorf("a run deleted on History: dirty %v, %d deltas, A %q, %q", h.compareDirty, len(h.deltas), h.selA.Selected, h.summary.String())
	}
}

// TestHistoryFollowsLatest checks History compares the two latest runs,
// moving on with each new one, until others are chosen.
func TestHistoryFollowsLatest(t *testing.T) {
	isolate(t)
	u := newUI(test.NewTempApp(t), "test", systemDNS())
	h := u.history
	dir, err := history.Dir()
	if err != nil {
		t.Fatal(err)
	}
	finish := func(day int) {
		t.Helper()
		doc := sampleDoc()
		doc.Result.Started = time.Date(2026, 12, day, 6, 0, 0, 0, time.UTC)
		path, err := history.Save(dir, doc)
		if err != nil {
			t.Fatal(err)
		}
		u.finishRun(doc, path, nil, nil)
	}
	comparing := func(when string, wantA, wantB int) {
		t.Helper()
		a, b := h.entries[h.indexOf(h.selA.Selected)].Started.Day(), h.entries[h.indexOf(h.selB.Selected)].Started.Day()
		if a != wantA || b != wantB {
			t.Errorf("%s: comparing run %d with %d, want %d with %d", when, a, b, wantA, wantB)
		}
	}
	finish(1)
	finish(2)
	comparing("after two runs", 1, 2)
	finish(3)
	comparing("after a third", 2, 3)
	h.selA.SetSelected(h.labels[2])
	finish(4)
	comparing("after a fourth, the first having been chosen", 1, 3)
}

// TestHistoryUnreadable checks History says when the saved runs cannot be
// read, rather than that there are none.
func TestHistoryUnreadable(t *testing.T) {
	for _, k := range []string{"APPDATA", "HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(k, "")
	}
	h := newUI(test.NewTempApp(t), "test", systemDNS()).history
	if got := h.empty.String(); !h.empty.Visible() || !strings.HasPrefix(got, "The saved runs could not be read: ") {
		t.Errorf("History says %q", got)
	}
}

func TestSettingsAppearance(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	a.Preferences().SetString(prefTheme, string(ModeLight))
	u := newUI(a, "test", systemDNS())
	u.applyTheme()
	mode := func() ThemeMode { return a.Settings().Theme().(*appTheme).mode }

	open := func() (dialog.Dialog, *segmented, map[string]*uiButton) {
		d := u.showSettings()
		top := u.win.Canvas().Overlays().Top()
		segs := objectsOf[*segmented](top)
		buttons := make(map[string]*uiButton)
		for _, b := range objectsOf[*uiButton](top) {
			buttons[b.Text()] = b
		}
		if len(segs) != 1 || buttons["Save"] == nil || buttons["Cancel"] == nil {
			t.Fatalf("settings: %d appearance controls, buttons %v", len(segs), buttons)
		}
		// The form keeps its own Submit and Cancel buttons, hidden.
		for _, b := range objectsOf[*widget.Button](top) {
			if b.Visible() {
				t.Errorf("settings shows a stock Fyne button %q", b.Text)
			}
		}
		if n := len(objectsOf[*widget.Check](top)); n != 0 {
			t.Errorf("settings shows %d stock Fyne check boxes", n)
		}
		if checks := objectsOf[*uiCheck](top); len(checks) != 2 || !checks[0].Checked || !checks[1].Checked {
			t.Errorf("settings check boxes: %d, want 2, both checked by default", len(checks))
		}
		return d, segs[0], buttons
	}

	// Choosing an appearance previews it; Cancel puts the saved one back.
	_, seg, buttons := open()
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
	if top := u.win.Canvas().Overlays().Top(); top != nil {
		t.Error("Cancel should close the dialog")
	}

	// Dismissing the dialog any other way, as Escape would, without Cancel
	// or Save, puts the saved one back too.
	d, seg, _ := open()
	seg.Select(slices.Index(appearances, ModeDark))
	if mode() != ModeDark {
		t.Errorf("second preview: theme %q", mode())
	}
	d.Hide()
	if mode() != ModeLight || a.Preferences().String(prefTheme) != string(ModeLight) {
		t.Errorf("after dismissing: theme %q, saved %q", mode(), a.Preferences().String(prefTheme))
	}
	if top := u.win.Canvas().Overlays().Top(); top != nil {
		t.Error("dismissing should close the dialog")
	}

	// Escape closes it as Cancel does, putting the saved appearance back,
	// whether nothing in it has the focus or one of its controls has. Keys
	// it has no use for go on to the window's own handler, which it gives
	// back on closing.
	c := u.win.Canvas()
	var passed []fyne.KeyName
	c.SetOnTypedKey(func(e *fyne.KeyEvent) { passed = append(passed, e.Name) })
	for _, focus := range []string{"nothing", "appearance", "check box", "Cancel", "Save", "drop-down"} {
		_, seg, buttons := open()
		top := c.Overlays().Top()
		var f fyne.Focusable
		switch focus {
		case "appearance":
			f = seg
		case "check box":
			f = objectsOf[*uiCheck](top)[0]
		case "Cancel", "Save":
			f = buttons[focus]
		case "drop-down":
			f = objectsOf[*uiSelect](top)[0]
		}
		seg.Select(slices.Index(appearances, ModeDark))
		if f != nil {
			c.Focus(f)
		}
		if c.Focused() != f {
			t.Fatalf("%s: focus %v", focus, c.Focused())
		}
		passed = nil
		pressKey(c, fyne.KeyF2)
		if !slices.Equal(passed, []fyne.KeyName{fyne.KeyF2}) || c.Overlays().Top() != top {
			t.Errorf("%s focused, F2: passed on %v, dialog shown %v", focus, passed, c.Overlays().Top() == top)
		}
		pressKey(c, fyne.KeyEscape)
		if c.Overlays().Top() != nil || len(passed) != 1 {
			t.Errorf("%s focused, Escape: dialog shown %v, passed on %v", focus, c.Overlays().Top() != nil, passed)
		}
		if mode() != ModeLight || a.Preferences().String(prefTheme) != string(ModeLight) {
			t.Errorf("%s focused, after Escape: theme %q, saved %q", focus, mode(), a.Preferences().String(prefTheme))
		}
		// The window's handler is its own again.
		pressKey(c, fyne.KeyEscape)
		if !slices.Equal(passed, []fyne.KeyName{fyne.KeyF2, fyne.KeyEscape}) {
			t.Errorf("%s focused, after closing: the window's handler got %v", focus, passed)
		}
	}

	// A drop-down's open list takes the first Escape; the next closes the
	// dialog.
	_, seg, _ = open()
	top := c.Overlays().Top()
	seg.Select(slices.Index(appearances, ModeDark))
	test.Tap(objectsOf[*uiSelect](top)[0])
	if c.Overlays().Top() == top {
		t.Fatal("the drop-down did not open")
	}
	pressKey(c, fyne.KeyEscape)
	if c.Overlays().Top() != top || mode() != ModeDark {
		t.Errorf("Escape on an open list: dialog on top %v, theme %q", c.Overlays().Top() == top, mode())
	}
	pressKey(c, fyne.KeyEscape)
	if c.Overlays().Top() != nil || mode() != ModeLight {
		t.Errorf("second Escape: dialog shown %v, theme %q", c.Overlays().Top() != nil, mode())
	}
	c.SetOnTypedKey(nil)

	// Save keeps it, and closing the dialog afterwards does not undo it.
	_, seg, buttons = open()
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
	u := newUI(a, "test", systemDNS())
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
			u.showPage(pageTable)
			b.table.selectRow(0)
		}, map[string]probe{
			"selected cell": {func() color.Color { return cellAt(0, 1).bg.FillColor }, named(theme.ColorNameSelection)},
			"cell text":     {func() color.Color { return cellAt(0, 1).text.Color }, named(theme.ColorNameForeground)},
			"heading":       {func() color.Color { return cellAt(-1, 1).text.Color }, named(colorTextMuted)},
		}},
		{"findings", func() { u.showPage(pageFindings) }, map[string]probe{
			"severity pill": {func() color.Color {
				if ps := objectsOf[*pillBadge](b.findings.content); len(ps) > 0 {
					return test.WidgetRenderer(ps[0]).(*pillRenderer).text.Color
				}
				return nil
			}, func(p map[fyne.ThemeColorName]color.Color) color.Color {
				return p[severityTone(u.current.doc.Analysis.Findings[0].Severity).ink()]
			}},
			"copy button": {func() color.Color {
				for _, btn := range objectsOf[*uiButton](b.findings.content) {
					return test.WidgetRenderer(btn).(*uiButtonRenderer).text.Color
				}
				return nil
			}, named(colorTextSecondary)},
		}},
		{"resolvers", func() { u.showPage(pageResolvers) }, map[string]probe{
			"row title": {func() color.Color {
				return test.WidgetRenderer(objectsOf[*resolverItem](u.resolvers.root)[0]).(*resolverItemRenderer).title.Color
			}, named(theme.ColorNameForeground)},
			"row check": {func() color.Color {
				return test.WidgetRenderer(objectsOf[*resolverItem](u.resolvers.root)[0].check).(*uiCheckRenderer).box.FillColor
			}, named(theme.ColorNamePrimary)},
			"protocol chip": {func() color.Color {
				for _, p := range u.resolvers.protos {
					if p.on {
						return test.WidgetRenderer(p).(*togglePillRenderer).bg.FillColor
					}
				}
				return nil
			}, func(p map[fyne.ThemeColorName]color.Color) color.Color {
				return withAlpha(p[theme.ColorNamePrimary], 0x1F)
			}},
			"KPI figure": {func() color.Color {
				return test.WidgetRenderer(u.resolvers.selected).(*kpiRenderer).value.Color
			}, named(theme.ColorNameForeground)},
		}},
		{"history", func() { u.showPage(pageHistory) }, map[string]probe{
			"loaded run pill": {func() color.Color {
				for _, it := range objectsOf[*runItem](u.history.root) {
					if r := test.WidgetRenderer(it).(*runItemRenderer); it.Visible() && r.pillText.Visible() {
						return r.pillText.Color
					}
				}
				return nil
			}, named(theme.ColorNameHyperlink)},
			"picker frame": {func() color.Color {
				return test.WidgetRenderer(u.history.selA.frame).(*selectFrameRenderer).bg.FillColor
			}, named(colorInput)},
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

// TestFonts checks the theme draws text in the embedded faces: Geist,
// proportional, for prose and the large figures, and Geist Mono,
// monospaced, for tabular figures and addresses.
func TestFonts(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	th := newTheme(ModeLight)
	for style, want := range map[fyne.TextStyle]fyne.Resource{
		{}:                            fontText,
		{Bold: true}:                  fontTextBold,
		{Italic: true}:                fontTextItalic,
		{Bold: true, Italic: true}:    fontTextBoldItalic,
		{Monospace: true}:             fontMono,
		{Monospace: true, Bold: true}: fontMonoBold,
	} {
		if got := th.Font(style); got != want {
			t.Errorf("font for %+v = %s, want %s", style, got.Name(), want.Name())
		}
		if c := want.Content(); len(c) < 100_000 || !bytes.HasPrefix(c, []byte{0, 1, 0, 0}) {
			t.Errorf("%s is not a TrueType font (%d bytes)", want.Name(), len(c))
		}
	}
	symbol := fyne.TextStyle{Symbol: true}
	if th.Font(symbol) != theme.DefaultTheme().Font(symbol) {
		t.Error("symbols should come from Fyne's own font")
	}

	// Each face is the Geist or Geist Mono its file name says, in the
	// weight and style it is drawn for; bold is drawn in SemiBold.
	for res, want := range map[fyne.Resource][3]string{
		fontText:           {"Geist-Regular.ttf", "Geist", "Regular"},
		fontTextBold:       {"Geist-SemiBold.ttf", "Geist", "SemiBold"},
		fontTextItalic:     {"Geist-Italic.ttf", "Geist", "Italic"},
		fontTextBoldItalic: {"Geist-SemiBoldItalic.ttf", "Geist", "SemiBold Italic"},
		fontMono:           {"GeistMono-Regular.ttf", "Geist Mono", "Regular"},
		fontMonoBold:       {"GeistMono-SemiBold.ttf", "Geist Mono", "SemiBold"},
	} {
		family, style := ttfFamily(t, res.Content())
		if res.Name() != want[0] || family != want[1] || style != want[2] {
			t.Errorf("%s is %q %q, want %s, %q %q", res.Name(), family, style, want[0], want[1], want[2])
		}
		m := ttfMetrics(t, res.Content())
		mono := res == fontMono || res == fontMonoBold
		if m.fixedPitch != mono {
			t.Errorf("%s: fixed pitch %v", res.Name(), m.fixedPitch)
		}
		// The line box centers the capitals: as much room above them as
		// below the baseline. So centering a text's box centers its
		// capitals, in a button, a pill or beside a dot, and both faces
		// share a baseline at one size.
		if m.ascent-m.capHeight != -m.descent || m.ascent != 1005 || m.descent != -295 {
			t.Errorf("%s: ascent %d, descent %d, cap height %d", res.Name(), m.ascent, m.descent, m.capHeight)
		}
	}

	width := func(s string, style fyne.TextStyle) float32 { return fyne.MeasureText(s, 13, style).Width }
	for _, mono := range []fyne.TextStyle{{Monospace: true}, {Monospace: true, Bold: true}} {
		if a, b := width("iiii", mono), width("MMMM", mono); a != b {
			t.Errorf("the monospace face %+v is proportional: %v vs %v", mono, a, b)
		}
		if a, b := width("0123456789", mono), width("1111111111", mono); a != b {
			t.Errorf("the figures of %+v are not tabular: %v vs %v", mono, a, b)
		}
		// No ligatures: an address draws one cell per character.
		for _, addr := range []string{"https://dns.quad9.net", "2606:4700::1111", "->=>!="} {
			if a, b := width(addr, mono), float32(len([]rune(addr)))*width("0", mono); math.Abs(float64(a-b)) > 0.01 {
				t.Errorf("%q in %+v is %v wide, want %v", addr, mono, a, b)
			}
		}
	}
	if a, b := width("iiii", fyne.TextStyle{}), width("MMMM", fyne.TextStyle{}); a >= b {
		t.Errorf("the text face is monospaced: %v vs %v", a, b)
	}
	// Text is measured in Geist, and figures in Geist Mono, not in Fyne's
	// default faces.
	d := fyne.CurrentApp().Driver()
	for _, style := range []fyne.TextStyle{{}, {Bold: true}, {Monospace: true}, {Monospace: true, Bold: true}} {
		const s = "Querymark 2606:4700::1111 8.9 ms"
		def := theme.DefaultTheme().Font(style)
		ours, _ := d.RenderedTextSize(s, 13, style, nil)
		theirs, _ := d.RenderedTextSize(s, 13, style, def)
		if ours == theirs {
			t.Errorf("%+v text measures as Fyne's default face: %v", style, ours)
		}
		if bytes.Equal(th.Font(style).Content(), def.Content()) {
			t.Errorf("%+v is Fyne's default face %s", style, def.Name())
		}
	}

	for name, want := range map[fyne.ThemeSizeName]float32{
		theme.SizeNameHeadingText:    20,
		theme.SizeNameSubHeadingText: 15,
		sizeNameHeadline:             14,
		theme.SizeNameText:           13,
		theme.SizeNameCaptionText:    11,
		theme.SizeNameInputRadius:    controlRadius,
	} {
		if got := th.Size(name); got != want {
			t.Errorf("size %s = %v, want %v", name, got, want)
		}
	}
}

// ttfTable finds a TrueType font's table by its tag, and returns its
// offset.
func ttfTable(t *testing.T, b []byte, tag string) int {
	t.Helper()
	for i := range int(ttfInt(t, b, 4, 2)) {
		if rec := 12 + 16*i; string(b[rec:rec+4]) == tag {
			return int(ttfInt(t, b, rec+8, 4))
		}
	}
	t.Fatalf("font has no %s table", tag)
	return 0
}

// ttfInt reads a big-endian unsigned integer of n bytes at off.
func ttfInt(t *testing.T, b []byte, off, n int) uint32 {
	t.Helper()
	if off < 0 || off+n > len(b) {
		t.Fatalf("font truncated at %d", off)
	}
	var v uint32
	for _, c := range b[off : off+n] {
		v = v<<8 | uint32(c)
	}
	return v
}

// ttfFamily reads a TrueType font's family and style from its name table:
// the typographic names if it has them, else the legacy ones.
func ttfFamily(t *testing.T, b []byte) (family, style string) {
	t.Helper()
	be := func(off, n int) uint32 { return ttfInt(t, b, off, n) }
	name := ttfTable(t, b, "name")
	names := make(map[uint32]string)
	strs := name + int(be(name+4, 2))
	for i := range int(be(name+2, 2)) {
		rec := name + 6 + 12*i
		platform, lang, id := be(rec, 2), be(rec+4, 2), be(rec+6, 2)
		if platform != 3 || lang != 0x409 {
			continue
		}
		n, off := int(be(rec+8, 2)), strs+int(be(rec+10, 2))
		var r []rune
		for j := 0; j+1 < n; j += 2 {
			r = append(r, rune(be(off+j, 2)))
		}
		names[id] = string(r)
	}
	family, style = names[16], names[17]
	if family == "" {
		family, style = names[1], names[2]
	}
	return family, style
}

// fontMetrics are a font's vertical metrics, in font units, and whether
// it says it is monospaced.
type fontMetrics struct {
	ascent, descent, capHeight int16
	fixedPitch                 bool
}

// ttfMetrics reads a TrueType font's line metrics from its hhea table, its
// cap height from its OS/2 table, and its pitch from its post table.
func ttfMetrics(t *testing.T, b []byte) fontMetrics {
	t.Helper()
	be := func(off int) int16 { return int16(ttfInt(t, b, off, 2)) }
	hhea, os2, post := ttfTable(t, b, "hhea"), ttfTable(t, b, "OS/2"), ttfTable(t, b, "post")
	if v := be(os2); v < 2 {
		t.Fatalf("OS/2 table version %d has no cap height", v)
	}
	return fontMetrics{
		ascent:     be(hhea + 4),
		descent:    be(hhea + 6),
		capHeight:  be(os2 + 88),
		fixedPitch: ttfInt(t, b, post+12, 4) != 0,
	}
}

// TestIcons checks the line icons are tinted, cached per tint, and draw
// in their tint.
func TestIcons(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	red, blue := hex("#FF0000"), hex("#0000FF")
	r := iconPlay.tinted(red)
	if iconPlay.tinted(red) != r {
		t.Error("a tinted icon is not cached")
	}
	if b := iconPlay.tinted(blue); b == r || b.Name() == r.Name() {
		t.Error("tints share a resource")
	}
	if !strings.Contains(string(r.Content()), `stroke="#ff0000"`) || !strings.HasSuffix(r.Name(), ".svg") {
		t.Errorf("tinted icon %s: %s", r.Name(), r.Content())
	}
	for _, ic := range []*icon{iconPlay, iconStop, iconExport, iconSettings, iconSearch, iconInspector,
		iconCopy, iconCheck, iconAdd, iconDelete, iconFolder, iconClose, iconTick} {
		img := canvas.NewImageFromResource(ic.tinted(red))
		w := test.NewTempWindow(t, img)
		w.SetPadded(false)
		w.Resize(fyne.NewSquareSize(28))
		inked := 0
		pix := w.Canvas().Capture()
		for y := pix.Bounds().Min.Y; y < pix.Bounds().Max.Y; y++ {
			for x := pix.Bounds().Min.X; x < pix.Bounds().Max.X; x++ {
				if r, g, b, _ := pix.At(x, y).RGBA(); r > 0xC000 && g < 0x6000 && b < 0x6000 {
					inked++
				}
			}
		}
		if inked < 12 {
			t.Errorf("icon %s draws %d pixels in its tint", ic.name, inked)
		}
	}
	img := newIconImage()
	if !setIcon(img, iconAdd, red) || img.Hidden || !setIcon(img, nil, red) || !img.Hidden || setIcon(img, nil, red) {
		t.Error("setIcon does not report its changes")
	}
}

// TestButton checks uiButton's variants, states and keyboard use.
func TestButton(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	p := palettes[theme.VariantLight]
	taps := 0
	b := newButton("Run benchmark", iconPlay, btnPrimary, func() { taps++ })
	w := test.NewTempWindow(t, container.NewCenter(b))
	r := test.WidgetRenderer(b).(*uiButtonRenderer)
	if s := b.MinSize(); s.Height != controlH || s.Width < 100 {
		t.Errorf("size %v", s)
	}
	// The main action is drawn in ink, edgeless, not in the accent.
	if r.bg.FillColor != p[colorCTABg] || r.text.Color != p[colorCTAFg] || r.bg.StrokeWidth != 0 ||
		!r.text.TextStyle.Bold || r.img.Resource != iconPlay.tinted(p[colorCTAFg]) {
		t.Errorf("primary: fill %v, ink %v, icon %v", r.bg.FillColor, r.text.Color, r.img.Resource)
	}
	if r.bg.FillColor == p[theme.ColorNamePrimary] {
		t.Error("the main action is drawn in the accent")
	}
	// Its label is centered: Geist centers its capitals in its line.
	if ty, ts := r.text.Position().Y, r.text.Size().Height; math.Abs(float64(ty+ts/2-r.bg.Position().Y-r.bg.Size().Height/2)) > 0.01 {
		t.Errorf("label centered at %v in a button of %v", ty+ts/2, r.bg.Size().Height)
	}
	if r.img.Size() != fyne.NewSquareSize(iconSize) || r.bg.Size().Height != controlH {
		t.Errorf("icon %v, chrome %v", r.img.Size(), r.bg.Size())
	}

	test.Tap(b)
	b.MouseIn(&desktop.MouseEvent{})
	if r.bg.FillColor != p[colorCTAHover] || b.Cursor() != desktop.PointerCursor {
		t.Errorf("hovered: fill %v", r.bg.FillColor)
	}
	b.MouseDown(&desktop.MouseEvent{Button: desktop.MouseButtonPrimary})
	if r.bg.FillColor == p[colorCTAHover] || r.bg.FillColor == p[colorCTABg] {
		t.Errorf("pressed: fill %v", r.bg.FillColor)
	}
	b.MouseUp(&desktop.MouseEvent{})
	b.MouseOut()
	if r.bg.FillColor != p[colorCTABg] || b.hovered || b.pressed {
		t.Errorf("after the pointer left: fill %v", r.bg.FillColor)
	}

	// Only the primary mouse button, which taps it, shows a press.
	b.MouseIn(&desktop.MouseEvent{})
	b.MouseDown(&desktop.MouseEvent{Button: desktop.MouseButtonSecondary})
	if b.pressed || r.bg.FillColor != p[colorCTAHover] {
		t.Errorf("right-clicked: pressed %v, fill %v", b.pressed, r.bg.FillColor)
	}

	// Hidden under the pointer, as a recycled list row's button is, it
	// forgets it: shown again, it is neither hovered nor pressed.
	b.MouseDown(&desktop.MouseEvent{Button: desktop.MouseButtonPrimary})
	b.Hide()
	b.Show()
	if b.hovered || b.pressed || r.bg.FillColor != p[colorCTABg] {
		t.Errorf("shown again: hovered %v, pressed %v, fill %v", b.hovered, b.pressed, r.bg.FillColor)
	}

	w.Canvas().Focus(b)
	if r.bg.StrokeColor != p[theme.ColorNameFocus] || r.bg.StrokeWidth != focusRing {
		t.Errorf("focused: stroke %v %v", r.bg.StrokeWidth, r.bg.StrokeColor)
	}
	for _, k := range []fyne.KeyName{fyne.KeySpace, fyne.KeyReturn, fyne.KeyEnter, fyne.KeyTab, fyne.KeyA} {
		w.Canvas().Focused().TypedKey(&fyne.KeyEvent{Name: k})
	}
	if taps != 4 {
		t.Errorf("%d presses, want 4: a tap, Space, Return and Enter", taps)
	}

	// Disabled with focus, as Stop is when a run ends, it gives the focus
	// up, so that enabled again it shows no focus it does not have.
	b.Disable()
	if b.focused || w.Canvas().Focused() != nil || r.bg.StrokeWidth == focusRing {
		t.Errorf("disabled with focus: focused %v, canvas focus %v, stroke %v", b.focused, w.Canvas().Focused(), r.bg.StrokeWidth)
	}
	test.Tap(b)
	b.TypedKey(&fyne.KeyEvent{Name: fyne.KeySpace})
	b.MouseIn(&desktop.MouseEvent{})
	if taps != 4 || !b.Disabled() || b.hovered || b.Cursor() != desktop.DefaultCursor ||
		r.bg.FillColor != p[colorPanel] || r.text.Color != p[theme.ColorNameDisabled] {
		t.Errorf("disabled: %d presses, fill %v, ink %v", taps, r.bg.FillColor, r.text.Color)
	}
	var _ fyne.Disableable = b // the focus chain skips it
	b.Enable()
	if b.focused || r.bg.StrokeWidth == focusRing {
		t.Errorf("enabled again: focused %v, stroke %v", b.focused, r.bg.StrokeWidth)
	}

	// The run button's other face, at the same width.
	b.minWidth = b.MinSize().Width
	b.SetText("Stop")
	b.SetIcon(iconStop)
	b.SetVariant(btnDanger)
	if r.bg.FillColor != p[theme.ColorNameError] || b.MinSize().Width != b.minWidth || r.img.Resource != iconStop.tinted(p[theme.ColorNameForegroundOnError]) {
		t.Errorf("danger: fill %v, width %v", r.bg.FillColor, b.MinSize().Width)
	}

	g := newButton("Inspector", iconInspector, btnGhost, nil)
	gw := test.NewTempWindow(t, container.NewCenter(g))
	gr := test.WidgetRenderer(g).(*uiButtonRenderer)
	test.Tap(g) // no action set: nothing happens
	if gr.bg.FillColor != color.Transparent || gr.bg.StrokeWidth != 0 || gr.text.Color != p[colorTextSecondary] || gr.text.TextStyle.Bold {
		t.Errorf("ghost: fill %v, edge %v, ink %v", gr.bg.FillColor, gr.bg.StrokeWidth, gr.text.Color)
	}
	// Toggled on, it is raised a step, with no edge: no box in a box.
	g.SetToggled(true)
	if gr.bg.FillColor != p[colorPanel] || gr.bg.StrokeWidth != 0 || gr.text.Color != p[theme.ColorNameForeground] {
		t.Errorf("toggled: fill %v, edge %v, ink %v", gr.bg.FillColor, gr.bg.StrokeWidth, gr.text.Color)
	}
	gw.Canvas().Focus(g)
	if gr.bg.StrokeWidth != focusRing || gr.bg.StrokeColor != p[theme.ColorNameFocus] {
		t.Errorf("toggled with focus: edge %v %v", gr.bg.StrokeWidth, gr.bg.StrokeColor)
	}

	// A secondary button's edge is a quiet hairline.
	s := newButton("Import…", iconFolder, btnSecondary, nil)
	test.NewTempWindow(t, container.NewCenter(s))
	sr := test.WidgetRenderer(s).(*uiButtonRenderer)
	if sr.bg.FillColor != p[colorPanel] || sr.bg.StrokeColor != p[colorBorder] || sr.bg.StrokeWidth != 1 {
		t.Errorf("secondary: fill %v, edge %v %v", sr.bg.FillColor, sr.bg.StrokeWidth, sr.bg.StrokeColor)
	}
	s.Disable()
	if sr.text.Color != p[theme.ColorNameDisabled] || sr.bg.StrokeColor != p[colorBorder] {
		t.Errorf("disabled secondary: ink %v, edge %v", sr.text.Color, sr.bg.StrokeColor)
	}
	if got := newIconButton(iconDelete, nil).MinSize(); got != fyne.NewSquareSize(controlH) {
		t.Errorf("icon button size %v", got)
	}
}

// TestInput checks uiInput keeps the Entry's editing inside its own
// frame: the Entry's chrome gone, focus shown on the frame, a clear button
// while there is text.
func TestInput(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	p := palettes[theme.VariantLight]
	in := newInput("Filter resolvers", iconSearch)
	var changed []string
	submitted := ""
	in.OnChanged = func(s string) { changed = append(changed, s) }
	in.OnSubmitted = func(s string) { submitted = s }
	w := test.NewTempWindow(t, container.NewCenter(container.New(fixedWidth(220), in)))
	r := test.WidgetRenderer(in).(*uiInputRenderer)

	if in.MinSize().Height != controlH || r.bg.Size().Height != controlH || r.bg.CornerRadius != controlRadius {
		t.Errorf("size %v, chrome %v", in.MinSize(), r.bg.Size())
	}
	// Its edge is the quiet hairline the toggle pills and secondary
	// buttons beside it have.
	if r.bg.FillColor != p[colorInput] || r.bg.StrokeColor != p[colorBorder] || r.bg.StrokeWidth != 1 || in.clear.Visible() {
		t.Errorf("idle: fill %v, edge %v %v, clear shown %v", r.bg.FillColor, r.bg.StrokeWidth, r.bg.StrokeColor, in.clear.Visible())
	}
	er := test.WidgetRenderer(in.entry).Objects()
	box, border := er[0].(*canvas.Rectangle), er[1].(*canvas.Rectangle)
	if box.Visible() || box.FillColor != color.Transparent || border.Visible() || border.StrokeWidth != 0 {
		t.Error("the Entry still draws its own border or background")
	}
	if x := in.entry.Position().X; x < inputPadX+iconSize {
		t.Errorf("the text starts at %v, over the search icon", x)
	}
	if in.entry.PlaceHolder != "Filter resolvers" {
		t.Errorf("placeholder %q", in.entry.PlaceHolder)
	}

	w.Canvas().Focus(in.entry)
	test.Type(in.entry, "quad")
	if in.Text() != "quad" || changed[len(changed)-1] != "quad" || !in.clear.Visible() {
		t.Errorf("typed: %q, changes %v, clear shown %v", in.Text(), changed, in.clear.Visible())
	}
	// Focused, it has the ring every control has.
	if !in.focused || r.bg.StrokeColor != p[theme.ColorNameFocus] || r.bg.StrokeWidth != focusRing {
		t.Errorf("focused: %v, edge %v %v", in.focused, r.bg.StrokeWidth, r.bg.StrokeColor)
	}
	w.Canvas().Focused().TypedKey(&fyne.KeyEvent{Name: fyne.KeyReturn})
	if submitted != "quad" {
		t.Errorf("submitted %q", submitted)
	}
	in.clear.MouseIn(&desktop.MouseEvent{})
	test.Tap(in.clear)
	if in.Text() != "" || changed[len(changed)-1] != "" || in.clear.Visible() || w.Canvas().Focused() != fyne.Focusable(in.entry) {
		t.Errorf("cleared: %q, clear shown %v", in.Text(), in.clear.Visible())
	}
	w.Canvas().Unfocus()
	if in.focused || r.bg.StrokeColor != p[colorBorder] || r.bg.StrokeWidth != 1 {
		t.Errorf("unfocused: edge %v %v", r.bg.StrokeWidth, r.bg.StrokeColor)
	}
	in.SetText("9.9.9.9")
	if changed[len(changed)-1] != "9.9.9.9" || !in.clear.Visible() || in.clear.hovered {
		t.Errorf("SetText: changes %v, clear hovered %v", changed, in.clear.hovered)
	}
	in.Tapped(&fyne.PointEvent{})
	if w.Canvas().Focused() != fyne.Focusable(in.entry) {
		t.Error("clicking the frame should focus the text")
	}

	// Disabled, it gives up the focus, takes no clicks or typing, hides its
	// clear button and goes flat and quiet, like a disabled button.
	var _ fyne.Disableable = in
	in.Disable()
	if !in.Disabled() || !in.entry.Disabled() || in.focused || w.Canvas().Focused() != nil || in.clear.Visible() {
		t.Errorf("disabled: focused %v, canvas focus %v, clear shown %v", in.focused, w.Canvas().Focused(), in.clear.Visible())
	}
	if r.bg.FillColor != p[colorPanel] || r.bg.StrokeColor != p[colorBorder] || r.img.Resource != iconSearch.tinted(p[theme.ColorNameDisabled]) {
		t.Errorf("disabled: fill %v, edge %v", r.bg.FillColor, r.bg.StrokeColor)
	}
	if in.Cursor() != desktop.DefaultCursor || in.entry.Cursor() != desktop.DefaultCursor {
		t.Error("disabled: the pointer still offers to edit")
	}
	in.Tapped(&fyne.PointEvent{})
	in.entry.TypedRune('x')
	if w.Canvas().Focused() != nil || in.focused || in.Text() != "9.9.9.9" {
		t.Errorf("disabled: focus %v, text %q", w.Canvas().Focused(), in.Text())
	}
	in.Disable() // no change
	in.Enable()
	if in.Disabled() || !in.clear.Visible() || r.bg.FillColor != p[colorInput] || r.bg.StrokeColor != p[colorBorder] ||
		in.Cursor() != desktop.TextCursor || in.entry.Cursor() != desktop.TextCursor {
		t.Errorf("enabled again: fill %v, edge %v, clear shown %v", r.bg.FillColor, r.bg.StrokeColor, in.clear.Visible())
	}
}

// TestSelect checks a drop-down is framed like an input, at the same
// height, and that its frame, not the Select inside it, shows its focus
// and its disabled state as the other controls do, in either appearance.
func TestSelect(t *testing.T) {
	a := test.NewTempApp(t)
	a.Settings().SetTheme(newTheme(ModeLight))
	var chosen []string
	sel := newSelect([]string{"25", "50 (default)", "100"}, func(s string) { chosen = append(chosen, s) })
	sel.SetSelected("50 (default)")
	in := newInput("Filter resolvers", nil)
	w := test.NewTempWindow(t, container.NewVBox(container.New(fixedWidth(220), sel.frame), container.New(fixedWidth(220), in)))
	c := w.Canvas()
	r := test.WidgetRenderer(sel.frame).(*selectFrameRenderer)
	ir := test.WidgetRenderer(in).(*uiInputRenderer)
	inner := test.WidgetRenderer(sel).Objects()[0].(*canvas.Rectangle) // the Select's own background

	if sel.frame.MinSize().Height != controlH || r.bg.Size().Height != controlH || r.bg.CornerRadius != controlRadius {
		t.Errorf("size %v, chrome %v, radius %v", sel.frame.MinSize(), r.bg.Size(), r.bg.CornerRadius)
	}
	// state checks the frame in each appearance, against a uiInput in the
	// same state, and that the Select inside draws no chrome of its own.
	state := func(name string, fill, edge fyne.ThemeColorName, width float32) {
		t.Helper()
		for _, mode := range []ThemeMode{ModeDark, ModeLight} {
			a.Settings().SetTheme(newTheme(mode))
			p := palettes[newTheme(mode).variant(theme.VariantLight)]
			if r.bg.FillColor != p[fill] || r.bg.StrokeColor != p[edge] || r.bg.StrokeWidth != width {
				t.Errorf("%s in %s: fill %v, edge %v %v; want %v, %v %v", name, mode,
					r.bg.FillColor, r.bg.StrokeWidth, r.bg.StrokeColor, p[fill], width, p[edge])
			}
			if r.bg.FillColor != ir.bg.FillColor || r.bg.StrokeColor != ir.bg.StrokeColor || r.bg.StrokeWidth != ir.bg.StrokeWidth {
				t.Errorf("%s in %s: the drop-down's frame differs from an input's", name, mode)
			}
			if inner.FillColor != color.Transparent {
				t.Errorf("%s in %s: the Select fills itself with %v", name, mode, inner.FillColor)
			}
		}
	}
	state("idle", colorInput, colorBorder, 1)

	// Focused, it has the ring every control has, and its keys.
	c.Focus(sel)
	in.setFocused(true) // drawn as focused too, to compare
	if !sel.frame.focused {
		t.Fatal("the frame does not know the Select has the focus")
	}
	state("focused", colorInput, theme.ColorNameFocus, focusRing)
	pressKey(c, fyne.KeyRight)
	if sel.Selected != "100" || chosen[len(chosen)-1] != "100" {
		t.Errorf("Right chose %q", sel.Selected)
	}
	// It passes on the keys it has no use for, such as Escape.
	var passed []fyne.KeyName
	c.SetOnTypedKey(func(e *fyne.KeyEvent) { passed = append(passed, e.Name) })
	pressKey(c, fyne.KeyEscape)
	if !slices.Equal(passed, []fyne.KeyName{fyne.KeyEscape}) || sel.Selected != "100" {
		t.Errorf("Escape: passed on %v, selected %q", passed, sel.Selected)
	}
	// Its open list takes its own Escape, and the Select keeps the focus.
	test.Tap(sel)
	if c.Overlays().Top() == nil || !sel.frame.focused {
		t.Fatalf("tapped: list shown %v, focused %v", c.Overlays().Top() != nil, sel.frame.focused)
	}
	pressKey(c, fyne.KeyEscape)
	if c.Overlays().Top() != nil || len(passed) != 1 || c.Focused() != fyne.Focusable(sel) {
		t.Errorf("Escape on the open list: overlay %v, passed on %v, focus %v", c.Overlays().Top(), passed, c.Focused())
	}
	c.Unfocus()
	in.setFocused(false)
	if sel.frame.focused {
		t.Error("the frame still shows the focus")
	}
	state("unfocused", colorInput, colorBorder, 1)

	// Disabled, it gives up the focus and goes flat and quiet, like a
	// disabled input, and does not open.
	c.Focus(sel)
	sel.Disable()
	in.Disable()
	if c.Focused() != nil || sel.frame.focused {
		t.Errorf("disabled: focus %v, frame focused %v", c.Focused(), sel.frame.focused)
	}
	state("disabled", colorPanel, colorBorder, 1)
	test.Tap(sel)
	if c.Overlays().Top() != nil {
		t.Error("a disabled drop-down opened")
	}
	sel.Enable()
	in.Enable()
	state("enabled again", colorInput, colorBorder, 1)
}

// TestFocusRings checks every control shows the focus with the same ring:
// focusRing wide, in the theme's focus color.
func TestFocusRings(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	p := palettes[theme.VariantLight]
	btn := newButton("Export", nil, btnSecondary, nil)
	check := newCheck("Full scale", nil)
	seg := newSegmented([]string{"Cached", "Uncached"}, nil)
	pill := newTogglePill("DoH", true, nil)
	in := newInput("Filter resolvers", nil)
	sel := newSelect([]string{"50 (default)"}, nil)
	w := test.NewTempWindow(t, container.NewVBox(btn, check, seg, pill, in, sel.frame))
	for _, c := range []struct {
		name  string
		focus fyne.Focusable
		ring  func() *canvas.Rectangle
	}{
		{"button", btn, func() *canvas.Rectangle { return test.WidgetRenderer(btn).(*uiButtonRenderer).bg }},
		{"check box", check, func() *canvas.Rectangle { return test.WidgetRenderer(check).(*uiCheckRenderer).ring }},
		{"segmented control", seg, func() *canvas.Rectangle { return test.WidgetRenderer(seg).(*segmentedRenderer).track }},
		{"toggle pill", pill, func() *canvas.Rectangle { return test.WidgetRenderer(pill).(*togglePillRenderer).bg }},
		{"input", in.entry, func() *canvas.Rectangle { return test.WidgetRenderer(in).(*uiInputRenderer).bg }},
		{"drop-down", sel, func() *canvas.Rectangle { return test.WidgetRenderer(sel.frame).(*selectFrameRenderer).bg }},
	} {
		w.Canvas().Focus(c.focus)
		if ring := c.ring(); !ring.Visible() || ring.StrokeColor != p[theme.ColorNameFocus] || ring.StrokeWidth != focusRing {
			t.Errorf("focused %s: ring %v %v (shown %v), want %v %v", c.name, ring.StrokeWidth, ring.StrokeColor, ring.Visible(), focusRing, p[theme.ColorNameFocus])
		}
		w.Canvas().Unfocus()
		if ring := c.ring(); ring.Visible() && ring.StrokeColor == p[theme.ColorNameFocus] {
			t.Errorf("unfocused %s still shows the ring", c.name)
		}
	}
}

// TestZeroSizeLayouts checks controls and layouts given no room, as
// before the window is laid out, size nothing negatively.
func TestZeroSizeLayouts(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	negative := func(s fyne.Size) bool { return s.Width < 0 || s.Height < 0 }

	in := newInput("Filter resolvers", iconSearch)
	test.WidgetRenderer(in).Layout(fyne.Size{})
	if s := in.entry.Size(); negative(s) {
		t.Errorf("input text at no size: %v", s)
	}
	tab := newNavTab("Chart", nil)
	tab.setActive(true)
	tr := test.WidgetRenderer(tab).(*navTabRenderer)
	tr.Layout(fyne.Size{})
	if s := tr.indicator.Size(); negative(s) {
		t.Errorf("tab indicator at no size: %v", s)
	}
	content := canvas.NewRectangle(color.Transparent)
	readableLayout{}.Layout([]fyne.CanvasObject{content}, fyne.NewSize(10, 10))
	if s := content.Size(); negative(s) {
		t.Errorf("findings report in a small space: %v", s)
	}
	sp := newSparkline()
	sp.set([]sparkSeries{{samples: []float64{10, 20, 30}, median: 20, p95: 28, color: colorSeriesCached}})
	sr := test.WidgetRenderer(sp).(*sparklineRenderer)
	sr.Layout(fyne.NewSize(288, 0))
	if len(sr.Objects()) != 0 || sr.buf != nil {
		t.Errorf("sparkline at zero height draws %d objects (buf=%v)", len(sr.Objects()), sr.buf != nil)
	}
	c := newBarChart(false)
	c.SetData(chartData{
		kinds: bench.Kinds, valueKind: bench.Cached, baselineVal: 15,
		rows: []chartRow{{key: "a", rank: 1, title: "A", t: [3]stats.Summary{{N: 10, Mean: 15}}}},
	})
	test.WidgetRenderer(c.body).Layout(fyne.NewSize(600, -10))
}

// TestHiddenControlsForgetPointer checks that a control hidden under the
// pointer, which then gets no MouseOut, does not come back hovered.
func TestHiddenControlsForgetPointer(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	c := newCheck("Full scale", nil)
	pill := newTogglePill("DoH", false, nil)
	test.NewTempWindow(t, container.NewHBox(c, pill))
	c.MouseIn(&desktop.MouseEvent{})
	pill.MouseIn(&desktop.MouseEvent{})
	setVisible(c, false)
	setVisible(pill, false)
	setVisible(c, true)
	setVisible(pill, true)
	if c.hovered || pill.hovered {
		t.Errorf("shown again: check hovered %v, pill hovered %v", c.hovered, pill.hovered)
	}
}

// TestCopyButtonWidth checks a Copy button keeps room to say "Copied", so
// its feedback neither overflows it nor shifts its neighbors.
func TestCopyButtonWidth(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	b := newCopyButton(nil)
	test.NewTempWindow(t, container.NewCenter(b))
	r := test.WidgetRenderer(b).(*uiButtonRenderer)
	w := b.MinSize().Width
	if b.Text() != "Copy" || b.icon != iconCopy || r.text.Text != "Copy" {
		t.Errorf("new: %q, drawn %q", b.Text(), r.text.Text)
	}
	b.SetText("Copied")
	b.SetIcon(iconCheck)
	if got := b.MinSize().Width; got != w || r.contentWidth()+2*btnPadX > w || r.bg.Size().Width != w {
		t.Errorf("Copied: width %v, content %v, chrome %v, want %v", got, r.contentWidth()+2*btnPadX, r.bg.Size().Width, w)
	}
	b.SetText("Copy")
	b.SetIcon(iconCopy)
	if got := b.MinSize().Width; got != w {
		t.Errorf("Copy again: width %v, want %v", got, w)
	}
}

// TestCheck checks uiCheck by pointer and keyboard, and disabled.
func TestCheck(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	p := palettes[theme.VariantLight]
	var got []bool
	c := newCheck("Full scale", func(on bool) { got = append(got, on) })
	w := test.NewTempWindow(t, container.NewCenter(c))
	r := test.WidgetRenderer(c).(*uiCheckRenderer)
	if c.MinSize().Height != controlH || r.box.Size() != fyne.NewSquareSize(checkBox) || r.box.CornerRadius != checkRadius {
		t.Errorf("size %v, box %v", c.MinSize(), r.box.Size())
	}
	if r.box.FillColor != p[colorInput] || r.box.StrokeColor != p[colorBorderStrong] || r.mark.Visible() {
		t.Errorf("unchecked: fill %v, edge %v, mark %v", r.box.FillColor, r.box.StrokeColor, r.mark.Visible())
	}
	c.MouseIn(&desktop.MouseEvent{})
	if r.box.StrokeColor != p[colorTextMuted] {
		t.Errorf("hovered: edge %v", r.box.StrokeColor)
	}
	c.MouseOut()

	test.Tap(c)
	if !c.Checked || r.box.FillColor != p[theme.ColorNamePrimary] || !r.mark.Visible() ||
		r.mark.Resource != iconTick.tinted(p[theme.ColorNameForegroundOnPrimary]) {
		t.Errorf("checked: fill %v, mark %v", r.box.FillColor, r.mark.Visible())
	}
	w.Canvas().Focus(c)
	if !r.ring.Visible() {
		t.Error("focused: no ring")
	}
	w.Canvas().Focused().TypedKey(&fyne.KeyEvent{Name: fyne.KeySpace})
	w.Canvas().Focused().TypedKey(&fyne.KeyEvent{Name: fyne.KeyReturn})
	c.SetChecked(true) // no change, no call
	if !slices.Equal(got, []bool{true, false, true}) {
		t.Errorf("changes %v", got)
	}

	// Disabled with focus, it gives the focus up.
	c.Disable()
	if c.focused || w.Canvas().Focused() != nil || r.ring.Visible() {
		t.Errorf("disabled with focus: focused %v, canvas focus %v", c.focused, w.Canvas().Focused())
	}
	test.Tap(c)
	c.TypedKey(&fyne.KeyEvent{Name: fyne.KeySpace})
	if !c.Checked || len(got) != 3 || r.label.Color != p[theme.ColorNameDisabled] || c.Cursor() != desktop.DefaultCursor {
		t.Errorf("disabled: checked %v, %d changes, label %v", c.Checked, len(got), r.label.Color)
	}
	c.Enable()
	if c.Disabled() || r.label.Color != p[theme.ColorNameForeground] || c.focused || r.ring.Visible() {
		t.Errorf("enabled again: disabled %v, focused %v", c.Disabled(), c.focused)
	}
}

// TestVerdictStrip checks the strip over the Benchmark workspace: its
// status line, verdict and key figures before, during and after a run.
func TestVerdictStrip(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	b := newBenchmarkView(func() {})
	w := test.NewTempWindow(t, b.root)
	w.Resize(fyne.NewSize(1280, 800))
	if h := b.strip.MinSize().Height; h != stripH+1 {
		t.Errorf("strip height %v, want %v and a hairline", h, stripH)
	}

	b.setCount(3)
	if b.kpis.Visible() || b.dot.fill != colorTextMuted || b.eyebrow.Text() != "No run yet" ||
		b.headline.Text() != "Ready to benchmark · 3 resolvers selected" {
		t.Errorf("ready: figures %v, %q / %q", b.kpis.Visible(), b.eyebrow.Text(), b.headline.Text())
	}

	doc := sampleDoc()
	v := newView(doc, false)
	b.set(v)
	base, best := v.baseline().res.Cached.Mean, v.rows[0].res.Cached.Mean
	saving := doc.Analysis.Faster[0].Saving
	for _, f := range []struct {
		k           *kpi
		value, unit string
		ink         fyne.ThemeColorName
	}{
		{b.yours, fmt.Sprintf("%.1f", base), "ms", theme.ColorNameForeground},
		{b.fastest, fmt.Sprintf("%.1f", best), "ms", theme.ColorNameForeground},
		{b.saving, fmt.Sprintf("%.1f", saving), "ms", colorGoodInk},
		{b.measured, "4/5", "", colorWarnInk}, // one never answered
	} {
		if f.k.value != f.value || f.k.unit != f.unit || f.k.ink != f.ink {
			t.Errorf("%s = %q %q in %s, want %q %q in %s", f.k.label, f.k.value, f.k.unit, f.k.ink, f.value, f.unit, f.ink)
		}
	}
	if want := "Completed · 50 rounds · 1m 52s · " + runTitle(doc.Result.Started); b.eyebrow.Text() != want {
		t.Errorf("status line %q, want %q", b.eyebrow.Text(), want)
	}
	if !b.kpis.Visible() || b.dot.fill != theme.ColorNameWarning || !strings.HasPrefix(b.headline.Text(), "Cloudflare is ") {
		t.Errorf("verdict %q, dot %s", b.headline.Text(), b.dot.fill)
	}
	kr := test.WidgetRenderer(b.yours).(*kpiRenderer)
	// Large figures are in Geist SemiBold, not the tabular face.
	if kr.value.TextSize != 20 || kr.value.TextStyle != (fyne.TextStyle{Bold: true}) || kr.label.TextSize != 11 ||
		kr.unit.Position().X <= kr.value.Position().X+kr.value.Size().Width-1 || kr.unit.Position().Y <= kr.value.Position().Y {
		t.Errorf("figure: value %v at %v, unit at %v", kr.value.TextSize, kr.value.Position(), kr.unit.Position())
	}

	// With the user's own resolver the fastest, there is nothing to save.
	fast := sampleDoc()
	fast.Result.Results[0].Resolver.System, fast.Result.Results[1].Resolver.System = false, true
	b.set(newView(report.NewDocument("test", fast.Result), false))
	if b.saving.value != "—" || b.saving.ink != colorTextMuted || b.dot.fill != theme.ColorNameSuccess {
		t.Errorf("no faster resolver: saving %q in %s, dot %s", b.saving.value, b.saving.ink, b.dot.fill)
	}

	// During a run: the phase, the provisional leader, the progress line.
	b.setRunning(true)
	b.setProgress(progress{step: 3, label: "Measuring", detail: "64% · ~14s left", frac: 0.64})
	b.set(newView(sampleDoc(), true))
	if b.eyebrow.Text() != "Phase 3/3 · Measuring · 64% · ~14s left" || !strings.HasPrefix(b.headline.Text(), "Cloudflare leads at ") ||
		b.dot.fill != theme.ColorNamePrimary || b.progress.frac != 0.64 {
		t.Errorf("live: %q / %q, dot %s, progress %v", b.eyebrow.Text(), b.headline.Text(), b.dot.fill, b.progress.frac)
	}
	// Progress moves the status and progress lines; the figures wait for
	// the next snapshot.
	fastest := b.fastest.value
	b.fastest.set("stale", "", colorTextMuted)
	b.setProgress(progress{step: 3, label: "Measuring", detail: "65%", frac: 0.65})
	if b.eyebrow.Text() != "Phase 3/3 · Measuring · 65%" || b.progress.frac != 0.65 || b.fastest.value != "stale" {
		t.Errorf("progress: %q, progress %v, fastest %q", b.eyebrow.Text(), b.progress.frac, b.fastest.value)
	}
	b.set(newView(sampleDoc(), true))
	if b.fastest.value != fastest {
		t.Errorf("the next snapshot shows fastest %q, want %q", b.fastest.value, fastest)
	}
	b.setRunning(false)
	if b.progress.frac >= 0 {
		t.Error("the progress line outlived the run")
	}

	partial := sampleDoc()
	partial.Result.Interrupted = true
	b.set(newView(partial, false))
	if !strings.HasPrefix(b.eyebrow.Text(), "Stopped early · ") {
		t.Errorf("partial run: %q", b.eyebrow.Text())
	}
}

// TestHeader checks the header's tabs and buttons, and that the window
// shows none of Fyne's stock buttons, check boxes or entries.
func TestHeader(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	a.Settings().SetTheme(newTheme(ModeLight))
	u := newUI(a, "test", systemDNS())
	h := u.header
	if got := h.root.MinSize().Height; got != headerH {
		t.Errorf("header height %v, want %v", got, headerH)
	}
	for i, tab := range h.tabs {
		r := test.WidgetRenderer(tab).(*navTabRenderer)
		if tab.label != pageNames[i] || r.indicator.Visible() != (i == pageChart) || r.text.TextStyle.Bold != (i == pageChart) {
			t.Errorf("tab %q: indicator %v, bold %v", tab.label, r.indicator.Visible(), r.text.TextStyle.Bold)
		}
	}
	// Activating a tab, in bold, does not move its neighbors.
	before := h.tabs[pageTable].MinSize()
	u.showPage(pageTable)
	if h.tabs[pageTable].MinSize() != before {
		t.Error("the active tab changed width")
	}
	tab := h.tabs[pageHistory]
	tab.MouseIn(&desktop.MouseEvent{})
	if r := test.WidgetRenderer(tab).(*navTabRenderer); r.text.Color != palettes[theme.VariantLight][theme.ColorNameForeground] {
		t.Errorf("hovered tab ink %v", r.text.Color)
	}
	tab.MouseOut()

	width := h.run.MinSize().Width
	h.setRunning(true)
	if h.run.Text() != "Stop" || h.run.variant != btnDanger || h.run.icon != iconStop || !h.export.Disabled() || h.run.MinSize().Width != width {
		t.Errorf("running: %q (variant %d), export disabled %v, width %v", h.run.Text(), h.run.variant, h.export.Disabled(), h.run.MinSize().Width)
	}
	h.setRunning(false)
	if h.run.Text() != "Run benchmark" || h.run.variant != btnPrimary || h.run.icon != iconPlay || h.export.Disabled() {
		t.Errorf("idle: %q", h.run.Text())
	}

	// The status shows wherever it says something the page does not: how
	// to start a run before the first, and how far a run has got, on every
	// page; once a run has finished, only on Resolvers and History, as the
	// Benchmark pages' verdict and figures already sum it up.
	pages := []int{pageChart, pageTable, pageFindings, pageResolvers, pageHistory}
	status := func(when, text string, shown func(page int) bool) {
		t.Helper()
		for _, page := range pages {
			u.showPage(page)
			if h.status.Text() != text || h.status.Visible() != shown(page) {
				t.Errorf("%s, on %s: status %q shown %v, want %q shown %v", when, pageNames[page],
					h.status.Text(), h.status.Visible(), text, shown(page))
			}
		}
	}
	everywhere := func(int) bool { return true }
	status("before a run", "Ready · "+shortcutText("R"), everywhere)
	doc := sampleDoc()
	u.showDoc(doc, false)
	finished := fmt.Sprintf("%d/%d measured · %s", len(doc.Analysis.Ranking), len(doc.Result.Results),
		durationText(doc.Result.Finished.Sub(doc.Result.Started)))
	status("with a finished run", finished, func(page int) bool { return workspaceOf(page) != wsBenchmark })
	h.setRunning(true)
	u.setProgress(progress{step: 3, label: "Measuring", frac: 0.64})
	u.showDoc(doc, true)
	status("during a run", "Phase 3/3 · 64%", everywhere)
	h.setRunning(false)
	u.showDoc(doc, false)

	// A narrow window drops the status rather than crowding the tabs or the
	// actions: the header asks no room for it, so it never holds the window
	// wide.
	d := fyne.CurrentApp().Driver()
	leftOf := func(o fyne.CanvasObject) float32 { return d.AbsolutePositionForObject(o).X }
	rightOf := func(o fyne.CanvasObject) float32 { return leftOf(o) + o.Size().Width }
	const ε = 0.5
	u.showPage(pageResolvers)
	minW := h.root.MinSize().Width
	h.setStatus("Phase 3/3 · Measuring 64% · ~14s left, a long status")
	if h.root.MinSize().Width != minW {
		t.Errorf("the header's least width follows the status: %v, then %v", minW, h.root.MinSize().Width)
	}
	h.setStatus(finished)
	for _, page := range pages {
		u.showPage(page)
		if w := u.win.Content().MinSize().Width; w > 900 {
			t.Errorf("%s holds the window at least %v wide", pageNames[page], w)
		}
	}
	u.showPage(pageResolvers)
	for _, c := range []struct {
		width  float32
		status bool
	}{{1280, true}, {900, false}, {minW, false}, {1280, true}} {
		u.win.Resize(fyne.NewSize(c.width, 700))
		tabsEnd := rightOf(h.tabs[len(h.tabs)-1])
		if tabsEnd+headerGap > leftOf(h.export)+ε || rightOf(h.run) > c.width-12+ε {
			t.Errorf("at %v wide: the tabs end at %v, the actions run from %v to %v", c.width, tabsEnd, leftOf(h.export), rightOf(h.run))
		}
		if h.status.Visible() != c.status {
			t.Errorf("at %v wide: status shown %v, want %v", c.width, h.status.Visible(), c.status)
		}
		if h.status.Visible() && (leftOf(h.status) < tabsEnd+headerGap-ε || rightOf(h.status)+statusGap > leftOf(h.export)+ε) {
			t.Errorf("at %v wide: the status, from %v to %v, overlaps the tabs or the actions", c.width, leftOf(h.status), rightOf(h.status))
		}
	}

	for _, page := range pages {
		u.showPage(page)
		root := u.win.Content()
		for _, b := range objectsOf[*widget.Button](root) {
			if b.Visible() {
				t.Errorf("%s shows a stock button %q", pageNames[page], b.Text)
			}
		}
		if n := len(objectsOf[*widget.Check](root)) + len(objectsOf[*widget.Entry](root)); n > 0 {
			t.Errorf("%s shows %d stock check boxes or entries", pageNames[page], n)
		}
	}
}

// TestBenchmarkPages checks that Chart, Table and Findings share one
// workspace: the selection, the filter and the inspector carry across.
func TestBenchmarkPages(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	u := newUI(a, "test", systemDNS())
	u.win.Resize(fyne.NewSize(1280, 820))
	u.showDoc(sampleDoc(), false)
	b := u.bench

	u.showPage(pageTable)
	b.table.selectRow(b.table.indexOf("1.1.1.1"))
	b.search.SetText("cloud")
	test.Tap(b.inspectBtn)
	if b.side.Visible() || len(b.table.rows) != 1 {
		t.Fatalf("table: inspector shown %v, %d rows", b.side.Visible(), len(b.table.rows))
	}

	u.showPage(pageChart)
	if b.chart.selKey != "1.1.1.1" || len(b.chart.data.rows) != 1 || b.side.Visible() || b.inspectBtn.toggled || b.search.Text() != "cloud" {
		t.Errorf("chart: selected %q, %d rows, inspector shown %v", b.chart.selKey, len(b.chart.data.rows), b.side.Visible())
	}
	if !b.chartTools.Visible() || b.tableHint.Visible() || !b.toolbar.Visible() {
		t.Error("chart: the toolbar should show the lookup filter")
	}

	u.showPage(pageFindings)
	if b.toolbar.Visible() || b.side.Visible() || !b.findingsPane.Visible() || !b.strip.Visible() {
		t.Error("findings: only the strip and the report should show")
	}

	u.showPage(pageTable)
	test.Tap(b.inspectBtn)
	if !b.side.Visible() || b.inspector.row == nil || b.inspector.row.key != "1.1.1.1" || len(b.table.rows) != 1 {
		t.Errorf("table again: inspector shown %v on %v, %d rows", b.side.Visible(), b.inspector.row, len(b.table.rows))
	}
	b.search.SetText("")
	if len(b.table.rows) != 5 {
		t.Errorf("unfiltered: %d rows", len(b.table.rows))
	}
}

// TestNoThemeOverridesOrNavigationLeaks checks that no workspace or dialog
// uses container.ThemeOverride (which duplicates Fyne font caches per scope
// and leaks parsed faces into HarfBuzz's planCache on Refresh), and that
// repeated tab switches and Settings open/close cycles keep live heap flat.
func TestNoThemeOverridesOrNavigationLeaks(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	dir, err := history.Dir()
	if err != nil {
		t.Fatal(err)
	}
	for _, earlier := range []bool{true, false} {
		if _, err := history.Save(dir, richDoc(earlier)); err != nil {
			t.Fatal(err)
		}
	}
	u := newUI(a, "test", systemDNS())
	u.win.Resize(fyne.NewSize(1280, 820))
	for _, p := range []int{pageChart, pageTable, pageFindings, pageResolvers, pageHistory, pageChart} {
		u.showPage(p)
	}
	if overrides := objectsOf[*container.ThemeOverride](u.win.Content()); len(overrides) > 0 {
		t.Fatalf("main window contains %d ThemeOverride(s), want 0", len(overrides))
	}
	d := u.showSettings()
	if top := u.win.Canvas().Overlays().Top(); top != nil {
		if overrides := objectsOf[*container.ThemeOverride](top); len(overrides) > 0 {
			t.Fatalf("Settings dialog contains %d ThemeOverride(s), want 0", len(overrides))
		}
	}
	d.Hide()

	// Warm up one cycle so caches reach steady state, then measure growth.
	heapMB := func() float64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return float64(m.HeapAlloc) / (1 << 20)
	}
	before := heapMB()
	for i := range 25 {
		u.showPage(i % len(pageNames))
	}
	for range 6 {
		dlg := u.showSettings()
		dlg.Hide()
	}
	// applyTheme with an unchanged mode must not replace the active theme.
	curTheme := u.app.Settings().Theme()
	u.applyTheme()
	if u.app.Settings().Theme() != curTheme {
		t.Error("applyTheme replaced the theme when the mode did not change")
	}
	after := heapMB()
	if growth := after - before; growth > 8 {
		t.Errorf("live heap grew by %.1f MB across 25 tab switches and 6 Settings opens (%.1f -> %.1f MB)", growth, before, after)
	}
}

// longChartData is a chart of 95 resolvers of every kind, the user's own
// among them, their means moved by shift.
func longChartData(shift float64) chartData {
	d := chartData{kinds: bench.Kinds, valueKind: bench.Cached, baselineVal: 25}
	for i := range 95 {
		m := 8 + float64(i)*0.5 + shift
		d.rows = append(d.rows, chartRow{
			key:    fmt.Sprintf("r-%02d", i),
			rank:   i + 1,
			title:  fmt.Sprintf("Resolver %d", i+1),
			proto:  "UDP",
			system: i == 34,
			t: [3]stats.Summary{
				{N: 50, Mean: m, Min: m - 1, Median: m, P95: m + 2},
				{N: 50, Mean: m + 15, Min: m + 10, Median: m + 15, P95: m + 20},
				{N: 50, Mean: m + 30, Min: m + 25, Median: m + 30, P95: m + 35},
			},
			value: msText(m),
		})
	}
	return d
}

// newLongChart is a scrolling chart of longChartData in a window.
func newLongChart(tb testing.TB) *barChart {
	test.NewTempApp(tb).Settings().SetTheme(newTheme(ModeLight))
	c := newBarChart(true)
	c.SetData(longChartData(0))
	test.NewTempWindow(tb, c).Resize(fyne.NewSize(900, 700))
	return c
}

// BenchmarkChartLayout lays out the rows in view as live updates move
// their means, as every update, scroll and resize does.
func BenchmarkChartLayout(b *testing.B) {
	c := newLongChart(b)
	ds := [2]chartData{longChartData(0), longChartData(0.3)}
	for i := range ds {
		ds[i].ensureScale()
	}
	size := c.body.Size()
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		c.data = ds[i%2]
		c.body.rend.Layout(size)
	}
}

// BenchmarkChartRefreshRow restyles rows as the pointer moves down them.
func BenchmarkChartRefreshRow(b *testing.B) {
	c := newLongChart(b)
	first, n := c.body.rend.first, c.body.rend.last-c.body.rend.first
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		c.body.setHover(first + i%n)
	}
}

func TestChartVirtualization(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	light := palettes[theme.VariantLight]

	d := longChartData(0)
	c := newBarChart(true)
	c.SetData(d)
	w := test.NewTempWindow(t, c)
	w.Resize(fyne.NewSize(900, 400))

	r := c.body.rend
	if got, want := c.body.MinSize().Height, float32(2*chartPadY+95*chartRowH); got != want {
		t.Fatalf("body MinSize.Height = %v, want %v", got, want)
	}
	if len(r.rows) >= 25 || r.first != 0 || r.last != len(r.rows) {
		t.Fatalf("initial viewport laid out [%d,%d) (%d rows), want small virtualized window from 0", r.first, r.last, len(r.rows))
	}
	if h := r.dash.Size().Height; h == 0 || h >= c.body.Size().Height/2 || r.dash.Image.Bounds().Dy() != int(math.Ceil(float64(h))) {
		t.Fatalf("initial viewport laid out a dashed line %v long down %v, want just the part in view", h, c.body.Size().Height)
	}

	// Growing the window vertically without changing width must reveal newly
	// visible rows even though body.MinSize().Height stays unchanged.
	prevLast := r.last
	w.Resize(fyne.NewSize(900, 700))
	if r.last <= prevLast {
		t.Errorf("after vertical resize to 700px: last=%d did not grow past %d", r.last, prevLast)
	}

	// Jumping to the bottom via End key scrolls and lays out the tail rows,
	// with selection styling and globally aligned baseline dashes.
	c.body.TypedKey(&fyne.KeyEvent{Name: fyne.KeyEnd})
	if c.body.sel != 94 || r.last != 95 || r.first < 70 {
		t.Fatalf("after End: sel=%d range=[%d,%d)", c.body.sel, r.first, r.last)
	}
	lastObj := r.rowObj(94)
	if lastObj == nil {
		t.Fatal("row 94 not laid out after End")
	}
	if got, want := lastObj.bg.Position().Y, float32(chartPadY+94*chartRowH); got != want {
		t.Errorf("row 94 Y = %v, want %v", got, want)
	}
	if lastObj.bg.FillColor != light[theme.ColorNameSelection] {
		t.Errorf("row 94 FillColor = %v, want selection color", lastObj.bg.FillColor)
	}
	// The objects that showed the head show the tail now, their titles
	// measured afresh.
	for i := r.first; i < r.last; i++ {
		if o := r.rowObj(i); o.title.Text != d.rows[i].title || o.title.Size() != o.title.MinSize() {
			t.Errorf("row %d after End: title %q sized %v", i, o.title.Text, o.title.Size())
		}
	}
	if top := r.dash.Position().Y; r.dashFirst == 0 || top != float32(r.dashFirst*(dashLen+dashGap)) || top+r.dash.Size().Height != c.body.Size().Height {
		t.Errorf("scrolled dashed line misaligned: first=%d at %v, size %v", r.dashFirst, r.dash.Position(), r.dash.Size())
	}

	// Filtering to far fewer rows while scrolled near the bottom must clamp
	// scroll offset and display all remaining rows.
	few := d
	few.rows = d.rows[:5]
	few.scaled = false
	c.SetData(few)
	if c.scroll.Offset.Y != 0 || r.first != 0 || r.last != 5 {
		t.Errorf("after filtering to 5 rows: offset=%v range=[%d,%d)", c.scroll.Offset.Y, r.first, r.last)
	}

	// Non-scrolling chart (used for PNG export) must still lay out every row.
	whole := newBarChart(false)
	whole.SetData(d)
	wholeRend := whole.body.CreateRenderer()
	wholeRend.Layout(fyne.NewSize(900, wholeRend.MinSize().Height))
	if whole.body.rend.first != 0 || whole.body.rend.last != 95 || len(whole.body.rend.rows) != 95 {
		t.Errorf("non-scrolling chart laid out [%d,%d) (%d rows), want all 95",
			whole.body.rend.first, whole.body.rend.last, len(whole.body.rend.rows))
	}
}
