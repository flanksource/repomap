package deps

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/ignore"
)

// Resolve absolute links inside the chart too. The actual read stays rooted
// even if a link is replaced between resolution and opening the file.
func chartPath(root *os.Root, name string) (string, error) {
	target, err := filepath.EvalSymlinks(filepath.Join(root.Name(), name))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root.Name(), target)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s points outside chart", name)
	}
	return rel, nil
}

func readChartFile(root *os.Root, name string) ([]byte, error) {
	rel, err := chartPath(root, name)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(rel)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > loader.MaxDecompressedFileSize {
		return nil, fmt.Errorf("invalid chart file %s (mode %s, size %d)", name, info.Mode(), info.Size())
	}
	return root.ReadFile(rel)
}

func openChart(dir string) (*os.Root, error) {
	target, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	return os.OpenRoot(target)
}

func loadChart(dir string) (*chart.Chart, error) {
	root, err := openChart(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	rules := ignore.Empty()
	data, err := readChartFile(root, ignore.HelmIgnore)
	if err == nil {
		rules, err = ignore.Parse(bytes.NewReader(data))
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	rules.AddDefaults()
	var files []*loader.BufferedFile
	remaining := loader.MaxDecompressedChartSize
	var walk func(string, []string) error
	walk = func(name string, parents []string) error {
		rel, err := chartPath(root, name)
		if err != nil {
			return err
		}
		info, err := root.Stat(rel)
		if err != nil || rules.Ignore(filepath.ToSlash(name), info) {
			return err
		}
		if info.IsDir() {
			if slices.Contains(parents, rel) {
				return fmt.Errorf("cyclic chart directory %s", name)
			}
			entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(rel))
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if err := walk(filepath.Join(name, entry.Name()), append(parents, rel)); err != nil {
					return err
				}
			}
			return nil
		}
		remaining -= info.Size()
		if remaining < 0 {
			return fmt.Errorf("chart exceeds %d bytes", loader.MaxDecompressedChartSize)
		}
		data, err := readChartFile(root, rel)
		if err != nil {
			return err
		}
		files = append(files, &loader.BufferedFile{Name: filepath.ToSlash(name), Data: bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))})
		return nil
	}
	if err := walk(".", nil); err != nil {
		return nil, err
	}
	return loader.LoadFiles(files)
}
