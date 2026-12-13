package gitstage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type Conflict struct {
	Phase, Path string
	Cause       error
	message     string
}

func (c *Conflict) Error() string { return c.message }
func (c *Conflict) Unwrap() error { return c.Cause }

// Review captures the index and working files before a resolution is proposed.
type Review struct {
	StageWholeFiles bool
	session         *Session
	Paths           []string
	Unmerged        map[string]bool
	sides           map[int]map[string][]byte
}

func Inspect(ctx context.Context, dir string, paths []string) (*Review, error) {
	root, err := runGit(ctx, dir, "", nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	s := &Session{Root: strings.TrimSpace(string(root)), before: map[string]fileState{}}
	index, err := runGit(ctx, s.Root, "", nil, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return nil, err
	}
	s.index = strings.TrimSpace(string(index))
	s.original, err = os.ReadFile(s.index)
	if err != nil {
		return nil, err
	}
	r := &Review{session: s, Unmerged: map[string]bool{}, sides: map[int]map[string][]byte{2: {}, 3: {}}}
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		path, err = physicalFilePath(path)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(s.Root, path)
		if err != nil {
			return nil, err
		}
		if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("target outside repository: %s", path)
		}
		rel = filepath.ToSlash(rel)
		state, err := readState(path)
		if err != nil {
			return nil, err
		}
		if state.exists && state.mode != "100644" && state.mode != "100755" {
			return nil, fmt.Errorf("resolution requires regular file: %s", rel)
		}
		s.before[rel] = state
		r.Paths = append(r.Paths, rel)
		entries, err := runGit(ctx, s.Root, "", nil, "ls-files", "--stage", "-z", "--", rel)
		if err != nil {
			return nil, err
		}
		for _, entry := range bytes.Split(entries, []byte{0}) {
			fields := strings.Fields(strings.SplitN(string(entry), "\t", 2)[0])
			if len(fields) == 0 {
				continue
			}
			if len(fields) != 3 {
				return nil, fmt.Errorf("invalid index entry for %s", rel)
			}
			if fields[2] == "0" {
				continue
			}
			r.Unmerged[rel] = true
			for _, stage := range []int{2, 3} {
				if fields[2] != fmt.Sprint(stage) {
					continue
				}
				data, err := runGit(ctx, s.Root, "", nil, "cat-file", "blob", fields[1])
				if err != nil {
					return nil, err
				}
				r.sides[stage][rel] = data
			}
		}
	}
	sort.Strings(r.Paths)
	if err := os.MkdirAll(filepath.Join(s.Root, ".tmp"), 0700); err != nil {
		return nil, err
	}
	s.scratch, err = os.MkdirTemp(filepath.Join(s.Root, ".tmp"), "repomap-review-")
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Review) Root() string { return r.session.Root }
func (r *Review) Close() error { return r.session.Close() }
func (r *Review) Working() map[string][]byte {
	files := map[string][]byte{}
	for path, state := range r.session.before {
		files[path] = bytes.Clone(state.data)
	}
	return files
}
func (r *Review) Side(stage int) (map[string][]byte, error) {
	files := r.Working()
	for path := range r.Unmerged {
		data, ok := r.sides[stage][path]
		if !ok {
			return nil, fmt.Errorf("git index stage %d is absent for %s", stage, path)
		}
		files[path] = bytes.Clone(data)
	}
	return files, nil
}

func (r *Review) proposal(ctx context.Context, files map[string][]byte) (string, error) {
	if len(files) != len(r.session.before) {
		return "", fmt.Errorf("proposal paths differ from reviewed paths")
	}
	candidate := filepath.Join(r.session.scratch, "resolved-index")
	if err := os.WriteFile(candidate, r.session.original, 0600); err != nil {
		return "", err
	}
	return candidate, r.stageFiles(ctx, candidate, files)
}

