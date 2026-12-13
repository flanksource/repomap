package deps

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/mod/modfile"
)

func resolveGoManifest(project Project, opts Options) (*Node, []Warning, error) {
	file, data, err := readGoMod(project.Dir)
	if err != nil {
		return nil, nil, err
	}
	root := NewNode(ManagerGo, file.Module.Mod.Path, "")
	root.Path = filepath.Join(project.Dir, "go.mod")
	root.Source = "go.mod"
	locations := goRequireLocations(file, root.Path, data)
	for _, req := range file.Require {
		if req.Indirect && !opts.IncludeIndirect {
			continue
		}
		child := NewNode(ManagerGo, req.Mod.Path, req.Mod.Version)
		child.Depth = 1
		child.Direct = !req.Indirect
		child.Location = locations[req.Mod.Path]
		child.Scope = "require"
		if req.Indirect {
			child.Scope = "indirect"
		}
		if rep := goReplaceFor(file, req.Mod.Path, req.Mod.Version); rep != nil {
			child.Source = goReplaceSource(rep.New.Path, rep.New.Version)
			child.Local = isLocalRef(rep.New.Path)
		}
		root.Children = append(root.Children, child)
	}
	sortChildren(root)
	return root, []Warning{{Manager: ManagerGo, Project: project.Dir, Message: "offline go.mod parsing includes declared requirements only; transitive edges are unavailable"}}, nil
}

func loadGoModFile(dir string) (*modfile.File, error) {
	file, _, err := readGoMod(dir)
	return file, err
}

// readGoMod parses dir/go.mod and also returns its bytes for position lookups.
func readGoMod(dir string) (*modfile.File, []byte, error) {
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return nil, nil, err
	}
	file, err := modfile.Parse("go.mod", data, nil)
	return file, data, err
}

// goRequireLocations maps each required module path to the span of
// "<module> <version>" in go.mod, excluding a leading single-line `require`
// keyword and any trailing comment.
func goRequireLocations(file *modfile.File, path string, data []byte) map[string]*Location {
	out := make(map[string]*Location, len(file.Require))
	for _, req := range file.Require {
		start, end := req.Syntax.Start.Byte, req.Syntax.End.Byte
		if !req.Syntax.InBlock {
			start += bytes.Index(data[start:end], []byte(req.Mod.Path))
		}
		out[req.Mod.Path] = spanLocation(path, data, start, end)
	}
	return out
}

func goReplaceFor(file *modfile.File, path, version string) *modfile.Replace {
	for _, rep := range file.Replace {
		if rep.Old.Path == path && (rep.Old.Version == "" || rep.Old.Version == version) {
			return rep
		}
	}
	return nil
}

func goReplaceSource(path, version string) string {
	if version == "" {
		return path
	}
	return fmt.Sprintf("%s@%s", path, version)
}
