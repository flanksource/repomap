package deps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/flanksource/clicky"
	"github.com/flanksource/clicky/prompt"
	"github.com/flanksource/repomap/deps/internal/gitstage"
	"golang.org/x/mod/modfile"
	"golang.org/x/term"
)

type ConflictAction string

const (
	ConflictReview     ConflictAction = "Review staged and unstaged changes"
	ConflictRetry      ConflictAction = "Retry after manual resolution"
	ConflictWorking    ConflictAction = "Accept working files and mark resolved"
	ConflictStage2     ConflictAction = "Use Git index stage 2 (current index side)"
	ConflictStage3     ConflictAction = "Use Git index stage 3 (other index side)"
	ConflictRegenerate ConflictAction = "Regenerate go.sum from valid go.mod"
	ConflictStage      ConflictAction = "Stage complete working files (includes existing edits)"
	ConflictSkip       ConflictAction = "Skip module / leave changes unstaged"
	ConflictAbort      ConflictAction = "Abort remaining work"
	ConflictApply      ConflictAction = "Apply reviewed proposal"
	ConflictBack       ConflictAction = "Back to recovery options"
)

type ConflictPrompt struct {
	Root, Module, Phase, Reason, Preview string
	Actions                              []ConflictAction
}
type ConflictResolver func(context.Context, ConflictPrompt) (ConflictAction, error)

func chooseConflict(ctx context.Context, opts UpdateOptions, p ConflictPrompt) (ConflictAction, error) {
	if opts.NoConflictPrompt || opts.Check || opts.DryRun {
		return ConflictSkip, nil
	}
	if opts.ResolveConflict != nil {
		return opts.ResolveConflict(ctx, p)
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stderr.Fd())) {
		tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
		if err != nil && !prompt.HasInteractiveSink() {
			return ConflictSkip, nil
		}
		if tty != nil {
			if err := tty.Close(); err != nil {
				return "", err
			}
		}
	}
	if p.Preview != "" {
		fmt.Fprintln(os.Stderr, p.Preview)
	}
	action, ok := clicky.PromptSelectCtx(ctx, p.Actions, clicky.PromptSelectOptions[ConflictAction]{Title: fmt.Sprintf("%s conflict: %s (%s)\n%s", p.Phase, p.Module, p.Root, p.Reason), PageSize: 10})
	if !ok {
		return ConflictAbort, nil
	}
	return action, nil
}

func prepareGoConflicts(ctx context.Context, path string, opts UpdateOptions) (UpdateOptions, error) {
	if opts.conflictsPrepared || opts.Check || opts.DryRun {
		return opts, nil
	}
	opts.conflictsPrepared = true
	managers, err := updateManagers(opts.Managers)
	if err != nil {
		return opts, err
	}
	if !managerSet(managers)[ManagerGo] {
		return opts, nil
	}
	projects, err := discoverUpdateProjects(path, []Manager{ManagerGo}, opts.Recursive)
	if errors.Is(err, ErrNoDependencies) {
		return opts, nil
	}
	if err != nil {
		return opts, err
	}
	opts.blockedGo = map[string]error{}
	for _, project := range projects {
		_, paths := splitExplicitPathPatterns(splitUpdatePatterns(opts.Filters))
		if len(paths.values) > 0 && !(UpdateCandidate{File: cwdRelativePath(project.File)}).matches(pathsWithPrefix(paths.values)) {
			continue
		}
		if err := recoverGoModule(ctx, project.Dir, opts); err != nil {
			if errors.Is(err, context.Canceled) {
				return opts, err
			}
			opts.blockedGo[project.Dir] = err
		}
	}
	return opts, nil
}

func pathsWithPrefix(values []string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = "file:" + v
	}
	return out
}

func recoverGoModule(ctx context.Context, dir string, opts UpdateOptions) error {
	for {
		cmd := Command{Dir: dir, Name: "git", Args: []string{"ls-files", "--unmerged", "--", "go.mod", "go.sum"}}
		result, err := (ExecRunner{}).Run(ctx, cmd)
		if err != nil {
			return fmt.Errorf("inspect Go conflicts: %s", commandFailure(cmd, result, err))
		}
		markers := false
		for _, name := range []string{"go.mod", "go.sum"} {
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			markers = markers || hasConflictMarkers(data)
		}
		if result.Stdout == "" && !markers {
			return nil
		}
		review, err := gitstage.Inspect(ctx, dir, []string{"go.mod", "go.sum"})
		if err != nil {
			return err
		}
		if !goConflictMatches(review, dir, opts.Filters) {
			return review.Close()
		}
		retry, err := resolveGoReview(ctx, review, dir, opts)
		closeErr := review.Close()
		if err != nil || closeErr != nil {
			return errors.Join(err, closeErr)
		}
		if !retry {
			return nil
		}
	}
}

func hasConflictMarkers(data []byte) bool {
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "<<<<<<<") || strings.HasPrefix(line, "=======") || strings.HasPrefix(line, ">>>>>>>") || strings.HasPrefix(line, "|||||||") {
			return true
		}
	}
	return false
}

func validateGoResolution(files map[string][]byte) error {
	for path, data := range files {
		if hasConflictMarkers(data) {
			return fmt.Errorf("%s still contains conflict markers", path)
		}
		if filepath.Base(path) == "go.mod" {
			mod, err := modfile.Parse(path, data, nil)
			if err != nil {
				return err
			}
			if mod.Module == nil {
				return fmt.Errorf("%s: missing module directive", path)
			}
		}
	}
	return validateChecksums(files)
}

