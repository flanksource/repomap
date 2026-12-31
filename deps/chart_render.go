package deps

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
)

// renderedImage is an image a chart runs with its default values, and the template that
// names it.
type renderedImage struct{ ref, template string }

// renderedImages renders a chart without its subcharts, which are charts of their own.
// Helm gives a template no access to the environment, to files outside the chart or to
// the network, so rendering someone else's chart is safe.
func renderedImages(chartDir string) ([]renderedImage, error) {
	loaded, err := loader.LoadDir(chartDir)
	if err != nil {
		return nil, fmt.Errorf("load chart: %w", err)
	}
	loaded.SetDependencies()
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
		_, template, _ := strings.Cut(file, "/")
		for _, ref := range imageValuesInTemplate(content) {
			images = append(images, renderedImage{ref: strings.Trim(ref, `"'`), template: path.Clean(template)})
		}
	}
	slices.SortFunc(images, func(a, b renderedImage) int {
		return strings.Compare(a.ref+" "+a.template, b.ref+" "+b.template)
	})
	return slices.CompactFunc(images, func(a, b renderedImage) bool { return a.ref == b.ref }), nil
}

// isSameImage reports whether a rendered reference is one written in the chart, with the
// registry the template put before it.
func isSameImage(rendered, written string) bool {
	return rendered == written || strings.HasSuffix(rendered, "/"+written)
}

// namesImage reports whether the chart writes a rendered image's name without its version.
func namesImage(rendered, written string) bool {
	name, version := splitImageRef(rendered)
	return version != "" && !strings.Contains(written, "@") && imageTagSeparator(written) < 0 && isSameImage(name, written)
}
