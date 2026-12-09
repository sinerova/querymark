package history

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/report"
	"github.com/sinerova/querymark/internal/resolver"
	"github.com/sinerova/querymark/internal/stats"
)

func doc(started time.Time) *report.Document {
	r, _ := resolver.ParseSpec("1.1.1.1")
	r.Name = "Cloudflare"
	rr := bench.ResolverResult{Resolver: r, Status: bench.Status{State: bench.StateOK}}
	rr.Cached.Samples = []float64{10, 11}
	rr.Cached.Sent, rr.Cached.Answered = 2, 2
	rr.Cached.Summary = stats.Summarize(rr.Cached.Samples)
	return report.NewDocument("test", &bench.Result{Started: started, Results: []bench.ResolverResult{rr}})
}

func TestSaveListResolve(t *testing.T) {
	dir := t.TempDir()
	older := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC)
	p1, err := Save(dir, doc(older))
	if err != nil {
		t.Fatal(err)
	}
	p2, err := Save(dir, doc(newer))
	if err != nil {
		t.Fatal(err)
	}
	p2dup, err := Save(dir, doc(newer))
	if err != nil {
		t.Fatalf("saving a second run in the same second should disambiguate, got error: %v", err)
	}
	if p2dup == p2 {
		t.Fatalf("second save overwrote %s", p2)
	}
	entries, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 || !entries[0].Started.Equal(newer) || entries[0].ID != "2026-12-07T09-30-00Z-2" || entries[1].ID != "2026-12-07T09-30-00Z" {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[2].Best != "Cloudflare (1.1.1.1)" || entries[2].Measured != 1 {
		t.Errorf("entry = %+v", entries[2])
	}
	for ref, want := range map[string]string{
		"latest":               entries[0].Path,
		"latest~1":             p2,
		"latest~2":             p1,
		"2026-12-01T08-00-00Z": p1,
		p1:                     p1,
	} {
		got, err := Resolve(dir, ref)
		if err != nil || filepath.Clean(got) != filepath.Clean(want) {
			t.Errorf("Resolve(%q) = %q, %v; want %q", ref, got, err, want)
		}
	}
	for _, bad := range []string{"latest~3", "latest~x", "latest~1abc", "latest~", "latest1", "nope"} {
		if _, err := Resolve(dir, bad); err == nil {
			t.Errorf("Resolve(%q) should fail", bad)
		}
	}
	loaded, err := Load(p1)
	if err != nil || loaded.Result.Results[0].Cached.Mean != 10.5 {
		t.Fatalf("Load = %+v, %v", loaded, err)
	}
}
