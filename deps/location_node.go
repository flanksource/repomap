package deps

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// annotateNodeManifestLocations sets Location on the direct children of root by
// looking each one up in the package.json that declares it: project.Dir's for
// npm/pnpm root dependencies, and the importer's or workspace member's own
// package.json for pnpm importers and npm workspaces (located at their "name").
// Lockfile-backed projects still point at package.json because that is where a
// dependency is declared. A missing package.json leaves Location nil, which
// Facts reports as an error for direct dependencies.
func annotateNodeManifestLocations(root *Node, dir string) error {
	if err := annotateDirectChildren(root.Children, filepath.Join(dir, "package.json")); err != nil {
		return err
	}
	for _, child := range root.Children {
		if child.Source != "workspace" && child.Source != "importer" {
			continue
		}
		memberDir := filepath.Join(dir, child.Path)
		if child.Source == "importer" {
			memberDir = filepath.Join(dir, child.Name)
		}
		decl, err := readPackageJSONDeclarations(filepath.Join(memberDir, "package.json"))
		if err != nil {
			return err
		}
		if decl == nil {
			continue
		}
		child.Location = decl.Name
		if child.Source == "importer" {
			annotateFromDeclarations(child.Children, decl)
		}
	}
	return nil
}

func annotateDirectChildren(children []*Node, packageJSON string) error {
	decl, err := readPackageJSONDeclarations(packageJSON)
	if err != nil || decl == nil {
		return err
	}
	annotateFromDeclarations(children, decl)
	return nil
}

func annotateFromDeclarations(children []*Node, decl *packageJSONDeclarations) {
	for _, child := range children {
		if !child.Direct || child.Source == "workspace" || child.Source == "importer" {
			continue
		}
		if isDependencySection(child.Scope) {
			child.Location = decl.lookup(child.Name, child.Scope)
		} else {
			child.Location = decl.lookup(child.Name)
		}
	}
}

// readPackageJSONDeclarations returns nil, nil when the file does not exist.
func readPackageJSONDeclarations(path string) (*packageJSONDeclarations, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return scanPackageJSONDeclarations(filepath.ToSlash(path), data)
}
