package deps

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/flanksource/repomap/deps/security"
)

func goImportChains(ctx context.Context, candidate UpdateCandidate, runner CommandRunner) ([][]string, error) {
	command := Command{Dir: candidate.Dir, Name: "go", Args: []string{"mod", "why", "-m", candidate.Name}, Env: []string{"GOFLAGS=-mod=readonly", "GOWORK=off"}}
	result, err := runner.Run(ctx, command)
	if err != nil {
		return nil, fmt.Errorf("import chain for %s: %s", candidate.Name, commandFailure(command, result, err))
	}
	var chain []string
	for _, line := range strings.Split(result.Stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "(") {
			return nil, nil
		}
		chain = append(chain, line)
	}
	if len(chain) == 0 {
		return nil, fmt.Errorf("go mod why returned no explanation for %s", candidate.Name)
	}
	return [][]string{chain}, nil
}

type nodeChainOptions struct {
	Root           *Node
	File, Name     string
	Alerts         []security.Alert
	TransitiveOnly bool
	Importers      []string
}

func nodeImportChains(opts nodeChainOptions) ([][]string, error) {
	root := opts.Root
	var err error
	if root == nil {
		if filepath.Base(opts.File) == "pnpm-lock.yaml" {
			root, err = parsePNPMLock(opts.File)
		} else {
			root, err = parsePackageLock(opts.File)
		}
	}
	if err != nil {
		return nil, err
	}
	var chains [][]string
	seen := map[string]bool{}
	var chainErr error
	var visit func(*Node, []string, string, int)
	visit = func(node *Node, path []string, importer string, packageDepth int) {
		if chainErr != nil {
			return
		}
		if node.Circular {
			return
		}
		if message := node.prop("lock_error"); message != "" {
			chainErr = fmt.Errorf("%s: %s", opts.File, message)
			return
		}
		if node.Source == "workspace" {
			importer = node.Path
			packageDepth = 0
		}
		if node.Source == "importer" {
			importer = node.Name
			packageDepth = 0
		}
		label := node.Name
		if node.Version != "" {
			label += "@" + node.Version
		}
		path = append(append([]string{}, path...), label)
		packageName := node.Name
		if node.PackageName != "" {
			packageName = node.PackageName
		}
		if packageName == opts.Name && packageDepth > 0 && (!opts.TransitiveOnly || packageDepth > 1) && nodeChainImporterMatches(importer, opts.Importers) {
			affected := len(opts.Alerts) == 0
			for _, alert := range opts.Alerts {
				matches, err := alert.Affected(node.Version)
				if err != nil {
					chainErr = err
					return
				}
				affected = affected || matches
			}
			key := strings.Join(path, "\x00")
			if affected && !seen[key] {
				chains = append(chains, path)
				seen[key] = true
			}
		}
		for _, child := range node.Children {
			visit(child, path, importer, packageDepth+1)
		}
	}
	visit(root, nil, ".", 0)
	return chains, chainErr
}

func nodeChainImporterMatches(importer string, selected []string) bool {
	if len(selected) == 0 {
		return true
	}
	for _, path := range selected {
		if path == importer || strings.HasPrefix(importer, path+"/") {
			return true
		}
	}
	return false
}

func attachSecurityChains(ctx context.Context, candidates []UpdateCandidate, reports []UpdatePlan, opts UpdateOptions) error {
	for i, candidate := range candidates {
		if !candidate.Indirect {
			continue
		}
		chains, err := goImportChains(ctx, candidate, opts.Runner)
		if err != nil {
			candidates[i].discoveryError = err.Error()
			continue
		}
		candidates[i].ImportChains = chains
	}
	for i, report := range reports {
		if len(report.ImportChains) > 0 {
			continue
		}
		if !strings.HasPrefix(report.Skipped, "manual remediation") {
			continue
		}
		var chains [][]string
		var err error
		switch report.Manager {
		case ManagerGo:
			chains, err = goImportChains(ctx, UpdateCandidate{Dir: filepath.Dir(report.File), Name: report.Name}, opts.Runner)
		case ManagerNPM, ManagerPNPM:
			base := filepath.Base(report.File)
			if base == "pnpm-lock.yaml" || base == "package-lock.json" || base == "npm-shrinkwrap.json" {
				chains, err = nodeImportChains(nodeChainOptions{File: report.File, Name: report.Name, Alerts: report.Security})
			}
		}
		if err != nil {
			reports[i].Error = fmt.Sprintf("%s: %v", report.File, err)
			continue
		}
		reports[i].ImportChains = chains
		if len(chains) == 0 {
			reports[i].Skipped += "; no import chain found in the local graph"
		}
	}
	return nil
}

func importChainText(chains [][]string) string {
	var paths []string
	for _, chain := range chains {
		paths = append(paths, strings.Join(chain, " → "))
	}
	return strings.Join(paths, "\n")
}
