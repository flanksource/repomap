package deps

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"golang.org/x/mod/modfile"
)

func expandGoWorkProjects(root string, projects []Project, recursive bool) ([]Project, error) {
	var out []Project
	seen := map[string]bool{}
	var queue []string
	for _, project := range projects {
		if project.Manager == ManagerGo {
			dir, err := filepath.EvalSymlinks(project.Dir)
			if err != nil {
				return nil, err
			}
			project.Dir = dir
			project.File = filepath.Join(dir, filepath.Base(project.File))
		}
		if filepath.Base(project.File) == "go.work" {
			if recursive {
				queue = append(queue, project.File)
			}
			continue
		}
		out = append(out, project)
		if project.Manager == ManagerGo {
			seen[project.Dir] = true
			if recursive {
				queue = append(queue, filepath.Join(project.Dir, "go.work"))
			}
		}
	}
	if !recursive {
		return out, nil
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(abs); err != nil {
		return nil, err
	} else if !info.IsDir() {
		abs = filepath.Dir(abs)
	}
	for dir := abs; ; dir = filepath.Dir(dir) {
		file := filepath.Join(dir, "go.work")
		if _, err := os.Stat(file); err == nil {
			queue = append(queue, file)
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	visited := map[string]bool{}
	for len(queue) > 0 {
		file := queue[0]
		queue = queue[1:]
		data, err := os.ReadFile(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		file, err = filepath.EvalSymlinks(file)
		if err != nil {
			return nil, err
		}
		if visited[file] {
			continue
		}
		visited[file] = true
		work, err := modfile.ParseWork(file, data, nil)
		if err != nil {
			return nil, err
		}
		for _, use := range work.Use {
			dir := use.Path
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(filepath.Dir(file), dir)
			}
			dir, err = filepath.EvalSymlinks(dir)
			if err != nil {
				return nil, fmt.Errorf("%s use %s: %w", file, use.Path, err)
			}
			mod, err := loadGoModFile(dir)
			if err != nil {
				return nil, fmt.Errorf("%s use %s: %w", file, use.Path, err)
			}
			if mod.Module == nil {
				return nil, fmt.Errorf("%s: missing module directive", dir)
			}
			if !seen[dir] {
				seen[dir] = true
				out = append(out, Project{Manager: ManagerGo, Dir: dir, File: filepath.Join(dir, "go.mod"), Name: mod.Module.Mod.Path})
			}
			queue = append(queue, filepath.Join(dir, "go.work"))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out, nil
}
