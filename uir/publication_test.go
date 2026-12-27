package uir

import (
	"encoding/json"
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/repomap/deps"
	"github.com/flanksource/repomap/kubernetes"
)

const (
	goModPath   = "svc/go.mod"
	deployPath  = "k8s/deploy.yaml"
	goModText   = "module example.com/svc\n\nrequire golang.org/x/net v0.30.0\nrequire github.com/pkg/errors v0.9.1\n"
	deployText  = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\nspec:\n  containers:\n    - name: app\n      image: nginx:1.25\n"
	netID       = "go:golang.org/x/net@v0.30.0"
	errorsID    = "go:github.com/pkg/errors@v0.9.1"
	textID      = "go:golang.org/x/text@v0.19.0"
	sysID       = "go:golang.org/x/sys@v0.26.0"
	nginxID     = "image:nginx@1.25"
	advisoryURL = "https://github.com/advisories/GHSA-xxxx-yyyy-zzzz"
)

func factSet() *deps.FactSet {
	netLocation := &deps.Location{File: goModPath, StartLine: 3, StartColumn: 1, EndLine: 3, EndColumn: 33}
	return &deps.FactSet{
		Version: deps.FactsVersion,
		Root:    deps.FactRoot{Dir: "/repo", Remote: "https://example.com/repo.git", Commit: "abc123", Dirty: true, DirtyTime: "20261102T101500.000000000Z"},
		Manifests: []deps.FactManifest{
			{Path: goModPath, SHA256: hashHex([]byte(goModText))},
			{Path: deployPath, SHA256: hashHex([]byte(deployText))},
		},
		Dependencies: []deps.FactDependency{
			{ID: netID, Manager: deps.ManagerGo, Name: "golang.org/x/net", Version: "v0.30.0", Project: "svc", Direct: true, Location: netLocation},
			{ID: errorsID, Manager: deps.ManagerGo, Name: "github.com/pkg/errors", Version: "v0.9.1", Project: "svc", Direct: true,
				Location: &deps.Location{File: goModPath, StartLine: 4, StartColumn: 1, EndLine: 4, EndColumn: 37}},
			{ID: textID, Manager: deps.ManagerGo, Name: "golang.org/x/text", Version: "v0.19.0", Project: "svc", Indirect: true},
			{ID: sysID, Manager: deps.ManagerGo, Name: "golang.org/x/sys", Version: "v0.26.0", Project: "svc", Indirect: true},
			{ID: nginxID, Manager: deps.ManagerImage, Name: "nginx", Version: "1.25", Project: "k8s",
				Location: &deps.Location{File: deployPath, StartLine: 8, StartColumn: 14, EndLine: 8, EndColumn: 24}},
		},
		Edges: []deps.Edge{
			{From: netID, To: textID, Manager: deps.ManagerGo},
			{From: netID, To: textID, Manager: deps.ManagerGo},
			{From: textID, To: sysID, Manager: deps.ManagerGo},
		},
		Resources: []deps.FactResource{{
			Ref:      kubernetes.KubernetesRef{APIVersion: "apps/v1", Kind: "Deployment", Name: "web"},
			Location: deps.Location{File: deployPath, StartLine: 1, StartColumn: 1, EndLine: 8, EndColumn: 24},
			Containers: []deps.FactContainer{{
				Name: "app", Location: deps.Location{File: deployPath, StartLine: 7, StartColumn: 7, EndLine: 8, EndColumn: 24}, Images: []string{nginxID},
			}},
		}},
		SecurityUpdates: []deps.FactSecurity{{
			DependencyID: netID, GHSA: "GHSA-xxxx-yyyy-zzzz", CVE: "CVE-2026-0001", Severity: "high", URL: advisoryURL,
			CurrentVersion: "v0.30.0", TargetVersion: "v0.31.0", Location: *netLocation,
		}},
	}
}

func sources() map[string][]byte {
	return map[string][]byte{goModPath: []byte(goModText), deployPath: []byte(deployText)}
}

