package deps

import (
	"context"
	"fmt"
	"golang.org/x/mod/module"

	"github.com/Masterminds/semver/v3"
	"github.com/flanksource/repomap/deps/security"
)

// applyExplicitVersionUpdates applies opts.Version to every candidate. For
// image/helm targets it first validates the version is published; package-manager
// updates pass the version straight to the manager, which validates it.
func applyExplicitVersionUpdates(ctx context.Context, candidates []UpdateCandidate, opts UpdateOptions) []UpdatePlan {
	plansByKey := make(map[string]UpdatePlan, len(candidates))
	var requests []updateRequest
	for _, candidate := range candidates {
		if candidate.ImageSecurity != nil {
			resolved, err := resolveSecurityImage(ctx, candidate, opts.Version, opts)
			if err != nil {
				plansByKey[candidate.key()] = failedUpdatePlan(candidate, err.Error())
				continue
			}
			candidate = resolved
		}
		if candidate.localNeedsSourceSwitch() && opts.Source != UpdateSourceRemote {
			plansByKey[candidate.key()] = skippedUpdatePlan(candidate, localLinkSkipReason)
			continue
		}
		if skipped, ok := explicitVersionSkip(ctx, candidate, opts); ok {
			plansByKey[candidate.key()] = skipped
			continue
		}
		requests = append(requests, updateRequest{Candidate: candidate, Version: opts.Version, Source: opts.Source})
	}
	for key, plan := range applyUpdateRequests(ctx, requests, opts) {
		plansByKey[key] = plan
	}
	return orderedUpdatePlans(candidates, plansByKey)
}

// explicitVersionSkip reports the plan for a candidate --version cannot be
// applied to. Image and Helm targets are validated against their published
// versions here; package managers validate the version themselves.
func explicitVersionSkip(ctx context.Context, candidate UpdateCandidate, opts UpdateOptions) (UpdatePlan, bool) {
	if candidate.git != nil {
		return failedUpdatePlan(candidate, "Git sourced dependency requires the interactive v picker for SHA selection"), true
	}
	if candidate.discoveryError != "" {
		return failedUpdatePlan(candidate, candidate.discoveryError), true
	}
	if candidate.Target != nil && candidate.Target.UnresolvedReason != "" {
		return skippedUpdatePlan(candidate, "not scanned: "+candidate.Target.UnresolvedReason), true
	}
	if len(candidate.Security) > 0 {
		if candidate.Manager == ManagerGo && module.IsPseudoVersion(opts.Version) {
			if err := validateSecurityGoVersion(ctx, candidate, opts); err != nil {
				return failedUpdatePlan(candidate, err.Error()), true
			}
			return UpdatePlan{}, false
		}
		if err := security.Validate(opts.Version, candidate.Security); err != nil {
			return failedUpdatePlan(candidate, err.Error()), true
		}
		available, err := AvailableDependencyVersions(ctx, opts.Runner, candidate)
		if err != nil {
			return failedUpdatePlan(candidate, err.Error()), true
		}
		if !containsString(available, opts.Version) {
			return failedUpdatePlan(candidate, fmt.Sprintf("version %q is not published", opts.Version)), true
		}
	}
	if candidate.actionSkip != "" {
		return skippedUpdatePlan(candidate, candidate.actionSkip), true
	}
	if requestIsNoop(updateRequest{Candidate: candidate, Version: opts.Version, Source: opts.Source}) {
		return skippedUpdatePlan(candidate, "already at selected version"), true
	}
	if candidate.Manager == ManagerActions {
		if !candidate.action.Pinned {
			if _, err := semver.NewVersion(candidate.action.Ref); err != nil {
				return skippedUpdatePlan(candidate, fmt.Sprintf("reference %q is not a version tag", candidate.action.Ref)), true
			}
		}
		tags, err := opts.actionResolver.Load(ctx, candidate.action.Repository)
		if err != nil {
			return failedUpdatePlan(candidate, err.Error()), true
		}
		if _, err = tags.Resolve(opts.Version); err != nil {
			return failedUpdatePlan(candidate, err.Error()), true
		}
		if candidate.action.Pinned && candidate.action.VersionComment != "" {
			if _, err = tags.CurrentVersion(candidate.action.Ref, candidate.action.VersionComment); err != nil {
				return failedUpdatePlan(candidate, err.Error()), true
			}
		}
		return UpdatePlan{}, false
	}
	if candidate.Manager != ManagerImage && candidate.Manager != ManagerHelm {
		return UpdatePlan{}, false
	}
	available, _, _, err := availableImageTargetVersions(ctx, opts.ImageResolver, candidate)
	if err != nil {
		return failedUpdatePlan(candidate, err.Error()), true
	}
	if !containsString(available, opts.Version) {
		return failedUpdatePlan(candidate, fmt.Sprintf("version %q is not available", opts.Version)), true
	}
	return UpdatePlan{}, false
}

// applyLatestUpdates fills plansByKey with the highest-stable update for each
// candidate that has one, recording "already up to date" for the rest. Candidates
// whose version lookup already failed (a skipped plan exists) are left untouched.
func applyLatestUpdates(ctx context.Context, candidates []UpdateCandidate, choices []UpdateChoice, plansByKey map[string]UpdatePlan, opts UpdateOptions) {
	choiceByKey := make(map[string]UpdateChoice, len(choices))
	for _, choice := range choices {
		choiceByKey[choice.Candidate.key()] = choice
	}
	var requests []updateRequest
	for _, candidate := range candidates {
		key := candidate.key()
		if _, done := plansByKey[key]; done {
			continue
		}
		choice, ok := choiceByKey[key]
		if !ok {
			plansByKey[key] = skippedUpdatePlan(candidate, "already up to date")
			continue
		}
		if candidate.localNeedsSourceSwitch() && opts.Source != UpdateSourceRemote {
			plansByKey[key] = skippedUpdatePlan(candidate, localLinkSkipReason)
			continue
		}
		version := choice.LatestStable
		// Switching a Go module off its checkout keeps the require pin unless
		// --latest also asked for a newer release.
		if opts.Source == UpdateSourceRemote && candidate.Manager == ManagerGo && (!opts.Latest || version == "") {
			version = candidate.Current
		}
		if version == "" && choice.UpToDate {
			plansByKey[key] = skippedUpdatePlan(candidate, "already up to date")
			continue
		}
		if version == "" {
			plansByKey[key] = skippedUpdatePlan(candidate, "no stable version available")
			continue
		}
		requests = append(requests, updateRequest{Candidate: choice.Candidate, Version: version, Source: opts.Source})
	}
	requests, failed := raiseGoLatestToRequirements(ctx, requests, opts)
	for key, plan := range failed {
		plansByKey[key] = plan
	}
	for key, plan := range applyUpdateRequests(ctx, requests, opts) {
		plansByKey[key] = plan
	}
}

func containsString(values []string, target string) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}
