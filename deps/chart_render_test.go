package deps

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeChart(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "Chart.yaml"), "apiVersion: v2\nname: ui\nversion: 1.0.0\nappVersion: v3.2.1\n"+
		"dependencies:\n  - {name: common, version: 1.0.0, repository: \"https://charts.example.com\"}\n")
	for name, content := range files {
		writeFile(t, filepath.Join(dir, name), content)
	}
	return dir
}

func chartRefs(t *testing.T, dir string) ([]string, []Warning) {
	t.Helper()
	nodes, warnings := chartImageNodes(dir, dir)
	var refs []string
	for _, node := range nodes {
		refs = append(refs, node.Source)
	}
	slices.Sort(refs)
	return refs, warnings
}

func TestChartImagesPutTogetherByTemplates(t *testing.T) {
	for name, test := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"a name and a version from different places": {map[string]string{
			"values.yaml":        "global: {registry: docker.io, prefix: acme}\nimage: {name: \"{{.Values.global.prefix}}/ui\", tag: \"\"}\n",
			"templates/app.yaml": "containers:\n  - image: \"{{ tpl .Values.global.registry . }}/{{ tpl .Values.image.name . }}:{{ .Values.image.tag | default .Chart.AppVersion }}\"\n",
		}, []string{"docker.io/acme/ui:v3.2.1"}},
		"a version the values leave out": {map[string]string{
			"values.yaml":        "image: {repository: acme/ui}\n",
			"templates/app.yaml": "image: {{ .Values.image.repository }}:{{ .Chart.AppVersion }}\n",
		}, []string{"acme/ui:v3.2.1"}},
		"one the values already have, given a registry": {map[string]string{
			"values.yaml":        "image: {repository: acme/ui, tag: \"1\"}\n",
			"templates/app.yaml": "image: docker.io/{{ .Values.image.repository }}:{{ .Values.image.tag }}\n",
		}, []string{"acme/ui:1"}},
		"one that is off by default, and a value that is required": {map[string]string{
			"values.yaml":        "db: {enabled: false, image: \"postgres:17\"}\n",
			"templates/db.yaml":  "{{ if .Values.db.enabled }}\nimage: {{ .Values.db.image }}\n{{ end }}\n",
			"templates/app.yaml": "host: {{ required \"set a host\" .Values.host }}\nimage: acme/ui:{{ .Chart.AppVersion }}\n",
		}, []string{"acme/ui:v3.2.1", "postgres:17"}},
	} {
		t.Run(name, func(t *testing.T) {
			refs, warnings := chartRefs(t, writeChart(t, test.files))
			if !slices.Equal(refs, test.want) || len(warnings) != 0 {
				t.Fatalf("images = %v, want %v (warnings %v)", refs, test.want, warnings)
			}
		})
	}
}

func TestAChartThatCannotBeRenderedSaysWhatIsMissing(t *testing.T) {
	refs, warnings := chartRefs(t, writeChart(t, map[string]string{
		"values.yaml":        "sidecar: {image: \"busybox:1\"}\n",
		"templates/app.yaml": "image: {{ include \"common.image\" . }}\n",
	}))
	if !slices.Equal(refs, []string{"busybox:1"}) {
		t.Fatalf("images = %v", refs)
	}
	if len(warnings) != 1 || warnings[0].Manager != ManagerHelm || !strings.HasPrefix(warnings[0].Message, "chart ") {
		t.Fatalf("warnings = %v", warnings)
	}
}
