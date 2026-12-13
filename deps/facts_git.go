package deps

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func factGitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	result, err := ExecRunner{}.Run(ctx, Command{Dir: dir, Name: "git", Args: args})
	if err != nil {
		return "", fmt.Errorf("git %s in %s: %w: %s", strings.Join(args, " "), dir, err, strings.TrimSpace(result.Stderr))
	}
	return result.Stdout, nil
}

// gitFactRoot reads the repository containing dir: toplevel, origin URL (empty
// when there is no origin), HEAD commit and the dirty state.
func gitFactRoot(ctx context.Context, dir string) (FactRoot, error) {
	top, err := factGitOutput(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return FactRoot{}, err
	}
	root := FactRoot{Dir: strings.TrimSpace(top)}
	remote, err := factGitOutput(ctx, root.Dir, "config", "--default", "", "--get", "remote.origin.url")
	if err != nil {
		return FactRoot{}, err
	}
	root.Remote = strings.TrimSpace(remote)
	commit, err := factGitOutput(ctx, root.Dir, "rev-parse", "HEAD")
	if err != nil {
		return FactRoot{}, err
	}
	root.Commit = strings.TrimSpace(commit)
	status, err := factGitOutput(ctx, root.Dir, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return FactRoot{}, err
	}
	dirty := dirtyPaths(status)
	if len(dirty) == 0 {
		return root, nil
	}
	latest, err := latestModTime(root.Dir, dirty)
	if err != nil {
		return FactRoot{}, err
	}
	root.Dirty, root.DirtyTime = true, latest.UTC().Format(time.RFC3339)
	return root, nil
}

// dirtyPaths extracts paths from `git status --porcelain=v1 -z`; a rename or
// copy entry is followed by its source path as a bare entry, which is skipped.
func dirtyPaths(status string) []string {
	var paths []string
	entries := strings.Split(status, "\x00")
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if len(entry) < 4 {
			continue
		}
		paths = append(paths, entry[3:])
		if entry[0] == 'R' || entry[0] == 'C' {
			i++
		}
	}
	return paths
}

// latestModTime returns the newest mtime among paths. A deleted path counts as
// the mtime of its nearest existing ancestor directory, which changes on removal.
func latestModTime(root string, paths []string) (time.Time, error) {
	var latest time.Time
	for _, rel := range paths {
		mtime, err := nearestModTime(root, filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return time.Time{}, err
		}
		if mtime.After(latest) {
			latest = mtime
		}
	}
	return latest, nil
}

func nearestModTime(root, path string) (time.Time, error) {
	for {
		info, err := os.Lstat(path)
		if err == nil {
			return info.ModTime(), nil
		}
		if !errors.Is(err, fs.ErrNotExist) || path == root {
			return time.Time{}, err
		}
		path = filepath.Dir(path)
	}
}
