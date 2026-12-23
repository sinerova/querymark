// Package history saves benchmark reports to disk and lists them, so runs
// can be compared over time or across networks.
package history

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sinerova/querymark/internal/analysis"
	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/report"
	"github.com/sinerova/querymark/internal/resolver"
	"github.com/sinerova/querymark/internal/stats"
)

// Dir returns the directory runs are saved in: querymark/runs under the
// user's configuration directory.
func Dir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "querymark", "runs"), nil
}

// Save writes doc to dir, named after the run's start time (UTC).
// If a file for that second already exists, a numeric suffix (-2, -3, ...) is
// added so existing runs are never overwritten.
func Save(dir string, doc *report.Document) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	base := doc.Result.Started.UTC().Format("2006-01-02T15-04-05Z")
	var (
		path string
		f    *os.File
		err  error
	)
	for n := 1; n <= 1000; n++ {
		name := base + ".json"
		if n > 1 {
			name = fmt.Sprintf("%s-%d.json", base, n)
		}
		path = filepath.Join(dir, name)
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil || !errors.Is(err, os.ErrExist) {
			break
		}
	}
	if err != nil {
		return "", err
	}
	if err := report.JSON(f, doc); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	return path, f.Close()
}

// Add saves doc among the user's runs, and returns its path.
func Add(doc *report.Document) (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return Save(dir, doc)
}

// Load reads a saved run.
func Load(path string) (*report.Document, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	doc, err := report.ReadJSON(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return doc, nil
}

// Entry describes a saved run. Entries are cached as JSON in the runs
// directory's index: change indexVersion when changing what they hold.
type Entry struct {
	ID       string    `json:"-"` // file name without extension
	Path     string    `json:"-"`
	Started  time.Time `json:"started"`
	Tested   int       `json:"tested"`
	Measured int       `json:"measured"`
	Best     string    `json:"best,omitempty"`      // the fastest resolver, as "Name (spec)" or its spec
	BestName string    `json:"best_name,omitempty"` // the fastest resolver's name, or its spec if it has none
	BestMean float64   `json:"best_mean,omitempty"` // the fastest resolver's mean cached lookup, in ms
}

// summaryDoc decodes just the fields List needs, skipping raw samples and
// findings so scanning many saved runs stays fast and low-memory.
type summaryDoc struct {
	Tool   string `json:"tool"`
	Result *struct {
		Started time.Time `json:"started"`
		Results []struct {
			Resolver resolver.Resolver `json:"resolver"`
			Status   bench.Status      `json:"status"`
			Cached   stats.Summary     `json:"cached"`
			Uncached stats.Summary     `json:"uncached"`
			DotCom   stats.Summary     `json:"dotcom"`
		} `json:"results"`
	} `json:"result"`
}

// readEntry reads the entry of the run at path, all but its ID and Path.
func readEntry(path string) (Entry, bool) {
	f, err := os.Open(path)
	if err != nil {
		return Entry{}, false
	}
	var raw summaryDoc
	err = json.NewDecoder(f).Decode(&raw)
	f.Close()
	if err != nil || raw.Tool != "querymark" || raw.Result == nil {
		return Entry{}, false
	}
	res := &bench.Result{}
	for _, r := range raw.Result.Results {
		res.Results = append(res.Results, bench.ResolverResult{
			Resolver: r.Resolver, Status: r.Status,
			Cached: bench.Timing{Summary: r.Cached}, Uncached: bench.Timing{Summary: r.Uncached}, DotCom: bench.Timing{Summary: r.DotCom},
		})
	}
	// Rank the results as opening the run will, whatever the file says.
	ranking := analysis.Rank(res)
	e := Entry{Started: raw.Result.Started, Tested: len(res.Results), Measured: len(ranking)}
	if len(ranking) > 0 {
		best := &res.Results[ranking[0]]
		spec := best.Resolver.Spec()
		e.Best, e.BestName, e.BestMean = spec, spec, best.Cached.Mean
		if name := best.Resolver.Name; name != "" {
			e.Best, e.BestName = name+" ("+spec+")", name
		}
	}
	return e, true
}

// indexName is the file in the runs directory that caches List's entries.
const indexName = "index.json"

// indexVersion is the version of the index's format, and of how entries are
// worked out from runs. An index of another version is ignored and rebuilt.
const indexVersion = 2

// index is what the index file holds: the entries of the saved runs, by
// file name.
type index struct {
	Version int                   `json:"version"`
	Runs    map[string]indexedRun `json:"runs"`
}

// indexedRun is a run's entry together with the size and modification time
// of its file when it was read, which say whether the entry is still good.
type indexedRun struct {
	Size    int64 `json:"size"`
	ModTime int64 `json:"mod_time"` // in Unix nanoseconds
	Entry
}

// readIndex reads dir's index, or returns an empty one if it is missing,
// unreadable, corrupt or of another version.
func readIndex(dir string) index {
	var idx index
	data, err := os.ReadFile(filepath.Join(dir, indexName))
	if err != nil || json.Unmarshal(data, &idx) != nil || idx.Version != indexVersion {
		return index{}
	}
	return idx
}

// writeIndex replaces dir's index with idx, writing a temporary file and
// renaming it over the index so that no one reads it half-written. The
// index is only a cache, so failing to write it is not an error: the next
// List just reads the runs again.
func writeIndex(dir string, idx index) {
	data, err := json.Marshal(idx)
	if err != nil {
		return
	}
	f, err := os.CreateTemp(dir, "index-*.tmp")
	if err != nil {
		return
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, indexName))
	}
	if err != nil {
		os.Remove(f.Name())
	}
}

