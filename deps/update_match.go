package deps

import (
	"fmt"
	"sort"
	"strings"

	"github.com/flanksource/commons/collections"

	"github.com/flanksource/repomap/imageupdate"
)

func updateManagers(managers []Manager) ([]Manager, error) {
	if len(managers) == 0 {
		return []Manager{ManagerGo, ManagerNPM, ManagerPNPM, ManagerActions, ManagerImage, ManagerHelm}, nil
	}
	out := make([]Manager, 0, len(managers))
	var unsupported []string
	for _, manager := range managers {
		if !supportedUpdateManagers[manager] {
			unsupported = append(unsupported, string(manager))
			continue
		}
		out = append(out, manager)
	}
	if len(unsupported) > 0 {
		sort.Strings(unsupported)
		return nil, fmt.Errorf("dependency updates currently support go, npm, pnpm, actions, image, and helm; unsupported manager(s): %s", strings.Join(unsupported, ", "))
	}
	return out, nil
}

func packageUpdateManagers(managers []Manager) []Manager {
	var out []Manager
	for _, manager := range managers {
		switch manager {
		case ManagerGo, ManagerNPM, ManagerPNPM, ManagerActions:
			out = append(out, manager)
		}
	}
	return out
}

func imageUpdateManagers(managers []Manager) []Manager {
	var out []Manager
	for _, manager := range managers {
		switch manager {
		case ManagerImage, ManagerHelm:
			out = append(out, manager)
		}
	}
	return out
}

func splitUpdatePatterns(values []string) []string {
	var out []string
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

func (c UpdateCandidate) matches(patterns []string) bool {
	identityPatterns, pathPatterns := splitExplicitPathPatterns(patterns)
	hasPositivePattern := identityPatterns.hasPositive || pathPatterns.hasPositive
	matchedPositive := false

	for _, value := range c.matchValues() {
		if value == "" {
			continue
		}
		ok, negated := collections.MatchItem(value, identityPatterns.values...)
		if negated {
			return false
		}
		if ok && identityPatterns.hasPositive {
			matchedPositive = true
		}
	}
	if len(pathPatterns.values) > 0 {
		ok, negated := collections.MatchItem(c.File, pathPatterns.values...)
		if negated {
			return false
		}
		if ok && pathPatterns.hasPositive {
			matchedPositive = true
		}
	}
	if hasPositivePattern {
		return matchedPositive
	}
	return true
}

func (c UpdateCandidate) matchValues() []string {
	return []string{
		c.PackageName,
		c.Name,
		string(c.Manager),
		fmt.Sprintf("%s:%s", c.Manager, c.Name),
		fmt.Sprintf("%s:%s@%s", c.Manager, c.Name, c.Current),
		c.Scope,
		c.Current,
		"source:" + string(c.source()),
	}
}

// source is where the dependency resolves today; an env override counts as
// local because the declared version is not what runs.
func (c UpdateCandidate) source() UpdateSource {
	if c.local != nil || c.override != nil {
		return UpdateSourceLocal
	}
	return UpdateSourceRemote
}

// localLabel describes where the dependency resolves locally, or "".
func (c UpdateCandidate) localLabel() string {
	switch {
	case c.local != nil:
		return c.local.label()
	case c.override != nil:
		return c.override.label()
	default:
		return ""
	}
}

// localNeedsSourceSwitch reports whether the only update a dependency admits is
// a switch to its published release: a linked package has no version pin of
// its own, unlike a Go require shadowed by go.work or a replace.
func (c UpdateCandidate) localNeedsSourceSwitch() bool {
	return c.local != nil && c.Manager != ManagerGo
}

func (c UpdateCandidate) packageName() string {
	if c.PackageName != "" {
		return c.PackageName
	}
	return c.Name
}

type updatePatternSet struct {
	values      []string
	hasPositive bool
}

func splitExplicitPathPatterns(patterns []string) (identity updatePatternSet, path updatePatternSet) {
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		negated := strings.HasPrefix(pattern, "!")
		body := strings.TrimPrefix(pattern, "!")
		field, value, explicit := strings.Cut(body, ":")
		if explicit && (field == "path" || field == "file") {
			value = strings.TrimSpace(value)
			if value == "" {
				continue
			}
			if strings.HasPrefix(value, "!") {
				negated = true
				value = strings.TrimPrefix(value, "!")
			}
			if negated {
				value = "!" + value
			} else {
				path.hasPositive = true
			}
			path.values = append(path.values, value)
			continue
		}
		if !negated {
			identity.hasPositive = true
		}
		identity.values = append(identity.values, pattern)
	}
	return identity, path
}

func (c UpdateCandidate) key() string {
	return strings.Join([]string{string(c.Manager), c.Dir, c.File, c.Scope, c.Name}, "\x00")
}

// resolutionKey groups candidates whose published-version lookup yields the same
// result, so one network round-trip can serve every occurrence. Image tags come
// from the repository, chart versions from the chart+repo source, and package
// versions from the registry resolved in the project dir.
func (c UpdateCandidate) resolutionKey() string {
	switch c.Manager {
	case ManagerImage:
		return strings.Join([]string{string(ManagerImage), c.Name}, "\x00")
	case ManagerHelm:
		return strings.Join([]string{string(ManagerHelm), c.Name, helmSourceKey(c.Target)}, "\x00")
	case ManagerActions:
		if c.action != nil {
			return string(ManagerActions) + "\x00" + c.action.Repository
		}
		return string(ManagerActions) + "\x00" + c.Name
	default:
		return strings.Join([]string{string(c.Manager), c.Name, c.Dir}, "\x00")
	}
}

// helmSourceKey identifies the chart repository a Helm candidate resolves
// against; charts sharing a name but a different repo (or an unresolved source)
// must not collapse onto the same lookup.
func helmSourceKey(target *imageupdate.UpdateTarget) string {
	if target == nil {
		return ""
	}
	if target.SourceErr != "" {
		return "err:" + target.SourceErr
	}
	key := target.RepoURL
	if target.IsOCI {
		key += "|oci"
	}
	return key
}

func (c UpdateCandidate) less(other UpdateCandidate) bool {
	if c.Manager != other.Manager {
		return c.Manager < other.Manager
	}
	if c.File != other.File {
		return c.File < other.File
	}
	if c.Scope != other.Scope {
		return c.Scope < other.Scope
	}
	return c.Name < other.Name
}

func updateTaskName(candidate UpdateCandidate) string {
	return fmt.Sprintf("%s %s", candidate.Manager, candidate.Name)
}

func isLocalUpdateSpec(spec string) bool {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return true
	}
	if strings.HasPrefix(spec, "workspace:") {
		return true
	}
	return isLocalRef(spec)
}
