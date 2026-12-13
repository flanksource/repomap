package deps

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
)

// factPaths rebases scan-relative slash paths onto the git repository root.
type factPaths struct {
	rootDir string
	// prefix is the scan base directory relative to rootDir ("" at the root).
	prefix string
}

func newFactPaths(rootDir, scanBase string) (factPaths, error) {
	rel, err := filepath.Rel(rootDir, scanBase)
	if err != nil || rel == ".." || len(rel) > 2 && rel[:3] == ".."+string(filepath.Separator) {
		return factPaths{}, fmt.Errorf("scan path %s is outside repository %s", scanBase, rootDir)
	}
	if rel == "." {
		rel = ""
	}
	return factPaths{rootDir: rootDir, prefix: filepath.ToSlash(rel)}, nil
}

func (p factPaths) file(scanRelative string) string { return path.Join(p.prefix, scanRelative) }

func (p factPaths) location(loc *Location) *Location {
	if loc == nil {
		return nil
	}
	out := *loc
	out.File = p.file(loc.File)
	return &out
}

// repoRelative converts an absolute path to a repository-relative slash path.
func (p factPaths) repoRelative(abs string) (string, error) {
	rel, err := filepath.Rel(p.rootDir, abs)
	if err != nil || rel == ".." || len(rel) > 2 && rel[:3] == ".."+string(filepath.Separator) {
		return "", fmt.Errorf("%s is outside repository %s", abs, p.rootDir)
	}
	return filepath.ToSlash(rel), nil
}

// factDependencies projects the flat scan into FactDependency values. Every
// direct dependency must carry a Location.
func factDependencies(export *Export, paths factPaths) ([]FactDependency, error) {
	projects, err := projectDirs(export, paths)
	if err != nil {
		return nil, err
	}
	out := make([]FactDependency, 0, len(export.Nodes))
	for _, node := range export.Nodes {
		loc := paths.location(node.Location)
		if node.Direct && loc == nil {
			return nil, fmt.Errorf("direct %s dependency %s (%s) has no declaration location", node.Manager, node.Name, node.ID)
		}
		project := projects[node.ID]
		if loc != nil {
			project = path.Dir(loc.File)
		}
		out = append(out, FactDependency{
			ID: node.ID, Manager: node.Manager, Name: node.Name, Version: node.Version,
			Scope: node.Scope, Project: project, Direct: node.Direct, Dev: node.Dev,
			Indirect: !node.Direct, Location: loc,
		})
	}
	return out, nil
}

// projectDirs assigns each node the repo-relative directory of the project root
// it is first reachable from. Project roots are the depth-0 nodes.
func projectDirs(export *Export, paths factPaths) (map[string]string, error) {
	children := map[string][]string{}
	for _, edge := range export.Edges {
		children[edge.From] = append(children[edge.From], edge.To)
	}
	projects := map[string]string{}
	for _, node := range export.Nodes {
		if node.Depth != 0 || node.Path == "" {
			continue
		}
		dir, err := projectDir(node.Path, paths)
		if err != nil {
			return nil, fmt.Errorf("project of %s: %w", node.ID, err)
		}
		queue := []string{node.ID}
		for len(queue) > 0 {
			id := queue[0]
			queue = queue[1:]
			if _, seen := projects[id]; seen {
				continue
			}
			projects[id] = dir
			queue = append(queue, children[id]...)
		}
	}
	return projects, nil
}

func projectDir(rootPath string, paths factPaths) (string, error) {
	abs := filepath.FromSlash(rootPath)
	if info, err := os.Stat(abs); err == nil && !info.IsDir() {
		abs = filepath.Dir(abs)
	}
	return paths.repoRelative(abs)
}

// factManifests hashes every distinct file referenced by a location.
func factManifests(rootDir string, files map[string]bool) ([]FactManifest, error) {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]FactManifest, 0, len(names))
	for _, name := range names {
		sum, err := sha256File(filepath.Join(rootDir, filepath.FromSlash(name)))
		if err != nil {
			return nil, err
		}
		out = append(out, FactManifest{Path: name, SHA256: sum})
	}
	return out, nil
}