// List returns the saved runs in dir, newest first. Unreadable files are
// skipped.
//
// Runs are read only when new or changed: their entries are cached in an
// index file in dir, by file name, size and modification time. If the
// index is missing or cannot be read, every run is read and it is rebuilt.
func List(dir string) ([]Entry, error) {
	files, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cached := readIndex(dir)
	runs := make(map[string]indexedRun, len(files))
	read := false // whether any run was read rather than found in the index
	var out []Entry
	for _, f := range files {
		name := f.Name()
		if name == indexName || !strings.HasSuffix(name, ".json") {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := f.Info()
		if err == nil && f.Type()&fs.ModeSymlink != 0 {
			info, err = os.Stat(path) // the file linked to, which is what is read
		}
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		run, ok := cached.Runs[name]
		if !ok || run.Size != info.Size() || run.ModTime != info.ModTime().UnixNano() {
			e, ok := readEntry(path)
			if !ok {
				continue // not a run, or not yet whole: left out of the index, to be tried again
			}
			run = indexedRun{Size: info.Size(), ModTime: info.ModTime().UnixNano(), Entry: e}
			read = true
		}
		run.ID, run.Path = strings.TrimSuffix(name, ".json"), path
		runs[name] = run
		out = append(out, run.Entry)
	}
	// With no run read, runs holds only entries from the index, so it
	// differs from the index only if some of those runs are gone.
	if read || len(runs) != len(cached.Runs) {
		writeIndex(dir, index{Version: indexVersion, Runs: runs})
	}
	slices.SortFunc(out, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(b.Started.UnixNano(), a.Started.UnixNano()), cmp.Compare(b.ID, a.ID))
	})
	return out, nil
}

// Resolve turns a run reference into a file path. A reference is a path to
// a report file, a saved run's ID, or "latest" / "latest~N" for the newest
// saved run or the one N before it.
func Resolve(dir, ref string) (string, error) {
	if _, err := os.Stat(ref); err == nil {
		return ref, nil
	}
	if back, ok := strings.CutPrefix(ref, "latest"); ok {
		n := 0
		if back != "" {
			numStr, hasTilde := strings.CutPrefix(back, "~")
			if !hasTilde || numStr == "" {
				return "", fmt.Errorf("bad run reference %q", ref)
			}
			var err error
			if n, err = strconv.Atoi(numStr); err != nil || n < 0 {
				return "", fmt.Errorf("bad run reference %q", ref)
			}
		}
		entries, err := List(dir)
		if err != nil {
			return "", err
		}
		if n >= len(entries) {
			return "", fmt.Errorf("no saved run %q (runs saved: %d)", ref, len(entries))
		}
		return entries[n].Path, nil
	}
	path := filepath.Join(dir, strings.TrimSuffix(ref, ".json")+".json")
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("no saved run or file %q", ref)
	}
	return path, nil
}
