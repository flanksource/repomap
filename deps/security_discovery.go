package deps

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/flanksource/clicky"
	"github.com/flanksource/clicky/task"
	fc "github.com/flanksource/commons/context"
	"github.com/flanksource/repomap/deps/security"
)

type securityCheckout struct {
	root       string
	paths      []string
	candidates []UpdateCandidate
}

func discoverSecurityUpdates(ctx context.Context, path string, candidates []UpdateCandidate, opts UpdateOptions, all bool) ([]UpdateCandidate, []UpdatePlan, error) {
	if opts.ImageScanner == nil {
		opts.ImageScanner = &security.Trivy{Runner: opts.Runner}
	}
	var selected []UpdateCandidate
	var reports []UpdatePlan
	var packages []UpdateCandidate
	var images []UpdateCandidate
	for _, candidate := range candidates {
		if candidate.discoveryError != "" {
			reports = append(reports, failedUpdatePlan(candidate, candidate.discoveryError))
			continue
		}
		if candidate.Target != nil && candidate.Target.UnresolvedReason != "" {
			reports = append(reports, skippedUpdatePlan(candidate, "not scanned: "+candidate.Target.UnresolvedReason))
			continue
		}
		if candidate.Manager != ManagerImage {
			packages = append(packages, candidate)
			continue
		}
		images = append(images, candidate)
	}
	if len(packages) == 0 && (len(candidates) > 0 || len(packageUpdateManagers(opts.Managers)) == 0) {
		updates, notes, err := discoverImageSecurityUpdates(ctx, images, opts)
		return updates, append(reports, notes...), err
	}
	checkoutResult, err := updateTask(ctx, "Identifying security repositories", func(ctx fc.Context, _ *task.Task) (securityCheckoutResult, error) {
		checkouts, notes, err := independentSecurityCheckouts(ctx, path, packages, opts)
		return securityCheckoutResult{checkouts, notes}, err
	}).GetResult()
	reports = append(reports, checkoutResult.Reports...)
	if err != nil {
		return nil, reports, err
	}
	imagesTask := imageSecurityTask(ctx, images, opts)
	checkouts := checkoutResult.Checkouts
	var group task.TypedGroup[[]security.Alert]
	cache := map[string]task.TypedTask[[]security.Alert]{}
	checkoutRepos := map[string]string{}
	for _, checkout := range checkouts {
		repo := opts.Repository
		if repo == "" {
			result, err := opts.Runner.Run(ctx, Command{Dir: checkout.root, Name: "git", Args: []string{"remote", "get-url", "origin"}})
			if err != nil {
				for _, c := range checkout.candidates {
					reports = append(reports, failedUpdatePlan(c, fmt.Sprintf("GitHub origin for %s: %v; use --repo", checkout.root, err)))
				}
				continue
			}
			repo = strings.TrimSpace(result.Stdout)
		}
		repo, err = security.Repository(repo)
		if err != nil {
			for _, c := range checkout.candidates {
				reports = append(reports, failedUpdatePlan(c, err.Error()))
			}
			continue
		}
		checkoutRepos[checkout.root] = repo
		if _, ok := cache[repo]; !ok {
			if len(cache) == 0 {
				group = clicky.StartGroup[[]security.Alert]("Fetching Dependabot alerts", task.WithConcurrency(updateResolveConcurrency))
			}
			repo := repo
			cache[repo] = group.Add(repo, func(ctx fc.Context, _ *task.Task) ([]security.Alert, error) {
				return opts.AlertSource.Alerts(ctx, repo)
			}, task.WithContext(ctx), task.WithCancellationDrain(), task.WithRetryConfig(task.RetryConfig{MaxRetries: 0}))
		}
	}
	var matching task.TypedGroup[securityDiscoveryResult]
	var handles []task.TypedTask[securityDiscoveryResult]
	var owners []securityCheckout
	for _, checkout := range checkouts {
		repo, ok := checkoutRepos[checkout.root]
		if !ok {
			continue
		}
		alerts, err := cache[repo].GetResult()
		if err != nil {
			for _, c := range checkout.candidates {
				reports = append(reports, failedUpdatePlan(c, err.Error()))
			}
			continue
		}
		if len(handles) == 0 {
			matching = clicky.StartGroup[securityDiscoveryResult]("Matching security alerts", task.WithConcurrency(updateResolveConcurrency))
		}
		checkout := checkout
		handles = append(handles, matching.Add("Matching alerts in "+checkout.root, func(ctx fc.Context, _ *task.Task) (securityDiscoveryResult, error) {
			matches, notes := matchCheckoutAlerts(ctx, securityMatch{Root: checkout.root, Path: checkout.paths[0], Paths: checkout.paths, Candidates: checkout.candidates, Alerts: alerts, Options: opts, AllManagers: all})
			return securityDiscoveryResult{matches, notes}, nil
		}, task.WithContext(ctx), task.WithCancellationDrain(), task.WithRetryConfig(task.RetryConfig{MaxRetries: 0})))
		owners = append(owners, checkout)
	}
	for i, handle := range handles {
		result, err := handle.GetResult()
		if err != nil {
			for _, c := range owners[i].candidates {
				reports = append(reports, failedUpdatePlan(c, err.Error()))
			}
			continue
		}
		selected = append(selected, result.Candidates...)
		reports = append(reports, result.Reports...)
	}
	imageResult, err := imagesTask.GetResult()
	return append(selected, imageResult.Candidates...), append(reports, imageResult.Reports...), err
}

