package deps

import (
	"context"
	"encoding/json"
	"fmt"
	"golang.org/x/mod/module"
	"strings"
	"time"

	"github.com/flanksource/clicky"
	"github.com/flanksource/clicky/task"
	flanksourceContext "github.com/flanksource/commons/context"
	"github.com/flanksource/repomap/deps/security"
)

func resolveUpdateChoices(ctx context.Context, candidates []UpdateCandidate, opts UpdateOptions) ([]UpdateChoice, map[string]UpdatePlan) {
	var registryCandidates []UpdateCandidate
	for _, candidate := range candidates {
		if candidate.git == nil && candidate.actionSkip == "" && candidate.discoveryError == "" && (candidate.Target == nil || candidate.Target.UnresolvedReason == "") {
			registryCandidates = append(registryCandidates, candidate)
		}
	}
	rawByKey := resolveRawVersionsByKey(ctx, registryCandidates, opts)

	plansByKey := map[string]UpdatePlan{}
	choices := make([]UpdateChoice, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.discoveryError != "" {
			plansByKey[candidate.key()] = failedUpdatePlan(candidate, candidate.discoveryError)
			continue
		}
		if candidate.Target != nil && candidate.Target.UnresolvedReason != "" {
			plansByKey[candidate.key()] = skippedUpdatePlan(candidate, "not scanned: "+candidate.Target.UnresolvedReason)
			continue
		}
		if candidate.actionSkip != "" {
			plansByKey[candidate.key()] = skippedUpdatePlan(candidate, candidate.actionSkip)
			continue
		}
		if candidate.git != nil {
			if opts.Check || opts.Latest {
				plansByKey[candidate.key()] = skippedUpdatePlan(candidate, "Git dependency requires interactive SHA selection")
			} else {
				choices = append(choices, UpdateChoice{Candidate: candidate})
			}
			continue
		}
		raw := rawByKey[candidate.resolutionKey()]
		if raw.err != nil && candidate.localNeedsSourceSwitch() {
			plansByKey[candidate.key()] = skippedUpdatePlan(candidate, "local only, no published release: "+raw.err.Error())
			continue
		}
		if raw.err != nil {
			plansByKey[candidate.key()] = failedUpdatePlan(candidate, raw.err.Error())
			continue
		}
		// A linked package has no pin to compare against: every published
		// release is a valid target for switching it back to the registry.
		if candidate.localNeedsSourceSwitch() {
			choices = append(choices, UpdateChoice{
				Candidate:        candidate,
				Versions:         raw.versions,
				LatestStable:     latestStableVersion(raw.versions),
				LatestPrerelease: latestPrereleaseVersion(raw.versions),
			})
			continue
		}
		if candidate.Manager == ManagerActions && len(raw.versions) == 0 {
			plansByKey[candidate.key()] = skippedUpdatePlan(candidate, "no full release tags available")
			continue
		}
		// The "newer than current" filtering is per occurrence: duplicates of the
		// same dependency may sit at different current versions even though they
		// share one published-version list.
		current := candidate.Current
		if candidate.ImageSecurity != nil {
			choice, plan := securityImageChoice(ctx, candidate, raw.versions, opts)
			if choice.Candidate.Name != "" {
				choices = append(choices, choice)
			} else {
				plansByKey[candidate.key()] = plan
			}
			continue
		}
		if candidate.Manager == ManagerActions {
			tags, err := opts.actionResolver.Load(ctx, candidate.action.Repository)
			if err != nil {
				plansByKey[candidate.key()] = failedUpdatePlan(candidate, err.Error())
				continue
			}
			current, err = tags.CurrentVersion(candidate.action.Ref, candidate.action.VersionComment)
			if err != nil {
				if candidate.action.Pinned {
					plansByKey[candidate.key()] = failedUpdatePlan(candidate, err.Error())
				} else {
					plansByKey[candidate.key()] = skippedUpdatePlan(candidate, err.Error())
				}
				continue
			}
		}
		versions := updateableVersions(current, raw.versions)
		if len(candidate.Security) > 0 {
			if candidate.Manager == ManagerGo && module.IsPseudoVersion(opts.Version) {
				if err := validateSecurityGoVersion(ctx, candidate, opts); err != nil {
					plansByKey[candidate.key()] = failedUpdatePlan(candidate, err.Error())
				} else {
					choices = append(choices, UpdateChoice{Candidate: candidate, Versions: []string{opts.Version}, LatestPrerelease: opts.Version})
				}
				continue
			}
			if opts.Version != "" {
				if err := security.Validate(opts.Version, candidate.Security); err != nil {
					plansByKey[candidate.key()] = failedUpdatePlan(candidate, err.Error())
					continue
				}
				if !containsString(versions, opts.Version) {
					plansByKey[candidate.key()] = failedUpdatePlan(candidate, "selected version is not a published upgrade")
					continue
				}
				versions = []string{opts.Version}
			}
			versions, err := securityVersions(candidate, versions)
			if err != nil {
				plansByKey[candidate.key()] = failedUpdatePlan(candidate, err.Error())
				continue
			}
			if len(versions) == 0 {
				plansByKey[candidate.key()] = skippedUpdatePlan(candidate, "manual remediation required: no safe stable release for this package identity")
				continue
			}
			choices = append(choices, UpdateChoice{Candidate: candidate, Versions: versions, LatestStable: latestStableVersion(versions)})
			continue
		}
		// Local rows stay listed even when up to date: switching their source is
		// an update of its own.
		if len(versions) == 0 && !opts.Interactive && candidate.source() == UpdateSourceRemote && (candidate.Manager != ManagerGo || opts.Check || opts.Latest) {
			continue
		}
		choice := UpdateChoice{
			Candidate:        candidate,
			Versions:         versions,
			LatestStable:     latestStableVersion(versions),
			LatestPrerelease: latestPrereleaseVersion(versions),
			UpToDate:         len(versions) == 0,
		}
		if candidate.Manager == ManagerActions && candidate.action.Pinned && checkUpdateVersion(choice) != "" {
			tags, _ := opts.actionResolver.Load(ctx, candidate.action.Repository)
			choice.ResolvedRef, _ = tags.Resolve(checkUpdateVersion(choice))
		}
		choices = append(choices, choice)
	}
	return choices, plansByKey
}

