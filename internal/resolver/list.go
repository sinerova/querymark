package resolver

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/sinerova/querymark/data"
)

// ParseList reads a resolver list: one spec per line, optionally followed by
// a display name. Blank lines, comments ('#' or ';') and INI section headers
// ("[name]") are ignored, so GRC DNS Benchmark INI files (an IP, then its
// reverse-DNS name) load as-is.
//
// Lines that fail to parse are reported in warnings and skipped. Duplicate
// specs are dropped, keeping the first.
func ParseList(r io.Reader) (list []Resolver, warnings []string, err error) {
	seen := make(map[string]bool)
	sc := bufio.NewScanner(r)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if line == 1 {
			text = strings.TrimPrefix(text, "\uFEFF") // UTF-8 BOM
		}
		if text == "" || strings.HasPrefix(text, "#") || strings.HasPrefix(text, ";") {
			continue
		}
		spec, name := text, ""
		if i := strings.IndexAny(text, " \t"); i >= 0 {
			spec, name = text[:i], text[i+1:]
		}
		if strings.HasPrefix(spec, "[") && !strings.Contains(spec, ":") {
			continue // a section header: an IPv6 address in brackets has colons
		}
		res, perr := ParseSpec(spec)
		if perr != nil {
			warnings = append(warnings, fmt.Sprintf("line %d: %v", line, perr))
			continue
		}
		res.Name = cleanName(name)
		key := res.Spec()
		if seen[key] {
			continue
		}
		seen[key] = true
		list = append(list, res)
	}
	return list, warnings, sc.Err()
}

func cleanName(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimLeft(s, "#; \t")
	return strings.Join(strings.Fields(s), " ")
}

// LoadFile reads a resolver list from a file.
func LoadFile(path string) ([]Resolver, []string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	list, warnings, err := ParseList(f)
	if err != nil {
		return nil, warnings, fmt.Errorf("%s: %w", path, err)
	}
	for i := range warnings {
		warnings[i] = path + ": " + warnings[i]
	}
	return list, warnings, nil
}

// Builtin returns Querymark's curated resolver list.
func Builtin() []Resolver {
	list, warnings, err := ParseList(strings.NewReader(data.Resolvers))
	if err != nil || len(warnings) > 0 {
		// The embedded list is covered by tests; this cannot happen in a
		// released build.
		panic(fmt.Sprintf("built-in resolver list is invalid: %v %v", err, warnings))
	}
	return list
}

// Merge appends the resolvers in add to list, skipping specs already
// present. A later entry's name fills in a missing name, and System is
// sticky.
func Merge(list []Resolver, add ...Resolver) []Resolver {
	index := make(map[string]int, len(list))
	for i, r := range list {
		index[r.Spec()] = i
	}
	for _, r := range add {
		if i, ok := index[r.Spec()]; ok {
			if list[i].Name == "" {
				list[i].Name = r.Name
			}
			list[i].System = list[i].System || r.System
			continue
		}
		index[r.Spec()] = len(list)
		list = append(list, r)
	}
	return list
}

// Filter returns the resolvers whose protocol is in protos.
func Filter(list []Resolver, protos []Protocol) []Resolver {
	want := make(map[Protocol]bool, len(protos))
	for _, p := range protos {
		want[p] = true
	}
	var out []Resolver
	for _, r := range list {
		if want[r.Protocol] {
			out = append(out, r)
		}
	}
	return out
}
