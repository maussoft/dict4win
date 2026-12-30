package tinyasr

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// newClock returns a monotonic clock in seconds. tinyasr times its steps
// of 40 ms of audio with it, and stops streaming when they seem to take
// more than half of real time, so it needs to be fine-grained. The
// monotonic time of Go is not on Windows: it is the interrupt time, which
// moves on at each tick of the system timer (15.6 ms by default; under
// Wine it stood still during a step). QueryPerformanceCounter is exact.
func newClock() func() float64 {
	var freq, start int64
	if r, _, _ := procQueryPerformanceFrequency.Call(uintptr(unsafe.Pointer(&freq))); r == 0 || freq <= 0 {
		t := time.Now()
		return func() float64 { return time.Since(t).Seconds() }
	}
	procQueryPerformanceCounter.Call(uintptr(unsafe.Pointer(&start)))
	return func() float64 {
		var now int64
		procQueryPerformanceCounter.Call(uintptr(unsafe.Pointer(&now)))
		return float64(now-start) / float64(freq)
	}
}

var (
	kernel32                      = windows.NewLazySystemDLL("kernel32.dll")
	procQueryPerformanceCounter   = kernel32.NewProc("QueryPerformanceCounter")
	procQueryPerformanceFrequency = kernel32.NewProc("QueryPerformanceFrequency")
)
