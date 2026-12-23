package deps

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
)

// raiseGoLatestToRequirements lifts each Go --latest selection to the highest
// version any other selection in the same module directory requires. A module's
// latest release can depend on an untagged commit of a sibling newer than that
// sibling's latest tag; pinning the sibling to its tag makes `go get` refuse the
// whole batch, so the required pseudo-version is selected instead. Selections
// only ever rise, so iterating to a fixed point terminates. A directory whose
// requirements cannot be read fails as a whole rather than running a `go get`
// that is known to be unverified.
func raiseGoLatestToRequirements(ctx context.Context, requests []updateRequest, opts UpdateOptions) ([]updateRequest, map[string]UpdatePlan) {
	byDir := map[string][]int{}
	for i, request := range requests {
		if request.Candidate.Manager == ManagerGo {
			byDir[request.Candidate.Dir] = append(byDir[request.Candidate.Dir], i)
		}
	}
	failed := map[string]UpdatePlan{}
	failedIndex := map[int]bool{}
	for dir, indexes := range byDir {
		if len(indexes) < 2 {
			continue
		}
		if err := raiseGoDirToRequirements(ctx, dir, requests, indexes, opts.Runner); err != nil {
			for _, i := range indexes {
				failed[requests[i].Candidate.key()] = failedUpdatePlan(requests[i].Candidate, err.Error())
				failedIndex[i] = true
			}
		}
	}
	kept := make([]updateRequest, 0, len(requests))
	for i, request := range requests {
		if !failedIndex[i] {
			kept = append(kept, request)
		}
	}
	return kept, failed
}

func raiseGoDirToRequirements(ctx context.Context, dir string, requests []updateRequest, indexes []int, runner CommandRunner) error {
	requirementsByTarget := map[string]map[string]string{}
	for changed := true; changed; {
		changed = false
		for _, i := range indexes {
			target := requests[i].Candidate.Name + "@" + requests[i].Version
			requires, ok := requirementsByTarget[target]
			if !ok {
				var err error
				if requires, err = goModuleRequirements(ctx, runner, dir, target); err != nil {
					return err
				}
				requirementsByTarget[target] = requires
			}
			for _, j := range indexes {
				required, ok := requires[requests[j].Candidate.Name]
				if ok && semver.Compare(required, requests[j].Version) > 0 {
					requests[j].Version = required
					changed = true
				}
			}
		}
	}
	return nil
}

// goModuleRequirements returns the module requirements declared by target's
// go.mod, as `go mod download` fetches it through the directory's own proxy and
// private-module settings.
func goModuleRequirements(ctx context.Context, runner CommandRunner, dir, target string) (map[string]string, error) {
	if runner == nil {
		runner = ExecRunner{}
	}
	cmd := Command{Dir: dir, Name: "go", Args: []string{"mod", "download", "-json", target}}
	result, runErr := runner.Run(ctx, cmd)
	var payload struct {
		GoMod string
		Error string
	}
	if err := json.Unmarshal([]byte(result.Stdout), &payload); err != nil && runErr == nil {
		return nil, fmt.Errorf("reading requirements of %s: parsing %s output: %w", target, cmd.String(), err)
	}
	if payload.Error != "" {
		return nil, fmt.Errorf("reading requirements of %s: %s", target, payload.Error)
	}
	if runErr != nil {
		return nil, fmt.Errorf("reading requirements of %s: %s", target, commandFailure(cmd, result, runErr))
	}
	if payload.GoMod == "" {
		return nil, fmt.Errorf("reading requirements of %s: %s reported no go.mod", target, cmd.String())
	}
	data, err := os.ReadFile(payload.GoMod)
	if err != nil {
		return nil, fmt.Errorf("reading requirements of %s: %w", target, err)
	}
	file, err := modfile.ParseLax(payload.GoMod, data, nil)
	if err != nil {
		return nil, fmt.Errorf("reading requirements of %s: %w", target, err)
	}
	requires := make(map[string]string, len(file.Require))
	for _, require := range file.Require {
		requires[require.Mod.Path] = require.Mod.Version
	}
	return requires, nil
}
