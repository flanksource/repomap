package deps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/flanksource/clicky/task"
	fc "github.com/flanksource/commons/context"
	"github.com/flanksource/repomap"
	"github.com/flanksource/repomap/deps/security"
)

func updateSecurity(ctx context.Context, path string, opts UpdateOptions) ([]UpdatePlan, error) {
	return updateTask(ctx, "Security updates", func(ctx fc.Context, _ *task.Task) ([]UpdatePlan, error) {
		return executeSecurityUpdate(ctx, path, opts)
	}, task.WithSlots(0)).GetResult()
}

func executeSecurityUpdate(ctx context.Context, path string, opts UpdateOptions) ([]UpdatePlan, error) {
	if opts.Runner == nil {
		opts.Runner = ExecRunner{}
	}
	if opts.AlertSource == nil {
		opts.AlertSource = security.Client{}
	}
	if opts.ImageScanner == nil {
		opts.ImageScanner = &security.Trivy{Runner: opts.Runner}
	}
	allManagers := len(opts.Managers) == 0
	if allManagers {
		opts.Managers = []Manager{ManagerGo, ManagerNPM, ManagerPNPM, ManagerImage}
	}
	discoveryManagers := opts.Managers
	if allManagers {
		discoveryManagers = nil
	}
	candidates, err := updateTask(ctx, "Discovering security dependencies", func(_ fc.Context, _ *task.Task) ([]UpdateCandidate, error) {
		return DiscoverUpdateCandidates(path, discoveryManagers, DiscoverFilter{blockedGo: opts.blockedGo, IncludeIndirect: true, Recursive: opts.Recursive, Matcher: repomap.NewResourceMatcher(opts.Kind, opts.Namespace, opts.Name, opts.Selector), ImagePatterns: splitUpdatePatterns(opts.Image)})
	}).GetResult()
	if err != nil && !errors.Is(err, ErrNoDependencies) {
		var partial *UpdateError
		if !errors.As(err, &partial) {
			return nil, err
		}
	}
	var supported []UpdateCandidate
	for _, candidate := range candidates {
		if candidate.Manager == ManagerImage && !candidate.matches(splitUpdatePatterns(opts.Filters)) {
			continue
		}
		if candidate.Manager == ManagerGo || candidate.Manager == ManagerNPM || candidate.Manager == ManagerPNPM || candidate.Manager == ManagerImage {
			supported = append(supported, candidate)
		}
	}
	candidates = supported
	selected, reports, err := discoverSecurityUpdates(ctx, path, candidates, opts, allManagers)
	if err != nil {
		return nil, err
	}
	_, err = updateTask(ctx, "Explaining vulnerable dependencies", func(ctx fc.Context, _ *task.Task) (struct{}, error) {
		return struct{}{}, attachSecurityChains(ctx, selected, reports, opts)
	}).GetResult()
	if err != nil {
		return nil, err
	}
	if len(selected) == 0 {
		return finishUpdate(reports)
	}
	opts.Security, opts.Repository, opts.securityCandidates = false, "", selected
	opts.Filters = nil
	if opts.ImageResolver == nil {
		opts.ImageResolver = newDefaultImageResolver()
	}
	if opts.ImageScanner == nil {
		opts.ImageScanner = &security.Trivy{Runner: opts.Runner}
	}
	plans, updateErr := Update(ctx, path, opts)
	plans = append(plans, reports...)
	if updateErr != nil {
		var result *UpdateError
		if !errors.As(updateErr, &result) {
			return plans, updateErr
		}
	}
	return finishUpdate(plans)
}

type securityMatch struct {
	Graphs      map[string]securityNodeGraph
	Paths       []string
	AllManagers bool
	Root, Path  string
	Candidates  []UpdateCandidate
	Alerts      []security.Alert
	Options     UpdateOptions
}

