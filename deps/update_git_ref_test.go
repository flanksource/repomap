package deps

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Git ref pins", func() {
	const (
		prSHA     = "1111111111111111111111111111111111111111"
		branchSHA = "2222222222222222222222222222222222222222"
		tagObject = "3333333333333333333333333333333333333333"
		tagSHA    = "4444444444444444444444444444444444444444"
	)
	remote := "https://github.com/acme/mono.git"

	DescribeTable("resolves a ref on the remote to a full commit SHA", func(ref, lsRemote string, wanted []string, expected gitRefTarget) {
		runner := &updateFakeRunner{responses: map[string]CommandResult{}}
		if wanted != nil {
			runner.responses["git ls-remote "+remote+" "+strings.Join(wanted, " ")] = CommandResult{Stdout: lsRemote}
		}
		Expect(resolveGitRef(context.Background(), runner, remote, ref)).To(Equal(expected))
	},
		Entry("GitHub pull request", "126", prSHA+"\trefs/pull/126/head\n",
			[]string{"refs/pull/126/head", "refs/merge-requests/126/head"}, gitRefTarget{SHA: prSHA, Ref: "refs/pull/126/head"}),
		Entry("GitLab merge request", "7", prSHA+"\trefs/merge-requests/7/head\n",
			[]string{"refs/pull/7/head", "refs/merge-requests/7/head"}, gitRefTarget{SHA: prSHA, Ref: "refs/merge-requests/7/head"}),
		Entry("branch wins over tag", "main", tagSHA+"\trefs/tags/main\n"+branchSHA+"\trefs/heads/main\n",
			[]string{"refs/heads/main", "refs/tags/main"}, gitRefTarget{SHA: branchSHA, Ref: "refs/heads/main"}),
		Entry("annotated tag is peeled", "v1.0.0", tagObject+"\trefs/tags/v1.0.0\n"+tagSHA+"\trefs/tags/v1.0.0^{}\n",
			[]string{"refs/heads/v1.0.0", "refs/tags/v1.0.0"}, gitRefTarget{SHA: tagSHA, Ref: "refs/tags/v1.0.0"}),
		Entry("full SHA needs no lookup", branchSHA, "", nil, gitRefTarget{SHA: branchSHA, Ref: branchSHA}),
	)

	DescribeTable("fails when the remote does not advertise the ref", func(ref, message string) {
		runner := &updateFakeRunner{succeedByDefault: true}
		_, err := resolveGitRef(context.Background(), runner, remote, ref)
		Expect(err).To(MatchError(ContainSubstring(message)))
	},
		Entry("missing pull request", "999", "refs/pull/999/head"),
		Entry("abbreviated SHA", "abc1234", "full 40-character commit SHA"),
	)

	It("switches a registry pnpm dependency to the PR head of its monorepo package", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"dependencies":{"@acme/ui":"^0.3.18"}}`), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "pnpm-lock.yaml"), []byte("lockfileVersion: '9.0'\n"), 0o644)).To(Succeed())
		runner := &updateFakeRunner{responses: map[string]CommandResult{
			"pnpm view @acme/ui repository --json":                                         {Stdout: `{"type":"git","url":"git+https://github.com/acme/mono.git","directory":"packages/ui"}`},
			"git ls-remote " + remote + " refs/pull/126/head refs/merge-requests/126/head": {Stdout: prSHA + "\trefs/pull/126/head\n"},
		}}
		plans, err := Update(context.Background(), dir, UpdateOptions{Managers: []Manager{ManagerPNPM}, Filters: []string{"@acme/ui"}, GitRef: "126", DryRun: true, Runner: runner})
		Expect(err).NotTo(HaveOccurred())
		Expect(plans).To(HaveLen(1))
		pinned := "github:acme/mono#" + prSHA + "&path:packages/ui"
		Expect(plans[0].NewVersion).To(Equal(pinned))
		Expect(plans[0].ResolvedRef).To(Equal("refs/pull/126/head"))
		Expect(plans[0].Command).To(Equal([]string{"pnpm", "add", "--lockfile-only", "--ignore-scripts", "--save-prod", "@acme/ui@" + pinned}))
		Expect(plans[0].DryRun).To(BeTrue())
	})

	It("refuses an npm monorepo package, which npm cannot install from a Git subdirectory", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"dependencies":{"@acme/ui":"^0.3.18"}}`), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "package-lock.json"), []byte(`{"lockfileVersion":3}`), 0o644)).To(Succeed())
		runner := &updateFakeRunner{responses: map[string]CommandResult{
			"npm view @acme/ui repository --json": {Stdout: `{"url":"git+https://github.com/acme/mono.git","directory":"packages/ui"}`},
		}}
		plans, err := Update(context.Background(), dir, UpdateOptions{Managers: []Manager{ManagerNPM}, Filters: []string{"@acme/ui"}, GitRef: "126", DryRun: true, Runner: runner})
		Expect(err).To(HaveOccurred())
		Expect(plans).To(HaveLen(1))
		Expect(plans[0].Error).To(ContainSubstring("npm cannot install a Git subdirectory"))
	})

	It("pins a Go module to a branch head with go get", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/app\n\ngo 1.26\n\nrequire github.com/acme/widget v1.0.0\n"), 0o644)).To(Succeed())
		widget := "https://github.com/acme/widget"
		runner := &updateFakeRunner{responses: map[string]CommandResult{
			"go list -m -json github.com/acme/widget@v1.0.0":              {Stdout: `{"Path":"github.com/acme/widget","Origin":{"VCS":"git","URL":"` + widget + `"}}`},
			"git ls-remote " + widget + " refs/heads/main refs/tags/main": {Stdout: branchSHA + "\trefs/heads/main\n"},
		}}
		plans, err := Update(context.Background(), dir, UpdateOptions{Managers: []Manager{ManagerGo}, GitRef: "main", DryRun: true, Runner: runner})
		Expect(err).NotTo(HaveOccurred())
		Expect(plans).To(HaveLen(1))
		Expect(plans[0].Command).To(Equal([]string{"go", "get", "github.com/acme/widget@" + branchSHA}))
		Expect(plans[0].ResolvedRef).To(Equal("refs/heads/main"))
	})

	It("refuses a PR number that matches dependencies from several repositories", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/app\n\ngo 1.26\n\nrequire (\n\tgithub.com/acme/a v1.0.0\n\tgithub.com/acme/b v1.0.0\n)\n"), 0o644)).To(Succeed())
		runner := &updateFakeRunner{responses: map[string]CommandResult{
			"go list -m -json github.com/acme/a@v1.0.0": {Stdout: `{"Path":"github.com/acme/a","Origin":{"VCS":"git","URL":"https://github.com/acme/a"}}`},
			"go list -m -json github.com/acme/b@v1.0.0": {Stdout: `{"Path":"github.com/acme/b","Origin":{"VCS":"git","URL":"https://github.com/acme/b"}}`},
		}}
		_, err := Update(context.Background(), dir, UpdateOptions{Managers: []Manager{ManagerGo}, Filters: []string{"github.com/acme/*"}, GitRef: "12", DryRun: true, Runner: runner})
		Expect(err).To(MatchError(ContainSubstring("span 2 repositories")))
	})

	It("rejects combining a ref with another version mode", func() {
		_, err := Update(context.Background(), GinkgoT().TempDir(), UpdateOptions{GitRef: "main", Latest: true})
		Expect(err).To(MatchError(ContainSubstring("#<ref> pin cannot be combined")))
	})
})
