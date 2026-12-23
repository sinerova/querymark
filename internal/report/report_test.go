package report

import (
	"bytes"
	"encoding/csv"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/sinerova/querymark/internal/analysis"
	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/resolver"
	"github.com/sinerova/querymark/internal/stats"
)

func sampleResult() *bench.Result {
	mk := func(spec, name string, system bool, samples ...float64) bench.ResolverResult {
		r, _ := resolver.ParseSpec(spec)
		r.Name, r.System = name, system
		rr := bench.ResolverResult{Resolver: r, Status: bench.Status{State: bench.StateOK}}
		for _, k := range bench.Kinds {
			t := rr.Timing(k)
			t.Samples = samples
			t.Sent, t.Answered = len(samples), len(samples)
			t.Summary = stats.Summarize(samples)
		}
		return rr
	}
	sys := mk("192.168.1.1", "Router", true, 20, 21, 22, 23)
	sys.Status.Redirects = bench.Redirects{Tested: true, DotCom: true, To: netip.MustParseAddr("198.51.100.7")}
	dead := bench.ResolverResult{Resolver: resolver.Plain(netip.MustParseAddr("192.0.2.1")), Status: bench.Status{State: bench.StateError, Detail: "timed out"}}
	return &bench.Result{
		Started:  time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC),
		Settings: bench.Settings{Rounds: 4, Interval: 20 * time.Millisecond, Timeout: time.Second},
		Results: []bench.ResolverResult{
			sys,
			mk("https://cloudflare-dns.com/dns-query", "Cloudflare", false, 10, 11, 12, 13),
			dead,
		},
	}
}

func TestTable(t *testing.T) {
	var buf bytes.Buffer
	if err := Table(&buf, NewDocument("test", sampleResult())); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"Cloudflare  https://cloudflare-dns.com/dns-query", "11.5 ±", "DoH", "SR...", "Not measured:",
		"192.0.2.1", "Could not connect to this server: timed out", "Conclusions:", "[XX]",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("table lacks %q:\n%s", want, out)
		}
	}
	// Cloudflare is faster, so it is ranked first.
	if strings.Index(out, "Cloudflare") > strings.Index(out, "Router") {
		t.Errorf("ranking order wrong:\n%s", out)
	}
}

func TestCSV(t *testing.T) {
	var buf bytes.Buffer
	if err := CSV(&buf, sampleResult()); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 {
		t.Fatalf("got %d rows, want header + 3", len(rows))
	}
	col := make(map[string]int)
	for i, h := range rows[0] {
		col[h] = i
	}
	for _, h := range []string{"rank", "cached_mean", "uncached_p95", "dotcom_ci95", "redirect_to", "dnssec_sets_ad"} {
		if _, ok := col[h]; !ok {
			t.Errorf("missing column %q", h)
		}
	}
	if rows[1][col["name"]] != "Cloudflare" || rows[1][col["rank"]] != "1" || rows[1][col["cached_mean"]] != "11.500" {
		t.Errorf("first row = %v", rows[1])
	}
	if rows[3][col["rank"]] != "" || rows[3][col["state"]] != "error" || rows[3][col["cached_mean"]] != "" || rows[3][col["rebinding_blocked"]] != "" {
		t.Errorf("unmeasured row = %v", rows[3])
	}
	if r := rows[2]; r[col["redirects_bad"]] != "false" || r[col["redirects_com"]] != "true" || r[col["redirect_to"]] != "198.51.100.7" {
		t.Errorf("redirecting row = %v", r)
	}
	if r := rows[3]; r[col["redirects_bad"]]+r[col["redirects_com"]]+r[col["redirects_www"]] != "" {
		t.Errorf("redirection was never tested, but the row says %v", r)
	}
}

func TestTrimUTF8(t *testing.T) {
	got := trim("Müller Résolver — 日本語名前テスト", 12)
	if !utf8.ValidString(got) {
		t.Fatalf("trim produced invalid UTF-8: %q", got)
	}
	if len([]rune(got)) != 12 || !strings.HasSuffix(got, "…") {
		t.Errorf("trim = %q (runes=%d)", got, len([]rune(got)))
	}
}

func TestJSONRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	doc := NewDocument("test", sampleResult())
	if err := JSON(&buf, doc); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"mean": 11.5`) {
		t.Errorf("timing summary not flattened into JSON:\n%s", buf.String())
	}
	back, err := ReadJSON(&buf)
	if err != nil {
		t.Fatal(err)
	}
	r := back.Result.Results[1]
	if r.Resolver.Spec() != "https://cloudflare-dns.com/dns-query" || r.Cached.Mean != 11.5 || len(r.Cached.Samples) != 4 {
		t.Errorf("round trip lost data: %+v", r)
	}
	if back.Result.Results[0].Status.Redirects.To != netip.MustParseAddr("198.51.100.7") {
		t.Errorf("redirect address lost")
	}
	if _, err := ReadJSON(strings.NewReader(`{"tool":"other"}`)); err == nil {
		t.Error("expected an error for a foreign document")
	}
}

// TestReadJSONIgnoresAnalysis checks that a report's results are analyzed
// afresh, so that a damaged analysis cannot point outside them.
func TestReadJSONIgnoresAnalysis(t *testing.T) {
	doc := NewDocument("test", sampleResult())
	want := doc.Analysis
	doc.Analysis = &analysis.Analysis{Ranking: []int{99}, Baseline: 99}
	var buf bytes.Buffer
	if err := JSON(&buf, doc); err != nil {
		t.Fatal(err)
	}
	back, err := ReadJSON(&buf)
	if err != nil || !reflect.DeepEqual(back.Analysis, want) {
		t.Errorf("analysis = %+v, %v; want %+v", back.Analysis, err, want)
	}
}
