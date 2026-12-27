package deps

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/flanksource/repomap"
	"github.com/flanksource/repomap/imageupdate"
)

func discoverImageDependencyRoots(root string, managers []Manager, matcher repomap.ResourceMatcher) ([]*Node, []Warning, error) {
	selected := managerSet(managers)
	conf, err := repomap.GetConf(root)
	if err != nil {
		return nil, nil, err
	}
	res, err := imageupdate.DiscoverRepoTargets(conf, root)
	if err != nil {
		return nil, nil, err
	}
	if res.UntrackedTarget != "" {
		return nil, nil, fmt.Errorf("%s is not tracked by git; deps only scans git-tracked manifests — run 'git add %s' first", res.UntrackedTarget, res.UntrackedTarget)
	}
	targets := imageupdate.Filter(res.Targets, matcher, nil, nil)

	var imageChildren []*Node
	var helmChildren []*Node
	var warnings []Warning
	for _, w := range res.Warnings {
		warnings = append(warnings, Warning{Manager: ManagerHelm, Project: w.File, Message: w.Message})
	}
	for _, failure := range res.Failures {
		warnings = append(warnings, Warning{Manager: ManagerImage, Project: failure.File, Message: failure.Message})
	}
	for _, target := range targets {
		manager := managerForUpdateTarget(target)
		if manager == "" || (len(selected) > 0 && !selected[manager]) {
			continue
		}
		node, err := nodeForImageTarget(conf.RepoPath(), target, manager)
		if err != nil {
			return nil, nil, err
		}
		switch manager {
		case ManagerImage:
			imageChildren = append(imageChildren, node)
		case ManagerHelm:
			helmChildren = append(helmChildren, node)
		}
	}

	var roots []*Node
	if len(imageChildren) > 0 {
		roots = append(roots, imageDependencyRoot(ManagerImage, "container images", root, imageChildren))
	}
	if len(helmChildren) > 0 {
		roots = append(roots, imageDependencyRoot(ManagerHelm, "helm charts", root, helmChildren))
	}
	return roots, warnings, nil
}

func imageDependencyRoot(manager Manager, name, path string, children []*Node) *Node {
	sort.SliceStable(children, func(i, j int) bool {
		return dependencyLess(children[i], children[j])
	})
	root := NewNode(manager, name, "")
	root.Source = "kubernetes manifests"
	root.Path = filepath.ToSlash(path)
	root.Depth = 0
	root.Children = children
	return root
}

// nodeForImageTarget builds the dependency node for target. Its Location is the
// anchor text of target; the absolute file path is repoPath/target.File.
func nodeForImageTarget(repoPath string, target imageupdate.UpdateTarget, manager Manager) (*Node, error) {
	abs := filepath.Join(repoPath, filepath.FromSlash(target.File))
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	location, err := anchorLocation(abs, data, target)
	if err != nil {
		return nil, err
	}
	node := NewNode(manager, updateTargetName(target), updateTargetCurrentVersion(target))
	node.Location = location
	node.Direct = true
	node.Depth = 1
	node.Scope = updateTargetScope(target)
	node.Source = imageTargetSource(target)
	node.Path = filepath.ToSlash(target.File)
	node.setProp(propNamespace, target.Ref.Namespace)
	node.setProp(propKind, target.Ref.Kind)
	node.setProp(propResource, target.Ref.Name)
	node.setProp(propContainer, target.ContainerName)
	return node, nil
}

func anchorLocation(file string, data []byte, target imageupdate.UpdateTarget) (*Location, error) {
	line, text := target.Anchor()
	return lineNeedleLocation(file, data, line, text)
}

func imageTargetSource(target imageupdate.UpdateTarget) string {
	switch target.Kind {
	case imageupdate.TargetImage:
		return target.CurrentValue
	case imageupdate.TargetChart:
		if target.RepoURL != "" {
			return target.RepoURL
		}
		if target.SourceRefName != "" {
			if target.SourceRefNamespace != "" {
				return target.SourceRefNamespace + "/" + target.SourceRefName
			}
			return target.SourceRefName
		}
	}
	return ""
}
