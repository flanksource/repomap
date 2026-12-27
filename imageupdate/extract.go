package imageupdate

import (
	"fmt"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"

	"github.com/flanksource/repomap/kubernetes"
)

// podSpecPaths locates the pod spec inside each kind that runs containers.
var podSpecPaths = map[string][]string{
	"Pod":         {"spec"},
	"Deployment":  {"spec", "template", "spec"},
	"StatefulSet": {"spec", "template", "spec"},
	"DaemonSet":   {"spec", "template", "spec"},
	"ReplicaSet":  {"spec", "template", "spec"},
	"Job":         {"spec", "template", "spec"},
	"CronJob":     {"spec", "jobTemplate", "spec", "template", "spec"},
}

// ExtractTargets parses a manifest file's content and returns its container
// images and Flux HelmRelease chart versions. FieldLine on each target is the
// absolute 1-based line of the value, resolved from the YAML AST so the editor
// can replace it surgically. Targets of the valid documents are returned even
// when the error reports documents that could not be parsed.
//
// Documents are split with the line-based splitter (kubernetes.ParseYAMLDocuments)
// and each parsed individually: the goccy AST parser drops every document after a
// comment-only document, which would hide trailing HelmReleases/workloads. The
// per-document line offset is added back so FieldLine stays absolute in the file.
func ExtractTargets(file, content string) ([]UpdateTarget, error) {
	parsed := parseManifest(content)
	return extractTargets(file, parsed), parsed.wrapErr(file)
}

func extractTargets(file string, parsed *manifest) []UpdateTarget {
	var targets []UpdateTarget
	for _, d := range parsed.resources() {
		if path, ok := podSpecPaths[d.ref.Kind]; ok {
			targets = append(targets, extractImages(file, d, path)...)
		} else if d.ref.Kind == "HelmRelease" {
			if t, ok := extractChart(file, d); ok {
				targets = append(targets, t)
			}
		}
	}
	return targets
}

// manifest is one parsed file, shared by the kustomize tree, the source index
// and target extraction so each file is decoded once per discovery.
type manifest struct {
	lines []string
	docs  []kubernetes.YAMLDocument
	err   error
}

func parseManifest(content string) *manifest {
	docs, err := kubernetes.ParseYAMLDocuments(content)
	return &manifest{lines: strings.Split(content, "\n"), docs: docs, err: err}
}

func (m *manifest) wrapErr(file string) error {
	if m.err == nil {
		return nil
	}
	return fmt.Errorf("parse %s: %w", file, m.err)
}

// resourceDoc is a single Kubernetes resource document: its decoded map content,
// its source text, and the line offset that converts positions within the
// document back to absolute file lines.
type resourceDoc struct {
	ref    kubernetes.KubernetesRef
	m      map[string]interface{}
	text   string
	offset int
}

func (m *manifest) resources() []resourceDoc {
	var out []resourceDoc
	for _, d := range m.docs {
		if !kubernetes.IsKubernetesResource(d.Content) {
			continue
		}
		out = append(out, resourceDoc{
			ref:    kubernetes.ExtractKubernetesRef(d),
			m:      d.Content,
			text:   strings.Join(m.lines[d.StartLine-1:d.EndLine], "\n"),
			offset: d.StartLine - 1,
		})
	}
	return out
}

// valueLines returns the absolute 1-based line of the value at each YAML path,
// 0 where a path cannot be resolved. The AST is only built here, because most
// documents (CRDs, ConfigMaps) hold no value anyone needs to locate.
func (d resourceDoc) valueLines(paths ...string) []int {
	lines := make([]int, len(paths))
	file, err := parser.ParseBytes([]byte(d.text), 0)
	if err != nil || len(file.Docs) == 0 {
		return lines
	}
	for i, path := range paths {
		lines[i] = valueLine(file.Docs[0], path, d.offset)
	}
	return lines
}