func matchCheckoutAlerts(ctx context.Context, input securityMatch) ([]UpdateCandidate, []UpdatePlan) {
	input.Graphs = map[string]securityNodeGraph{}
	var selected []UpdateCandidate
	var reports []UpdatePlan
	byKey := map[string]int{}
	for _, alert := range input.Alerts {
		one := input
		one.Alerts = []security.Alert{alert}
		matches, notes, err := matchSecurityAlerts(ctx, one)
		reports = append(reports, notes...)
		if err != nil {
			c := UpdateCandidate{Manager: Manager(alert.Dependency.Package.Ecosystem), Name: alert.Dependency.Package.Name, File: alert.Dependency.Manifest, Security: []security.Alert{alert}}
			reports = append(reports, failedUpdatePlan(c, err.Error()))
			continue
		}
		for _, c := range matches {
			if i, ok := byKey[c.key()]; ok {
				selected[i].Security = append(selected[i].Security, c.Security...)
			} else {
				byKey[c.key()] = len(selected)
				selected = append(selected, c)
			}
		}
	}
	return selected, reports
}

func independentSecurityCheckouts(ctx context.Context, path string, candidates []UpdateCandidate, opts UpdateOptions) ([]securityCheckout, []UpdatePlan, error) {
	byDir := map[string][]UpdateCandidate{}
	for _, c := range candidates {
		byDir[c.Dir] = append(byDir[c.Dir], c)
	}
	if len(byDir) == 0 {
		byDir[path] = nil
	}
	byRoot := map[string]*securityCheckout{}
	var reports []UpdatePlan
	for dir, group := range byDir {
		checkouts, err := securityCheckouts(ctx, dir, group, opts)
		if err != nil {
			if len(group) == 0 {
				group = []UpdateCandidate{{Manager: ManagerGo, Name: "security alerts", File: path}}
			}
			for _, c := range group {
				reports = append(reports, failedUpdatePlan(c, err.Error()))
			}
			continue
		}
		for _, checkout := range checkouts {
			if byRoot[checkout.root] == nil {
				byRoot[checkout.root] = &securityCheckout{root: checkout.root}
			}
			owner := byRoot[checkout.root]
			owner.paths = append(owner.paths, checkout.paths...)
			owner.candidates = append(owner.candidates, checkout.candidates...)
			if withinPath(owner.root, path) {
				owner.paths = append(owner.paths, path)
			}
		}
	}
	if opts.Repository != "" && len(byRoot) > 1 {
		return nil, reports, fmt.Errorf("--repo cannot override multiple recursive GitHub repositories")
	}
	var roots []string
	for root := range byRoot {
		roots = append(roots, root)
	}
	sort.Strings(roots)
	var result []securityCheckout
	for _, root := range roots {
		result = append(result, *byRoot[root])
	}
	return result, reports, nil
}

