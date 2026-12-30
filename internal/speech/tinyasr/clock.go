//go:build !windows

package tinyasr

import "time"

// newClock returns a monotonic clock in seconds. tinyasr times its steps
// of 40 ms of audio with it, and stops streaming when they seem to take
// more than half of real time, so it needs to be fine-grained.
func newClock() func() float64 {
	start := time.Now()
	return func() float64 { return time.Since(start).Seconds() }
}
