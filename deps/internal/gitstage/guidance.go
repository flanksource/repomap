package gitstage

import (
	"fmt"
	"strings"
)

func quotePath(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'"
}

func (s *Session) stagingNextSteps(paths []string) string {
	quoted := make([]string, len(paths))
	for i, path := range paths {
		quoted[i] = quotePath(path)
	}
	return fmt.Sprintf("Written dependency updates remain in the working tree. From %s, review both unstaged and staged changes:\n  git diff -- %s\n  git diff --cached -- %s\nResolve overlapping edits, then select only the intended update hunks:\n  git add -p -- %s\nRerunning repomap does not stage updates already at the selected version.", s.Root, strings.Join(quoted, " "), strings.Join(quoted, " "), strings.Join(quoted, " "))
}
