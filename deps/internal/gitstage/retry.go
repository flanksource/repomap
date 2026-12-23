package gitstage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

func (s *Session) resolve(ctx context.Context, trial string, data []byte, cause error) (pathsResult []string, resultErr error) {
	var conflict *Conflict
	if !errors.As(cause, &conflict) {
		return nil, cause
	}
	var paths []string
	for path := range s.before {
		paths = append(paths, filepath.Join(s.Root, path))
	}
	review, err := Inspect(ctx, s.Root, paths)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, review.Close()) }()
	accepted, err := s.Resolve(ctx, review, cause)
	if err != nil {
		return nil, err
	}
	if !accepted {
		return nil, cause
	}
	if err := os.WriteFile(trial, data, 0600); err != nil {
		return nil, err
	}
	if !review.StageWholeFiles {
		if err := review.Validate(); err != nil {
			return nil, err
		}
		return s.apply(ctx, trial)
	}
	if err := review.StageReviewed(ctx, trial); err != nil {
		return nil, err
	}
	return review.stagedPaths(ctx, trial)
}
