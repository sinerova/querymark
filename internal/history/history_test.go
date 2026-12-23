package history

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sinerova/querymark/internal/analysis"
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

// TestListIndex checks List keeps the runs' entries in its index, reads
// only the runs that are new or changed, and rebuilds an index that is
// missing, corrupt, unreadable or outdated without failing.
func TestListIndex(t *testing.T) {
	dir := t.TempDir()
	if entries, err := List(filepath.Join(dir, "none")); entries != nil || err != nil {
		t.Fatalf("List of a missing directory = %v, %v", entries, err)
	}
	base := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	var paths []string
	for i := range 3 {
		p, err := Save(dir, doc(base.Add(time.Duration(i)*time.Hour)))
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.json"), []byte(`{"tool":"other"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(dir, indexName)
	// list lists the runs, by path, checking there are as many as want and
	// that the index holds just those.
	list := func(want int) map[string]Entry {
		t.Helper()
		entries, err := List(dir)
		if err != nil || len(entries) != want {
			t.Fatalf("List = %d runs, %v; want %d", len(entries), err, want)
		}
		idx := readIndex(dir)
		byPath := make(map[string]Entry, len(entries))
		for _, e := range entries {
			byPath[e.Path] = e
			if _, ok := idx.Runs[e.ID+".json"]; !ok {
				t.Errorf("%s is not in the index", e.ID)
			}
		}
		if len(idx.Runs) != want {
			t.Errorf("the index holds %d runs, want %d", len(idx.Runs), want)
		}
		return byPath
	}

	// The first List reads every run, with its fastest resolver and time.
	if e := list(3)[paths[0]]; e.Best != "Cloudflare (1.1.1.1)" || e.BestName != "Cloudflare" || e.BestMean != 10.5 {
		t.Errorf("entry = %+v", e)
	}

	// Later, entries come from the index while their files are unchanged,
	// and the index is left alone.
	idx := readIndex(dir)
	run := idx.Runs[filepath.Base(paths[0])]
	run.BestName = "from the index"
	idx.Runs[filepath.Base(paths[0])] = run
	writeIndex(dir, idx)
	written := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(indexPath, written, written); err != nil {
		t.Fatal(err)
	}
	if e := list(3)[paths[0]]; e.BestName != "from the index" || e.ID != strings.TrimSuffix(filepath.Base(paths[0]), ".json") {
		t.Errorf("entry not from the index: %+v", e)
	}
	if info, err := os.Stat(indexPath); err != nil || !info.ModTime().Equal(written) {
		t.Error("the index was written though no run changed")
	}

	// A changed run is read again, a deleted one dropped and a new one read.
	touched := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(paths[0], touched, touched); err != nil {
		t.Fatal(err)
	}
	if e := list(3)[paths[0]]; e.BestName != "Cloudflare" {
		t.Errorf("changed run not read again: %+v", e)
	}
	if err := os.Remove(paths[1]); err != nil {
		t.Fatal(err)
	}
	list(2)
	if _, err := Save(dir, doc(base.Add(5*time.Hour))); err != nil {
		t.Fatal(err)
	}
	list(3)

	// A broken index is rebuilt, and never fails List.
	for name, breakIndex := range map[string]func() error{
		"missing":  func() error { return os.Remove(indexPath) },
		"corrupt":  func() error { return os.WriteFile(indexPath, []byte(`{"version":1,"runs":`), 0o644) },
		"outdated": func() error { return os.WriteFile(indexPath, []byte(`{"version":0,"runs":{}}`), 0o644) },
	} {
		if err := breakIndex(); err != nil {
			t.Fatal(err)
		}
		if e := list(3)[paths[0]]; e.BestName != "Cloudflare" {
			t.Errorf("%s index: entry = %+v", name, e)
		}
	}
	// One that can be neither read nor replaced is left as it is.
	if err := os.Remove(indexPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(indexPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if entries, err := List(dir); err != nil || len(entries) != 3 {
		t.Fatalf("with an unreadable index: List = %d runs, %v", len(entries), err)
	}
	if tmp, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(tmp) != 0 {
		t.Errorf("temporary files left behind: %v", tmp)
	}
}

// TestListRanksAfresh checks that a run's fastest resolver is worked out
// from its results, as opening the run does, not taken from the ranking it
// was saved with.
func TestListRanksAfresh(t *testing.T) {
	d := doc(time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC))
	gone := d.Result.Results[0]
	gone.Resolver, _ = resolver.ParseSpec("9.9.9.9")
	gone.Status.Sidelined = true
	gone.Cached.Summary = stats.Summarize([]float64{2})
	d.Result.Results = append(d.Result.Results, gone)
	d.Analysis = &analysis.Analysis{Ranking: []int{1, 0, 7}}
	dir := t.TempDir()
	if _, err := Save(dir, d); err != nil {
		t.Fatal(err)
	}
	entries, err := List(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("List = %+v, %v", entries, err)
	}
	if e := entries[0]; e.BestName != "Cloudflare" || e.Measured != 2 || e.Tested != 2 {
		t.Errorf("entry = %+v, want Cloudflare the fastest of 2", e)
	}
}

// largeDoc is a run as the default settings save it: 40 resolvers timed 50
// times for each lookup kind, 6,000 samples in all.
func largeDoc(started time.Time) *report.Document {
	rng := rand.New(rand.NewPCG(1, uint64(started.Unix())))
	res := &bench.Result{Started: started}
	for i := range 40 {
		r, _ := resolver.ParseSpec(fmt.Sprintf("10.0.%d.%d", i/250, i%250+1))
		r.Name = fmt.Sprintf("Resolver %d", i)
		rr := bench.ResolverResult{Resolver: r, Status: bench.Status{State: bench.StateOK}}
		for _, k := range bench.Kinds {
			t := rr.Timing(k)
			for range 50 {
				t.Samples = append(t.Samples, 5+rng.Float64()*100)
			}
			t.Sent, t.Answered = len(t.Samples), len(t.Samples)
			t.Summary = stats.Summarize(t.Samples)
		}
		res.Results = append(res.Results, rr)
	}
	return report.NewDocument("test", res)
}

// BenchmarkList lists 200 saved runs: cold, with no index, as on the first
// launch after upgrading, and warm, as on every launch and reload after.
func BenchmarkList(b *testing.B) {
	dir := b.TempDir()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 200 {
		if _, err := Save(dir, largeDoc(base.Add(time.Duration(i)*time.Hour))); err != nil {
			b.Fatal(err)
		}
	}
	list := func(b *testing.B) {
		entries, err := List(dir)
		if err != nil || len(entries) != 200 {
			b.Fatalf("listed %d runs, %v", len(entries), err)
		}
	}
	b.Run("cold", func(b *testing.B) {
		for range b.N {
			b.StopTimer()
			os.Remove(filepath.Join(dir, indexName))
			b.StartTimer()
			list(b)
		}
	})
	b.Run("warm", func(b *testing.B) {
		list(b) // build the index
		b.ResetTimer()
		for range b.N {
			list(b)
		}
	})
}