// project renders a publication as stable lines, naming ids by "kind:name" via SymbolID.
func project(p PublicationPayload) []string {
	names := map[string]string{}
	lines := []string{fmt.Sprintf("root %s %q %s %s", p.RootKey, p.Name, p.Location.URI, p.Revision)}
	for _, s := range p.Symbols {
		names[SymbolID(s.Identity)] = s.Kind + ":" + s.Name
		lines = append(lines, fmt.Sprintf("symbol %s:%s pkg=%s", s.Kind, s.Name, s.PackagePath))
	}
	for _, d := range p.Documents {
		lines = append(lines, fmt.Sprintf("doc %s pkg=%s", d.PathKey, d.PackagePath))
		for _, s := range d.Content.Symbols {
			props, _ := json.Marshal(s.Props)
			measures, _ := json.Marshal(s.Measures)
			lines = append(lines, fmt.Sprintf("  decl %s:%s ord=%d range=%v bytes=%v props=%s measures=%s", s.Kind, s.Identifier.Method, s.Ordinal, s.Extent, s.ExtentBytes, props, measures))
		}
		for _, r := range d.Content.Relationships {
			targets := []string{}
			for _, t := range r.Targets {
				targets = append(targets, names[t])
			}
			lines = append(lines, fmt.Sprintf("  rel %s %s -> %v ref=%q %s evidence=%v", r.Kind, names[r.Source], targets, r.Reference, r.Resolution, r.Evidence.Bytes))
		}
	}
	return lines
}

