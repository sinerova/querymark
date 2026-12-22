package clock

import (
	"syscall"
	"time"
	"unsafe"
)

// The performance counter, its rate in ticks per second, and its reading at
// a known time.
var (
	counter   = syscall.NewLazyDLL("kernel32.dll").NewProc("QueryPerformanceCounter")
	frequency = read(syscall.NewLazyDLL("kernel32.dll").NewProc("QueryPerformanceFrequency"))
	base      = time.Now()
	baseTicks = read(counter)
)

func read(proc *syscall.LazyProc) (v int64) {
	// Neither call can fail on Windows XP or later.
	_, _, _ = syscall.SyscallN(proc.Addr(), uintptr(unsafe.Pointer(&v)))
	return v
}

// Now returns the current time. On Windows, time.Now moves in steps of half
// a millisecond at best, so it would time many round trips on a local
// network at exactly zero. The performance counter is good to 100 ns.
func Now() time.Time {
	ticks := read(counter) - baseTicks
	// Whole seconds apart, since ticks×1e9 overflows after 15 minutes.
	return base.Add(time.Duration(ticks/frequency*1e9 + ticks%frequency*1e9/frequency))
}
