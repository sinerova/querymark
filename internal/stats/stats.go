// Package stats holds the statistics Querymark reports: order statistics,
// mean and standard deviation, 95% confidence intervals, and Welch's t-test
// for deciding whether one resolver is significantly faster than another.
//
// Values are plain float64s; Querymark uses milliseconds throughout.
package stats

import (
	"cmp"
	"math"
	"slices"
	"sync"
)

// Summary describes a sample of timings.
type Summary struct {
	N      int     `json:"n"`
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
	Mean   float64 `json:"mean"`
	Median float64 `json:"median"`
	P95    float64 `json:"p95"`
	P99    float64 `json:"p99"`
	StdDev float64 `json:"stddev"`
	// CI95 is the half-width of the 95% confidence interval of the mean:
	// the true mean lies in Mean ± CI95 with 95% confidence.
	CI95 float64 `json:"ci95"`
}

// Summarize computes a Summary of xs. xs is not modified. An empty sample
// yields the zero Summary, so the result never contains NaN.
func Summarize(xs []float64) Summary {
	n := len(xs)
	if n == 0 {
		return Summary{}
	}
	sorted := slices.Clone(xs)
	slices.Sort(sorted)
	mean, sd := MeanStdDev(sorted)
	s := Summary{
		N:      n,
		Min:    sorted[0],
		Max:    sorted[n-1],
		Mean:   mean,
		Median: Percentile(sorted, 50),
		P95:    Percentile(sorted, 95),
		P99:    Percentile(sorted, 99),
		StdDev: sd,
	}
	if n > 1 {
		s.CI95 = studentT975(n-1) * sd / math.Sqrt(float64(n))
	}
	return s
}

// t975Cache caches StudentTQuantile(0.975, df) for common integer degrees of
// freedom so repeated Summarize calls during live snapshots do not redo the
// incomplete-beta bisection.
var (
	t975Once  sync.Once
	t975Table [257]float64
)

func studentT975(df int) float64 {
	if df >= 1 && df < len(t975Table) {
		t975Once.Do(func() {
			for i := 1; i < len(t975Table); i++ {
				t975Table[i] = StudentTQuantile(0.975, float64(i))
			}
		})
		return t975Table[df]
	}
	return StudentTQuantile(0.975, float64(df))
}

// Percentile returns the p-th percentile (0–100) of an ascending sorted
// sample, interpolating linearly between closest ranks.
func Percentile(sorted []float64, p float64) float64 {
	n := len(sorted)
	switch {
	case n == 0:
		return 0
	case n == 1 || p <= 0:
		return sorted[0]
	case p >= 100:
		return sorted[n-1]
	}
	rank := p / 100 * float64(n-1)
	lo := int(math.Floor(rank))
	frac := rank - float64(lo)
	if lo+1 >= n {
		return sorted[n-1]
	}
	return sorted[lo] + frac*(sorted[lo+1]-sorted[lo])
}

// MeanStdDev returns the mean and sample standard deviation (n-1
// denominator) of xs. The standard deviation of fewer than two values is 0.
func MeanStdDev(xs []float64) (mean, sd float64) {
	n := len(xs)
	if n == 0 {
		return 0, 0
	}
	var sum float64
	for _, x := range xs {
		sum += x
	}
	mean = sum / float64(n)
	if n < 2 {
		return mean, 0
	}
	var ss float64
	for _, x := range xs {
		d := x - mean
		ss += d * d
	}
	return mean, math.Sqrt(ss / float64(n-1))
}

// WelchFaster runs a one-sided Welch's t-test of the hypothesis that the
// population behind a has a lower mean than the one behind b, and returns
// the p-value: below 0.05, it holds with 95% confidence. It is 1 when
// either sample has fewer than two values, too few to tell.
func WelchFaster(a, b Summary) float64 {
	if a.N < 2 || b.N < 2 {
		return 1
	}
	va := a.StdDev * a.StdDev / float64(a.N)
	vb := b.StdDev * b.StdDev / float64(b.N)
	se2 := va + vb
	if se2 == 0 {
		if a.Mean < b.Mean {
			return 0
		}
		return 1
	}
	t := (a.Mean - b.Mean) / math.Sqrt(se2)
	df := se2 * se2 / (va*va/float64(a.N-1) + vb*vb/float64(b.N-1))
	return StudentTCDF(t, df)
}

