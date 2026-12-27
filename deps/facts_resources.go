package deps

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"github.com/flanksource/repomap"
	"github.com/flanksource/repomap/imageupdate"
	"github.com/flanksource/repomap/kubernetes"
)

func sha256File(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

type resourceKey struct {
	file                              string
	apiVersion, kind, namespace, name string
	startLine                         int
}

// factResources groups the discovered image and chart targets by Kubernetes
// resource. Image IDs are only emitted for dependencies present in known.
func factResources(scanPath string, scan Options, known map[string]bool) ([]FactResource, error) {
	conf, err := repomap.GetConf(scanPath)
	if err != nil {
		return nil, err
	}
	res, err := imageupdate.DiscoverRepoTargets(conf, scanPath)
	if err != nil {
		return nil, err
	}
	targets := imageupdate.Filter(res.Targets, repomap.NewResourceMatcher(scan.Kind, scan.Namespace, scan.Name, scan.Selector), nil, nil)
	selected := managerSet(imageScanManagers(scan.Managers))
	files := map[string][]byte{}
	byKey := map[resourceKey]*FactResource{}
	var order []resourceKey
	for _, target := range targets {
		manager := managerForUpdateTarget(target)
		id := NodeID(manager, updateTargetName(target), updateTargetCurrentVersion(target))
		if manager == "" || (len(selected) > 0 && !selected[manager]) || !known[id] || target.Ref.Kind == "" || target.Ref.Name == "" {
			continue
		}
		data, err := repoFile(conf.RepoPath(), target.File, files)
		if err != nil {
			return nil, err
		}
		key := resourceKey{file: target.File, apiVersion: target.Ref.APIVersion, kind: target.Ref.Kind, namespace: target.Ref.Namespace, name: target.Ref.Name, startLine: target.Ref.StartLine}
		resource, ok := byKey[key]
		if !ok {
			resource, err = newFactResource(target, data)
			if err != nil {
				return nil, err
			}
			byKey[key] = resource
			order = append(order, key)
		}
		if err := addFactContainer(resource, target, data, id); err != nil {
			return nil, err
		}
	}
	out := make([]FactResource, 0, len(order))
	for _, key := range order {
		out = append(out, *byKey[key])
	}
	return out, nil
}

func repoFile(repoPath, rel string, cache map[string][]byte) ([]byte, error) {
	if data, ok := cache[rel]; ok {
		return data, nil
	}
	data, err := os.ReadFile(filepath.Join(repoPath, filepath.FromSlash(rel)))
	if err != nil {
		return nil, err
	}
	cache[rel] = data
	return data, nil
}

func newFactResource(target imageupdate.UpdateTarget, data []byte) (*FactResource, error) {
	return NewFactResource(target.File, target.Ref, data)
}

// NewFactResource locates ref, whose lines are set, in the content of file.
func NewFactResource(file string, ref kubernetes.KubernetesRef, data []byte) (*FactResource, error) {
	if ref.StartLine < 1 || ref.EndLine < ref.StartLine {
		return nil, fmt.Errorf("%s: %s/%s has no line range (%d-%d)", file, ref.Kind, ref.Name, ref.StartLine, ref.EndLine)
	}
	lines := bytes.Split(data, []byte{'\n'})
	for ref.EndLine > ref.StartLine && ref.EndLine <= len(lines) && len(bytes.TrimSpace(lines[ref.EndLine-1])) == 0 {
		ref.EndLine--
	}
	loc, err := wholeLinesLocation(file, data, ref.StartLine, ref.EndLine)
	if err != nil {
		return nil, err
	}
	return &FactResource{Ref: ref, Location: *loc}, nil
}

func addFactContainer(resource *FactResource, target imageupdate.UpdateTarget, data []byte, imageID string) error {
	if target.ContainerName == "" {
		return nil
	}
	for i := range resource.Containers {
		if resource.Containers[i].Name == target.ContainerName {
			resource.Containers[i].Images = append(resource.Containers[i].Images, imageID)
			return nil
		}
	}
	loc, err := anchorLocation(target.File, data, target)
	if err != nil {
		return err
	}
	resource.Containers = append(resource.Containers, FactContainer{Name: target.ContainerName, Location: *loc, Images: []string{imageID}})
	return nil
}

// wholeLinesLocation spans from the first column of startLine to the end of endLine.
func wholeLinesLocation(file string, data []byte, startLine, endLine int) (*Location, error) {
	lines := bytes.Split(data, []byte{'\n'})
	if endLine > len(lines) {
		return nil, fmt.Errorf("%s: line %d is out of range", file, endLine)
	}
	start := 0
	for _, line := range lines[:startLine-1] {
		start += len(line) + 1
	}
	end := start
	for _, line := range lines[startLine-1 : endLine-1] {
		end += len(line) + 1
	}
	end += len(bytes.TrimSuffix(lines[endLine-1], []byte{'\r'}))
	return spanLocation(file, data, start, end), nil
}
