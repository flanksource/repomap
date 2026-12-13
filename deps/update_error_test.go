package deps

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/flanksource/repomap/deps/security"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("dependency update errors", func() {
	It("explains a staging conflict and shows how to stage just the image update", func(ctx SpecContext) {
		const file = "remote-runner.yaml"
		dir := filepath.Join(GinkgoT().TempDir(), "example repo")
		Expect(os.MkdirAll(filepath.Join(dir, "specs"), 0o755)).To(Succeed())
		path := filepath.Join(dir, "specs", file)
		Expect(os.WriteFile(path, []byte(deploymentUpdateFixture), 0o644)).To(Succeed())
		Expect(prepareUpdateTestRepo(dir)).To(Succeed())
		edited := strings.Replace(deploymentUpdateFixture, "1.25.3", "1.26.0", 1)
		Expect(os.WriteFile(path, []byte(edited), 0o644)).To(Succeed())
		GinkgoT().Chdir(filepath.Dir(path))

		plans, err := Update(ctx, ".", UpdateOptions{
			Managers: []Manager{ManagerImage}, Filters: []string{"*nginx*"},
			ImageResolver:    fakeImageVersionResolver{"nginx": {"1.27.0", "1.26.0"}},
			SelectCandidates: selectAllAt("1.27.0"),
		})
		Expect(err).To(HaveOccurred())
		root, pathErr := filepath.EvalSymlinks(dir)
		Expect(pathErr).NotTo(HaveOccurred())
		Expect(err.Error()).To(Equal(`[1] Could not stage remote-runner.yaml (1 dependency)
    The update overlaps existing edits. Your staged changes are intact.
    Repomap left the updated files in your working tree.

    1. Review unstaged and staged changes.
       cd '` + root + `'
       git diff -- 'specs/remote-runner.yaml'
       git diff --cached -- 'specs/remote-runner.yaml'

    2. Resolve overlapping edits, then stage only the changes you want.
       git add -p -- 'specs/remote-runner.yaml'

    Rerunning repomap does not stage updates already at the selected version.`))
		Expect(plans).To(HaveLen(1))
		Expect(plans[0].Written).To(BeTrue())
		Expect(plans[0].Staged).To(BeEmpty())
		Expect(plans[0].StageError).NotTo(BeEmpty())
	})

	It("reports each shared failure once and links affected rows to it", func() {
		const reason = "target go.mod is unmerged"
		plans := []UpdatePlan{
			{Name: "acme/core", File: "go.mod", Error: reason},
			{Name: "acme/ui", File: "go.mod", Error: reason},
			{Name: "acme/other", File: "other/go.mod", StageError: "index changed", Security: []security.Alert{{Number: 1}}},
		}
		result, err := finishUpdate(plans)
		Expect(result).To(Equal(plans))
		Expect(err).To(HaveOccurred())
		Expect(strings.Count(err.Error(), reason)).To(Equal(1))
		var updateErr *UpdateError
		Expect(errors.As(err, &updateErr)).To(BeTrue())
		Expect(updateErr.Rows[0]["status"].String()).To(Equal("failed [1]"))
		Expect(updateErr.Rows[1]["status"].String()).To(Equal("failed [1]"))
		Expect(updateErr.Rows[2]["status"].String()).To(Equal("stage failed [2]"))
		Expect(updateErr.Rows[0]["error"].String()).To(Equal(reason))
		Expect(err.Error()).To(ContainSubstring("[1]"))
		Expect(err.Error()).To(ContainSubstring("[2] Could not stage other/go.mod (1 dependency, 1 alert)\n    index changed"))
		Expect(err.Error()).To(ContainSubstring("2 dependencies"))
	})
})