type rawVersionResult struct {
	versions []string
	err      error
}

// resolveRawVersionsByKey looks up the published versions for every distinct
// dependency source among candidates, running one lookup per source and sharing
// it across duplicate occurrences. The same image repository, chart+repo, or
// package resolves identically wherever it is referenced, so collapsing them
// avoids redundant registry/proxy round-trips. The result is keyed by
// UpdateCandidate.resolutionKey.
func resolveRawVersionsByKey(ctx context.Context, candidates []UpdateCandidate, opts UpdateOptions) map[string]rawVersionResult {
	keys := make([]string, 0, len(candidates))
	rep := map[string]UpdateCandidate{}
	for _, candidate := range candidates {
		key := candidate.resolutionKey()
		if _, ok := rep[key]; !ok {
			rep[key] = candidate
			keys = append(keys, key)
		}
	}

	if len(keys) == 0 {
		return map[string]rawVersionResult{}
	}
	group := clicky.StartGroup[map[string]rawVersionResult]("Resolving dependency versions", task.WithConcurrency(updateResolveConcurrency))
	var handles []task.TypedTask[map[string]rawVersionResult]
	lookups := groupVersionLookups(keys, rep)
	for _, lookup := range lookups {
		lookup := lookup
		taskOpts := []task.Option{task.WithContext(ctx), task.WithCancellationDrain(), task.WithRetryConfig(task.RetryConfig{MaxRetries: 0})}
		if lookup.candidates[0].Manager == ManagerImage {
			taskOpts = append(taskOpts, task.WithTimeout(30*time.Second))
		}
		handles = append(handles, group.Add(lookup.name, func(ctx flanksourceContext.Context, tk *task.Task) (map[string]rawVersionResult, error) {
			tk.Infof("looking up published versions")
			results := map[string]rawVersionResult{}
			var failed bool
			for i, candidate := range lookup.candidates {
				versions, err := lookup.resolve(ctx, opts, candidate)
				results[candidate.resolutionKey()] = rawVersionResult{versions: versions, err: err}
				tk.SetProgress(i+1, len(lookup.candidates))
				if err != nil {
					tk.Warnf("%s: %s", candidate.Name, err.Error())
					failed = true
				}
			}
			if failed {
				tk.Warning()
			} else {
				tk.Success()
			}
			return results, nil
		}, taskOpts...))
	}
	byKey := make(map[string]rawVersionResult, len(keys))
	for i, handle := range handles {
		results, err := handle.GetResult()
		for _, candidate := range lookups[i].candidates {
			key := candidate.resolutionKey()
			if err != nil {
				byKey[key] = rawVersionResult{err: err}
			} else {
				byKey[key] = results[key]
			}
		}
	}
	return byKey
}

