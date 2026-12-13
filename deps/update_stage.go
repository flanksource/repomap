package deps

import (
	"context"
	"errors"
	"path/filepath"
	"sort"

	"github.com/flanksource/repomap/deps/internal/gitstage"
)

type updateStage struct {
	session *gitstage.Session
	indexes []int
}

func beginUpdateStages(ctx context.Context, requests []updateRequest, plans []UpdatePlan, opts UpdateOptions) []updateStage {
	if opts.DryRun {
		return nil
	}
	var stages []updateStage
	for _, lane := range groupUpdateBatchesIntoLanes(groupUpdateRequestsIntoBatches(requests)) {
		var indexes []int
		var paths []string
		for _, batch := range lane.Batches {
			for _, i := range batch.Indexes {
				if requestIsNoop(requests[i]) {
					continue
				}
				indexes = append(indexes, i)
				paths = append(paths, workspaceFiles(requests[i].Candidate)...)
			}
		}
		if len(indexes) == 0 {
			continue
		}
		blocked := false
		for _, i := range indexes {
			blocked = blocked || plans[i].Error != ""
		}
		if blocked {
			continue
		}
		session, err := gitstage.Begin(ctx, requests[indexes[0]].Candidate.Dir, paths)
		if err != nil {
			for _, i := range indexes {
				plans[i].Error = err.Error()
			}
			continue
		}
		stages = append(stages, updateStage{session: session, indexes: indexes})
		if requests[indexes[0]].Candidate.Manager == ManagerGo && !opts.NoConflictPrompt {
			session.Resolve = func(ctx context.Context, review *gitstage.Review, cause error) (bool, error) {
				return resolveStagingConflict(ctx, review, requests, indexes, opts, cause)
			}
		}
	}
	return stages
}

func finishUpdateStages(ctx context.Context, plans []UpdatePlan, stages []updateStage) {
	byRoot := map[string][]updateStage{}
	defer func() {
		for _, stage := range stages {
			if err := stage.session.Close(); err != nil {
				for _, i := range stage.indexes {
					plans[i].StageError = err.Error()
				}
			}
		}
	}()
	for _, stage := range stages {
		changed, err := stage.session.Changed()
		failed := err != nil
		for _, i := range stage.indexes {
			if plans[i].Error != "" {
				failed = true
			}
		}
		if !failed {
			byRoot[stage.session.Root] = append(byRoot[stage.session.Root], stage)
		}
		for _, i := range stage.indexes {
			for _, path := range changed {
				plans[i].ChangedFiles = append(plans[i].ChangedFiles, cwdRelativePath(filepath.Join(stage.session.Root, path)))
			}
			if err != nil {
				plans[i].StageError = err.Error()
			}
		}
	}
	var roots []string
	for root := range byRoot {
		roots = append(roots, root)
	}
	sort.Strings(roots)
	aborted := false
	for _, root := range roots {
		group := byRoot[root]
		var sessions []*gitstage.Session
		for _, stage := range group {
			sessions = append(sessions, stage.session)
		}
		results := make([]gitstage.Result, len(sessions))
		if aborted {
			for i := range results {
				results[i].Error = context.Canceled
			}
		} else {
			results = gitstage.Publish(ctx, sessions)
		}
		for j, result := range results {
			aborted = aborted || errors.Is(result.Error, context.Canceled)
			for _, i := range group[j].indexes {
				for _, path := range result.Paths {
					plans[i].Staged = append(plans[i].Staged, cwdRelativePath(filepath.Join(group[j].session.Root, path)))
				}
				if result.Error != nil {
					plans[i].StageError = result.Error.Error()
				}
			}
		}
	}
}

// updatedRepoFiles lists the files a manager rewrites during an update, relative
// to candidate.Dir using forward slashes.
func updatedRepoFiles(candidate UpdateCandidate) []string {
	switch candidate.Manager {
	case ManagerGo:
		return []string{"go.mod", "go.sum"}
	case ManagerNPM:
		return []string{"package.json", "package-lock.json"}
	case ManagerPNPM:
		return []string{"package.json", "pnpm-lock.yaml"}
	case ManagerActions:
		return []string{filepath.Base(candidate.File)}
	case ManagerImage, ManagerHelm:
		if candidate.Target != nil && candidate.Target.File != "" {
			return []string{candidate.Target.File}
		}
		return nil
	default:
		return nil
	}
}
