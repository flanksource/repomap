package gitstage

import (
	"fmt"
	"strings"
)

func (r *Review) Guidance() string {
	var paths []string
	for _, path := range r.Paths {
		if r.session.before[path].exists || r.Unmerged[path] {
			paths = append(paths, quotePath(path))
		}
	}
	args := strings.Join(paths, " ")
	git := "git -C " + quotePath(r.Root())
	return fmt.Sprintf("Review staged and unstaged changes:\n  %s diff -- %s\n  %s diff --cached -- %s\nResolve the files, then mark the reviewed paths resolved:\n  %s add -- %s\nCheck remaining conflicts:\n  %s diff --name-only --diff-filter=U", git, args, git, args, git, args, git)
}
