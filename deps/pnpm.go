package deps

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
)

func resolvePNPMManifest(project Project) (*Node, []Warning, error) {
	root, err := parsePNPMLock(project.File)
	if err != nil {
		return nil, nil, err
	}
	if err := annotateNodeManifestLocations(root, project.Dir); err != nil {
		return nil, nil, err
	}
	return root, []Warning{{Manager: ManagerPNPM, Project: project.Dir, Message: "offline pnpm-lock.yaml parsing may approximate peer and hoisting semantics"}}, nil
}

func parsePNPMLock(path string) (*Node, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	root := NewNode(ManagerPNPM, filepath.Base(filepath.Dir(path)), "")
	root.Path = path
	root.Source = filepath.Base(path)
	packages := pnpmPackageIndex(raw)
	importers := asMap(raw["importers"])
	if len(importers) == 0 {
		importers = map[string]any{".": raw}
	}
	importerKeys := make([]string, 0, len(importers))
	for key := range importers {
		importerKeys = append(importerKeys, key)
	}
	sort.Strings(importerKeys)
	for _, importerKey := range importerKeys {
		importerNode := NewNode(ManagerPNPM, importerKey, "")
		importerNode.Depth = 1
		importerNode.Direct = true
		importerNode.Source = "importer"
		importerData := asMap(importers[importerKey])
		addPNPMImporterDeps(importerNode, importerData, packages)
		sortChildren(importerNode)
		root.Children = append(root.Children, importerNode)
	}
	sortChildren(root)
	return root, nil
}

type pnpmPackage struct {
	Name       string
	Version    string
	Key        string
	Resolution map[string]any
	Children   map[string]string
}

func pnpmPackageIndex(raw map[string]any) map[string]pnpmPackage {
	out := map[string]pnpmPackage{}
	for _, section := range []string{"packages", "snapshots"} {
		for key, value := range asMap(raw[section]) {
			name, version := splitPNPMPackageKey(key)
			if name == "" {
				continue
			}
			data := asMap(value)
			resolution := asMap(data["resolution"])
			if len(resolution) == 0 && section == "snapshots" {
				resolution = out[pnpmPackageID(name, stripPNPMPeerSuffix(version))].Resolution
			}
			pkg := pnpmPackage{Name: name, Version: version, Key: key, Resolution: resolution, Children: pnpmDeps(data)}
			out[pnpmPackageID(name, version)] = pkg
		}
	}
	return out
}

func addPNPMImporterDeps(parent *Node, importer map[string]any, packages map[string]pnpmPackage) {
	sections := []struct {
		name     string
		dev      bool
		optional bool
	}{
		{"dependencies", false, false},
		{"devDependencies", true, false},
		{"optionalDependencies", false, true},
	}
	for _, section := range sections {
		deps := asMap(importer[section.name])
		keys := make([]string, 0, len(deps))
		for key := range deps {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, depName := range keys {
			version := pnpmDependencyVersion(deps[depName])
			child := buildPNPMNode(depName, version, section.name, 2, section.dev, section.optional, packages, map[string]bool{})
			child.Direct = true
			parent.Children = append(parent.Children, child)
		}
	}
}

func buildPNPMNode(name, version, scope string, depth int, dev, optional bool, packages map[string]pnpmPackage, seen map[string]bool) *Node {
	packageName, reference := pnpmResolvedReference(name, version)
	node := NewNode(ManagerPNPM, name, stripPNPMPeerSuffix(reference))
	node.ID = NodeID(ManagerPNPM, name, reference)
	if packageName != name {
		node.PackageName = packageName
	}
	node.Depth = depth
	node.Scope = scope
	node.Dev = dev
	node.Optional = optional
	node.Local = isLocalRef(version)
	pkg := packages[pnpmPackageID(packageName, reference)]
	if pkg.Name == "" && !node.Local {
		node.setProp("lock_error", "missing pnpm lock snapshot for "+pnpmPackageID(packageName, reference))
	}
	if pkg.Key != "" {
		node.Source = pkg.Key
	}
	node.setProp("npm_origin", firstNonEmpty(stringValue(pkg.Resolution["repo"]), stringValue(pkg.Resolution["tarball"])))
	node.setProp("npm_registry", stringValue(pkg.Resolution["registry"]))
	seenKey := pnpmPackageID(packageName, reference)
	if seen[seenKey] {
		node.Circular = true
		return node
	}
	seen[seenKey] = true
	keys := make([]string, 0, len(pkg.Children))
	for key := range pkg.Children {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, childName := range keys {
		childVersion := pkg.Children[childName]
		node.Children = append(node.Children, buildPNPMNode(childName, childVersion, "dependencies", depth+1, dev, optional, packages, cloneBoolMap(seen)))
	}
	sortChildren(node)
	return node
}

func pnpmDeps(data map[string]any) map[string]string {
	out := map[string]string{}
	for _, section := range []string{"dependencies", "optionalDependencies"} {
		for key, value := range asMap(data[section]) {
			out[key] = pnpmDependencyVersion(value)
		}
	}
	return out
}

func pnpmDependencyVersion(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case map[string]any:
		if version := stringValue(v["version"]); version != "" {
			return version
		}
		if specifier := stringValue(v["specifier"]); specifier != "" {
			return specifier
		}
	case map[any]any:
		if version := stringValue(v["version"]); version != "" {
			return version
		}
	}
	return ""
}

func splitPNPMPackageKey(key string) (string, string) {
	key = strings.TrimPrefix(key, "/")
	peer := ""
	if idx := strings.Index(key, "("); idx >= 0 {
		key, peer = key[:idx], key[idx:]
	}
	if strings.HasPrefix(key, "@") {
		idx := strings.LastIndex(key, "@")
		if idx > 0 {
			return key[:idx], key[idx+1:] + peer
		}
	}
	name, version, ok := strings.Cut(key, "@")
	if ok && name != "" {
		return name, version + peer
	}
	if index := strings.LastIndex(key, "/"); index > 0 {
		return key[:index], key[index+1:] + peer
	}
	return key, ""
}

func stripPNPMPeerSuffix(value string) string {
	if idx := strings.Index(value, "("); idx >= 0 {
		return value[:idx]
	}
	return value
}

func pnpmPackageID(name, version string) string {
	if version == "" {
		return name
	}
	return name + "@" + version
}

func pnpmResolvedReference(name, reference string) (string, string) {
	if strings.Contains(reference, "://") {
		return name, reference
	}
	if strings.Contains(stripPNPMPeerSuffix(reference), "@") {
		actual, version := splitPNPMPackageKey(reference)
		if version != "" {
			return actual, version
		}
	}
	return name, reference
}

func asMap(value any) map[string]any {
	out := map[string]any{}
	switch v := value.(type) {
	case map[string]any:
		return v
	case map[any]any:
		for key, item := range v {
			out[fmt.Sprint(key)] = item
		}
	}
	return out
}

func stringValue(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}
