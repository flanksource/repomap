package deps

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/flanksource/repomap/imageupdate"
)

func discoverDockerfileCandidates(root string) ([]UpdateCandidate, error) {
	var out []UpdateCandidate
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	files := []string{root}
	if info.IsDir() {
		files, err = discoverManifestFiles(root, true)
		if err != nil {
			return nil, err
		}
	}
	for _, path := range files {
		if !isDockerfileName(filepath.Base(path)) {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			out = append(out, UpdateCandidate{Manager: ManagerImage, File: path, Dir: filepath.Dir(path), Name: filepath.Base(path), Scope: "discovery", discoveryError: err.Error()})
			continue
		}
		targets, err := imageupdate.ExtractDockerfileTargets(cwdRelativePath(path), string(data))
		if err != nil {
			out = append(out, UpdateCandidate{Manager: ManagerImage, File: path, Dir: filepath.Dir(path), Name: filepath.Base(path), Scope: "discovery", discoveryError: err.Error()})
			continue
		}
		for _, target := range targets {
			t := target
			t.File = filepath.Base(path)
			out = append(out, UpdateCandidate{Manager: ManagerImage, Name: updateTargetName(t), Current: updateTargetCurrentVersion(t), Scope: fmt.Sprintf("base image line/%d", t.FieldLine), File: path, Dir: filepath.Dir(path), Target: &t})
		}
	}
	return out, err
}

func isDockerfileName(name string) bool {
	return name == "Dockerfile" || strings.HasPrefix(name, "Dockerfile.") || strings.HasSuffix(name, ".Dockerfile")
}
