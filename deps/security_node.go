package deps

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/flanksource/repomap/deps/security"
)

type securityNodeGraph struct {
	Root *Node
	Err  error
}

func nodeTransitiveFinding(input securityMatch, alert security.Alert, manifest string) (*UpdatePlan, error) {
	if alert.Dependency.Package.Ecosystem != "npm" || !input.AllManagers && !securityManagerSelected(ManagerNPM, input.Options.Managers) {
		return nil, nil
	}
	candidate := UpdateCandidate{Manager: ManagerNPM, Name: alert.Dependency.Package.Name, File: cwdRelativePath(manifest), Dir: filepath.Dir(manifest), Security: []security.Alert{alert}}
	matched := candidate.matches(splitUpdatePatterns(input.Options.Filters))
	for _, consumer := range input.Candidates {
		if candidateAlertManifest(consumer, manifest) && consumer.matches(splitUpdatePatterns(input.Options.Filters)) {
			matched = true
		}
	}
	if !matched {
		return nil, nil
	}
	lock, err := nodeAlertLockfile(manifest, input.Candidates)
	if err != nil {
		return nil, err
	}
	if lock == "" {
		return nil, nil
	}
	importers, err := nodeAlertImporters(input, lock)
	if err != nil {
		return nil, err
	}
	if filepath.Base(lock) == "pnpm-lock.yaml" {
		candidate.Manager = ManagerPNPM
	}
	graph, ok := input.Graphs[lock]
	if !ok {
		if filepath.Base(lock) == "pnpm-lock.yaml" {
			graph.Root, graph.Err = parsePNPMLock(lock)
		} else {
			graph.Root, graph.Err = parsePackageLock(lock)
		}
		if input.Graphs != nil {
			input.Graphs[lock] = graph
		}
	}
	if graph.Err != nil {
		return nil, graph.Err
	}
	chains, err := nodeImportChains(nodeChainOptions{Root: graph.Root, File: lock, Name: candidate.Name, Alerts: candidate.Security, TransitiveOnly: true, Importers: importers})
	if err != nil {
		return nil, err
	}
	if len(chains) == 0 {
		for _, consumer := range input.Candidates {
			if consumer.packageName() == candidate.Name && candidateAlertManifest(consumer, manifest) {
				return nil, nil
			}
		}
		plan := skippedUpdatePlan(candidate, "not affected in the local dependency graph")
		return &plan, nil
	}
	plan := skippedUpdatePlan(candidate, "manual remediation required: update the parent dependency")
	plan.ImportChains = chains
	return &plan, nil
}

func nodeAlertLockfile(manifest string, candidates []UpdateCandidate) (string, error) {
	base := filepath.Base(manifest)
	if base == "pnpm-lock.yaml" || base == "package-lock.json" || base == "npm-shrinkwrap.json" {
		return manifest, nil
	}
	if base != "package.json" {
		return "", nil
	}
	root := filepath.Dir(manifest)
	names := []string{"npm-shrinkwrap.json", "package-lock.json"}
	for _, candidate := range candidates {
		if candidateAlertManifest(candidate, manifest) {
			if candidate.workspace != nil {
				root = candidate.workspace.Root
				names = []string{"pnpm-lock.yaml"}
			} else if candidate.npmWorkspace != nil {
				root = candidate.npmWorkspace.Root
			}
			break
		}
	}
	for _, name := range names {
		file := filepath.Join(root, name)
		if _, err := os.Stat(file); err == nil {
			return file, nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
	}
	return "", nil
}

func nodeAlertImporters(input securityMatch, lock string) ([]string, error) {
	root, err := filepath.EvalSymlinks(filepath.Dir(lock))
	if err != nil {
		return nil, err
	}
	var importers []string
	for _, scope := range append([]string{input.Path}, input.Paths...) {
		if withinPath(scope, root) {
			return nil, nil
		}
		if !withinPath(root, scope) {
			continue
		}
		dir, err := filepath.EvalSymlinks(scope)
		if err != nil {
			return nil, err
		}
		if info, err := os.Stat(dir); err != nil {
			return nil, err
		} else if !info.IsDir() {
			dir = filepath.Dir(dir)
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			return nil, err
		}
		importers = append(importers, filepath.ToSlash(rel))
	}
	if len(importers) == 0 {
		return nil, fmt.Errorf("cannot determine selected importers for %s", lock)
	}
	return importers, nil
}
