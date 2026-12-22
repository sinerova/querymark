// Package clock tells the time precisely enough to time a DNS round trip,
// which takes less than a millisecond on a local network.
package clock

import "time"

// Since returns the time elapsed since start, a time returned by Now.
func Since(start time.Time) time.Duration { return Now().Sub(start) }
