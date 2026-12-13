package deps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/flanksource/repomap/deps/internal/gitstage"
	"golang.org/x/mod/modfile"
)

func validateChecksums(files map[string][]byte) error {
	seen := map[string]string{}
	for path, data := range files {
		if filepath.Base(path) != "go.sum" {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) != 3 || !strings.HasPrefix(fields[2], "h1:") {
				return fmt.Errorf("%s: invalid checksum entry %q", path, line)
			}
			key := fields[0] + " " + fields[1]
			if hash, ok := seen[key]; ok && hash != fields[2] {
				return fmt.Errorf("conflicting checksums for %s", key)
			}
			seen[key] = fields[2]
		}
	}
	return nil
}

func regenerateGoChecksums(ctx context.Context, review *gitstage.Review, opts UpdateOptions) (files map[string][]byte, err error) {
	files = review.Working()
	var modPath, sumPath string
	for path := range files {
		if filepath.Base(path) == "go.mod" {
			modPath = path
		}
		if filepath.Base(path) == "go.sum" {
			sumPath = path
		}
	}
	if modPath == "" || sumPath == "" {
		return nil, fmt.Errorf("regeneration requires a go.mod/go.sum pair")
	}
	mod, err := modfile.Parse(modPath, files[modPath], nil)
	if err != nil {
		return nil, fmt.Errorf("choose or manually resolve go.mod before regenerating go.sum: %w", err)
	}
	if mod.Module == nil {
		return nil, fmt.Errorf("missing module directive")
	}
	sums := map[string]bool{}
	for _, line := range strings.Split(string(files[sumPath]), "\n") {
		if !hasConflictMarkers([]byte(line)) && strings.TrimSpace(line) != "" {
			sums[line] = true
		}
	}
	for _, stage := range []int{2, 3} {
		side, sideErr := review.Side(stage)
		if sideErr != nil {
			continue
		}
		for _, line := range strings.Split(string(side[sumPath]), "\n") {
			if strings.TrimSpace(line) != "" {
				sums[line] = true
			}
		}
	}
	var lines []string
	for line := range sums {
		lines = append(lines, line)
	}
	sort.Strings(lines)
	files[sumPath] = []byte(strings.Join(lines, "\n") + "\n")
	if err := validateChecksums(files); err != nil {
		return nil, err
	}
	scratch, err := os.MkdirTemp(filepath.Join(review.Root(), ".tmp"), "repomap-go-sum-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(scratch)) }()
	for name, data := range map[string][]byte{"go.mod": files[modPath], "go.sum": files[sumPath]} {
		if err := os.WriteFile(filepath.Join(scratch, name), data, 0600); err != nil {
			return nil, err
		}
	}
	runner := opts.Runner
	if runner == nil {
		runner = ExecRunner{}
	}
	cmd := Command{Dir: filepath.Dir(filepath.Join(review.Root(), modPath)), Name: "go", Args: []string{"mod", "tidy", "-modfile=" + filepath.Join(scratch, "go.mod")}, Env: []string{"GOWORK=off"}}
	result, err := runner.Run(ctx, cmd)
	if err != nil {
		return nil, fmt.Errorf("regenerate checksums: %s", commandFailure(cmd, result, err))
	}
	files[modPath], err = os.ReadFile(filepath.Join(scratch, "go.mod"))
	if err != nil {
		return nil, err
	}
	files[sumPath], err = os.ReadFile(filepath.Join(scratch, "go.sum"))
	return files, err
}
