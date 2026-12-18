package changeclass_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/repomap"
	"github.com/flanksource/repomap/changeclass"
)

func TestChangeClass(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Change classification")
}

var _ = Describe("Classify", func() {
	var classifier *changeclass.Classifier
	BeforeEach(func() {
		var err error
		classifier, err = changeclass.New(nil)
		Expect(err).NotTo(HaveOccurred())
	})

	DescribeTable("default rules",
		func(in changeclass.Input, want changeclass.Result) {
			Expect(classifier.Classify(in)).To(Equal(want))
		},
		Entry("generated file", changeclass.Input{Path: "api/v1/zz_generated.deepcopy.go", Class: "body"},
			changeclass.Result{Category: changeclass.Generated, Severity: repomap.Medium, Rule: "generated", Tags: []changeclass.Category{changeclass.Behaviour}}),
		Entry("go test file", changeclass.Input{Path: "internal/x/x_test.go", Class: "body"},
			changeclass.Result{Category: changeclass.Tests, Severity: repomap.Medium, Rule: "tests", Tags: []changeclass.Category{changeclass.Behaviour}}),
		Entry("vitest file", changeclass.Input{Path: "www/src/a.test.tsx", Class: "added"},
			changeclass.Result{Category: changeclass.Tests, Severity: repomap.Medium, Rule: "tests", Tags: []changeclass.Category{changeclass.Behaviour}}),
		Entry("docs scope", changeclass.Input{Path: "docs/a.md", Scopes: []string{"docs"}},
			changeclass.Result{Category: changeclass.Docs, Severity: repomap.Info, Rule: "docs"}),
		Entry("ci scope", changeclass.Input{Path: ".github/workflows/pr.yml", Scopes: []string{"ci"}},
			changeclass.Result{Category: changeclass.CI, Severity: repomap.Low, Rule: "ci"}),
		Entry("go.mod", changeclass.Input{Path: "go.mod"},
			changeclass.Result{Category: changeclass.Dependency, Severity: repomap.Medium, Rule: "dependency-manifest"}),
		Entry("import change", changeclass.Input{Path: "a.go", Class: "import"},
			changeclass.Result{Category: changeclass.Dependency, Severity: repomap.Low, Rule: "dependency-import"}),
		Entry("gofmt only", changeclass.Input{Path: "a.go", Class: "format"},
			changeclass.Result{Category: changeclass.CosmeticFormat, Severity: repomap.Info, Rule: "cosmetic-format"}),
		Entry("whitespace-only document", changeclass.Input{Path: "a.xml", WhitespaceOnly: true},
			changeclass.Result{Category: changeclass.CosmeticFormat, Severity: repomap.Info, Rule: "cosmetic-format"}),
		Entry("new network effect", changeclass.Input{Path: "a.go", Class: "body", EffectsAdded: []string{"network.io"}},
			changeclass.Result{Category: changeclass.Behaviour, Severity: repomap.High, Rule: "effects-changed"}),
		Entry("public signature", changeclass.Input{Path: "pkg/a.go", Class: "signature", Public: true},
			changeclass.Result{Category: changeclass.BreakingAPI, Severity: repomap.Critical, Rule: "breaking-api", Tags: []changeclass.Category{changeclass.Behaviour}}),
		Entry("public rename", changeclass.Input{Path: "pkg/a.go", Class: "renamed", Public: true},
			changeclass.Result{Category: changeclass.BreakingAPI, Severity: repomap.Critical, Rule: "breaking-api", Tags: []changeclass.Category{changeclass.Rename}}),
		Entry("public addition", changeclass.Input{Path: "pkg/a.go", Class: "added", Public: true},
			changeclass.Result{Category: changeclass.APIAddition, Severity: repomap.Medium, Rule: "api-addition", Tags: []changeclass.Category{changeclass.Behaviour}}),
		Entry("internal rename", changeclass.Input{Path: "internal/a.go", Class: "renamed"},
			changeclass.Result{Category: changeclass.Rename, Severity: repomap.Low, Rule: "rename"}),
		Entry("move", changeclass.Input{Path: "internal/b.go", Class: "moved"},
			changeclass.Result{Category: changeclass.RefactorMove, Severity: repomap.Low, Rule: "refactor-move"}),
		Entry("domain kinds require a project rule", changeclass.Input{Kind: "script"}, changeclass.Result{}),
		Entry("config scope", changeclass.Input{Path: "chart/values.yaml", Scopes: []string{"config"}},
			changeclass.Result{Category: changeclass.Config, Severity: repomap.Medium, Rule: "config"}),
		Entry("private body", changeclass.Input{Path: "internal/a.go", Class: "body"},
			changeclass.Result{Category: changeclass.Behaviour, Severity: repomap.Medium, Rule: "behaviour"}),
		Entry("nothing matches", changeclass.Input{Path: "README"}, changeclass.Result{}),
	)

	It("lets a project rule win over the defaults", func() {
		project, err := changeclass.New(changeclass.Rules{{ID: "billing", When: `change.path.startsWith("internal/billing/")`, Category: changeclass.BreakingAPI, Severity: repomap.Critical}})
		Expect(err).NotTo(HaveOccurred())
		Expect(project.Classify(changeclass.Input{Path: "internal/billing/fee.go", Class: "body"})).To(Equal(
			changeclass.Result{Category: changeclass.BreakingAPI, Severity: repomap.Critical, Rule: "billing", Tags: []changeclass.Category{changeclass.Behaviour}}))
	})

	It("refuses an unknown category", func() {
		_, err := changeclass.New(changeclass.Rules{{ID: "x", When: "true", Category: "nope", Severity: repomap.Low}})
		Expect(err).To(MatchError(ContainSubstring(`unknown category "nope"`)))
	})

	It("refuses an expression that does not compile", func() {
		_, err := changeclass.New(changeclass.Rules{{ID: "x", When: "change.", Category: changeclass.Docs, Severity: repomap.Low}})
		Expect(err).To(MatchError(ContainSubstring("change rule x: compile")))
	})
})