func resolveGoReview(ctx context.Context, review *gitstage.Review, dir string, opts UpdateOptions) (bool, error) {
	p := ConflictPrompt{Root: review.Root(), Module: dir, Phase: "Git merge", Reason: "Resolve go.mod/go.sum, then continue dependency discovery."}
	for {
		p.Actions = []ConflictAction{ConflictReview, ConflictRetry, ConflictSkip, ConflictAbort}
		if validateGoResolution(review.Working()) == nil {
			p.Actions = append(p.Actions, ConflictWorking)
		}
		for _, side := range []struct {
			stage  int
			action ConflictAction
		}{{2, ConflictStage2}, {3, ConflictStage3}} {
			if files, err := review.Side(side.stage); err == nil && len(review.Unmerged) > 0 && validateGoResolution(files) == nil {
				p.Actions = append(p.Actions, side.action)
			}
		}
		p.Actions = append(p.Actions, ConflictRegenerate)
		action, err := chooseConflict(ctx, opts, p)
		if err != nil {
			return false, err
		}
		if action == ConflictAbort {
			return false, context.Canceled
		}
		if action == ConflictSkip {
			return false, fmt.Errorf("unresolved Go conflict in %s\n%s\nRerun without -y/--update for recovery options", dir, review.Guidance())
		}
		if action == ConflictRetry {
			return true, nil
		}
		files := review.Working()
		switch action {
		case ConflictReview:
			p.Preview, err = review.Preview(ctx, files)
			if err != nil {
				return false, err
			}
			continue
		case ConflictWorking:
		case ConflictStage2:
			files, err = review.Side(2)
		case ConflictStage3:
			files, err = review.Side(3)
		case ConflictRegenerate:
			files, err = regenerateGoChecksums(ctx, review, opts)
		default:
			return false, fmt.Errorf("invalid conflict action %q", action)
		}
		if err == nil {
			err = validateGoResolution(files)
		}
		if err != nil {
			p.Reason = err.Error()
			continue
		}
		accepted, err := confirmGoProposal(ctx, review, files, opts, p)
		if err != nil {
			return false, err
		}
		if !accepted {
			continue
		}
		return false, review.Apply(ctx, files)
	}
}

func confirmGoProposal(ctx context.Context, review *gitstage.Review, files map[string][]byte, opts UpdateOptions, p ConflictPrompt) (bool, error) {
	diff, err := review.Preview(ctx, files)
	if err != nil {
		return false, err
	}
	p.Preview, p.Actions = diff, []ConflictAction{ConflictBack, ConflictApply}
	action, err := chooseConflict(ctx, opts, p)
	if err != nil {
		return false, err
	}
	if action == ConflictAbort {
		return false, context.Canceled
	}
	if action != ConflictBack && action != ConflictApply {
		return false, fmt.Errorf("invalid confirmation action %q", action)
	}
	return action == ConflictApply, nil
}

func resolveStagingConflict(ctx context.Context, review *gitstage.Review, requests []updateRequest, indexes []int, opts UpdateOptions, cause error) (bool, error) {
	p := ConflictPrompt{Root: review.Root(), Module: requests[indexes[0]].Candidate.Dir, Phase: "Staging", Reason: cause.Error(), Actions: []ConflictAction{ConflictReview, ConflictRetry, ConflictStage, ConflictSkip, ConflictAbort}}
	for {
		action, err := chooseConflict(ctx, opts, p)
		if err != nil {
			return false, err
		}
		switch action {
		case ConflictAbort:
			return false, context.Canceled
		case ConflictSkip:
			return false, nil
		case ConflictReview:
			p.Preview, err = review.Preview(ctx, review.Working())
			if err != nil {
				return false, err
			}
		case ConflictStage, ConflictRetry:
			review.StageWholeFiles = action == ConflictStage
			files := review.Working()
			if err := validateGoResolution(files); err != nil {
				p.Reason = err.Error()
				continue
			}
			for _, i := range indexes {
				if requests[i].Source == UpdateSourceLocal || validCommitSHA(requests[i].Version) {
					continue
				}
				rel, err := filepath.Rel(review.Root(), filepath.Join(requests[i].Candidate.Dir, "go.mod"))
				if err != nil {
					return false, err
				}
				data := files[filepath.ToSlash(rel)]
				mod, err := modfile.Parse("go.mod", data, nil)
				if err != nil {
					return false, err
				}
				found := false
				expected := requests[i].Version
				if expected == "" && requests[i].Source == UpdateSourceRemote {
					expected = requests[i].Candidate.Current
				}
				for _, req := range mod.Require {
					if req.Mod.Path == requests[i].Candidate.Name && req.Mod.Version == expected {
						found = true
					}
				}
				if !found {
					return false, fmt.Errorf("%s no longer has selected version %s", requests[i].Candidate.Name, requests[i].Version)
				}
			}
			selected := make([]updateRequest, 0, len(indexes))
			plans := make([]UpdatePlan, 0, len(indexes))
			for _, i := range indexes {
				selected = append(selected, requests[i])
				plans = append(plans, UpdatePlan{Written: true})
			}
			verifyGitPins(ctx, selected, plans, opts)
			verifySourceSwitches(selected, plans, opts)
			for _, plan := range plans {
				if plan.Error != "" {
					return false, fmt.Errorf("revalidate resolution: %s", plan.Error)
				}
			}
			return confirmGoProposal(ctx, review, files, opts, p)
		default:
			return false, fmt.Errorf("invalid staging action %q", action)
		}
	}
}
