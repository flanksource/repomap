package nodespec

import (
	"fmt"
	"regexp"
	"strings"
)

type Spec struct {
	PackageName, Version string
	Alias                bool
}

func Parse(name, value string) (Spec, error) {
	spec := Spec{PackageName: name, Version: value}
	if !strings.HasPrefix(value, "npm:") {
		return spec, nil
	}
	spec.Alias = true
	source := strings.TrimPrefix(value, "npm:")
	index := strings.LastIndex(source, "@")
	if index > 0 {
		spec.PackageName, spec.Version = source[:index], source[index+1:]
	} else {
		spec.PackageName, spec.Version = source, "latest"
	}
	parts := strings.Split(strings.TrimPrefix(spec.PackageName, "@"), "/")
	if spec.PackageName == "" || spec.Version == "" || strings.ContainsAny(spec.PackageName, " :#") || strings.HasPrefix(spec.PackageName, "@") && len(parts) != 2 || !strings.HasPrefix(spec.PackageName, "@") && len(parts) != 1 {
		return Spec{}, fmt.Errorf("invalid npm alias %q", value)
	}
	return spec, nil
}

var versionTag = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._-]*$`)

func IsTag(value string) bool { return versionTag.MatchString(value) }

func (s Spec) Pin(version string) string {
	if s.Alias {
		return "npm:" + s.PackageName + "@" + version
	}
	return version
}
