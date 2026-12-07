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
	if _, err := Save(dir, doc(newer)); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(dir, doc(newer)); err == nil {
		t.Error("saving a run with the same start time twice should fail, not overwrite")
	}
	entries, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || !entries[0].Started.Equal(newer) || entries[0].ID != "2026-12-07T09-30-00Z" {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[1].Best != "Cloudflare (1.1.1.1)" || entries[1].Measured != 1 {
		t.Errorf("entry = %+v", entries[1])
	}
	for ref, want := range map[string]string{
		"latest":               entries[0].Path,
		"latest~1":             p1,
		"2026-12-01T08-00-00Z": p1,
		p1:                     p1,
	} {
		got, err := Resolve(dir, ref)
		if err != nil || filepath.Clean(got) != filepath.Clean(want) {
			t.Errorf("Resolve(%q) = %q, %v; want %q", ref, got, err, want)
		}
	}
	for _, bad := range []string{"latest~2", "latest~x", "nope"} {
		if _, err := Resolve(dir, bad); err == nil {
			t.Errorf("Resolve(%q) should fail", bad)
		}
	}
	loaded, err := Load(p1)
	if err != nil || loaded.Result.Results[0].Cached.Mean != 10.5 {
		t.Fatalf("Load = %+v, %v", loaded, err)
	}
}
