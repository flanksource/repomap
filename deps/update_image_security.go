package deps

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/flanksource/clicky/task"
	fc "github.com/flanksource/commons/context"
	"github.com/flanksource/repomap/deps/security"
)

var imageReleaseTag = regexp.MustCompile(`^v?[0-9]+\.[0-9]+(?:\.[0-9]+)?(?:-[A-Za-z0-9_.-]+)?$`)

func imageSecurityVersion(current string, versions []string) string {
	parsed, err := semver.NewVersion(current)
	if err != nil {
		return ""
	}
	suffix := parsed.Prerelease()
	var best string
	var bestVersion *semver.Version
	for _, version := range versions {
		if !imageReleaseTag.MatchString(version) {
			continue
		}
		candidate, err := semver.NewVersion(version)
		if err != nil || candidate.Prerelease() != suffix {
			continue
		}
		if candidate.GreaterThan(parsed) && (bestVersion == nil || candidate.GreaterThan(bestVersion)) {
			best, bestVersion = version, candidate
		}
	}
	return best
}

func imageSecuritySummary(change *security.ImageChange) string {
	if change.After.Reference == "" {
		return fmt.Sprintf("%d image vulnerabilities", len(change.Before.Vulnerabilities))
	}
	return fmt.Sprintf("%d fixed; %d remaining", change.Fixed, change.Remaining)
}

func resolveSecurityImage(ctx context.Context, candidate UpdateCandidate, version string, opts UpdateOptions) (UpdateCandidate, error) {
	if candidate.Target == nil || candidate.ImageSecurity == nil {
		return candidate, fmt.Errorf("missing image security metadata")
	}
	value, err := opts.ImageResolver.NewImageValue(ctx, *candidate.Target, version)
	if err != nil {
		return candidate, err
	}
	after, err := updateTask(ctx, "Scanning proposed image "+value, func(ctx fc.Context, _ *task.Task) (security.ImageReport, error) {
		return opts.ImageScanner.Scan(ctx, value)
	}).GetResult()
	if err != nil {
		return candidate, err
	}
	if !strings.Contains(after.DigestReference, "@sha256:") {
		return candidate, fmt.Errorf("image scanner returned no immutable digest")
	}
	change, err := security.CompareImages(candidate.ImageSecurity.Before, after)
	if err != nil {
		return candidate, err
	}
	candidate.ImageSecurity = &change
	return candidate, nil
}

func securityImageChoice(ctx context.Context, candidate UpdateCandidate, versions []string, opts UpdateOptions) (UpdateChoice, UpdatePlan) {
	version := opts.Version
	if version == "" {
		version = imageSecurityVersion(candidate.Current, versions)
	}
	if version == "" {
		if _, err := semver.NewVersion(candidate.Current); err != nil {
			return UpdateChoice{}, skippedUpdatePlan(candidate, "manual remediation required: floating or unversioned image reference; select an explicit published tag with --version")
		}
		return UpdateChoice{}, skippedUpdatePlan(candidate, "manual remediation required: no newer compatible image tag")
	}
	if !containsString(versions, version) {
		return UpdateChoice{}, failedUpdatePlan(candidate, "selected image version is not published")
	}
	resolved, err := resolveSecurityImage(ctx, candidate, version, opts)
	if err != nil {
		if errors.Is(err, security.ErrNoImageFix) {
			return UpdateChoice{}, skippedUpdatePlan(candidate, "manual remediation required: "+err.Error())
		}
		return UpdateChoice{}, failedUpdatePlan(candidate, err.Error())
	}
	return UpdateChoice{Candidate: resolved, Versions: []string{version}, LatestStable: version}, UpdatePlan{}
}