func matchSecurityAlerts(ctx context.Context, input securityMatch) ([]UpdateCandidate, []UpdatePlan, error) {
	byKey := map[string]UpdateCandidate{}
	var reports []UpdatePlan
	for _, alert := range input.Alerts {
		if alert.State != "open" || alert.Advisory.Withdrawn != nil {
			continue
		}
		manifest, err := alertManifest(input.Root, alert.Dependency.Manifest)
		if err != nil {
			return nil, nil, err
		}
		if !securityPathMatches(input, manifest) && !hasAlertConsumer(input.Candidates, manifest) {
			continue
		}
		matched := false
		if _, err := os.Stat(manifest); os.IsNotExist(err) {
			c := UpdateCandidate{Manager: Manager(alert.Dependency.Package.Ecosystem), Name: alert.Dependency.Package.Name, File: cwdRelativePath(manifest), Security: []security.Alert{alert}}
			reports = append(reports, skippedUpdatePlan(c, "manifest absent locally"))
			continue
		} else if err != nil {
			return nil, nil, err
		}
		for _, candidate := range input.Candidates {
			if !candidate.matches(splitUpdatePatterns(input.Options.Filters)) {
				continue
			}
			if candidate.packageName() != alert.Dependency.Package.Name || !candidateAlertManifest(candidate, manifest) {
				continue
			}
			if candidate.Manager == ManagerGo && alert.Dependency.Package.Ecosystem != "go" || candidate.Manager != ManagerGo && alert.Dependency.Package.Ecosystem != "npm" {
				continue
			}
			matched = true
			candidate.Security = []security.Alert{alert}
			version, err := securityCurrentVersion(ctx, candidate, input.Options.Runner)
			if err != nil {
				reports = append(reports, failedUpdatePlan(candidate, err.Error()))
				continue
			}
			affected, err := alert.Affected(version)
			if err != nil {
				return nil, nil, err
			}
			if !affected {
				reports = append(reports, skippedUpdatePlan(candidate, "already fixed locally"))
				continue
			}
			candidate.Current = version
			if previous, ok := byKey[candidate.key()]; ok {
				candidate.Security = append(previous.Security, alert)
			}
			byKey[candidate.key()] = candidate
		}
		transitive, err := nodeTransitiveFinding(input, alert, manifest)
		if err != nil {
			return nil, nil, err
		}
		if transitive != nil {
			reports = append(reports, *transitive)
			matched = true
		}
		if !matched {
			candidate := UpdateCandidate{Manager: Manager(alert.Dependency.Package.Ecosystem), Name: alert.Dependency.Package.Name, File: cwdRelativePath(manifest), Dir: filepath.Dir(manifest), Security: []security.Alert{alert}}
			if candidate.matches(splitUpdatePatterns(input.Options.Filters)) && (input.AllManagers || securityManagerSelected(candidate.Manager, input.Options.Managers)) {
				reports = append(reports, skippedUpdatePlan(candidate, "manual remediation required: transitive, replaced, unsupported, or absent locally"))
			}
		}
	}
	var selected []UpdateCandidate
	for _, candidate := range input.Candidates {
		if matched, ok := byKey[candidate.key()]; ok {
			matched.Security = nil
			for _, alert := range input.Alerts {
				manifest, err := alertManifest(input.Root, alert.Dependency.Manifest)
				if err != nil {
					return nil, nil, err
				}
				if alert.State == "open" && alert.Advisory.Withdrawn == nil && alert.Dependency.Package.Name == candidate.packageName() && candidateAlertManifest(candidate, manifest) {
					matched.Security = append(matched.Security, alert)
				}
			}
			selected = append(selected, matched)
		}
	}
	return selected, reports, nil
}

func securityPathMatches(input securityMatch, manifest string) bool {
	if withinPath(input.Path, manifest) {
		return true
	}
	for _, path := range input.Paths {
		if withinPath(path, manifest) {
			return true
		}
	}
	return false
}

