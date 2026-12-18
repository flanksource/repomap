package changeclass

import "github.com/flanksource/repomap"

// DefaultRules are the built-in classification, in priority order. Where a
// file is (generated, test, docs, CI, manifests) decides before what changed
// in it; an observed effect change outranks the shape of the diff.
var DefaultRules = Rules{
	{ID: "generated", When: `change.path.matches("(^|/)zz_generated[^/]*$|\\.pb\\.go$|_gen\\.go$|\\.generated\\.")`, Category: Generated, Severity: repomap.Info},
	{ID: "tests", When: `"test" in change.scopes || change.path.matches("_test\\.go$|\\.(test|spec)\\.[cm]?[jt]sx?$|(^|/)testdata/")`, Category: Tests, Severity: repomap.Low},
	{ID: "docs", When: `"docs" in change.scopes || change.path.matches("\\.mdx?$")`, Category: Docs, Severity: repomap.Info},
	{ID: "ci", When: `"ci" in change.scopes`, Category: CI, Severity: repomap.Low},
	{ID: "dependency-manifest", When: `change.path.matches("(^|/)(go\\.mod|go\\.sum|package\\.json|pnpm-lock\\.yaml|package-lock\\.json|yarn\\.lock)$")`, Category: Dependency, Severity: repomap.Medium},
	{ID: "dependency-import", When: `change.class == "import"`, Category: Dependency, Severity: repomap.Low},
	{ID: "cosmetic-format", When: `change.class == "format" || change.whitespace_only`, Category: CosmeticFormat, Severity: repomap.Info},
	{ID: "effects-changed", When: `size(change.effects_added) > 0 || size(change.effects_removed) > 0`, Category: Behaviour, Severity: repomap.High},
	{ID: "breaking-api", When: `change.public && change.class in ["signature", "removed", "renamed"]`, Category: BreakingAPI, Severity: repomap.Critical},
	{ID: "api-addition", When: `change.public && change.class == "added"`, Category: APIAddition, Severity: repomap.Medium},
	{ID: "rename", When: `change.class == "renamed"`, Category: Rename, Severity: repomap.Low},
	{ID: "refactor-move", When: `change.class == "moved"`, Category: RefactorMove, Severity: repomap.Low},
	{ID: "config", When: `"config" in change.scopes`, Category: Config, Severity: repomap.Medium},
	{ID: "behaviour", When: `change.class in ["body", "structure", "signature", "added", "removed"]`, Category: Behaviour, Severity: repomap.Medium},
}
