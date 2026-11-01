package imageupdate

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var dockerFrom = regexp.MustCompile(`(?i)^(\s*FROM\s+(?:--[^\s]+\s+)*)([^\s]+)(.*)$`)
var dockerArg = regexp.MustCompile(`(?i)^(\s*ARG\s+[A-Za-z_][A-Za-z0-9_]*=)([^\s]+)(.*)$`)

func ExtractDockerfileTargets(file, content string) ([]UpdateTarget, error) {
	stages := map[string]bool{}
	args := map[string]int{}
	lines := strings.Split(content, "\n")
	var targets []UpdateTarget
	seen := map[int]int{}
	globalArgs := true
	for index, line := range lines {
		if m := dockerArg.FindStringSubmatch(line); m != nil && globalArgs {
			fields := strings.Fields(m[1])
			name := strings.TrimSuffix(fields[len(fields)-1], "=")
			args[name] = index
		}
		match := dockerFrom.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		image := match[2]
		globalArgs = false
		internal := stages[strings.ToLower(image)]
		fields := strings.Fields(match[3])
		if len(fields) >= 2 && strings.EqualFold(fields[0], "AS") {
			stages[strings.ToLower(fields[1])] = true
		}
		if strings.EqualFold(image, "scratch") || internal {
			continue
		}
		anchor := index
		target := UpdateTarget{Kind: TargetImage, File: file, Dockerfile: true}
		if strings.Contains(image, "$") {
			var err error
			target, anchor, err = dockerfileArgTarget(target, image, index, lines, args)
			if err != nil {
				var unresolved *unresolvedDockerArg
				if !errors.As(err, &unresolved) {
					return nil, err
				}
				target.UnresolvedReason = err.Error()
				target.CurrentValue = image
				anchor = index
			}
			image = target.CurrentValue
		}
		if previous, ok := seen[anchor]; ok {
			if targets[previous].CurrentValue != image {
				return nil, fmt.Errorf("%s:%d: one ARG controls multiple base image identities", file, anchor+1)
			}
			targets[previous].DockerfileExpressions = append(targets[previous].DockerfileExpressions, target.DockerfileExpressions...)
			continue
		}
		seen[anchor] = len(targets)
		target.FieldLine, target.CurrentValue = anchor+1, image
		if target.UnresolvedReason == "" {
			target.Image = NewContainerImage(image)
		}
		targets = append(targets, target)
	}
	return targets, nil
}

func editDockerfile(content string, target UpdateTarget, newValue string) (EditResult, error) {
	if target.UnresolvedReason != "" {
		return EditResult{}, fmt.Errorf("cannot edit unresolved base image: %s", target.UnresolvedReason)
	}
	if len(target.DockerfileExpressions) > 0 {
		return editDockerfileArg(content, target, newValue)
	}
	lines := strings.Split(content, "\n")
	index := target.FieldLine - 1
	if index < 0 || index >= len(lines) {
		return EditResult{}, fmt.Errorf("%s: Dockerfile line out of range", target.File)
	}
	before := lines[index]
	match := dockerFrom.FindStringSubmatch(before)
	if match == nil {
		match = dockerArg.FindStringSubmatch(before)
	}
	if match == nil || strings.Trim(match[2], `"'`) != target.CurrentValue {
		return EditResult{}, fmt.Errorf("%s:%d: base image changed since discovery", target.File, target.FieldLine)
	}
	quote := ""
	if strings.HasPrefix(match[2], `"`) {
		quote = `"`
	} else if strings.HasPrefix(match[2], "'") {
		quote = "'"
	}
	lines[index] = match[1] + quote + newValue + quote + match[3]
	return EditResult{File: target.File, Line: target.FieldLine, Before: before, After: lines[index], NewContent: strings.Join(lines, "\n")}, nil
}