func discoverImageSecurityUpdates(ctx context.Context, candidates []UpdateCandidate, opts UpdateOptions) ([]UpdateCandidate, []UpdatePlan, error) {
	if len(candidates) == 0 {
		return nil, nil, nil
	}
	var selected []UpdateCandidate
	var reports []UpdatePlan
	group := clicky.StartGroup[security.ImageReport]("Scanning current images", task.WithConcurrency(1))
	cache := map[string]task.TypedTask[security.ImageReport]{}
	for _, candidate := range candidates {
		reference := candidate.Target.CurrentValue
		if _, ok := cache[reference]; !ok {
			cache[reference] = group.Add(reference, func(ctx fc.Context, _ *task.Task) (security.ImageReport, error) {
				return opts.ImageScanner.Scan(ctx, reference)
			}, task.WithContext(ctx), task.WithCancellationDrain(), task.WithRetryConfig(task.RetryConfig{MaxRetries: 0}))
		}
	}
	for _, candidate := range candidates {
		report, err := cache[candidate.Target.CurrentValue].GetResult()
		if err != nil {
			reports = append(reports, failedUpdatePlan(candidate, err.Error()))
			continue
		}
		candidate.ImageSecurity = &security.ImageChange{Before: report}
		if len(report.Vulnerabilities) == 0 {
			reports = append(reports, skippedUpdatePlan(candidate, "no image vulnerabilities found"))
		} else {
			selected = append(selected, candidate)
		}
	}
	return selected, reports, nil
}

func securityCheckouts(ctx context.Context, path string, candidates []UpdateCandidate, opts UpdateOptions) ([]securityCheckout, error) {
	var paths []string
	for _, candidate := range candidates {
		paths = append(paths, candidate.Dir)
	}
	if len(paths) == 0 {
		paths = []string{path}
	}
	byRoot := map[string]*securityCheckout{}
	for _, dir := range paths {
		if info, err := os.Stat(dir); err != nil {
			return nil, err
		} else if !info.IsDir() {
			dir = filepath.Dir(dir)
		}
		result, err := opts.Runner.Run(ctx, Command{Dir: dir, Name: "git", Args: []string{"rev-parse", "--show-toplevel"}})
		if err != nil {
			return nil, fmt.Errorf("security checkout %s: %w", dir, err)
		}
		root := strings.TrimSpace(result.Stdout)
		if root == "" {
			return nil, fmt.Errorf("security checkout %s has no Git root", dir)
		}
		if byRoot[root] == nil {
			byRoot[root] = &securityCheckout{root: root}
		}
		byRoot[root].paths = append(byRoot[root].paths, dir)
	}
	if opts.Repository != "" && len(byRoot) > 1 {
		return nil, fmt.Errorf("--repo cannot override multiple recursive GitHub repositories")
	}
	for root, checkout := range byRoot {
		if withinPath(root, path) {
			checkout.paths = append(checkout.paths, path)
		}
	}
	for _, candidate := range candidates {
		var owner *securityCheckout
		for root, checkout := range byRoot {
			file, err := filepath.EvalSymlinks(candidate.File)
			if err != nil {
				return nil, err
			}
			if withinPath(root, file) {
				if owner == nil || len(root) > len(owner.root) {
					owner = checkout
				}
			}
		}
		if owner == nil {
			return nil, fmt.Errorf("candidate %s has no owning checkout", candidate.File)
		}
		owner.candidates = append(owner.candidates, candidate)
	}
	var out []securityCheckout
	for _, checkout := range byRoot {
		out = append(out, *checkout)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].root < out[j].root })
	return out, nil
}
