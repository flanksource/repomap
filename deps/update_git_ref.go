package deps

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/flanksource/repomap/deps/internal/gitspec"
)

var (
	pullRequestRef = regexp.MustCompile(`^[0-9]+$`)
	partialSHA     = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
)

// gitRefTarget is a Git ref resolved for one remote.
type gitRefTarget struct {
	SHA string
	Ref string
}

// gitRefPinsOneRepository reports refs that only make sense in a single
// repository: a pull request number or a commit SHA. A branch or tag name can
// fan out across repositories.
func gitRefPinsOneRepository(ref string) bool {
	return pullRequestRef.MatchString(ref) || validCommitSHA(ref)
}

// resolveGitRef resolves a pull/merge request number, full commit SHA, branch,
// or tag on remote to a full commit SHA.
func resolveGitRef(ctx context.Context, runner CommandRunner, remote, ref string) (gitRefTarget, error) {
	if validCommitSHA(ref) {
		return gitRefTarget{SHA: ref, Ref: ref}, nil
	}
	var wanted []string
	if pullRequestRef.MatchString(ref) {
		wanted = []string{"refs/pull/" + ref + "/head", "refs/merge-requests/" + ref + "/head"}
	} else {
		wanted = []string{"refs/heads/" + ref, "refs/tags/" + ref}
	}
	output, err := runGitPickerCommand(ctx, runner, "", remote, append([]string{"ls-remote", remote}, wanted...)...)
	if err != nil {
		return gitRefTarget{}, fmt.Errorf("resolve Git ref %q: %w", ref, err)
	}
	return pickGitRef(output, ref, wanted)
}

// pickGitRef takes the first wanted ref the remote advertised, preferring a
// peeled tag over the annotated tag object.
func pickGitRef(output, ref string, wanted []string) (gitRefTarget, error) {
	advertised := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		if line == "" {
			continue
		}
		hash, name, ok := strings.Cut(line, "\t")
		if !ok || !validCommitSHA(hash) {
			return gitRefTarget{}, fmt.Errorf("invalid Git remote ref line %q", line)
		}
		advertised[name] = hash
	}
	for _, name := range wanted {
		if hash, ok := advertised[name+"^{}"]; ok {
			return gitRefTarget{SHA: hash, Ref: name}, nil
		}
		if hash, ok := advertised[name]; ok {
			return gitRefTarget{SHA: hash, Ref: name}, nil
		}
	}
	if partialSHA.MatchString(ref) {
		return gitRefTarget{}, fmt.Errorf("%q is not a branch or tag; pass the full 40-character commit SHA", ref)
	}
	return gitRefTarget{}, fmt.Errorf("remote advertises none of %s", strings.Join(wanted, ", "))
}

// gitRefSource is the Git source a candidate is pinned from: the module origin
// for Go, the declared spec for a Git sourced Node dependency, or the published
// repository metadata for a registry Node dependency.
func gitRefSource(ctx context.Context, runner CommandRunner, candidate UpdateCandidate) (gitspec.Spec, error) {
	switch {
	case candidate.Manager == ManagerGo:
		remote, err := goModuleGitRemote(ctx, runner, candidate)
		return gitspec.Spec{Remote: remote}, err
	case candidate.git != nil:
		return *candidate.git, nil
	default:
		return npmPackageRepository(ctx, runner, candidate)
	}
}

func npmPackageRepository(ctx context.Context, runner CommandRunner, candidate UpdateCandidate) (gitspec.Spec, error) {
	cmd := Command{Dir: candidate.Dir, Name: string(candidate.Manager), Args: []string{"view", candidate.packageName(), "repository", "--json"}}
	result, err := runner.Run(ctx, cmd)
	if err != nil {
		return gitspec.Spec{}, fmt.Errorf("%s", commandFailure(cmd, result, err))
	}
	var repository struct {
		URL       string `json:"url"`
		Directory string `json:"directory"`
	}
	stdout := []byte(strings.TrimSpace(result.Stdout))
	if err := json.Unmarshal(stdout, &repository); err != nil {
		if err := json.Unmarshal(stdout, &repository.URL); err != nil {
			return gitspec.Spec{}, fmt.Errorf("%s: read published repository: %w", candidate.packageName(), err)
		}
	}
	spec, err := gitspec.FromRepository(repository.URL, repository.Directory)
	if err != nil {
		return gitspec.Spec{}, fmt.Errorf("%s: %w", candidate.packageName(), err)
	}
	return spec, nil
}

