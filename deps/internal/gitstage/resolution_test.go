package gitstage

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("reviewed conflict resolution", func() {
	var dir string
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(out))
		return string(out)
	}
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		git("init", "--quiet")
		Expect(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/app\n"), 0600)).To(Succeed())
		git("add", "--", "go.mod")
	})
	It("previews without mutation and publishes only reviewed paths", func() {
		ctx := context.Background()
		r, err := Inspect(ctx, dir, []string{"go.mod", "go.sum"})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(r.Close)
		files := r.Working()
		files["go.mod"] = []byte("module example.com/updated\n")
		diff, err := r.Preview(ctx, files)
		Expect(err).NotTo(HaveOccurred())
		Expect(diff).To(ContainSubstring("+module example.com/updated"))
		Expect(git("show", ":go.mod")).To(Equal("module example.com/app\n"))
		Expect(r.Apply(ctx, files)).To(Succeed())
		Expect(git("show", ":go.mod")).To(Equal("module example.com/updated\n"))
	})
	It("rejects a proposal after the index changes", func() {
		r, err := Inspect(context.Background(), dir, []string{"go.mod"})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(r.Close)
		Expect(os.WriteFile(filepath.Join(dir, "other"), []byte("user"), 0600)).To(Succeed())
		git("add", "--", "other")
		Expect(r.Apply(context.Background(), r.Working())).To(MatchError(ContainSubstring("index changed")))
	})
	It("rejects a proposal after a working file changes", func() {
		r, err := Inspect(context.Background(), dir, []string{"go.mod"})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(r.Close)
		files := r.Working()
		Expect(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/user\n"), 0600)).To(Succeed())
		Expect(r.Apply(context.Background(), files)).To(MatchError(ContainSubstring("changed during review")))
	})
	It("stages reviewed bytes even when the index stat cache says unchanged", func() {
		git("update-index", "--assume-unchanged", "--", "go.mod")
		Expect(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/new\n"), 0600)).To(Succeed())
		r, err := Inspect(context.Background(), dir, []string{"go.mod"})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(r.Close)
		trial := filepath.Join(r.session.scratch, "trial")
		Expect(os.WriteFile(trial, r.session.original, 0600)).To(Succeed())
		Expect(r.StageReviewed(context.Background(), trial)).To(Succeed())
		data, err := runGit(context.Background(), dir, trial, nil, "show", ":go.mod")
		Expect(err).NotTo(HaveOccurred())
		Expect(string(data)).To(Equal("module example.com/new\n"))
	})
})
