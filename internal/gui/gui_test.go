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
	"reflect"
	"regexp"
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

// TestTheme checks which palette each appearance draws in, and which face
// each style of text.
func TestTheme(t *testing.T) {
	light, dark := palettes[theme.VariantLight], palettes[theme.VariantDark]
	for _, c := range []struct {
		mode ThemeMode
		os   fyne.ThemeVariant
		want map[fyne.ThemeColorName]color.Color
	}{
		{ModeLight, theme.VariantDark, light},
		{ModeDark, theme.VariantLight, dark},
		{ModeSystem, theme.VariantLight, light},
		{ModeSystem, theme.VariantDark, dark},
		{ModeSystem, 2, light}, // one Fyne may add
	} {
		if got := newTheme(c.mode).Color(colorSurface, c.os); got != c.want[colorSurface] {
			t.Errorf("%s, with the system in variant %d: surface %v", c.mode, c.os, got)
		}
	}
	// A color in one palette alone is Fyne's in the other.
	for n := range light {
		if dark[n] == nil {
			t.Errorf("the dark palette lacks %s", n)
		}
	}
	for n := range dark {
		if light[n] == nil {
			t.Errorf("the light palette lacks %s", n)
		}
	}

	th := newTheme(ModeLight)
	for style, want := range map[fyne.TextStyle]fyne.Resource{
		{}:                            fontText,
		{Bold: true}:                  fontTextBold,
		{Italic: true}:                fontTextItalic,
		{Bold: true, Italic: true}:    fontTextBoldItalic,
		{Monospace: true}:             fontMono,
		{Monospace: true, Bold: true}: fontMonoBold,
		{Symbol: true}:                theme.DefaultTheme().Font(fyne.TextStyle{Symbol: true}),
	} {
		if got := th.Font(style); got != want {
			t.Errorf("%+v is drawn in %s, want %s", style, got.Name(), want.Name())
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

// TestChartGeometry checks the chart of every kind: a mark at each mean a
// row has, on spans from the fastest to the slowest, and a line down the
// rows, from a notch on the axis, at the user's own resolver.
func TestChartGeometry(t *testing.T) {
	c, _, _ := newChartWindow(t)
	doc := sampleDoc()
	doc.Result.Results[2].DotCom = bench.Timing{} // Google, without .com lookups
	chart := func() chartData {
		return buildChartData(newView(report.NewDocument("test", doc.Result), false), bench.Cached, bench.Kinds, nil)
	}
	d := chart()
	c.SetData(d)
	g := c.body.rend.geom
	if g.max < d.max() || g.ticks[len(g.ticks)-1] != g.max {
		t.Fatalf("scale %v does not cover the data maximum %v", g.max, d.max())
	}
	near := func(a, b float32) bool { return math.Abs(float64(a-b)) < 0.01 }
	subtitles := map[string]string{
		"192.168.1.1": "IPv4", // the title is the address
		"Cloudflare":  "IPv4 · 1.1.1.1",
		"Google":      "IPv4 · 8.8.8.8",
		"Quad9":       "DoH · dns.quad9.net/dns-query",
	}
	for i, row := range d.rows {
		o := c.body.rend.rows[i]
		cy := float32(chartPadY+i*chartRowH) + chartRowH/2
		lo, hi := g.plotX1, g.plotX0
		for _, k := range bench.Kinds {
			m, sum := o.marks[k], row.t[k]
			if m.Visible() != (sum.N > 0) {
				t.Errorf("%s: %d %v lookups, marked: %v", row.title, sum.N, k, m.Visible())
			}
			if sum.N == 0 {
				continue
			}
			x := g.x(sum.Mean)
			lo, hi = min(lo, x), max(hi, x)
			if at := m.Position().AddXY(m.Size().Width/2, m.Size().Height/2); !near(at.X, x) || at.Y != cy {
				t.Errorf("%s: %v marked at %v, want %v, %v", row.title, k, at, x, cy)
			}
		}
		end := lo
		for _, s := range o.spans {
			if s.Visible() {
				if !near(s.Position().X, end) {
					t.Errorf("%s: a span from %v, want from %v", row.title, s.Position().X, end)
				}
				end = s.Position().X + s.Size().Width
			}
		}
		if !near(end, hi) {
			t.Errorf("%s: spans end at %v, want %v", row.title, end, hi)
		}
		if o.capsule.Visible() || o.dot.Visible() || o.median.Visible() || o.ci.Visible() || o.stub.Visible() {
			t.Errorf("%s: a distribution in the chart of every kind", row.title)
		}

		if o.value.Text != msText(row.t[bench.Cached].Mean) || row.system != (o.delta.Text == "") {
			t.Errorf("%s: value %q, delta %q", row.title, o.value.Text, o.delta.Text)
		}
		if got := o.proto.Text + o.address.Text; got != subtitles[row.title] || o.sysBg.Visible() != row.system {
			t.Errorf("%s: subtitle %q, Your DNS pill %v", row.title, got, o.sysBg.Visible())
		}
	}
	if r := d.rows[0]; r.title != "Cloudflare" || r.deltaTone != toneGood || !strings.HasPrefix(r.delta, "−") {
		t.Errorf("fastest row: %s, %q in tone %v", r.title, r.delta, r.deltaTone)
	}

	// The line at the user's own resolver, and its notch on the axis.
	axis := test.WidgetRenderer(c.axis).(*chartAxisRenderer)
	notched := func() bool { return slices.Contains(axis.Objects(), fyne.CanvasObject(axis.notch)) }
	dash := drawnDash(c)
	if dash == nil || !notched() {
		t.Fatalf("line at the user's own resolver %v, notch %v", dash != nil, notched())
	}
	x := g.x(d.rows[slices.IndexFunc(d.rows, func(r chartRow) bool { return r.system })].t[bench.Cached].Mean)
	if at := dash.Position(); math.Abs(float64(at.X+0.5-x)) > 0.5 || at.Y != 0 || dash.Size().Height != c.body.Size().Height ||
		axis.notch.Position().X+notchW/2. != at.X+0.5 {
		t.Errorf("line at %v, %v tall, notch at %v, want at %v", at, dash.Size().Height, axis.notch.Position(), x)
	}
	doc.Result.Results[0].Resolver.System = false
	c.SetData(chart())
	if drawnDash(c) != nil || notched() {
		t.Errorf("no resolver of the user's own: line %v, notch %v", drawnDash(c) != nil, notched())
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

// TestChartSingleKind checks the distribution drawn for one lookup kind: a
// capsule from the fastest lookup to p95, a bar over the confidence
// interval, a dot at the mean and a tick at the median.
func TestChartSingleKind(t *testing.T) {
	c, _, _ := newChartWindow(t)
	v := newView(sampleDoc(), false)
	d := buildChartData(v, bench.Uncached, []bench.Kind{bench.Uncached}, nil)
	c.SetData(d)
	g := c.body.rend.geom
	if slowest := d.rows[len(d.rows)-1].t[bench.Uncached].P95; g.max < slowest {
		t.Errorf("scale %v does not reach the slowest p95, %v", g.max, slowest)
	}
	near := func(a, b float32) bool { return math.Abs(float64(a-b)) < 0.01 }
	for i, row := range d.rows {
		o, u := c.body.rend.rows[i], row.t[bench.Uncached]
		for _, m := range []struct {
			name     string
			drawn    *canvas.Rectangle
			from, to float32
		}{
			{"capsule", o.capsule, g.x(u.Min), g.x(u.P95)},
			{"confidence interval", o.ci, g.x(u.Mean - u.CI95), g.x(u.Mean + u.CI95)},
			{"mean", o.dot, g.x(u.Mean) - markDot/2, g.x(u.Mean) + markDot/2},
			{"median", o.median, g.x(u.Median) - medianW/2, g.x(u.Median) + medianW/2},
		} {
			from := m.drawn.Position().X
			to := from + m.drawn.Size().Width
			if !m.drawn.Visible() || !near(from, m.from) || !near(to, m.to) {
				t.Errorf("%s: %s shown %v, from %v to %v, want %v to %v", row.title, m.name, m.drawn.Visible(), from, to, m.from, m.to)
			}
		}
		if o.spans[0].Visible() || o.stub.Visible() || slices.ContainsFunc(o.marks[:], (*canvas.Rectangle).Visible) {
			t.Errorf("%s: marks of the chart of every kind", row.title)
		}
		if o.value.Text != msText(u.Mean) {
			t.Errorf("%s: value %q", row.title, o.value.Text)
		}
		if i > 0 && d.rows[i-1].t[bench.Uncached].Mean > u.Mean {
			t.Errorf("rows not ranked by uncached time at %d", i)
		}
	}
	// The line at the user's own resolver follows the kind shown.
	if base := v.baseline().res.Uncached.Mean; d.baselineVal != base || drawnDash(c) == nil {
		t.Errorf("baseline %v, want the uncached mean %v", d.baselineVal, base)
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

	// A single kind past the scale: the capsule ends at the cut, and past
	// it nothing else is drawn.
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
	if !stubAt(tail) || tail.capsule.Position().X+tail.capsule.Size().Width != g.cut() || tail.dot.Hidden {
		t.Errorf("tail past the scale: capsule %v %v, stub %v, dot %v", tail.capsule.Position(), tail.capsule.Size(), !tail.stub.Hidden, !tail.dot.Hidden)
	}
	if !stubAt(gone) || !gone.dot.Hidden || !gone.ci.Hidden || !gone.median.Hidden || gone.capsule.Position().X != g.cut()-stubLead {
		t.Errorf("mean past the scale: dot %v, stub %v, capsule %v", !gone.dot.Hidden, !gone.stub.Hidden, gone.capsule.Position())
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
	test.MoveMouse(w.Canvas(), fyne.NewPos(0, 0)) // onto the column headings
	if got := c.body.rend.rows[1].bg.FillColor; c.body.hover != -1 || got == light[colorHover] {
		t.Errorf("the pointer gone: hover %d, row background %v", c.body.hover, got)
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

// TestTableHeadings checks that every heading fits its column in full, with
// the arrow it has while the table is sorted by it.
func TestTableHeadings(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	tv := newTableView()
	tv.set(newView(sampleDoc(), false), "")
	test.NewTempWindow(t, tv.root).Resize(fyne.NewSize(1600, 400)) // every column in view
	for i, col := range columns {
		tv.sortBy(i)
		var heading string
		for _, c := range objectsOf[*tableCell](tv.root) {
			if c.row < 0 && c.col == i {
				heading = test.WidgetRenderer(c).(*tableCellRenderer).text.Text
			}
		}
		if !strings.Contains(heading, col.title) || heading == col.title {
			t.Errorf("sorted by %q, its heading says %q", col.title, heading)
		}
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

// onlyResolvers has the app test the resolvers in specs, one on a line,
// and no others.
func onlyResolvers(p fyne.Preferences, specs string) {
	var builtin []string
	for _, r := range resolver.Builtin() {
		builtin = append(builtin, r.Spec())
	}
	p.SetString(prefDisabled, strings.Join(builtin, "\n"))
	p.SetBool(prefSystem, false)
	p.SetString(prefCustom, specs+"\n")
}

// TestRunTakesStopHook checks that Fyne has no stop hook left to wait for
// when the app quits, which can hang it, and that the hook still runs.
func TestRunTakesStopHook(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	l := a.Lifecycle().(stopHook)
	ran := 0
	l.SetOnStoppedHookExecuted(func() { ran++ })
	Run(a, "test", Options{})
	if l.OnStopped() != nil {
		t.Error("Fyne still has its stop hook")
	}
	if ran != 1 {
		t.Errorf("the stop hook ran %d times, want 1", ran)
	}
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
	onlyResolvers(p, slowAddr+" Slow\n"+fastAddr+" Fast")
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

// TestStopRun checks that Stop ends a run early, says so, and leaves the
// window ready for the next.
func TestStopRun(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	// Nothing answers, so that the run touches the window only once stopped.
	onlyResolvers(a.Preferences(), dnstest.UDP(t, func([]byte) []byte { return nil }).String())
	a.Preferences().SetInt(prefTimeout, 10_000)
	u := newUI(a, "test", systemDNS())
	done := make(chan struct{})
	u.onFinish = func() { close(done) }
	h := u.header

	// Start it with the button of the empty page, from the keyboard. The
	// button goes, and the keys no longer go to it.
	c := u.win.Canvas()
	c.Focus(u.bench.empty.run)
	pressKey(c, fyne.KeyReturn)
	if u.cancel == nil || h.run.Text() != "Stop" || !h.export.Disabled() {
		t.Fatalf("started: running %v, button %q, export disabled %v", u.cancel != nil, h.run.Text(), h.export.Disabled())
	}
	if u.bench.empty.run.Visible() || c.Focused() != nil {
		t.Errorf("started: the empty page's button is shown %v, and %T has the focus", u.bench.empty.run.Visible(), c.Focused())
	}
	test.Tap(h.run)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the run did not stop")
	}
	if u.cancel != nil || h.run.Text() != "Run benchmark" || h.run.Disabled() || h.export.Disabled() {
		t.Errorf("stopped: running %v, button %q, disabled %v, export disabled %v", u.cancel != nil, h.run.Text(), h.run.Disabled(), h.export.Disabled())
	}
	if got := u.bench.eyebrow.Text(); !strings.HasPrefix(got, "Stopped early · ") || !u.current.doc.Result.Interrupted {
		t.Errorf("status line %q, interrupted %v", got, u.current.doc.Result.Interrupted)
	}
	// Nothing was measured because the run was stopped, not for want of a
	// connection.
	if verdict, page := u.bench.headline.Text(), u.bench.empty.title.Text(); verdict != "Stopped before any resolver was measured" ||
		page != "The run was stopped early" || u.bench.dot.fill == theme.ColorNameError {
		t.Errorf("verdict %q (dot %s), over %q", verdict, u.bench.dot.fill, page)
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
		if it.id >= 0 && it.id < len(h.entries) {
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

// TestHistoryChangedTint checks the Changed figure is good news if every
// resolver that changed got faster, a warning if every one got slower,
// muted if none changed, and plain if some did each.
func TestHistoryChangedTint(t *testing.T) {
	isolate(t)
	h := newUI(test.NewTempApp(t), "test", systemDNS()).history
	for _, c := range []struct {
		faster, slower int
		value          string
		ink            fyne.ThemeColorName
	}{
		{3, 0, "3", colorGoodInk},
		{0, 2, "2", colorWarnInk},
		{0, 0, "0", colorTextMuted},
		{2, 1, "3", theme.ColorNameForeground},
	} {
		h.setChanged(c.faster, c.slower)
		if unit := fmt.Sprintf("%d faster · %d slower", c.faster, c.slower); h.changed.ink != c.ink || h.changed.value != c.value || h.changed.unit != unit {
			t.Errorf("%s: %q %q in %s, want %q in %s", unit, h.changed.value, h.changed.unit, h.changed.ink, c.value, c.ink)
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
		u := newUI(a, "1.3.0", systemDNS(sys...))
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

// TestThemeSwitch checks that everything drawn restyles in place when the
// appearance changes: each page must look as it does in a window opened in
// that appearance.
func TestThemeSwitch(t *testing.T) {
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
	open := func(mode ThemeMode) *ui {
		a.Preferences().SetString(prefTheme, string(mode))
		u := newUI(a, "test", systemDNS())
		u.win.Resize(fyne.NewSize(1280, 820))
		return u
	}
	// Positions are left out: the desktop lays a window out again as its
	// texts change size, and Fyne's test driver does not.
	place := regexp.MustCompile(` (pos|size)="[^"]*"`)
	draw := func(u *ui, page int) (lines []string, images []*canvas.Image) {
		u.showPage(page)
		markup := test.RenderToMarkup(u.win.Canvas())
		return strings.Split(place.ReplaceAllString(markup, ""), "\n"), objectsOf[*canvas.Image](u.win.Content())
	}
	for _, mode := range [][2]ThemeMode{{ModeLight, ModeDark}, {ModeDark, ModeLight}} {
		u := open(mode[0])
		for page := range pageNames {
			draw(u, page)
		}
		a.Settings().SetTheme(newTheme(mode[1]))
		fresh := open(mode[1])
		for page, name := range pageNames {
			got, gotImages := draw(u, page)
			want, wantImages := draw(fresh, page)
			if len(got) != len(want) || len(gotImages) != len(wantImages) {
				t.Errorf("%s, switched to %s: %d lines and %d images, want %d and %d", name, mode[1], len(got), len(gotImages), len(want), len(wantImages))
				continue
			}
			for i := range want {
				if got[i] != want[i] {
					t.Errorf("%s, switched to %s:\n got %s\nwant %s", name, mode[1], strings.TrimSpace(got[i]), strings.TrimSpace(want[i]))
				}
			}
			for i, img := range wantImages {
				if g := gotImages[i]; g.Resource != img.Resource || !reflect.DeepEqual(g.Image, img.Image) {
					t.Errorf("%s, switched to %s: image %d of %d differs", name, mode[1], i, len(wantImages))
				}
			}
		}
	}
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
	if in.copyBtn.Text() != "Copy" || in.copied.button != nil {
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

// TestInspectorFits checks that a 1280×820 window shows everything about an
// encrypted resolver, its four checks included, without scrolling.
func TestInspectorFits(t *testing.T) {
	isolate(t)
	u := newUI(test.NewTempApp(t), "test", systemDNS())
	u.win.Resize(fyne.NewSize(1280, 820))
	u.showDoc(richDoc(false), false)
	u.bench.selectResolver("quic://dns.adguard-dns.com")
	in := u.bench.inspector
	bottom := func(o fyne.CanvasObject) float32 {
		return fyne.CurrentApp().Driver().AbsolutePositionForObject(o).Y + o.Size().Height
	}
	for _, c := range []*checkRow{in.nx, in.rebind, in.sec, in.conn} {
		if !c.root.Visible() || bottom(c.root) > bottom(in.root) {
			t.Errorf("check %q shown %v, down to %v, in an inspector down to %v", c.pill.label, c.root.Visible(), bottom(c.root), bottom(in.root))
		}
	}
}

// TestSparkline checks what the inspector's plot draws: each kind's
// samples in its own color, on a scale from the least to the greatest, a
// lone sample, and nothing at all, for which it keeps no pixels.
func TestSparkline(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeDark))
	p := palettes[theme.VariantDark]
	s := newSparkline()
	w := test.NewTempWindow(t, s)
	w.SetPadded(false)
	w.Resize(fyne.NewSize(288, sparkH))
	r := test.WidgetRenderer(s).(*sparklineRenderer)
	empty := func(when string) {
		t.Helper()
		if objs := r.Objects(); len(objs) != 1 || objs[0] != r.none || r.buf != nil || r.plot.Image != nil {
			t.Errorf("%s: %d objects drawn, pixels kept %v, image kept %v", when, len(objs), r.buf != nil, r.plot.Image != nil)
		}
	}
	empty("no samples yet")

	// drawn is which kinds' colors are in the plot.
	drawn := func() (kinds []bench.Kind) {
		near := func(a, b uint8) bool { return max(a, b)-min(a, b) <= 12 }
		for _, k := range bench.Kinds {
			c := color.NRGBAModel.Convert(p[seriesColor(k)]).(color.NRGBA)
			for i := 0; i < len(r.buf.Pix); i += 4 {
				if px := r.buf.Pix[i : i+4]; px[3] >= 200 && near(px[0], c.R) && near(px[1], c.G) && near(px[2], c.B) {
					kinds = append(kinds, k)
					break
				}
			}
		}
		return kinds
	}
	all := sparkFixture() // .com, uncached, cached
	s.set(all)
	if got := drawn(); !slices.Equal(got, bench.Kinds) || !slices.Contains(r.Objects(), fyne.CanvasObject(r.plot)) {
		t.Errorf("every kind: drew %v", got)
	}
	if hi, lo := fmt.Sprintf("%.1f", slices.Max(all[0].samples)), fmt.Sprintf("%.1f", slices.Min(all[2].samples)); r.hi.Text != hi || r.lo.Text != lo {
		t.Errorf("scale from %q to %q, want %q to %q", r.lo.Text, r.hi.Text, lo, hi)
	}
	buf := r.buf
	s.set(all[1:2])
	if got := drawn(); !slices.Equal(got, []bench.Kind{bench.Uncached}) || r.buf != buf {
		t.Errorf("one kind: drew %v, in the same pixels %v", got, r.buf == buf)
	}
	s.set([]sparkSeries{{samples: []float64{20}, median: 20, p95: 20, color: colorSeriesCached}})
	if got := drawn(); !slices.Equal(got, []bench.Kind{bench.Cached}) {
		t.Errorf("one sample: drew %v", got)
	}
	s.set(nil)
	empty("samples gone")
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

	// No resolver answered.
	doc = report.NewDocument("test", &bench.Result{Results: sampleDoc().Result.Results[4:], Interrupted: true, Error: bench.ErrNoConnectivity.Error()})
	if text, sev := newView(doc, false).verdictSummary(); !strings.HasPrefix(text, "No resolver could be measured") || sev != analysis.Bad {
		t.Errorf("verdict with no resolver answering = %q, %v", text, sev)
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

// TestLookupKind checks that choosing a lookup kind draws and ranks the
// chart by it, and that its legend and the inspector follow.
func TestLookupKind(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	b := newBenchmarkView(func() {})
	test.NewTempWindow(t, b.root).Resize(fyne.NewSize(1100, 700))
	doc := sampleDoc()
	cloudflare, google := &doc.Result.Results[1], &doc.Result.Results[2]
	cloudflare.Uncached, google.Uncached = google.Uncached, cloudflare.Uncached
	b.set(newView(report.NewDocument("test", doc.Result), false))
	for _, c := range []struct {
		mode          int // of kindModes
		first, legend string
		kinds         []bench.Kind
	}{
		{0, "Cloudflare", "", bench.Kinds},
		{2, "Google", "Uncached lookups", []bench.Kind{bench.Uncached}},
		{1, "Cloudflare", "Cached lookups", []bench.Kind{bench.Cached}},
		{0, "Cloudflare", "", bench.Kinds},
	} {
		b.kinds.Select(c.mode)
		if d := b.chart.data; d.rows[0].title != c.first || !slices.Equal(d.kinds, c.kinds) {
			t.Errorf("%s: %s first, drawing %v; want %s, %v", kindModes[c.mode], d.rows[0].title, d.kinds, c.first, c.kinds)
		}
		one := c.legend != ""
		if b.legendAll.Visible() == one || b.legendOne.Visible() != one || one && b.legendLabel.Text() != c.legend {
			t.Errorf("%s: legend of every kind %v, of one %v, %q", kindModes[c.mode], b.legendAll.Visible(), b.legendOne.Visible(), b.legendLabel.Text())
		}
		if got := b.inspector.kinds.selected; got != c.mode {
			t.Errorf("%s: the inspector shows %s", kindModes[c.mode], kindModes[got])
		}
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

// TestFocusStaysInView checks that a control keeps the focus from one page
// to another only while it is in view: hidden, it would still take the
// keys. The chart or table shown takes it over.
func TestFocusStaysInView(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	u := newUI(a, "test", systemDNS())
	u.showDoc(sampleDoc(), false)
	c, b := u.win.Canvas(), u.bench
	chart, table, filter := b.chart.body, b.table.table, b.search.entry
	for _, s := range []struct {
		from  int
		focus fyne.Focusable
		to    int
		want  fyne.Focusable
	}{
		{pageChart, chart, pageTable, table},
		{pageTable, table, pageChart, chart},
		{pageChart, b.kinds, pageTable, table},
		{pageChart, filter, pageTable, filter}, // they share it
		{pageChart, filter, pageHistory, nil},
		{pageTable, table, pageFindings, nil},
		{pageResolvers, u.resolvers.addSpec.entry, pageChart, chart},
		{pageChart, u.header.run, pageHistory, u.header.run},
		{pageChart, nil, pageTable, nil},
	} {
		u.showPage(s.from)
		c.Unfocus()
		if s.focus != nil {
			c.Focus(s.focus)
		}
		if c.Focused() != s.focus {
			t.Fatalf("%T does not take the focus on page %d", s.focus, s.from)
		}
		u.showPage(s.to)
		if got := c.Focused(); got != s.want {
			t.Errorf("from %T on page %d, page %d has the focus on %T, want %T", s.focus, s.from, s.to, got, s.want)
		}
	}
}

// objectsOf lists the objects of type T drawn under o, through the
// widgets' own renderers, leaving out the hidden ones.
func objectsOf[T fyne.CanvasObject](o fyne.CanvasObject) []T {
	var out []T
	var walk func(fyne.CanvasObject)
	walk = func(o fyne.CanvasObject) {
		if !o.Visible() {
			return
		}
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
	shortcut := func(k fyne.KeyName) fyne.Shortcut {
		return &desktop.CustomShortcut{KeyName: k, Modifier: fyne.KeyModifierShortcutDefault}
	}
	press := func(k fyne.KeyName) { u.handleShortcut(shortcut(k)) }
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

	// They work in every text field too, which gets them in the window's
	// place while it has the focus.
	u.showDoc(sampleDoc(), false)
	fields := 0
	for _, page := range []int{pageChart, pageTable, pageResolvers, pageHistory} {
		u.showPage(page)
		for _, in := range objectsOf[*uiInput](u.win.Content()) {
			fields++
			u.win.Canvas().Focus(in.entry)
			in.entry.TypedShortcut(shortcut(fyne.Key3))
			if u.page != pageFindings {
				t.Errorf("shortcut %s, typed in %q on page %d, does nothing", fyne.Key3, in.entry.PlaceHolder, page)
			}
			u.showPage(page)
		}
	}
	if fields != 5 { // the filter on two pages, and three fields on Resolvers
		t.Errorf("typed in %d text fields, want 5", fields)
	}

	// With nothing selected, the run shortcut says so and shows where to
	// choose resolvers, rather than starting a run. Until that message is
	// closed, no shortcut acts behind it.
	u.resolvers.setAll(false)
	press(fyne.KeyR)
	if u.cancel != nil || u.page != pageResolvers || u.win.Canvas().Overlays().Top() == nil {
		t.Errorf("run with nothing selected: running %v, page %d, dialog shown %v",
			u.cancel != nil, u.page, u.win.Canvas().Overlays().Top() != nil)
	}
	press(fyne.KeyR)
	press(fyne.Key1)
	if n := len(u.win.Canvas().Overlays().List()); n != 1 || u.page != pageResolvers {
		t.Errorf("shortcuts with a message open: %d messages, page %d, want 1 and %d", n, u.page, pageResolvers)
	}
}

// TestSegmented checks choosing by mouse and by keyboard: each choice is
// reported once, and the thumb goes under its label.
func TestSegmented(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	var got []int
	s := newSegmented([]string{"Cached", "Uncached", ".com"}, func(i int) { got = append(got, i) })
	c := test.NewTempWindow(t, container.NewCenter(s)).Canvas()
	r := test.WidgetRenderer(s).(*segmentedRenderer)
	middle := func(o fyne.CanvasObject) fyne.Position {
		return o.Position().AddXY(o.Size().Width/2, o.Size().Height/2)
	}
	click := func(i int) func() {
		return func() { test.TapCanvas(c, middle(r.texts[i]).Add(s.Position())) }
	}
	press := func(k fyne.KeyName) func() { return func() { pressKey(c, k) } }
	for _, step := range []struct {
		name string
		do   func()
		want int
	}{
		{"clicking .com", click(2), 2},
		{"clicking it again", click(2), 2},
		{"Left, with the focus the click gave it", press(fyne.KeyLeft), 1},
		{"Home", press(fyne.KeyHome), 0},
		{"Left at the first", press(fyne.KeyLeft), 0},
		{"Right", press(fyne.KeyRight), 1},
		{"End", press(fyne.KeyEnd), 2},
		{"Right at the last", press(fyne.KeyRight), 2},
		{"clicking Cached", click(0), 0},
	} {
		step.do()
		if off := middle(r.thumb).X - middle(r.texts[step.want]).X; s.selected != step.want || math.Abs(float64(off)) > 0.01 {
			t.Errorf("%s: chose %d, with the thumb %v off label %d", step.name, s.selected, off, step.want)
		}
	}
	if want := []int{2, 1, 0, 1, 2, 0}; !slices.Equal(got, want) {
		t.Errorf("choices reported: %v, want %v", got, want)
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
			if c.row == i {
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
	// Each is listed with its address, as one provider may have several.
	var texts []string
	for _, s := range objectsOf[*themedText](f.content) {
		texts = append(texts, s.Text())
	}
	for _, want := range []string{"Cloudflare (1.1.1.1)", "Cloudflare (2606:4700:4700::1111)"} {
		if !slices.Contains(texts, want) {
			t.Errorf("%q is not listed among the faster resolvers: %q", want, texts)
		}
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
	if f.copied.button != nil || copies[1].Text() != "Copy" {
		t.Errorf("the Copied feedback outlived the report: %q", copies[1].Text())
	}
}

// TestCloseStopsFeedback checks that closing the window ends the Copied
// feedback in the inspector and the findings, stopping their timers well
// before they are due, and stops the empty state's spinner, so that nothing
// fires on a closed window.
func TestCloseStopsFeedback(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	if _, err := history.Add(richDoc(false)); err != nil {
		t.Fatal(err)
	}
	u := newUI(a, "test", systemDNS())
	b := u.bench
	if b.v == nil || b.v.live {
		t.Fatal("the saved run should be on show")
	}

	test.Tap(b.inspector.copyBtn)
	u.showPage(pageFindings)
	copies := objectsOf[*uiButton](b.findings.content)
	if len(copies) == 0 {
		t.Fatal("no Copy button in the findings")
	}
	test.Tap(copies[0])
	b.empty.set(newView(report.NewDocument("test", &bench.Result{Started: time.Now()}), true))
	buttons := []*uiButton{b.inspector.copyBtn, copies[0]}
	timers := []*time.Timer{b.inspector.copied.timer, b.findings.copied.timer}
	if timers[0] == nil || timers[1] == nil || buttons[0].Text() != "Copied" || buttons[1].Text() != "Copied" || !b.empty.spinning {
		t.Fatalf("before closing: inspector %q, findings %q, spinning %v", buttons[0].Text(), buttons[1].Text(), b.empty.spinning)
	}

	u.win.Close()
	for i, where := range []string{"inspector", "findings"} {
		// Stop reports whether it stopped a pending timer: these were stopped
		// on closing, long before they were due.
		if pending := timers[i].Stop(); pending || buttons[i].Text() != "Copy" {
			t.Errorf("%s after closing: button %q, timer pending %v", where, buttons[i].Text(), pending)
		}
	}
	if b.empty.spinning {
		t.Error("the empty state still spins after the window closed")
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
		if it.res.Spec() == r.entries[0].Spec() {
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

	// With every protocol off, the list says why it is empty, and there is
	// no run to estimate.
	for _, p := range resolver.AllProtocols {
		if c.protocols[p] {
			test.Tap(r.protos[p])
		}
	}
	if len(r.entries) != 0 || !r.none.Visible() || !strings.HasPrefix(r.none.String(), "Every protocol") || badge() != "0" || r.estimate.value != "—" {
		t.Errorf("all off: %d entries, note %q, badge %q, estimate %q", len(r.entries), r.none.String(), badge(), r.estimate.value)
	}
}

// TestAddResolver checks what the Resolvers page says of an address added
// there, and that it says so only for as long as it is true.
func TestAddResolver(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	u := newUI(a, "test", systemDNS())
	u.showPage(pageResolvers)
	r, c := u.resolvers, u.win.Canvas()
	if u.catalog.protocols[resolver.DoQ] {
		test.Tap(r.protos[resolver.DoQ])
	}
	add := func(spec string) func() {
		return func() {
			r.addSpec.SetText(spec)
			c.Focus(r.addSpec.entry)
			pressKey(c, fyne.KeyReturn)
		}
	}
	remove := func() {
		for _, it := range objectsOf[*resolverItem](r.root) {
			if it.res.Spec() == "quic://a.example" {
				test.Tap(it.remove)
				return
			}
		}
		t.Error("quic://a.example is not in the list")
	}
	const off = ", but DNS over QUIC is switched off above, so it is hidden and will not be tested."
	for _, step := range []struct {
		name string
		do   func()
		want string
	}{
		{"a new address, its protocol off", add("quic://a.example"), "Added quic://a.example" + off},
		{"the same one again", add("quic://a.example"), "quic://a.example is already listed" + off},
		{"switching the protocol on", func() { test.Tap(r.protos[resolver.DoQ]) }, ""},
		{"the same one, its protocol on", add("quic://a.example"), "quic://a.example is already listed."},
		{"a new address, its protocol on", add("quic://b.example"), ""},
		{"filtering the list", func() { r.search.SetText("a.example") }, ""},
		{"the first one again", add("quic://a.example"), "quic://a.example is already listed."},
		{"removing it", remove, ""},
	} {
		step.do()
		if got := r.notice.String(); got != step.want || r.notice.Visible() != (step.want != "") {
			t.Errorf("%s: says %q (shown %v), want %q", step.name, got, r.notice.Visible(), step.want)
		}
	}
	if u.catalog.isCustom("quic://a.example") || !u.catalog.isCustom("quic://b.example") {
		t.Errorf("custom resolvers left: %v, want only quic://b.example", u.catalog.custom)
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
			if it.id >= 0 && it.id < len(h.entries) {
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
		if it.id < 0 || it.id >= len(h.deltas) {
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
			t.Errorf("settings shows a stock Fyne button %q", b.Text)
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

// TestButton checks presses by mouse and keyboard, that a button shows the
// pointer on it only while it is there, and that disabled it takes neither.
func TestButton(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	taps := 0
	b := newButton("Run benchmark", iconPlay, btnPrimary, func() { taps++ })
	c := test.NewTempWindow(t, container.NewCenter(b)).Canvas()
	bg := test.WidgetRenderer(b).(*uiButtonRenderer).bg
	primary := &desktop.MouseEvent{Button: desktop.MouseButtonPrimary}

	idle := bg.FillColor
	b.MouseIn(primary)
	hovered := bg.FillColor
	if hovered == idle || b.Cursor() != desktop.PointerCursor {
		t.Errorf("hovered: fill %v, idle %v, cursor %v", hovered, idle, b.Cursor())
	}
	b.MouseDown(&desktop.MouseEvent{Button: desktop.MouseButtonSecondary})
	if bg.FillColor != hovered {
		t.Error("the secondary button, which does not tap it, looks like a press")
	}
	b.MouseDown(primary)
	if bg.FillColor == hovered || bg.FillColor == idle {
		t.Errorf("pressed: fill %v", bg.FillColor)
	}
	b.MouseUp(primary)
	if bg.FillColor != hovered {
		t.Errorf("let go: fill %v, want %v", bg.FillColor, hovered)
	}
	// Leaving it with the mouse button down ends the press too.
	b.MouseDown(primary)
	b.MouseOut()
	if bg.FillColor != idle {
		t.Errorf("after the pointer left: fill %v", bg.FillColor)
	}
	// Hidden under the pointer, as a recycled list row's button is, it gets
	// no MouseOut. Shown again, it has forgotten the pointer.
	b.MouseIn(primary)
	b.MouseDown(primary)
	b.Hide()
	b.Show()
	if b.hovered || b.pressed || bg.FillColor != idle {
		t.Errorf("shown again: hovered %v, pressed %v, fill %v", b.hovered, b.pressed, bg.FillColor)
	}

	test.Tap(b)
	c.Focus(b)
	for _, k := range []fyne.KeyName{fyne.KeySpace, fyne.KeyReturn, fyne.KeyEnter, fyne.KeyTab, fyne.KeyA} {
		pressKey(c, k)
	}
	if taps != 4 {
		t.Errorf("%d presses, want 4: a tap, Space, Return and Enter", taps)
	}

	// Disabled with focus, as Stop is when a run ends, it gives the focus
	// up, so that enabled again it shows no focus it does not have.
	b.Disable()
	if b.focused || c.Focused() != nil {
		t.Errorf("disabled with focus: focused %v, canvas focus %v", b.focused, c.Focused())
	}
	test.Tap(b)
	b.TypedKey(&fyne.KeyEvent{Name: fyne.KeySpace})
	b.MouseIn(primary)
	if taps != 4 || b.hovered || b.Cursor() != desktop.DefaultCursor {
		t.Errorf("disabled: %d presses, hovered %v, cursor %v", taps, b.hovered, b.Cursor())
	}
	b.Enable()
	test.Tap(b)
	if taps != 5 {
		t.Error("enabled again, it takes no taps")
	}
}

// TestInput checks that a uiInput hides the frame of the Entry inside it,
// offers to clear its text while there is some, and disabled takes neither
// clicks nor typing.
func TestInput(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	in := newInput("Filter resolvers", iconSearch)
	var changed []string
	submitted := ""
	in.OnChanged = func(s string) { changed = append(changed, s) }
	in.OnSubmitted = func(s string) { submitted = s }
	c := test.NewTempWindow(t, container.NewCenter(container.New(fixedWidth(220), in))).Canvas()
	er := test.WidgetRenderer(in.entry).Objects()
	if box, border := er[0].(*canvas.Rectangle), er[1].(*canvas.Rectangle); box.Visible() || border.Visible() {
		t.Error("the Entry still draws its own border or background")
	}

	in.Tapped(&fyne.PointEvent{}) // on the frame, beside the text
	if c.Focused() != fyne.Focusable(in.entry) {
		t.Fatal("clicking the frame should focus the text")
	}
	test.Type(in.entry, "quad")
	pressKey(c, fyne.KeyReturn)
	if in.Text() != "quad" || submitted != "quad" || !in.clear.Visible() {
		t.Errorf("typed: %q, submitted %q, clear shown %v", in.Text(), submitted, in.clear.Visible())
	}
	in.clear.MouseIn(&desktop.MouseEvent{})
	test.Tap(in.clear)
	if in.Text() != "" || in.clear.Visible() || c.Focused() != fyne.Focusable(in.entry) {
		t.Errorf("cleared: %q, clear shown %v, focus %v", in.Text(), in.clear.Visible(), c.Focused())
	}
	in.SetText("9.9.9.9")
	if !in.clear.Visible() || in.clear.hovered {
		t.Errorf("SetText: clear shown %v, hovered %v", in.clear.Visible(), in.clear.hovered)
	}
	if want := []string{"q", "qu", "qua", "quad", "", "9.9.9.9"}; !slices.Equal(changed, want) {
		t.Errorf("changes %q, want %q", changed, want)
	}

	in.Disable()
	if in.focused || c.Focused() != nil || in.clear.Visible() || in.Cursor() != desktop.DefaultCursor || in.entry.Cursor() != desktop.DefaultCursor {
		t.Errorf("disabled: focused %v, canvas focus %v, clear shown %v, cursors %v %v", in.focused, c.Focused(), in.clear.Visible(), in.Cursor(), in.entry.Cursor())
	}
	in.Tapped(&fyne.PointEvent{})
	in.entry.TypedRune('x')
	if c.Focused() != nil || in.Text() != "9.9.9.9" {
		t.Errorf("clicked and typed in while disabled: focus %v, text %q", c.Focused(), in.Text())
	}
	in.Enable()
	if in.Disabled() || !in.clear.Visible() || in.Cursor() != desktop.TextCursor || in.entry.Cursor() != desktop.TextCursor {
		t.Errorf("enabled again: disabled %v, clear shown %v, cursors %v %v", in.Disabled(), in.clear.Visible(), in.Cursor(), in.entry.Cursor())
	}
}

// TestSelect checks that a drop-down's frame shows its focus, and never
// the Select inside it, and which keys it takes.
func TestSelect(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	sel := newSelect([]string{"25", "50 (default)", "100"}, nil)
	sel.SetSelected("50 (default)")
	c := test.NewTempWindow(t, container.New(fixedWidth(220), sel.frame)).Canvas()
	inner := test.WidgetRenderer(sel).Objects()[0].(*canvas.Rectangle) // the Select's own background
	state := func(when string, focused bool) {
		t.Helper()
		if sel.frame.focused != focused || inner.FillColor != color.Transparent {
			t.Errorf("%s: the frame shows focus %v, want %v; the Select fills itself with %v", when, sel.frame.focused, focused, inner.FillColor)
		}
	}
	state("idle", false)
	c.Focus(sel)
	state("focused", true)
	pressKey(c, fyne.KeyRight)
	if sel.Selected != "100" {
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
	if c.Overlays().Top() == nil {
		t.Fatal("tapped, it shows no list")
	}
	state("open", true)
	pressKey(c, fyne.KeyEscape)
	if c.Overlays().Top() != nil || len(passed) != 1 || c.Focused() != fyne.Focusable(sel) {
		t.Errorf("Escape on the open list: overlay %v, passed on %v, focus %v", c.Overlays().Top(), passed, c.Focused())
	}

	sel.Disable()
	state("disabled with focus", false)
	test.Tap(sel)
	if c.Focused() != nil || c.Overlays().Top() != nil {
		t.Errorf("disabled: focus %v, list shown %v", c.Focused(), c.Overlays().Top() != nil)
	}
	sel.Enable()
	state("enabled again", false)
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

// TestCopyButton checks that a Copy button says "Copied" for a moment after
// copying, in the width it always had, and that a timer that fires just as
// a second Copy stops it, too late, does not cut short what that one says.
func TestCopyButton(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	var f copyFeedback
	b := newCopyButton(&f, func() string { return "1.1.1.1" })
	test.NewTempWindow(t, container.NewCenter(b))
	r := test.WidgetRenderer(b).(*uiButtonRenderer)
	w := b.MinSize().Width
	check := func(when, label string, ic *icon) {
		t.Helper()
		if b.Text() != label || b.icon != ic || r.text.Text != label || (f.timer != nil) != (label == "Copied") {
			t.Errorf("%s: %q, drawn %q, timer %v", when, b.Text(), r.text.Text, f.timer != nil)
		}
		if got := b.MinSize().Width; got != w || r.contentWidth()+2*btnPadX > w || r.bg.Size().Width != w {
			t.Errorf("%s: width %v, content %v, chrome %v, want %v", when, got, r.contentWidth()+2*btnPadX, r.bg.Size().Width, w)
		}
	}
	check("new", "Copy", iconCopy)
	test.Tap(b)
	if got := fyne.CurrentApp().Clipboard().Content(); got != "1.1.1.1" {
		t.Errorf("copied %q", got)
	}
	check("after Copy", "Copied", iconCheck)
	first := f.ended
	test.Tap(b)
	f.expire(first)
	check("after the first Copy's timer", "Copied", iconCheck)
	f.expire(f.ended)
	check("after its own timer", "Copy", iconCopy)
}

// TestCheck checks ticking a box by mouse and keyboard, and that disabled
// it takes neither.
func TestCheck(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	var got []bool
	c := newCheck("Full scale", func(on bool) { got = append(got, on) })
	w := test.NewTempWindow(t, container.NewCenter(c))
	tick := test.WidgetRenderer(c).(*uiCheckRenderer).mark
	state := func(after string, on bool) {
		t.Helper()
		if c.Checked != on || tick.Visible() != on {
			t.Errorf("after %s: checked %v, ticked %v, want %v", after, c.Checked, tick.Visible(), on)
		}
	}
	state("nothing", false)
	test.Tap(c)
	state("a tap", true)
	w.Canvas().Focus(c)
	pressKey(w.Canvas(), fyne.KeySpace)
	state("Space", false)
	pressKey(w.Canvas(), fyne.KeyReturn)
	state("Return", true)
	c.SetChecked(true) // no change, no call

	// Disabled with focus, it gives the focus up.
	c.Disable()
	if c.focused || w.Canvas().Focused() != nil || c.Cursor() != desktop.DefaultCursor {
		t.Errorf("disabled with focus: focused %v, canvas focus %v, cursor %v", c.focused, w.Canvas().Focused(), c.Cursor())
	}
	test.Tap(c)
	c.TypedKey(&fyne.KeyEvent{Name: fyne.KeySpace})
	state("a tap and Space while disabled", true)
	c.Enable()
	test.Tap(c)
	state("a tap once enabled again", false)
	if want := []bool{true, false, true, false}; !slices.Equal(got, want) {
		t.Errorf("changes reported: %v, want %v", got, want)
	}
}

// TestVerdictStrip checks the strip over the Benchmark workspace: its
// status line, verdict and key figures before, during and after a run.
func TestVerdictStrip(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newTheme(ModeLight))
	b := newBenchmarkView(func() {})
	w := test.NewTempWindow(t, b.root)
	w.Resize(fyne.NewSize(1280, 800))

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

// TestHeader checks the header's tabs, its run button, and when its status
// shows.
func TestHeader(t *testing.T) {
	isolate(t)
	a := test.NewTempApp(t)
	a.Settings().SetTheme(newTheme(ModeLight))
	u := newUI(a, "test", systemDNS())
	h := u.header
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
	for p, name := range pageNames {
		u.showPage(p)
		if n := len(objectsOf[*container.ThemeOverride](u.win.Content())); n > 0 {
			t.Errorf("%s contains %d ThemeOverride(s), want 0", name, n)
		}
	}
	u.showPage(pageChart)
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
