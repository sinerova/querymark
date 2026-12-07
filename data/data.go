// Package data embeds Querymark's built-in resolver and domain lists.
package data

import (
	_ "embed"
	"strings"
)

// Resolvers is the curated built-in resolver list, in the format read by
// resolver.ParseList.
//
//go:embed resolvers.txt
var Resolvers string

//go:embed domains.txt
var domains string

// Domains returns the built-in list of popular domains used for the cached
// and uncached lookup tests.
func Domains() []string { return ParseDomains(domains) }

// ParseDomains reads one domain per line, ignoring blank lines, comments
// ('#' or ';') and anything after the first field.
func ParseDomains(s string) []string {
	var out []string
	seen := make(map[string]bool)
	for line := range strings.Lines(s) {
		f := strings.Fields(line)
		if len(f) == 0 || strings.HasPrefix(f[0], "#") || strings.HasPrefix(f[0], ";") {
			continue
		}
		d := strings.ToLower(strings.TrimSuffix(f[0], "."))
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}
