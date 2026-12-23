package clock

import (
	"testing"
	"time"
)

// TestResolution checks that the clock can tell apart times a few
// microseconds apart, which time.Now cannot on Windows.
func TestResolution(t *testing.T) {
	step := time.Hour
	for range 100 {
		start := Now()
		d := Since(start)
		for d == 0 {
			d = Since(start)
		}
		step = min(step, d)
	}
	if step > 20*time.Microsecond {
		t.Errorf("the clock moves in steps of %v, want 20µs or less", step)
	}
}

// TestAgainstTimeNow checks that the clock keeps the same time as time.Now.
func TestAgainstTimeNow(t *testing.T) {
	start, want := Now(), time.Now()
	time.Sleep(200 * time.Millisecond)
	got, elapsed := Since(start), time.Since(want)
	if diff := (got - elapsed).Abs(); diff > 20*time.Millisecond {
		t.Errorf("measured %v where time.Now measured %v", got, elapsed)
	}
	if diff := time.Until(Now()).Abs(); diff > 20*time.Millisecond {
		t.Errorf("the clock is %v off time.Now", diff)
	}
}
