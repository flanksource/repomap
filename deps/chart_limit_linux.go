package deps

import (
	"fmt"
	"os"
	"syscall"
)

// Count the runtime's existing virtual reservations separately from the
// render budget. RLIMIT_AS stops large single allocations before pages fault in.
func limitChartMemory(budget uint64) error {
	go watchChartMemory(budget)
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return err
	}
	var pages uint64
	if _, err := fmt.Sscan(string(data), &pages); err != nil {
		return err
	}
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_AS, &limit); err != nil {
		return err
	}
	limit.Cur = min(limit.Cur, pages*uint64(os.Getpagesize())+budget)
	return syscall.Setrlimit(syscall.RLIMIT_AS, &limit)
}
