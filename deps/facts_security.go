package deps

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/flanksource/repomap/deps/security"
)

// factSecurity runs the read-only security check and projects every
// UpdatePlan x Alert into a FactSecurity tied to a scanned dependency.
func factSecurity(ctx context.Context, scanPath string, opts FactsOptions, deps []FactDependency, paths factPaths) ([]FactSecurity, error) {
	update := opts.Update
	update.Security, update.Check = true, true
	plans, err := Update(ctx, scanPath, update)
	if err != nil {
		return nil, err
	}
	var out []FactSecurity
	for _, plan := range plans {
		dep, err := planDependency(deps, plan)
		if err != nil {
			return nil, err
		}
		loc, err := securityLocation(dep, plan, paths)
		if err != nil {
			return nil, err
		}
		for _, fact := range planFacts(plan) {
			fact.DependencyID, fact.Indirect, fact.Location = dep.ID, dep.Indirect, *loc
			out = append(out, fact)
		}
	}
	return out, nil
}

// planFacts returns one fact per advisory, or a single advisory-less fact for
// plans that only carry image scan results or an error.
func planFacts(plan UpdatePlan) []FactSecurity {
	base := FactSecurity{
		CurrentVersion: plan.OldVersion, TargetVersion: plan.NewVersion,
		ImportChains: plan.ImportChains, Image: plan.ImageSecurity, Error: plan.Error,
	}
	if len(plan.Security) == 0 {
		if plan.ImageSecurity == nil && plan.Error == "" {
			return nil
		}
		return []FactSecurity{base}
	}
	facts := make([]FactSecurity, 0, len(plan.Security))
	for _, alert := range plan.Security {
		fact := base
		fact.GHSA, fact.CVE, fact.Summary, fact.URL = alert.Advisory.GHSA, alert.Advisory.CVE, alert.Advisory.Summary, alert.URL
		fact.Severity = firstNonEmpty(alert.Advisory.Severity, alert.Vulnerability.Severity)
		fact.VulnerableRange = vulnerableRange(alert)
		facts = append(facts, fact)
	}
	return facts
}

func vulnerableRange(alert security.Alert) string {
	if alert.Vulnerability.Range != "" {
		return alert.Vulnerability.Range
	}
	for _, v := range alert.Advisory.Vulnerabilities {
		if v.Package == alert.Dependency.Package {
			return v.Range
		}
	}
	return ""
}

// planDependency matches a plan to exactly one scanned dependency by manager and
// name, using the old version to break ties.
func planDependency(deps []FactDependency, plan UpdatePlan) (FactDependency, error) {
	var matches []FactDependency
	for _, dep := range deps {
		if dep.Manager == plan.Manager && dep.Name == plan.Name {
			matches = append(matches, dep)
		}
	}
	if len(matches) > 1 {
		var exact []FactDependency
		for _, dep := range matches {
			if dep.Version == plan.OldVersion {
				exact = append(exact, dep)
			}
		}
		matches = exact
	}
	if len(matches) != 1 {
		return FactDependency{}, fmt.Errorf("security plan %s %s@%s matches %d scanned dependencies, want 1 (transitive dependencies need a scan depth other than 1)", plan.Manager, plan.Name, plan.OldVersion, len(matches))
	}
	return matches[0], nil
}

// securityLocation is the dependency's own declaration, or for an undeclared
// npm/pnpm transitive the lockfile entry that pins it.
func securityLocation(dep FactDependency, plan UpdatePlan, paths factPaths) (*Location, error) {
	if dep.Location != nil {
		return dep.Location, nil
	}
	for _, lock := range lockfileCandidates(plan.File) {
		rel, err := paths.repoRelative(lock)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(lock)
		if err != nil {
			continue
		}
		if loc := lockEntryLocation(rel, data, dep); loc != nil {
			return loc, nil
		}
	}
	return nil, fmt.Errorf("security fact for %s has no declaration or lockfile location", dep.ID)
}

func lockfileCandidates(planFile string) []string {
	abs, err := filepath.Abs(planFile)
	if err != nil {
		return nil
	}
	dir := filepath.Dir(abs)
	return []string{abs, filepath.Join(dir, "package-lock.json"), filepath.Join(dir, "pnpm-lock.yaml")}
}

func lockEntryLocation(file string, data []byte, dep FactDependency) *Location {
	switch dep.Manager {
	case ManagerNPM:
		loc, err := textLocation(file, data, `"node_modules/`+dep.Name+`"`)
		if err == nil {
			return loc
		}
	case ManagerPNPM:
		entry := regexp.MustCompile(`(?m)^\s+['"]?/?(` + regexp.QuoteMeta(dep.Name+"@"+dep.Version) + `)[^:\n]*:`)
		if m := entry.FindSubmatchIndex(data); m != nil {
			return spanLocation(file, data, m[2], m[3])
		}
	}
	return nil
}
