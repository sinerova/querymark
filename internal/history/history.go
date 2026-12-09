// Package history saves benchmark reports to disk and lists them, so runs
// can be compared over time or across networks.
package history

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sinerova/querymark/internal/report"
	"github.com/sinerova/querymark/internal/resolver"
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

// Entry describes a saved run.
type Entry struct {
	ID       string // file name without extension
	Path     string
	Started  time.Time
	Tested   int
	Measured int
	Best     string // the fastest resolver
}

// summaryDoc decodes just the fields List needs, skipping raw samples and
// findings so scanning many saved runs stays fast and low-memory.
type summaryDoc struct {
	Tool   string `json:"tool"`
	Result *struct {
		Started time.Time `json:"started"`
		Results []struct {
			Resolver resolver.Resolver `json:"resolver"`
		} `json:"results"`
	} `json:"result"`
	Analysis *struct {
		Ranking []int `json:"ranking"`
	} `json:"analysis"`
}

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
	if raw.Analysis == nil {
		doc, err := Load(path)
		if err != nil {
			return Entry{}, false
		}
		return entryFromDoc(path, doc), true
	}
	e := Entry{
		ID:       strings.TrimSuffix(filepath.Base(path), ".json"),
		Path:     path,
		Started:  raw.Result.Started,
		Tested:   len(raw.Result.Results),
		Measured: len(raw.Analysis.Ranking),
	}
	if len(raw.Analysis.Ranking) > 0 {
		if idx := raw.Analysis.Ranking[0]; idx >= 0 && idx < len(raw.Result.Results) {
			r := raw.Result.Results[idx].Resolver
			e.Best = r.Spec()
			if r.Name != "" {
				e.Best = r.Name + " (" + e.Best + ")"
			}
		}
	}
	return e, true
}

func entryFromDoc(path string, doc *report.Document) Entry {
	e := Entry{
		ID:       strings.TrimSuffix(filepath.Base(path), ".json"),
		Path:     path,
		Started:  doc.Result.Started,
		Tested:   len(doc.Result.Results),
		Measured: len(doc.Analysis.Ranking),
	}
	if len(doc.Analysis.Ranking) > 0 {
		if idx := doc.Analysis.Ranking[0]; idx >= 0 && idx < len(doc.Result.Results) {
			r := doc.Result.Results[idx].Resolver
			e.Best = r.Spec()
			if r.Name != "" {
				e.Best = r.Name + " (" + e.Best + ")"
			}
		}
	}
	return e
}

// List returns the saved runs in dir, newest first. Unreadable files are
// skipped.
func List(dir string) ([]Entry, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, path := range files {
		if e, ok := readEntry(path); ok {
			out = append(out, e)
		}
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
			return "", fmt.Errorf("only %d saved runs", len(entries))
		}
		return entries[n].Path, nil
	}
	path := filepath.Join(dir, strings.TrimSuffix(ref, ".json")+".json")
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("no saved run or file %q", ref)
	}
	return path, nil
}
