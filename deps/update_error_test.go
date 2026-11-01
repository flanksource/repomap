package deps

import (
	"errors"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("dependency update errors", func() {
	It("reports each shared failure once and links affected rows to it", func() {
		const reason = "target go.mod is unmerged"
		plans := []UpdatePlan{
			{Name: "acme/core", File: "go.mod", Error: reason},
			{Name: "acme/ui", File: "go.mod", Error: reason},
			{Name: "acme/other", File: "other/go.mod", StageError: "index changed"},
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
		Expect(err.Error()).To(ContainSubstring("[2]"))
		Expect(err.Error()).To(ContainSubstring("2 dependencies"))
	})
})