// BenjaminiHochberg adjusts the p-values of tests made together for how many
// there are, as the more there are, the likelier it is that some pass by
// luck. Of the tests whose adjusted value is below alpha, no more than that
// share is expected to have passed that way.
func BenjaminiHochberg(ps []float64) []float64 {
	order := make([]int, len(ps)) // from the largest p-value to the smallest
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(i, j int) int { return cmp.Compare(ps[j], ps[i]) })
	adjusted := make([]float64, len(ps))
	least := 1.0
	for larger, i := range order {
		least = min(least, ps[i]*float64(len(ps))/float64(len(ps)-larger))
		adjusted[i] = least
	}
	return adjusted
}

// StudentTCDF returns P(T <= t) for Student's t distribution with df
// degrees of freedom.
func StudentTCDF(t, df float64) float64 {
	if math.IsNaN(t) || df <= 0 {
		return math.NaN()
	}
	if df > 1e7 || math.IsInf(df, 1) {
		return 0.5 * math.Erfc(-t/math.Sqrt2)
	}
	x := df / (df + t*t)
	tail := 0.5 * regIncBeta(df/2, 0.5, x)
	if t > 0 {
		return 1 - tail
	}
	return tail
}

// StudentTQuantile returns the t such that StudentTCDF(t, df) = p, for p
// in (0, 1).
func StudentTQuantile(p, df float64) float64 {
	if p <= 0 || p >= 1 || df <= 0 {
		return math.NaN()
	}
	if p == 0.5 {
		return 0
	}
	lo, hi := -1e4, 1e4
	if p > 0.5 {
		lo = 0
	} else {
		hi = 0
	}
	for range 200 {
		mid := (lo + hi) / 2
		if StudentTCDF(mid, df) < p {
			lo = mid
		} else {
			hi = mid
		}
		if hi-lo < 1e-12 {
			break
		}
	}
	return (lo + hi) / 2
}

// regIncBeta is the regularized incomplete beta function I_x(a, b).
func regIncBeta(a, b, x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	la, _ := math.Lgamma(a)
	lb, _ := math.Lgamma(b)
	lab, _ := math.Lgamma(a + b)
	front := math.Exp(math.Log(x)*a + math.Log(1-x)*b + lab - la - lb)
	if x < (a+1)/(a+b+2) {
		return front * betaCF(a, b, x) / a
	}
	return 1 - front*betaCF(b, a, 1-x)/b
}

// betaCF evaluates the continued fraction for the incomplete beta function
// by the modified Lentz method.
func betaCF(a, b, x float64) float64 {
	const (
		maxIter = 300
		eps     = 3e-14
		tiny    = 1e-300
	)
	clamp := func(v float64) float64 {
		if math.Abs(v) < tiny {
			return tiny
		}
		return v
	}
	qab, qap, qam := a+b, a+1, a-1
	c := 1.0
	d := 1 / clamp(1-qab*x/qap)
	h := d
	for m := 1; m <= maxIter; m++ {
		fm := float64(m)
		m2 := 2 * fm
		aa := fm * (b - fm) * x / ((qam + m2) * (a + m2))
		d = 1 / clamp(1+aa*d)
		c = clamp(1 + aa/c)
		h *= d * c
		aa = -(a + fm) * (qab + fm) * x / ((a + m2) * (qap + m2))
		d = 1 / clamp(1+aa*d)
		c = clamp(1 + aa/c)
		del := d * c
		h *= del
		if math.Abs(del-1) < eps {
			break
		}
	}
	return h
}
