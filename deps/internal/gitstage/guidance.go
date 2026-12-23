package gitstage

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

func quotePath(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'"
}

func (s *Session) stagingFailure(ctx context.Context, index string, paths []string, cause error) error {
	// Only the trial index has the conflict. Git's stderr may be localized.
	args := []string{"--literal-pathspecs", "diff", "--cached", "--name-only", "--diff-filter=U", "-z", "--"}
	unmerged, err := runGit(ctx, s.Root, index, nil, append(args, paths...)...)
	if err != nil {
		cause = errors.Join(cause, err)
	}
	var reason string
	switch {
	case len(unmerged) == 0:
		reason = cause.Error() + "\n"
	case len(paths) == 1:
		reason = "The update overlaps existing edits. "
	default:
		files := strings.Split(strings.TrimSuffix(string(unmerged), "\x00"), "\x00")
		reason = fmt.Sprintf("The update overlaps existing edits in %s.\n", strings.Join(files, ", "))
	}
	return &Conflict{
		Phase: "staging", Cause: cause,
		message: reason + "Your staged changes are intact.\n" + s.stagingNextSteps(paths),
	}
}

func (s *Session) stagingNextSteps(paths []string) string {
	quoted := make([]string, len(paths))
	for i, path := range paths {
		quoted[i] = quotePath(path)
	}
	return fmt.Sprintf(`Repomap left the updated files in your working tree.

1. Review unstaged and staged changes.
   cd %[1]s
   git diff -- %[2]s
   git diff --cached -- %[2]s

2. Resolve overlapping edits, then stage only the changes you want.
   git add -p -- %[2]s

Rerunning repomap does not stage updates already at the selected version.`, quotePath(s.Root), strings.Join(quoted, " "))
}