func hasAlertConsumer(candidates []UpdateCandidate, manifest string) bool {
	for _, candidate := range candidates {
		if candidateAlertManifest(candidate, manifest) {
			return true
		}
	}
	return false
}

func securityManagerSelected(manager Manager, managers []Manager) bool {
	for _, selected := range managers {
		if manager == selected || manager == ManagerNPM && selected == ManagerPNPM {
			return true
		}
	}
	return false
}

func alertManifest(root, manifest string) (string, error) {
	if manifest == "" || filepath.IsAbs(manifest) {
		return "", fmt.Errorf("invalid alert manifest %q", manifest)
	}
	full := filepath.Join(root, filepath.FromSlash(manifest))
	if !withinPath(root, full) {
		return "", fmt.Errorf("alert manifest escapes checkout: %q", manifest)
	}
	return full, nil
}

func withinPath(parent, child string) bool {
	a, err := filepath.Abs(parent)
	if err != nil {
		return false
	}
	if physical, err := filepath.EvalSymlinks(a); err == nil {
		a = physical
	}
	b, err := filepath.Abs(child)
	if err != nil {
		return false
	}
	if physical, err := filepath.EvalSymlinks(b); err == nil {
		b = physical
	}
	rel, err := filepath.Rel(a, b)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func candidateAlertManifest(candidate UpdateCandidate, manifest string) bool {
	file, err := filepath.EvalSymlinks(candidate.File)
	if err != nil {
		return false
	}
	if sameSecurityPath(file, manifest) {
		return true
	}
	if filepath.Base(manifest) == "pnpm-lock.yaml" && candidate.workspace != nil {
		return sameSecurityPath(filepath.Dir(manifest), candidate.workspace.Root)
	}
	if candidate.npmWorkspace != nil && (filepath.Base(manifest) == "package-lock.json" || filepath.Base(manifest) == "npm-shrinkwrap.json") {
		return sameSecurityPath(filepath.Dir(manifest), candidate.npmWorkspace.Root)
	}
	return sameSecurityPath(filepath.Dir(manifest), candidate.Dir) && (filepath.Base(manifest) == "package-lock.json" || filepath.Base(manifest) == "npm-shrinkwrap.json" || filepath.Base(manifest) == "pnpm-lock.yaml")
}

func sameSecurityPath(left, right string) bool {
	var err error
	left, err = filepath.Abs(left)
	if err != nil {
		return false
	}
	right, err = filepath.Abs(right)
	if err != nil {
		return false
	}
	a, err := filepath.EvalSymlinks(left)
	if err != nil {
		return false
	}
	b, err := filepath.EvalSymlinks(right)
	return err == nil && a == b
}

func securitySummary(alerts []security.Alert) string {
	var labels []string
	seen := map[string]bool{}
	for _, alert := range alerts {
		label := alert.Advisory.Severity + " " + alert.Advisory.GHSA
		if !seen[label] {
			labels = append(labels, label)
			seen[label] = true
		}
	}
	return strings.Join(labels, ", ")
}

func securityVersions(candidate UpdateCandidate, versions []string) ([]string, error) {
	var safe []string
	for _, version := range versions {
		if isPrerelease(version) {
			continue
		}
		if err := security.Validate(version, candidate.Security); err == nil {
			safe = append(safe, version)
		}
	}
	return safe, nil
}

func verifySecurityUpdates(ctx context.Context, requests []updateRequest, plans []UpdatePlan, opts UpdateOptions) {
	if opts.DryRun {
		return
	}
	for i, request := range requests {
		if len(request.Candidate.Security) == 0 || !plans[i].Written || plans[i].Error != "" {
			continue
		}
		version, err := securityCurrentVersion(ctx, request.Candidate, opts.Runner)
		if err == nil {
			err = security.Validate(version, request.Candidate.Security)
		}
		if err != nil {
			plans[i].Error = fmt.Sprintf("verify security update: %v", err)
		}
	}
}