// gitRefCandidateError reports why a candidate cannot be pinned to a Git ref.
func gitRefCandidateError(candidate UpdateCandidate) string {
	switch {
	case candidate.discoveryError != "":
		return candidate.discoveryError
	case candidate.Manager != ManagerGo && candidate.Manager != ManagerNPM && candidate.Manager != ManagerPNPM:
		return "Git refs support go, npm and pnpm dependencies"
	case candidate.alias != nil:
		return "an npm: alias cannot point at a Git source"
	default:
		return ""
	}
}

// applyGitRefUpdates pins every candidate to the commit opts.GitRef resolves
// to on the candidate's own repository.
func applyGitRefUpdates(ctx context.Context, candidates []UpdateCandidate, opts UpdateOptions) ([]UpdatePlan, error) {
	plansByKey := make(map[string]UpdatePlan, len(candidates))
	sources := map[string]gitspec.Spec{}
	remotes := map[string]bool{}
	for _, candidate := range candidates {
		if reason := gitRefCandidateError(candidate); reason != "" {
			plansByKey[candidate.key()] = failedUpdatePlan(candidate, reason)
			continue
		}
		if candidate.localNeedsSourceSwitch() {
			plansByKey[candidate.key()] = skippedUpdatePlan(candidate, localLinkSkipReason)
			continue
		}
		spec, err := gitRefSource(ctx, opts.Runner, candidate)
		if err == nil && candidate.Manager == ManagerNPM && spec.Path() != "" {
			err = fmt.Errorf("%s is published from %s inside its repository; npm cannot install a Git subdirectory", candidate.packageName(), spec.Path())
		}
		if err != nil {
			plansByKey[candidate.key()] = failedUpdatePlan(candidate, err.Error())
			continue
		}
		sources[candidate.key()] = spec
		remotes[spec.Remote] = true
	}
	if len(remotes) > 1 && gitRefPinsOneRepository(opts.GitRef) {
		names := make([]string, 0, len(remotes))
		for remote := range remotes {
			names = append(names, remote)
		}
		sort.Strings(names)
		return nil, fmt.Errorf("#%s names a single pull request or commit but the matched dependencies span %d repositories (%s); narrow the pattern", opts.GitRef, len(names), strings.Join(names, ", "))
	}

	targets := map[string]gitRefTarget{}
	var requests []updateRequest
	resolved := map[string]string{}
	for _, candidate := range candidates {
		spec, ok := sources[candidate.key()]
		if !ok {
			continue
		}
		target, ok := targets[spec.Remote]
		if !ok {
			var err error
			if target, err = resolveGitRef(ctx, opts.Runner, spec.Remote, opts.GitRef); err != nil {
				plansByKey[candidate.key()] = failedUpdatePlan(candidate, err.Error())
				continue
			}
			targets[spec.Remote] = target
		}
		version := target.SHA
		if candidate.Manager != ManagerGo {
			version = spec.Pin(target.SHA)
			candidate.git = &spec
		}
		request := updateRequest{Candidate: candidate, Version: version}
		if requestIsNoop(request) {
			plansByKey[candidate.key()] = skippedUpdatePlan(candidate, "already at selected version")
			continue
		}
		resolved[candidate.key()] = target.Ref
		requests = append(requests, request)
	}
	for key, plan := range applyUpdateRequests(ctx, includeCatalogConsumers(candidates, requests), opts) {
		plan.ResolvedRef = resolved[key]
		plansByKey[key] = plan
	}
	return orderedUpdatePlans(candidates, plansByKey), nil
}