// versionLookup is one unit of version resolution: usually a single dependency,
// but Go modules sharing a directory resolve together in one `go list` run.
type versionLookup struct {
	name       string
	indexes    []int
	candidates []UpdateCandidate
	resolve    func(context.Context, UpdateOptions, UpdateCandidate) ([]string, error)
}

// groupVersionLookups collapses the Go modules of one directory into a single
// lookup. `go list -m -versions` accepts several modules per invocation, and one
// toolchain start-up beats one per dependency.
func groupVersionLookups(keys []string, rep map[string]UpdateCandidate) []versionLookup {
	var lookups []versionLookup
	goLookupByDir := map[string]int{}
	for i, key := range keys {
		candidate := rep[key]
		if candidate.Manager != ManagerGo {
			lookups = append(lookups, versionLookup{
				name:       updateTaskName(candidate),
				indexes:    []int{i},
				candidates: []UpdateCandidate{candidate},
				resolve:    resolveCandidateRawVersions,
			})
			continue
		}
		if j, ok := goLookupByDir[candidate.Dir]; ok {
			lookups[j].indexes = append(lookups[j].indexes, i)
			lookups[j].candidates = append(lookups[j].candidates, candidate)
			continue
		}
		goLookupByDir[candidate.Dir] = len(lookups)
		lookups = append(lookups, versionLookup{
			name:       updateTaskName(candidate),
			indexes:    []int{i},
			candidates: []UpdateCandidate{candidate},
		})
	}
	for i := range lookups {
		if lookups[i].resolve != nil {
			continue
		}
		lookups[i].resolve = newGoModuleVersionLookup(lookups[i].candidates)
		if len(lookups[i].candidates) > 1 {
			lookups[i].name = fmt.Sprintf("go %d modules", len(lookups[i].candidates))
		}
	}
	return lookups
}

// resolveCandidateRawVersions returns a candidate source's published versions
// without the per-occurrence "newer than current" filtering, so the result can
// be cached and reused across duplicate occurrences.
func resolveCandidateRawVersions(ctx context.Context, opts UpdateOptions, candidate UpdateCandidate) ([]string, error) {
	switch candidate.Manager {
	case ManagerActions:
		tags, err := opts.actionResolver.Load(ctx, candidate.action.Repository)
		return tags.Versions(), err
	case ManagerImage, ManagerHelm:
		versions, _, _, err := availableImageTargetVersions(ctx, opts.ImageResolver, candidate)
		return versions, err
	default:
		return AvailableDependencyVersions(ctx, opts.Runner, candidate)
	}
}

func AvailableDependencyVersions(ctx context.Context, runner CommandRunner, candidate UpdateCandidate) ([]string, error) {
	if runner == nil {
		runner = ExecRunner{}
	}
	cmd := Command{Dir: candidate.Dir}
	switch candidate.Manager {
	case ManagerGo:
		cmd.Name = "go"
		cmd.Args = []string{"list", "-m", "-versions", "-json", candidate.Name}
		cmd.Env = []string{"GOFLAGS=-mod=readonly"}
	case ManagerNPM:
		cmd.Name = "npm"
		cmd.Args = []string{"view", candidate.packageName(), "versions", "--json"}
	case ManagerPNPM:
		cmd.Name = "pnpm"
		cmd.Args = []string{"view", candidate.packageName(), "versions", "--json"}
	default:
		return nil, fmt.Errorf("dependency version lookup does not support manager %q", candidate.Manager)
	}
	result, err := runner.Run(ctx, cmd)
	if err != nil {
		return nil, fmt.Errorf("%s", commandFailure(cmd, result, err))
	}
	versions, err := parseAvailableVersions(candidate.Manager, result.Stdout)
	if err != nil {
		return nil, err
	}
	return sortDependencyVersions(versions), nil
}

func parseAvailableVersions(manager Manager, stdout string) ([]string, error) {
	stdout = strings.TrimSpace(stdout)
	if stdout == "" {
		return nil, nil
	}
	if manager == ManagerGo {
		var payload struct {
			Versions []string `json:"Versions"`
		}
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			return nil, err
		}
		return payload.Versions, nil
	}
	var list []string
	if err := json.Unmarshal([]byte(stdout), &list); err == nil {
		return list, nil
	}
	var single string
	if err := json.Unmarshal([]byte(stdout), &single); err == nil && single != "" {
		return []string{single}, nil
	}
	return nil, fmt.Errorf("expected JSON version array")
}