func (r *Review) stageFiles(ctx context.Context, candidate string, files map[string][]byte) error {
	for _, path := range r.Paths {
		data, ok := files[path]
		if !ok {
			return fmt.Errorf("proposal missing %s", path)
		}
		if data == nil {
			if _, err := runGit(ctx, r.Root(), candidate, nil, "update-index", "--force-remove", "--", path); err != nil {
				return err
			}
			continue
		}
		hash, err := runGit(ctx, r.Root(), candidate, data, "hash-object", "-w", "--path", path, "--stdin")
		if err != nil {
			return err
		}
		mode := r.session.before[path].mode
		if mode == "" {
			mode = "100644"
		}
		if _, err := runGit(ctx, r.Root(), candidate, nil, "update-index", "--add", "--cacheinfo", mode+","+strings.TrimSpace(string(hash))+","+path); err != nil {
			return err
		}
	}
	return nil
}

func (r *Review) Preview(ctx context.Context, files map[string][]byte) (string, error) {
	s := r.session
	before, err := s.tree(ctx, "review-before", false)
	if err != nil {
		return "", err
	}
	proposed := &Session{Root: s.Root, scratch: s.scratch, before: map[string]fileState{}}
	for path, state := range s.before {
		data, ok := files[path]
		if !ok {
			return "", fmt.Errorf("proposal missing %s", path)
		}
		state.data, state.exists = data, data != nil
		if state.mode == "" {
			state.mode = "100644"
		}
		proposed.before[path] = state
	}
	after, err := proposed.tree(ctx, "review-after", false)
	if err != nil {
		return "", err
	}
	diff, err := runGit(ctx, s.Root, "", nil, "diff-tree", "--no-commit-id", "-p", before, after)
	if err != nil {
		return "", err
	}
	indexDiff, err := runGit(ctx, s.Root, "", nil, append([]string{"diff", "--cached", "--"}, r.Paths...)...)
	if err != nil {
		return "", err
	}
	workingDiff, err := runGit(ctx, s.Root, "", nil, append([]string{"diff", "--"}, r.Paths...)...)
	return "Existing staged changes:\n" + string(indexDiff) + "\nExisting unstaged changes:\n" + string(workingDiff) + "\nProposed working-file changes:\n" + string(diff), err
}

func (r *Review) Validate() error {
	current, err := os.ReadFile(r.session.index)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, r.session.original) {
		return fmt.Errorf("index changed during review; review again")
	}
	for path, before := range r.session.before {
		current, err := readState(filepath.Join(r.Root(), path))
		if err != nil {
			return err
		}
		if !before.equal(current) {
			return fmt.Errorf("%s changed during review; review again", path)
		}
	}
	return nil
}

func (r *Review) Apply(ctx context.Context, files map[string][]byte) error {
	candidate, err := r.proposal(ctx, files)
	if err != nil {
		return err
	}
	if err := r.Validate(); err != nil {
		return err
	}
	var written []string
	for _, path := range r.Paths {
		if bytes.Equal(files[path], r.session.before[path].data) && r.session.before[path].exists == (files[path] != nil) {
			continue
		}
		if err = r.write(path, files[path]); err != nil {
			break
		}
		written = append(written, path)
	}
	if err == nil {
		err = r.session.publish(candidate)
	}
	if err == nil {
		return nil
	}
	for _, path := range written {
		current, readErr := os.ReadFile(filepath.Join(r.Root(), path))
		if readErr != nil && !os.IsNotExist(readErr) {
			err = errors.Join(err, readErr)
			continue
		}
		if !bytes.Equal(current, files[path]) {
			err = errors.Join(err, fmt.Errorf("%s changed during failed resolution; not restored", path))
			continue
		}
		err = errors.Join(err, r.write(path, r.session.before[path].data))
	}
	return err
}

func (r *Review) write(path string, data []byte) error {
	target := filepath.Join(r.Root(), path)
	if data == nil {
		err := os.Remove(target)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	mode := os.FileMode(0644)
	if r.session.before[path].mode == "100755" {
		mode = 0755
	}
	return os.WriteFile(target, data, mode)
}

// StageReviewed replaces only the reviewed paths in a private publication index.
func (r *Review) StageReviewed(ctx context.Context, candidate string) error {
	if err := r.Validate(); err != nil {
		return err
	}
	return r.stageFiles(ctx, candidate, r.Working())
}
