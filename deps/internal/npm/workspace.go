package npm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/bmatcuk/doublestar/v4"
	"github.com/flanksource/repomap/deps/internal/nodespec"
)

type Workspace struct {
	Root, File string
	Patterns   []string
}

func Find(dir string) (*Workspace, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	for root := dir; ; root = filepath.Dir(root) {
		file := filepath.Join(root, "package.json")
		data, err := os.ReadFile(file)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if err == nil {
			var pkg struct{ Workspaces json.RawMessage }
			if err := json.Unmarshal(data, &pkg); err != nil {
				return nil, fmt.Errorf("%s: %w", file, err)
			}
			if len(pkg.Workspaces) > 0 && string(pkg.Workspaces) != "null" {
				var patterns []string
				if err := json.Unmarshal(pkg.Workspaces, &patterns); err != nil {
					var object struct{ Packages []string }
					if err := json.Unmarshal(pkg.Workspaces, &object); err != nil {
						return nil, fmt.Errorf("%s: invalid npm workspaces: %w", file, err)
					}
					if object.Packages == nil {
						return nil, fmt.Errorf("%s: missing workspace packages", file)
					}
					patterns = object.Packages
				}
				for _, pattern := range patterns {
					if !doublestar.ValidatePattern(strings.TrimPrefix(pattern, "!")) {
						return nil, fmt.Errorf("%s: invalid workspace pattern %q", file, pattern)
					}
				}
				workspace := &Workspace{Root: root, File: file, Patterns: patterns}
				if workspace.Contains(dir) {
					return workspace, nil
				}
				return nil, nil
			}
		}
		if filepath.Dir(root) == root {
			return nil, nil
		}
	}
}

func (w *Workspace) Contains(dir string) bool {
	rel, err := filepath.Rel(w.Root, dir)
	if err != nil {
		return false
	}
	rel = filepath.ToSlash(rel)
	if rel == "." {
		return true
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "node_modules" || part == ".git" {
			return false
		}
	}
	included := false
	for _, pattern := range w.Patterns {
		matched, _ := doublestar.Match(strings.TrimPrefix(pattern, "!"), rel)
		if matched {
			if strings.HasPrefix(pattern, "!") {
				return false
			}
			included = true
		}
	}
	return included
}

func (w *Workspace) LocalDependency(name, spec string) (bool, error) {
	if nodespec.IsTag(spec) {
		return false, nil
	}
	constraint, err := semver.NewConstraint(spec)
	if err != nil {
		return false, err
	}
	for _, pattern := range w.Patterns {
		if strings.HasPrefix(pattern, "!") {
			continue
		}
		files, err := doublestar.FilepathGlob(filepath.Join(w.Root, pattern, "package.json"))
		if err != nil {
			return false, err
		}
		for _, file := range files {
			if !w.Contains(filepath.Dir(file)) {
				continue
			}
			data, err := os.ReadFile(file)
			if err != nil {
				return false, err
			}
			var pkg struct{ Name, Version string }
			if err := json.Unmarshal(data, &pkg); err != nil {
				return false, fmt.Errorf("%s: %w", file, err)
			}
			if pkg.Name != name {
				continue
			}
			if spec == "*" && pkg.Version == "" {
				return true, nil
			}
			version, err := semver.NewVersion(pkg.Version)
			if err != nil {
				return false, fmt.Errorf("%s: %w", file, err)
			}
			if constraint.Check(version) {
				return true, nil
			}
		}
	}
	return false, nil
}
