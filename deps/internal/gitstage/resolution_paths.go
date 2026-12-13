package gitstage

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
)

func (r *Review) stagedPaths(ctx context.Context, index string) ([]string, error) {
	original := filepath.Join(r.session.scratch, "review-original-index")
	if err := os.WriteFile(original, r.session.original, 0600); err != nil {
		return nil, err
	}
	var changed []string
	for _, path := range r.Paths {
		args := []string{"ls-files", "--stage", "-z", "--", path}
		before, err := runGit(ctx, r.Root(), original, nil, args...)
		if err != nil {
			return nil, err
		}
		after, err := runGit(ctx, r.Root(), index, nil, args...)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(before, after) {
			changed = append(changed, path)
		}
	}
	return changed, nil
}
