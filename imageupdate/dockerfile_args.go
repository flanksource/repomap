package imageupdate

import (
	"fmt"
	"regexp"
	"strings"
)

type DockerfileExpression struct {
	Line  int
	Value string
}

var dockerVariable = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)`)

type unresolvedDockerArg struct{ message string }

func (e *unresolvedDockerArg) Error() string { return e.message }

func dockerfileArgTarget(target UpdateTarget, expression string, line int, lines []string, args map[string]int) (UpdateTarget, int, error) {
	matches := dockerVariable.FindAllStringSubmatchIndex(expression, -1)
	if len(matches) != 1 {
		return target, 0, fmt.Errorf("%s:%d: base image must use a single defined ARG", target.File, line+1)
	}
	match := matches[0]
	token := expression[match[0]:match[1]]
	name := strings.Trim(token, "${}")
	anchor, ok := args[name]
	if !ok {
		return target, 0, &unresolvedDockerArg{fmt.Sprintf("%s:%d: base image ARG %s has no global default", target.File, line+1, name)}
	}
	arg := dockerArg.FindStringSubmatch(lines[anchor])
	value := strings.Trim(arg[2], `"'`)
	if value == "" || strings.Contains(value, "$") {
		return target, 0, &unresolvedDockerArg{fmt.Sprintf("%s:%d: unresolved base image ARG %s", target.File, line+1, name)}
	}
	target.DockerfileValue = value
	target.DockerfilePrefix = expression[:match[0]]
	target.DockerfileSuffix = strings.Split(expression[match[1]:], "@")[0]
	target.DockerfileExpressions = []DockerfileExpression{{Line: line + 1, Value: expression}}
	target.CurrentValue = strings.Replace(expression, token, value, 1)
	return target, anchor, nil
}

func editDockerfileArg(content string, target UpdateTarget, newValue string) (EditResult, error) {
	lines := strings.Split(content, "\n")
	anchor := target.FieldLine - 1
	if anchor < 0 || anchor >= len(lines) {
		return EditResult{}, fmt.Errorf("dockerfile ARG anchor out of range")
	}
	before := lines[anchor]
	arg := dockerArg.FindStringSubmatch(before)
	if arg == nil || strings.Trim(arg[2], `"'`) != target.DockerfileValue {
		return EditResult{}, fmt.Errorf("dockerfile ARG changed since discovery")
	}
	value := newValue
	if target.DockerfilePrefix != "" || target.DockerfileSuffix != "" {
		tagged := strings.Split(newValue, "@")[0]
		if !strings.HasPrefix(tagged, target.DockerfilePrefix) || !strings.HasSuffix(tagged, target.DockerfileSuffix) {
			return EditResult{}, fmt.Errorf("updated image no longer matches Dockerfile ARG expression")
		}
		value = strings.TrimSuffix(strings.TrimPrefix(tagged, target.DockerfilePrefix), target.DockerfileSuffix)
	}
	quote := ""
	if strings.HasPrefix(arg[2], `"`) {
		quote = `"`
	} else if strings.HasPrefix(arg[2], "'") {
		quote = "'"
	}
	lines[anchor] = arg[1] + quote + value + quote + arg[3]
	for _, expression := range target.DockerfileExpressions {
		index := expression.Line - 1
		if index < 0 || index >= len(lines) {
			return EditResult{}, fmt.Errorf("dockerfile FROM anchor out of range")
		}
		from := dockerFrom.FindStringSubmatch(lines[index])
		if from == nil || from[2] != expression.Value {
			return EditResult{}, fmt.Errorf("dockerfile FROM changed since discovery")
		}
		updated := strings.Split(expression.Value, "@")[0]
		if _, digest, ok := strings.Cut(newValue, "@"); ok && (target.DockerfilePrefix != "" || target.DockerfileSuffix != "") {
			updated += "@" + digest
		}
		lines[index] = from[1] + updated + from[3]
	}
	return EditResult{File: target.File, Line: target.FieldLine, Before: before, After: lines[anchor], NewContent: strings.Join(lines, "\n")}, nil
}
