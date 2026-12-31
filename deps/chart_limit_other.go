//go:build !linux

package deps

func limitChartMemory(budget uint64) error {
	go watchChartMemory(budget)
	return nil
}