var _ = Describe("Publication", func() {
	It("maps facts to the full expected publication", func() {
		p, err := Publication(factSet(), sources())
		Expect(err).NotTo(HaveOccurred())
		Expect(project(p)).To(Equal([]string{
			`root repomap:/repo "repo" /repo git-abc123-dirty-20261102T101500.000000000Z`,
			`symbol dep.image:nginx pkg=k8s`,
			`symbol k8s.container:app pkg=k8s`,
			`symbol k8s.resource:web pkg=k8s`,
			`symbol dep.package:github.com/pkg/errors pkg=svc`,
			`symbol dep.package:golang.org/x/net pkg=svc`,
			`symbol dep.package:golang.org/x/text pkg=svc`,
			`symbol security.advisory:GHSA-xxxx-yyyy-zzzz pkg=svc`,
			`doc k8s/deploy.yaml pkg=k8s`,
			`  decl k8s.resource:web ord=0 range=[1 1 8 24] bytes=[0 118] props={"api_version":"apps/v1","kind":"Deployment","name":"web"} measures=null`,
			`  decl k8s.container:app ord=1 range=[7 7 8 24] bytes=[85 118] props=null measures=null`,
			`  decl dep.image:nginx ord=2 range=[8 14 8 24] bytes=[108 118] props={"manager":"image","project":"k8s","version":"1.25"} measures=null`,
			`  rel k8s.contains k8s.resource:web -> [k8s.container:app] ref="" static evidence=[0 118]`,
			`  rel k8s.uses_image k8s.container:app -> [dep.image:nginx] ref="" static evidence=[85 118]`,
			`doc svc/go.mod pkg=svc`,
			`  decl dep.package:golang.org/x/net ord=0 range=[3 1 3 33] bytes=[24 56] props={"dev":false,"direct":true,"manager":"go","project":"svc","version":"v0.30.0"} measures={"open_advisories":1}`,
			`  decl security.advisory:GHSA-xxxx-yyyy-zzzz ord=1 range=[3 1 3 33] bytes=[24 56] props={"current_version":"v0.30.0","cve":"CVE-2026-0001","ghsa":"GHSA-xxxx-yyyy-zzzz","indirect":false,"severity":"high","target_version":"v0.31.0","url":"` + advisoryURL + `"} measures=null`,
			`  decl dep.package:github.com/pkg/errors ord=2 range=[4 1 4 37] bytes=[57 93] props={"dev":false,"direct":true,"manager":"go","project":"svc","version":"v0.9.1"} measures={"open_advisories":0}`,
			`  rel dep.provides dep.package:github.com/pkg/errors -> [] ref="github.com/pkg/errors" unresolved evidence=[57 93]`,
			`  rel dep.provides dep.package:golang.org/x/net -> [] ref="golang.org/x/net" unresolved evidence=[24 56]`,
			`  rel dep.requires dep.package:golang.org/x/net -> [dep.package:golang.org/x/text] ref="" static evidence=[24 56]`,
			`  rel security.affects security.advisory:GHSA-xxxx-yyyy-zzzz -> [dep.package:golang.org/x/net] ref="" static evidence=[24 56]`,
		}))
	})

	It("publishes references by what provides them, reusing the resource's symbol", func() {
		facts := factSet()
		deployment := facts.Resources[0]
		deployment.Containers = nil
		reference := func(kind, to string, target *deps.FactResource, missing bool) deps.FactReference {
			return deps.FactReference{Kind: kind, Cluster: "prod", From: deployment, To: to, Target: target, Missing: missing}
		}
		facts.References = []deps.FactReference{
			reference(RelUsesConfig, "Secret/shop/gone", nil, true),
			reference(RelUsesConfig, "ConfigMap/shop/generated", nil, false),
			reference(RelSelects, "Deployment/shop/web", &deployment, false),
		}
		publication, err := Publication(facts, sources())
		Expect(err).NotTo(HaveOccurred())
		got := map[string]string{}
		for _, document := range publication.Documents {
			for _, relationship := range document.Content.Relationships {
				if relationship.Props != nil {
					Expect(relationship.Props).To(Equal(map[string]any{"cluster": "prod", "to": relationship.Reference}))
					got[relationship.Kind+" "+relationship.Reference] = fmt.Sprintf("%s %d line %d", relationship.Resolution, len(relationship.Targets), relationship.Evidence.Range[0])
				}
			}
		}
		Expect(got).To(Equal(map[string]string{
			"k8s.uses_config Secret/shop/gone":         "unresolved 0 line 1",
			"k8s.uses_config ConfigMap/shop/generated": "dynamic 0 line 1",
			"k8s.selects Deployment/shop/web":          "static 1 line 1",
		}))
	})

	It("is deterministic", func() {
		first, err := Publication(factSet(), sources())
		Expect(err).NotTo(HaveOccurred())
		for range 5 {
			again, err := Publication(factSet(), sources())
			Expect(err).NotTo(HaveOccurred())
			Expect(again).To(Equal(first))
		}
	})

	DescribeTable("fails fast on inconsistent input",
		func(mutate func(*deps.FactSet, map[string][]byte), message string) {
			facts, src := factSet(), sources()
			mutate(facts, src)
			_, err := Publication(facts, src)
			Expect(err).To(MatchError(ContainSubstring(message)))
		},
		Entry("source hash mismatch", func(_ *deps.FactSet, s map[string][]byte) { s[goModPath] = []byte(goModText + "\n") }, "changed since the facts were collected"),
		Entry("missing source", func(_ *deps.FactSet, s map[string][]byte) { delete(s, deployPath) }, "source of manifest k8s/deploy.yaml was not provided"),
		Entry("direct dependency without location", func(f *deps.FactSet, _ map[string][]byte) { f.Dependencies[0].Location = nil }, "direct dependency "+netID+" has no declaration location"),
		Entry("location outside the manifests", func(f *deps.FactSet, _ map[string][]byte) { f.Dependencies[0].Location.File = "other/go.mod" }, "not a manifest of the facts"),
		Entry("location beyond the source", func(f *deps.FactSet, _ map[string][]byte) { f.Dependencies[0].Location.EndColumn = 99 }, "beyond the end of line"),
		Entry("edge to an unknown dependency", func(f *deps.FactSet, _ map[string][]byte) { f.Edges[0].To = "go:missing@v1" }, "references an unknown dependency"),
		Entry("advisory for an unknown dependency", func(f *deps.FactSet, _ map[string][]byte) { f.SecurityUpdates[0].DependencyID = "go:missing@v1" }, "unknown dependency"),
		Entry("advisory lookup error", func(f *deps.FactSet, _ map[string][]byte) { f.SecurityUpdates[0].Error = "rate limited" }, "rate limited"),
		Entry("dirty tree without a time", func(f *deps.FactSet, _ map[string][]byte) { f.Root.DirtyTime = "" }, "needs dirty_time"),
		Entry("wrong facts version", func(f *deps.FactSet, _ map[string][]byte) { f.Version = "0" }, "facts version"),
	)
})

var _ = Describe("byteOffset", func() {
	It("counts columns in UTF-16 units", func() {
		source := []byte("x\na😀b\n")
		starts := lineStarts(source)
		offset, err := byteOffset(source, starts, 2, 4)
		Expect(err).NotTo(HaveOccurred())
		Expect(strings.HasPrefix(string(source[offset:]), "b")).To(BeTrue())
		_, err = byteOffset(source, starts, 2, 3)
		Expect(err).To(MatchError(ContainSubstring("surrogate")))
	})
})
