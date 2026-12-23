package stats

import (
	"math"
	"slices"
	"testing"
)

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func TestSummarize(t *testing.T) {
	xs := []float64{10, 1, 9, 2, 8, 3, 7, 4, 6, 5}
	s := Summarize(xs)
	if s.N != 10 || s.Min != 1 || s.Max != 10 || s.Mean != 5.5 || s.Median != 5.5 {
		t.Fatalf("unexpected summary: %+v", s)
	}
	// Sample standard deviation of 1..10 is sqrt(55/6).
	if !near(s.StdDev, math.Sqrt(55.0/6), 1e-12) {
		t.Errorf("StdDev = %v", s.StdDev)
	}
	// p95 with linear interpolation: rank 0.95*9 = 8.55 -> 9 + 0.55.
	if !near(s.P95, 9.55, 1e-12) {
		t.Errorf("P95 = %v", s.P95)
	}
	// CI95 half-width: t(0.975, 9) = 2.262157 * sd / sqrt(10).
	want := 2.2621571628 * math.Sqrt(55.0/6) / math.Sqrt(10)
	if !near(s.CI95, want, 1e-6) {
		t.Errorf("CI95 = %v, want %v", s.CI95, want)
	}
	if xs[0] != 10 {
		t.Error("Summarize modified its input")
	}
}

func TestSummarizeEdgeCases(t *testing.T) {
	if s := Summarize(nil); s != (Summary{}) {
		t.Errorf("empty: %+v", s)
	}
	s := Summarize([]float64{42})
	if s.N != 1 || s.Mean != 42 || s.StdDev != 0 || s.CI95 != 0 || s.P99 != 42 {
		t.Errorf("single: %+v", s)
	}
}

func TestStudentT(t *testing.T) {
	cases := []struct{ p, df, want float64 }{
		{0.975, 1, 12.7062047},
		{0.975, 8, 2.3060041},
		{0.975, 30, 2.0422725},
		{0.95, 10, 1.8124611},
		{0.975, 1e9, 1.9599640},
	}
	for _, c := range cases {
		got := StudentTQuantile(c.p, c.df)
		if !near(got, c.want, 1e-5) {
			t.Errorf("quantile(%v, %v) = %v, want %v", c.p, c.df, got, c.want)
		}
		if back := StudentTCDF(got, c.df); !near(back, c.p, 1e-9) {
			t.Errorf("CDF(quantile) = %v, want %v", back, c.p)
		}
	}
	if got := StudentTCDF(0, 5); !near(got, 0.5, 1e-12) {
		t.Errorf("CDF(0) = %v", got)
	}
}

func TestWelchFaster(t *testing.T) {
	a := Summarize([]float64{10, 11, 12, 13, 14})
	b := Summarize([]float64{15, 16, 17, 18, 19})
	// t = -5, df = 8: one-sided p ≈ 0.000526.
	if p := WelchFaster(a, b); !near(p, 0.000526, 2e-5) {
		t.Errorf("a vs b: p = %v", p)
	}
	if p := WelchFaster(b, a); !near(p, 1-0.000526, 2e-5) {
		t.Errorf("b vs a: p = %v", p)
	}
	// Overlapping samples with a small difference are not significant.
	c := Summarize([]float64{10, 20, 12, 18, 15})
	d := Summarize([]float64{11, 21, 13, 19, 16})
	if p := WelchFaster(c, d); p < 0.05 {
		t.Errorf("c vs d should not be significant (p = %v)", p)
	}
	if p := WelchFaster(Summarize([]float64{1}), b); p != 1 {
		t.Errorf("a single sample must never be declared faster (p = %v)", p)
	}
}

func TestBenjaminiHochberg(t *testing.T) {
	// Three of these four pass at 0.05 on their own, but only one does as one
	// of four: 0.01 × 4/1 = 0.04. For 0.04 it is 4/3 = 0.0533, which the
	// smaller 0.03 shares, as its own 0.03 × 4/2 = 0.06 is more.
	got := BenjaminiHochberg([]float64{0.04, 0.01, 0.9, 0.03})
	for i, want := range []float64{0.16 / 3, 0.04, 0.9, 0.16 / 3} {
		if !near(got[i], want, 1e-12) {
			t.Errorf("adjusted p-values = %v, but number %d should be %v", got, i, want)
		}
	}
	if got := BenjaminiHochberg([]float64{0.04}); !slices.Equal(got, []float64{0.04}) {
		t.Errorf("the only p-value, 0.04, became %v", got)
	}
}
