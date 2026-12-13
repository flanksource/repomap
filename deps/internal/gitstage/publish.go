package gitstage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type Result struct {
	Paths []string
	Error error
}

func Publish(ctx context.Context, sessions []*Session) []Result {
	results := make([]Result, len(sessions))
	if len(sessions) == 0 {
		return results
	}
	first := sessions[0]
	candidate := filepath.Join(first.scratch, "candidate-index")
	var err error
	if len(first.original) > 0 {
		err = os.WriteFile(candidate, first.original, 0o600)
	} else {
		_, err = runGit(ctx, first.Root, candidate, nil, "read-tree", "--empty")
	}
	if err != nil {
		for i := range results {
			results[i].Error = err
		}
		return results
	}
	for i, s := range sessions {
		if s.Root != first.Root || !bytes.Equal(s.original, first.original) {
			results[i].Error = fmt.Errorf("inconsistent repository index snapshot")
			continue
		}
		trial := filepath.Join(s.scratch, "trial-index")
		data, readErr := os.ReadFile(candidate)
		if readErr != nil {
			results[i].Error = readErr
			continue
		}
		if writeErr := os.WriteFile(trial, data, 0o600); writeErr != nil {
			results[i].Error = writeErr
			continue
		}
		results[i].Paths, results[i].Error = s.apply(ctx, trial)
		if results[i].Error != nil && s.Resolve != nil {
			results[i].Paths, results[i].Error = s.resolve(ctx, trial, data, results[i].Error)
		}
		if errors.Is(results[i].Error, context.Canceled) {
			for j := i + 1; j < len(results); j++ {
				results[j].Error = context.Canceled
			}
			break
		}
		if results[i].Error == nil {
			if err := os.Rename(trial, candidate); err != nil {
				results[i].Paths = nil
				results[i].Error = err
			}
		}
	}
	any := false
	for _, r := range results {
		any = any || len(r.Paths) > 0
	}
	if any {
		if err := first.publish(candidate); err != nil {
			for i, s := range sessions {
				if results[i].Error == nil {
					results[i].Error = fmt.Errorf("%w\n%s", err, s.stagingNextSteps(results[i].Paths))
					results[i].Paths = nil
				}
			}
		}
	}
	return results
}
