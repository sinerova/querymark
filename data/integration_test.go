//go:build integration

// Live checks of the built-in resolver list against the real Internet.
// Run with: go test -tags integration ./data/...

package data_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sinerova/querymark/internal/bench"
	"github.com/sinerova/querymark/internal/resolver"
)

// TestBuiltinResolversAnswer checks that every built-in resolver answers.
// Failures caused by the local network (no IPv6, a firewall blocking
// encrypted DNS) are logged rather than failed, since they say nothing
// about the list.
func TestBuiltinResolversAnswer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res, err := bench.Benchmark(ctx, bench.Config{
		Resolvers: resolver.Builtin(),
		Rounds:    1,
		Timeout:   3 * time.Second,
	})
	if err != nil {
		t.Fatalf("benchmark: %v", err)
	}
	for _, r := range res.Results {
		st := r.Status
		switch {
		case st.State == bench.StateOK:
			t.Logf("ok    %-26s %s", r.Resolver.Name, r.Resolver.Spec())
		case strings.Contains(st.Detail, "unreachable") || strings.Contains(st.Detail, "firewall"):
			t.Logf("local %-26s %s: %s", r.Resolver.Name, r.Resolver.Spec(), st.Detail)
		default:
			t.Errorf("%s (%s): %s %s", r.Resolver.Name, r.Resolver.Spec(), st.State, st.Detail)
		}
	}
}