func extractImages(file string, d resourceDoc, podSpecPath []string) []UpdateTarget {
	podSpec := d.m
	for _, key := range podSpecPath {
		podSpec, _ = podSpec[key].(map[string]interface{})
	}
	var targets []UpdateTarget
	var paths []string
	for _, field := range []string{"initContainers", "containers"} {
		containers, _ := podSpec[field].([]interface{})
		for i, c := range containers {
			container, _ := c.(map[string]interface{})
			image, _ := container["image"].(string)
			if image == "" {
				continue
			}
			name, _ := container["name"].(string)
			path := fmt.Sprintf("$.%s.%s[%d].image", strings.Join(podSpecPath, "."), field, i)
			paths = append(paths, path)
			targets = append(targets, UpdateTarget{
				Ref:           d.ref,
				Kind:          TargetImage,
				File:          file,
				FieldJSONPath: path,
				CurrentValue:  image,
				Image:         NewContainerImage(image),
				ContainerName: name,
			})
		}
	}
	if len(targets) == 0 {
		return nil
	}
	for i, line := range d.valueLines(paths...) {
		targets[i].FieldLine = line
	}
	return targets
}

func extractChart(file string, d resourceDoc) (UpdateTarget, bool) {
	ref := d.ref
	spec, _ := d.m["spec"].(map[string]interface{})
	if spec == nil {
		return UpdateTarget{}, false
	}
	// Flux v2 spec.chartRef points at an OCIRepository/HelmChart that holds the
	// version literal; emit a deferred target that Resolve redirects onto it.
	if chartRef, ok := spec["chartRef"].(map[string]interface{}); ok {
		return extractChartRef(file, ref, chartRef)
	}
	chart, _ := spec["chart"].(map[string]interface{})
	chartSpec, _ := chart["spec"].(map[string]interface{})
	if chartSpec == nil {
		return UpdateTarget{}, false
	}
	version, _ := chartSpec["version"].(string)
	chartName, _ := chartSpec["chart"].(string)

	srcName, srcKind, srcNS := "", "", ""
	if srcRef, ok := chartSpec["sourceRef"].(map[string]interface{}); ok {
		srcName, _ = srcRef["name"].(string)
		srcKind, _ = srcRef["kind"].(string)
		srcNS, _ = srcRef["namespace"].(string)
	}
	if srcKind != "" && srcKind != "HelmRepository" {
		// GitRepository / Bucket sources don't carry chart versions we can resolve.
		return UpdateTarget{}, false
	}
	if srcNS == "" {
		// Default to the HelmRelease's own namespace, but only when the manifest
		// actually pins one. When it doesn't (the namespace is imposed by the
		// Flux/kustomize tree at apply time), leave it empty so Resolve derives
		// the effective namespace from the tree instead of treating "" as real.
		srcNS = ref.Namespace
	}

	path := "$.spec.chart.spec.version"
	lines := d.valueLines(path, "$.spec.chart.spec.chart")
	target := UpdateTarget{
		Ref:                ref,
		Kind:               TargetChart,
		File:               file,
		FieldLine:          lines[0],
		FieldJSONPath:      path,
		CurrentValue:       version,
		ChartName:          chartName,
		ChartLine:          lines[1],
		SourceRefName:      srcName,
		SourceRefNamespace: srcNS,
	}
	if version == "" {
		target.UnresolvedReason = fmt.Sprintf("HelmRelease %s/%s sets no version, so Flux installs the latest chart", ref.Namespace, ref.Name)
	}
	return target, true
}

// valueLine resolves the 1-based line of the value at a YAML path within a
// single-document parse, adding offset to yield the absolute file line. Returns
// 0 when the path cannot be resolved.
func valueLine(doc *ast.DocumentNode, pathStr string, offset int) int {
	path, err := yaml.PathString(pathStr)
	if err != nil {
		return 0
	}
	node, err := path.FilterNode(doc.Body)
	if err != nil || node == nil {
		return 0
	}
	tok := node.GetToken()
	if tok == nil {
		return 0
	}
	return tok.Position.Line + offset
}
