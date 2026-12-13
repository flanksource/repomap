package deps

import (
	"path/filepath"

	"github.com/flanksource/repomap/deps/internal/gitstage"
	"golang.org/x/mod/modfile"
)

func goConflictMatches(review *gitstage.Review, dir string, patterns []string) bool {
	if len(patterns) == 0 {
		return true
	}
	versions := []map[string][]byte{review.Working()}
	for _, stage := range []int{2, 3} {
		if side, err := review.Side(stage); err == nil {
			versions = append(versions, side)
		}
	}
	parsed := false
	for _, files := range versions {
		for path, data := range files {
			if filepath.Base(path) != "go.mod" {
				continue
			}
			mod, err := modfile.Parse(path, data, nil)
			if err != nil {
				continue
			}
			parsed = true
			for _, req := range mod.Require {
				c := UpdateCandidate{Manager: ManagerGo, File: cwdRelativePath(filepath.Join(review.Root(), path)), Dir: dir, Name: req.Mod.Path, Current: req.Mod.Version, Scope: "require"}
				if c.matches(splitUpdatePatterns(patterns)) {
					return true
				}
			}
		}
	}
	return !parsed
}
