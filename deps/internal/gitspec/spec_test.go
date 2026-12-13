package gitspec

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestGitSpec(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Git dependency specs")
}

const sha = "0123456789abcdef0123456789abcdef01234567"

var _ = Describe("Parse", func() {
	DescribeTable("keeps pnpm path params out of the ref and through Pin", func(value string, expected Spec, pinned string) {
		spec, ok, err := Parse(value)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(spec).To(Equal(expected))
		Expect(spec.Pin(sha)).To(Equal(pinned))
	},
		Entry("ref then path", "github:acme/mono#main&path:packages/ui",
			Spec{Remote: "https://github.com/acme/mono.git", Base: "github:acme/mono", Ref: "main", Params: []string{"path:packages/ui"}},
			"github:acme/mono#"+sha+"&path:packages/ui"),
		Entry("path only", "github:acme/mono#path:packages/ui",
			Spec{Remote: "https://github.com/acme/mono.git", Base: "github:acme/mono", Params: []string{"path:packages/ui"}},
			"github:acme/mono#"+sha+"&path:packages/ui"),
		Entry("npm semver range stays the ref", "github:acme/widget#semver:^1.0.0",
			Spec{Remote: "https://github.com/acme/widget.git", Base: "github:acme/widget", Ref: "semver:^1.0.0"},
			"github:acme/widget#"+sha),
	)
})

var _ = Describe("FromRepository", func() {
	DescribeTable("normalizes registry repository metadata", func(repository, directory, base, remote, path string) {
		spec, err := FromRepository(repository, directory)
		Expect(err).NotTo(HaveOccurred())
		Expect(spec.Base).To(Equal(base))
		Expect(spec.Remote).To(Equal(remote))
		Expect(spec.Path()).To(Equal(path))
	},
		Entry("git+https monorepo", "git+https://github.com/acme/mono.git", "packages/ui", "github:acme/mono", "https://github.com/acme/mono.git", "packages/ui"),
		Entry("https without .git", "https://github.com/acme/widget", "", "github:acme/widget", "https://github.com/acme/widget.git", ""),
		Entry("git protocol", "git://github.com/acme/widget.git", "", "github:acme/widget", "https://github.com/acme/widget.git", ""),
		Entry("shorthand", "acme/widget", "", "github:acme/widget", "https://github.com/acme/widget.git", ""),
		Entry("provider shorthand", "gitlab:acme/platform/widget", "", "gitlab:acme/platform/widget", "https://gitlab.com/acme/platform/widget.git", ""),
		Entry("scp", "git@github.com:acme/widget.git", "./packages/x/", "github:acme/widget", "https://github.com/acme/widget.git", "packages/x"),
		Entry("self hosted", "https://git.example.com/acme/widget.git", "", "git+https://git.example.com/acme/widget.git", "https://git.example.com/acme/widget.git", ""),
	)

	It("fails on a package without a repository", func() {
		_, err := FromRepository("", "")
		Expect(err).To(MatchError(ContainSubstring("no repository")))
	})
})
