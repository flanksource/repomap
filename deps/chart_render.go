package deps

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
)

// renderedImage is an image a chart runs with its default values, and the template that
// names it.
type renderedImage struct{ Ref, Template string }

func renderChart(chartDir string) ([]renderedImage, error) {
	loaded, err := loadChart(chartDir)
	if err != nil {
		return nil, fmt.Errorf("load chart: %w", err)
	}
	const skipSchema = true
	values, err := chartutil.ToRenderValuesWithSchemaValidation(loaded, nil,
		chartutil.ReleaseOptions{Name: "release", Namespace: "default", IsInstall: true}, chartutil.DefaultCapabilities, skipSchema)
	if err != nil {
		return nil, fmt.Errorf("read its default values: %w", err)
	}
	// In lint mode a value the chart requires but does not default renders empty.
	files, err := engine.Engine{LintMode: true}.Render(loaded, values)
	if err != nil {
		return nil, err
	}
	var images []renderedImage
	for file, content := range files {
		// Keep dependency helpers available to the parent, but collect only its manifests.
		template, ok := strings.CutPrefix(file, loaded.Name()+"/")
		if !ok || !strings.HasPrefix(template, "templates/") {
			continue
		}
		for _, ref := range imageValuesInTemplate(content) {
			images = append(images, renderedImage{Ref: strings.Trim(ref, `"'`), Template: path.Clean(template)})
		}
	}
	slices.SortFunc(images, func(a, b renderedImage) int {
		return strings.Compare(a.Ref+" "+a.Template, b.Ref+" "+b.Template)
	})
	return slices.CompactFunc(images, func(a, b renderedImage) bool { return a.Ref == b.Ref }), nil
}

func canonicalImage(ref string) string {
	host, rest, ok := strings.Cut(ref, "/")
	if ok && (host == "docker.io" || host == "index.docker.io" || host == "registry-1.docker.io") {
		ref = rest
	}
	return strings.TrimPrefix(ref, "library/")
}

func isSameImage(rendered, written string) bool {
	return canonicalImage(rendered) == canonicalImage(written)
}

// namesImage reports whether the chart writes a rendered image's name without its version.
func namesImage(rendered, written string) bool {
	name, version := splitImageRef(rendered)
	return version != "" && !strings.Contains(written, "@") && imageTagSeparator(written) < 0 && isSameImage(name, written)
}
