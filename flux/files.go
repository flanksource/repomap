package flux

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/flanksource/repomap/kubernetes"
)

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

func walkYAML(dir string, visit func(file string, content []byte) error) error {
	return filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path != dir && strings.HasPrefix(entry.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || !kubernetes.IsYaml(path) {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		return visit(filepath.ToSlash(rel), content)
	})
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	return execute(ctx, "git", command{tool: "git", args: args, dir: dir}, map[string]string{"GIT_TERMINAL_PROMPT": "0"})
}

// checkout copies the repository at revision into dir. An empty revision copies
// the working tree, including untracked files that are not ignored.
func checkout(ctx context.Context, repo, revision, dir string) error {
	if revision != "" {
		archive := dir + ".tar"
		defer func() { _ = os.Remove(archive) }()
		if _, err := git(ctx, repo, "archive", "--format=tar", "--output="+archive, revision); err != nil {
			return err
		}
		return untar(archive, dir)
	}
	list, err := git(ctx, repo, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return err
	}
	for _, file := range strings.Split(strings.TrimRight(list, "\x00"), "\x00") {
		source := filepath.Join(repo, file)
		info, err := os.Lstat(source)
		if errors.Is(err, os.ErrNotExist) {
			continue // deleted in the working tree
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		if err := writeFile(filepath.Join(dir, file), data); err != nil {
			return err
		}
	}
	return nil
}

func untar(archive, dir string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	reader := tar.NewReader(file)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		if !filepath.IsLocal(header.Name) {
			return fmt.Errorf("archive entry %q leaves the checkout", header.Name)
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			return err
		}
		if err := writeFile(filepath.Join(dir, header.Name), data); err != nil {
			return err
		}
	}
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
