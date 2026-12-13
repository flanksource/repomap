package deps

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func resolveGradleManifest(project Project) (*Node, []Warning, error) {
	root, err := parseGradleBuildFile(project.File)
	if err != nil {
		return nil, nil, err
	}
	return root, []Warning{{Manager: ManagerGradle, Project: project.Dir, Message: "offline Gradle build-file parsing includes direct dependency declarations only; resolved transitive edges are unavailable"}}, nil
}

var gradleDepRe = regexp.MustCompile(`(?m)^\s*([A-Za-z][A-Za-z0-9_]*(?:Implementation|CompileOnly|RuntimeOnly|Api|TestImplementation|testImplementation|implementation|api|compileOnly|runtimeOnly|testRuntimeOnly|annotationProcessor|kapt)?)\s*(?:\(?\s*)["']([^:"']+):([^:"']+):([^"']+)["']`)

func parseGradleBuildFile(path string) (*Node, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	root := NewNode(ManagerGradle, filepath.Base(filepath.Dir(path)), "")
	root.Path = path
	root.Source = filepath.Base(path)
	for _, idx := range gradleDepRe.FindAllSubmatchIndex(data, -1) {
		text := func(group int) string { return string(data[idx[2*group]:idx[2*group+1]]) }
		scope := text(1)
		name := text(2) + ":" + text(3)
		child := NewNode(ManagerGradle, name, text(4))
		child.Depth = 1
		child.Direct = true
		child.Location = spanLocation(path, data, idx[4], idx[9])
		child.Scope = scope
		child.Dev = strings.Contains(strings.ToLower(scope), "test")
		root.Children = append(root.Children, child)
	}
	sortChildren(root)
	return root, nil
}
