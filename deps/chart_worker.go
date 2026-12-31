package deps

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
	"runtime/metrics"
	"time"
)

const (
	chartWorkerArg = "--repomap-internal-render-chart"
	chartMemory    = 128 << 20
	chartTimeout   = 5 * time.Second
)

type chartResult struct {
	Images []renderedImage
	Error  string
}

// Helm buffers output and template functions allocate before returning. Run
// the entire loader and engine in a disposable process, including in library users.
func init() {
	if len(os.Args) != 3 || os.Args[1] != chartWorkerArg {
		return
	}
	debug.SetMemoryLimit(chartMemory * 3 / 4)
	if err := limitChartMemory(chartMemory); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	images, err := renderChart(os.Args[2])
	result := chartResult{Images: images}
	if err != nil {
		result.Error = err.Error()
	}
	data, err := json.Marshal(result)
	if err != nil || len(data) > 4<<20 {
		os.Exit(2)
	}
	if _, err := os.Stdout.Write(data); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func watchChartMemory(budget uint64) {
	samples := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	ticker := time.NewTicker(2 * time.Millisecond)
	for range ticker.C {
		metrics.Read(samples)
		if samples[0].Value.Uint64()-samples[1].Value.Uint64() > budget {
			os.Exit(2)
		}
	}
}

func renderedImages(chartDir string) ([]renderedImage, error) {
	binary, err := os.Executable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), chartTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, chartWorkerArg, chartDir)
	data, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("chart rendering exceeded %s: %w", chartTimeout, ctx.Err())
	}
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 2 {
			return nil, fmt.Errorf("chart rendering exceeded memory or output limit")
		}
		return nil, fmt.Errorf("chart renderer: %w", err)
	}
	var result chartResult
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("chart render result: %w", err)
	}
	if result.Error != "" {
		return nil, fmt.Errorf("render chart: %s", result.Error)
	}
	return result.Images, nil
}
