package analysis

import (
	"cmp"
	"slices"

	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/resolver"
	"github.com/sinerova/querymark/internal/stats"
)

// Delta compares one resolver across two runs. Resolvers are matched by
// spec.
type Delta struct {
	Spec     string            `json:"spec"`
	Name     string            `json:"name,omitempty"`
	Protocol resolver.Protocol `json:"protocol"`
	// InA and InB report whether the resolver was measured in each run.
	InA bool `json:"in_a"`
	InB bool `json:"in_b"`
	// A and B are the mean cached lookup times in ms.
	A float64 `json:"a_ms,omitempty"`
	B float64 `json:"b_ms,omitempty"`
	// Change is B - A: negative means faster in run B.
	Change float64 `json:"change_ms,omitempty"`
	// Significant reports whether the change holds with 95% confidence.
	Significant bool `json:"significant,omitempty"`
	// ReliabilityA and ReliabilityB are the answered fractions.
	ReliabilityA float64 `json:"reliability_a,omitempty"`
	ReliabilityB float64 `json:"reliability_b,omitempty"`
}

// Compare matches the resolvers of two runs. Resolvers measured in both
// come first, ordered by their cached time in run B, followed by those
// measured in only one run.
func Compare(a, b *bench.Result) []Delta {
	type entry struct {
		ra, rb *bench.ResolverResult
	}
	var order []string
	m := make(map[string]*entry)
	add := func(res *bench.Result, isA bool) {
		for i := range res.Results {
			r := &res.Results[i]
			if !r.Measured() {
				continue
			}
			spec := r.Resolver.Spec()
			e := m[spec]
			if e == nil {
				e = &entry{}
				m[spec] = e
				order = append(order, spec)
			}
			if isA {
				e.ra = r
			} else {
				e.rb = r
			}
		}
	}
	add(a, true)
	add(b, false)

	deltas := make([]Delta, 0, len(order))
	for _, spec := range order {
		e := m[spec]
		d := Delta{Spec: spec, InA: e.ra != nil, InB: e.rb != nil}
		src := e.rb
		if src == nil {
			src = e.ra
		}
		d.Name, d.Protocol = src.Resolver.Name, src.Resolver.Protocol
		if e.ra != nil {
			d.A, d.ReliabilityA = e.ra.Cached.Mean, e.ra.Reliability()
		}
		if e.rb != nil {
			d.B, d.ReliabilityB = e.rb.Cached.Mean, e.rb.Reliability()
		}
		if e.ra != nil && e.rb != nil {
			d.Change = d.B - d.A
			// Either run may be the faster, so each test gets half of the
			// chance of a false claim that Alpha allows.
			fasterB, _ := stats.WelchFaster(e.rb.Cached.Summary, e.ra.Cached.Summary, Alpha/2)
			fasterA, _ := stats.WelchFaster(e.ra.Cached.Summary, e.rb.Cached.Summary, Alpha/2)
			d.Significant = fasterA || fasterB
		}
		deltas = append(deltas, d)
	}
	both := func(d Delta) int {
		if d.InA && d.InB {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(deltas, func(x, y Delta) int {
		return cmp.Or(cmp.Compare(both(x), both(y)), cmp.Compare(primary(x), primary(y)))
	})
	return deltas
}

func primary(d Delta) float64 {
	if d.InB {
		return d.B
	}
	return d.A
}
